package artifactapp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/db"
)

type flakyViewStore struct {
	mu      sync.Mutex
	calls   int
	batches [][]db.ArtifactViewDelta
}

var errViewFlush = errors.New("flush failed")

func (s *flakyViewStore) FlushArtifactViewCounts(_ context.Context, batch []db.ArtifactViewDelta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.calls == 1 {
		return errViewFlush
	}
	cp := append([]db.ArtifactViewDelta(nil), batch...)
	s.batches = append(s.batches, cp)
	return nil
}

func TestViewsConcurrentRecordAndFailedFlushRecovery(t *testing.T) {
	var views Views
	store := &flakyViewStore{}
	now := time.Now().UTC()
	const goroutines = 8
	const perGoroutine = 50
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < perGoroutine; j++ {
				views.Record("art", now)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		views.Flush(context.Background(), store)
	}()
	close(start)
	wg.Wait()

	// The concurrent flush may have observed an empty buffer and skipped the store. Two more attempts cover both
	// that case and the one where it failed after taking a batch; the successful retry includes every increment.
	views.Flush(context.Background(), store)
	views.Flush(context.Background(), store)
	store.mu.Lock()
	defer store.mu.Unlock()
	var total int64
	for _, batch := range store.batches {
		for _, delta := range batch {
			if delta.ArtifactID == "art" {
				total += delta.Count
			}
		}
	}
	if total != goroutines*perGoroutine {
		t.Fatalf("flushed %d views, want %d", total, goroutines*perGoroutine)
	}
	views.mu.Lock()
	defer views.mu.Unlock()
	if len(views.m) != 0 {
		t.Fatalf("successful flush left %d artifacts buffered", len(views.m))
	}
}
