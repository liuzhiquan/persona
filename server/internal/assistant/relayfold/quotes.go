// Verified owner quotes carried by relays (#3822). The book keeps what the hub
// checked for a sender and message reference, with the same retention and
// upgrade scrubbing as the settings record it persists. R is the root's brief
// payload, passed through as JSON; this package does not interpret it.
//
//persona:layer library
package relayfold

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	RelayQuotesKey = "assistant.quotes"
	QuoteMemory    = 14 * 24 * time.Hour
	QuotesKept     = 64
)

// quote is one verified quote: what the receiver's brief takes, and when it was sent.
type quote[R any] struct {
	Request       R         `json:"request"`
	At            time.Time `json:"at"`
	SourceChecked bool      `json:"source_checked,omitempty"`
	Superseded    bool      `json:"superseded,omitempty"`
}

// QuoteRecord is the persisted quote shape. Its fields are the settings wire format.
type QuoteRecord[R any] = quote[R]

// quoteBook holds verified quotes by sender and reference. Mu/M/Loaded are exported for the root's white-box tests;
// production uses Verified, Keep and Supersede.
type quoteBook[R any] struct {
	Mu     sync.Mutex
	Loaded bool
	M      map[string]QuoteRecord[R]

	deps atomic.Pointer[bookDeps]
}

// QuoteBook is the root service's field type.
type QuoteBook[R any] = quoteBook[R]

// Bind supplies lazy settings and logging. The functions are called on use, so test store swaps and logger setup
// take effect without rebinding.
func (b *quoteBook[R]) Bind(store func() HandoverStore, logf func(string, ...any)) {
	if b.deps.Load() == nil {
		b.deps.CompareAndSwap(nil, &bookDeps{store: store, logf: logf})
	}
}

func (b *quoteBook[R]) logError(format string, args ...any) {
	d := b.deps.Load()
	if d != nil && d.logf != nil {
		d.logf(format, args...)
	}
}

func (b *quoteBook[R]) settings() HandoverStore {
	d := b.deps.Load()
	if d == nil || d.store == nil {
		return nil
	}
	return d.store()
}

func QuoteRef(from, id string) string { return from + "/" + id }

// LoadLocked reads the record and drops entries written before source sharing was checked.
func (b *quoteBook[R]) LoadLocked(ctx context.Context) bool {
	if b.Loaded {
		return true
	}
	m := map[string]QuoteRecord[R]{}
	if st := b.settings(); st != nil {
		if _, err := st.Setting(ctx, RelayQuotesKey, &m); err != nil {
			b.logError("load relay quotes: %v", err)
			return false
		}
		before := len(m)
		for k, q := range m {
			if !q.SourceChecked {
				delete(m, k)
			}
		}
		if len(m) != before {
			if err := st.PutSetting(ctx, RelayQuotesKey, m); err != nil {
				b.logError("remove unverified relay quotes: %v", err)
				return false
			}
		}
	}
	if m == nil {
		m = map[string]QuoteRecord[R]{}
	}
	b.M, b.Loaded = m, true
	return true
}

// Verified returns a clone of the stored request for from/id, unless it was superseded. clone may be nil when R has
// no reference fields to copy.
func (b *quoteBook[R]) Verified(ctx context.Context, from, id string, clone func(R) R) (R, bool) {
	var zero R
	if from == "" || id == "" {
		return zero, false
	}
	b.Mu.Lock()
	defer b.Mu.Unlock()
	if !b.LoadLocked(ctx) {
		return zero, false
	}
	q, ok := b.M[QuoteRef(from, id)]
	if !ok || q.Superseded {
		return zero, false
	}
	req := q.Request
	if clone != nil {
		req = clone(req)
	}
	return req, true
}

// Keep stores req under reference and applies the age/count retention before saving.
func (b *quoteBook[R]) Keep(ctx context.Context, from, reference string, req R) {
	b.Mu.Lock()
	defer b.Mu.Unlock()
	if !b.LoadLocked(ctx) {
		return
	}
	now := time.Now().UTC()
	b.M[QuoteRef(from, reference)] = QuoteRecord[R]{Request: req, At: now, SourceChecked: true}
	keys := make([]string, 0, len(b.M))
	for k, q := range b.M {
		if now.Sub(q.At) > QuoteMemory {
			delete(b.M, k)
			continue
		}
		keys = append(keys, k)
	}
	if len(keys) > QuotesKept {
		slices.SortFunc(keys, func(x, y string) int { return b.M[x].At.Compare(b.M[y].At) })
		for _, k := range keys[:len(keys)-QuotesKept] {
			delete(b.M, k)
		}
	}
	st := b.settings()
	if st == nil {
		return
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := st.PutSetting(sctx, RelayQuotesKey, b.M); err != nil {
		b.logError("save relay quotes: %v", err)
	}
}

// Supersede marks the stored records matches selects, then saves once when any changed.
func (b *quoteBook[R]) Supersede(ctx context.Context, matches func(R) bool) {
	if matches == nil {
		return
	}
	b.Mu.Lock()
	defer b.Mu.Unlock()
	if !b.LoadLocked(ctx) {
		return
	}
	changed := false
	for k, q := range b.M {
		if q.Superseded || !matches(q.Request) {
			continue
		}
		q.Superseded = true
		b.M[k] = q
		changed = true
	}
	if !changed {
		return
	}
	st := b.settings()
	if st == nil {
		return
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := st.PutSetting(sctx, RelayQuotesKey, b.M); err != nil {
		b.logError("save superseded relay quotes: %v", err)
	}
}
