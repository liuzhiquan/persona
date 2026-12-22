package contextbudget_test

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/logicalhistory/contextbudget"
)

// The hub numbers the snapshots it answers in the order their live parts were read, across concurrent messages.
func TestRevisionsOnlyGrow(t *testing.T) {
	var c contextbudget.Revisions
	var mu sync.Mutex
	var seen []int64
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			var read int64
			rev := c.ReadLive(context.Background(), func() { mu.Lock(); read = int64(len(seen)); seen = append(seen, -1); mu.Unlock() })
			mu.Lock()
			seen[read] = rev
			mu.Unlock()
		})
	}
	wg.Wait()
	for i := 1; i < len(seen); i++ {
		if seen[i] <= seen[i-1] {
			t.Fatalf("revision %d after %d: the order of the reads is lost", seen[i], seen[i-1])
		}
	}
}

// One conversation's slow read does not hold the others: they read out of turn and unnumbered.
func TestSlowLiveReadDoesNotHoldOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c contextbudget.Revisions
		release := make(chan struct{})
		first := make(chan int64, 1)
		go func() { first <- c.ReadLive(t.Context(), func() { <-release }) }()
		synctest.Wait()
		start, read := time.Now(), false
		if rev := c.ReadLive(t.Context(), func() { read = true }); rev != 0 || !read || time.Since(start) > time.Second {
			t.Fatalf("revision %d (read %v) after %s, want an unnumbered read at once", rev, read, time.Since(start))
		}
		close(release)
		if rev := <-first; rev == 0 || c.ReadLive(t.Context(), func() {}) <= rev {
			t.Fatal("the turn was not handed on")
		}
	})
}
