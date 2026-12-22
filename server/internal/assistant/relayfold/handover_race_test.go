package relayfold

import (
	"context"
	"sync"
	"testing"
	"time"
)

// memSettings is a concurrency-safe standalone settings store for the book tests.
type memSettings struct {
	mu sync.Mutex
	m  map[string]any
}

func newMemSettings() *memSettings { return &memSettings{m: map[string]any{}} }

func (s *memSettings) Setting(_ context.Context, key string, out any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[key]
	if !ok {
		return false, nil
	}
	// The books always read map[string]Handover or map[string]QuoteRecord[int] in these tests.
	switch dst := out.(type) {
	case *map[string]Handover:
		src := v.(map[string]Handover)
		*dst = cloneMap(src)
	case *map[string]QuoteRecord[int]:
		src := v.(map[string]QuoteRecord[int])
		*dst = cloneQuoteMap(src)
	}
	return true, nil
}

func (s *memSettings) PutSetting(_ context.Context, key string, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch src := v.(type) {
	case map[string]Handover:
		s.m[key] = cloneMap(src)
	case map[string]QuoteRecord[int]:
		s.m[key] = cloneQuoteMap(src)
	}
	return nil
}

func cloneMap(src map[string]Handover) map[string]Handover {
	out := make(map[string]Handover, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func cloneQuoteMap(src map[string]QuoteRecord[int]) map[string]QuoteRecord[int] {
	out := make(map[string]QuoteRecord[int], len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func newTestHandoverBook(st *memSettings) *HandoverBook {
	b := &HandoverBook{}
	b.Bind(func() HandoverStore { return st }, nil)
	return b
}

func TestHandoverTransitionsAreIdempotentAndClaimsExpireOnResend(t *testing.T) {
	st := newMemSettings()
	b := newTestHandoverBook(st)
	id, forget := b.For("main", "lead", "Lead", "main", "m1")
	defer forget()

	if b.Set(id, HandoverAnswered, "", nil) {
		t.Fatal("answered before delivered must be refused")
	}
	if !b.Set(id, HandoverQueued, "", nil) {
		t.Fatal("pending -> queued")
	}
	if b.Set(id, HandoverQueued, "", nil) {
		t.Fatal("queued -> queued must not move again")
	}
	if !b.Set(id, HandoverDelivered, "", nil) {
		t.Fatal("queued -> delivered")
	}
	if b.Set(id, HandoverQueued, "", nil) {
		t.Fatal("delivered -> queued must be refused")
	}
	if !b.Set(id, HandoverAnswered, "", nil) {
		t.Fatal("delivered -> answered")
	}
	if b.Set(id, HandoverNotDelivered, HandoverGone, nil) {
		t.Fatal("answered -> not_delivered must be refused")
	}

	now := time.Now().UTC()
	e := Handover{ResentAt: now}
	if ClaimHolds(e, now.Add(-time.Nanosecond)) {
		t.Fatal("an answer from before the resend must not claim the hand-over")
	}
	if !ClaimHolds(e, now) {
		t.Fatal("an answer at the resend time still claims it")
	}
}

func TestHandoverBookConcurrentReadersAndChanges(t *testing.T) {
	st := newMemSettings()
	b := newTestHandoverBook(st)
	id, done := b.For("main", "lead", "Lead", "main", "m1")
	defer done()
	if !b.Set(id, HandoverQueued, "", nil) {
		t.Fatal("queue")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				b.Entry(id)
				b.Kept(id)
				b.HandedWords("lead", "main", "m1")
				b.ToAnswer("main", "lead", func(string, string) (map[string][]time.Time, map[string]bool) {
					return nil, nil
				})
			}
		}()
	}
	wg.Wait()
}

func TestQuoteBookConcurrentKeepAndVerified(t *testing.T) {
	st := newMemSettings()
	b := &QuoteBook[int]{}
	b.Bind(func() HandoverStore { return st }, nil)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 30; j++ {
				b.Keep(context.Background(), "main", "m1", i)
				b.Verified(context.Background(), "main", "m1", nil)
				b.Supersede(context.Background(), func(v int) bool { return v == -1 })
			}
		}(i)
	}
	wg.Wait()
	if _, ok := b.Verified(context.Background(), "main", "m1", nil); !ok {
		t.Fatal("the kept quote disappeared")
	}
}
