package kb

import (
	"context"
	"sync/atomic"
	"time"
)

// Foreground searches share the same disks and CPU as the index. At most two scans run at once; further callers wait
// with their own context instead of adding more parallel stat/read workers. Active callers include queued ones, so
// the index yields as soon as a search arrives, before it holds any index lock.
const (
	foregroundSearchSlots = 2
	// ForegroundSearchBudget is the assistant's own ceiling for one interactive KB query, below the MCP read-only
	// caller's 60 s deadline. It leaves time to return the matches gathered so far instead of losing the whole call.
	ForegroundSearchBudget = 30 * time.Second
	searchWaitLogAfter     = 2 * time.Second
	searchSlowLogAfter     = 5 * time.Second
)

type searchGate struct {
	slots  chan struct{}
	active atomic.Int64
	last   atomic.Int64 // UnixNano of the latest search arrival
}

func (e *Engine) searchGateState() *searchGate {
	if g := e.Store.searchGate.Load(); g != nil {
		return g
	}
	g := &searchGate{slots: make(chan struct{}, foregroundSearchSlots)}
	if e.Store.searchGate.CompareAndSwap(nil, g) {
		return g
	}
	return e.Store.searchGate.Load()
}

// beginSearch reserves one foreground scan slot. The returned release is idempotent. A caller whose context ends
// while queued stops before reading any file.
func (e *Engine) beginSearch(ctx context.Context) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	g := e.searchGateState()
	start := time.Now()
	g.last.Store(start.UnixNano())
	g.active.Add(1)
	release := func() {
		<-g.slots
		g.active.Add(-1)
	}
	if err := ctx.Err(); err != nil {
		g.active.Add(-1)
		return func() {}, err
	}
	select {
	case g.slots <- struct{}{}:
	case <-ctx.Done():
		g.active.Add(-1)
		return func() {}, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		release()
		return func() {}, err
	}
	if waited := time.Since(start); waited >= searchWaitLogAfter {
		e.logf("search: waited %s for a foreground scan slot (active %d)", waited.Round(time.Millisecond), g.active.Load())
	}
	var once atomic.Bool
	return func() {
		if once.CompareAndSwap(false, true) {
			release()
		}
	}, nil
}

// SearchActive reports whether a foreground search is running or waiting for a slot.
func (e *Engine) SearchActive() bool {
	g := e.Store.searchGate.Load()
	return g != nil && g.active.Load() > 0
}

// LastSearchAt is when the latest foreground search arrived; zero before the first one. The assistant's background
// gate treats a recent search as foreground activity even after the scan itself finished.
func (e *Engine) LastSearchAt() time.Time {
	g := e.Store.searchGate.Load()
	if g == nil {
		return time.Time{}
	}
	n := g.last.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// SetBackgroundWait installs the assistant's cooperative pressure gate for index updates. It is set once when a
// writable engine is opened, before the lane loop uses it; nil restores standalone behavior.
func (e *Engine) SetBackgroundWait(wait func(context.Context) error) { e.backgroundWait = wait }

// yieldBackground is called by an index update only where it holds no search-index lock.
func (e *Engine) yieldBackground(ctx context.Context) error {
	if e.backgroundWait == nil {
		return nil
	}
	return e.backgroundWait(ctx)
}

func (e *Engine) logSlowSearch(start time.Time, hits int, partial bool) {
	took := time.Since(start)
	if took < searchSlowLogAfter {
		return
	}
	// Counts and duration only: never the query, a path or a document's text.
	e.logf("search: took %s, returned %d hit line(s), partial=%v", took.Round(time.Millisecond), hits, partial)
}

// logSearchPhase names a slow phase without the query, a file path or an identity. It lets an operator tell a
// blocked directory walk, recording snapshot or index-state read from ordinary file scanning.
func (e *Engine) logSearchPhase(phase string, took time.Duration) {
	if took < searchWaitLogAfter {
		return
	}
	e.logf("search: %s took %s", phase, took.Round(time.Millisecond))
}
