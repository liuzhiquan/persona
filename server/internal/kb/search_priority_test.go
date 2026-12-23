package kb

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestSearchSlotWaitHonorsCancellation(t *testing.T) {
	e := &Engine{Store: &Store{Dir: t.TempDir()}}
	first, err := e.beginSearch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.beginSearch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	defer second()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	release, err := e.beginSearch(ctx)
	if err == nil {
		release()
		t.Fatal("third search acquired a slot while both were held")
	}
	if ctx.Err() == nil {
		t.Fatalf("beginSearch error = %v, want the context deadline", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("queued search waited %s after cancellation", took)
	}
}

func TestSearchIndexYieldsToForegroundSearch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "docs", "a.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("needle in a document\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &Engine{Store: &Store{Dir: dir}}

	// Hold one foreground slot so the update's gate sees an active search. The second slot still lets the real
	// search below run while the update is paused at a safe boundary.
	held, err := e.beginSearch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	reached := make(chan struct{}, 1)
	resume := make(chan struct{})
	e.SetBackgroundWait(func(ctx context.Context) error {
		if e.SearchActive() {
			select {
			case reached <- struct{}{}:
			default:
			}
			select {
			case <-resume:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	})

	updateDone := make(chan error, 1)
	go func() {
		_, err := e.UpdateSearchIndex(context.Background())
		updateDone <- err
	}()
	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		held()
		close(resume)
		t.Fatal("index update did not reach its yield boundary")
	}

	hits := e.Search("needle", false, 10)
	if len(hits) != 1 {
		held()
		close(resume)
		t.Fatalf("foreground search while the index was paused returned %+v", hits)
	}
	held()
	close(resume)

	select {
	case err := <-updateDone:
		if err != nil {
			t.Fatalf("UpdateSearchIndex: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("index update did not resume")
	}
	if !e.Store.SearchIndexReady() {
		t.Fatal("index did not finish after the foreground search")
	}
}

func TestCanceledSearchStopsAtFileBoundary(t *testing.T) {
	dir := t.TempDir()
	for i := range 120 {
		path := filepath.Join(dir, "docs", fmt.Sprintf("page-%03d.md", i))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("ordinary text without the query\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e := &Engine{Store: &Store{Dir: dir}}
	ctx, cancel := context.WithCancel(context.Background())
	var checked atomic.Int64
	skipPath := func(string) bool {
		checked.Add(1)
		cancel()
		return false
	}

	start := time.Now()
	_, _, _, _, _, partial, err := e.SearchCoverageContext(ctx, "needle", "", false, 10, skipPath)
	if err != nil {
		t.Fatal(err)
	}
	if !partial {
		t.Fatal("canceled search was not marked partial")
	}
	if checked.Load() >= 120 {
		t.Fatalf("canceled search checked all %d files", checked.Load())
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("canceled search took %s to stop", took)
	}
}

func TestSearchIndexStateLockWaitHonorsCancellation(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	s.search.mu.Lock()
	defer s.search.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	if snap := s.search.snapshotContext(ctx, s.searchDir(), false); snap != nil {
		t.Fatal("snapshot returned without the state lock")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("snapshot waited %s after cancellation", took)
	}
}

func TestDirectoryWalkLockWaitHonorsCancellation(t *testing.T) {
	e := &Engine{Store: &Store{Dir: t.TempDir()}}
	e.find.walkMu.Lock()
	defer e.find.walkMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	if o := e.rankedFilesContext(ctx, "", false); len(o.files)+len(o.days)+len(o.moments) != 0 {
		t.Fatal("walk returned files without the lock")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("directory walk waited %s after cancellation", took)
	}
}

func TestRecordingSearchViewCancellationWhileWriteLocked(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, KindRecording, "r1"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := &Store{Dir: dir}
	s.recFilesMu.Lock()
	defer s.recFilesMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	source := s.recordingSearchSourceContext(ctx)
	done := make(chan struct{})
	go func() {
		_ = source.get("r1") // the lazy load waits for the write lock, not source construction
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("recording search waited for the write lock after its context ended")
	}
}
