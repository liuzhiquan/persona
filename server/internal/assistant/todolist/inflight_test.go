package todolist_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/todolist"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestInFlightCoalescesConcurrentReadsAndDoesNotCacheAfterCompletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var group todolist.InFlight[string, int]
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		var calls atomic.Int32

		var wg sync.WaitGroup
		results := make([]int, 5)
		for i := range results {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				val, _, err := group.Do(context.Background(), "default", func(context.Context) (int, error) {
					n := int(calls.Add(1))
					select {
					case started <- struct{}{}:
					default:
					}
					<-release
					return n, nil
				})
				if err != nil {
					t.Errorf("caller %d failed: %v", idx, err)
				}
				results[idx] = val
			}(i)
		}

		<-started
		synctest.Wait()
		close(release)
		wg.Wait()

		if calls.Load() != 1 {
			t.Fatalf("concurrent calls = %d, want 1", calls.Load())
		}
		for i, got := range results {
			if got != 1 {
				t.Fatalf("caller %d got %d, want 1", i, got)
			}
		}

		// A subsequent read after completion must execute fresh (no stale post-write cache).
		next, shared, err := group.Do(context.Background(), "default", func(context.Context) (int, error) {
			return int(calls.Add(1)), nil
		})
		if err != nil || shared || next != 2 {
			t.Fatalf("post-completion call = (%d, %v, %v), want (2, false, nil)", next, shared, err)
		}
	})
}

func TestInFlightCancelsSoloWaiterAndKeepsAliveForRemainingWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var group todolist.InFlight[string, string]

		// Case 1: solo waiter cancels -> shared flight context cancels immediately.
		soloStarted := make(chan struct{})
		soloCanceled := make(chan struct{})
		soloCtx, soloCancel := context.WithCancel(context.Background())
		soloErrCh := make(chan error, 1)
		go func() {
			_, _, err := group.Do(soloCtx, "solo", func(flightCtx context.Context) (string, error) {
				close(soloStarted)
				<-flightCtx.Done()
				close(soloCanceled)
				return "", flightCtx.Err()
			})
			soloErrCh <- err
		}()
		<-soloStarted
		soloCancel()
		if err := <-soloErrCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("solo cancel error = %v, want context.Canceled", err)
		}
		select {
		case <-soloCanceled:
		case <-time.After(time.Second):
			t.Fatal("solo flight context was not canceled when its only waiter left")
		}

		// Case 2: waiter 2 cancels while leader stays -> waiter 2 exits immediately, leader succeeds;
		// Case 3: leader cancels while waiter 3 stays -> shared build stays alive for waiter 3.
		sharedStarted := make(chan struct{})
		releaseShared := make(chan struct{})
		ctx1, cancel1 := context.WithCancel(context.Background())
		err1Ch := make(chan error, 1)
		go func() {
			_, _, err := group.Do(ctx1, "shared", func(flightCtx context.Context) (string, error) {
				close(sharedStarted)
				select {
				case <-releaseShared:
					return "fresh-tree", nil
				case <-flightCtx.Done():
					return "", flightCtx.Err()
				}
			})
			err1Ch <- err
		}()
		<-sharedStarted

		ctx2, cancel2 := context.WithCancel(context.Background())
		err2Ch := make(chan error, 1)
		go func() {
			_, _, err := group.Do(ctx2, "shared", func(context.Context) (string, error) {
				return "unexpected-second-build", nil
			})
			err2Ch <- err
		}()

		res3Ch := make(chan string, 1)
		err3Ch := make(chan error, 1)
		go func() {
			val, _, err := group.Do(context.Background(), "shared", func(context.Context) (string, error) {
				return "unexpected-third-build", nil
			})
			res3Ch <- val
			err3Ch <- err
		}()
		synctest.Wait()

		// Waiter 2 exits immediately on cancel without aborting shared flight.
		cancel2()
		if err := <-err2Ch; !errors.Is(err, context.Canceled) {
			t.Fatalf("waiter 2 error = %v, want context.Canceled", err)
		}

		// Leader cancels while waiter 3 remains -> shared flight stays alive for waiter 3.
		cancel1()
		synctest.Wait()
		close(releaseShared)
		if err := <-err1Ch; !errors.Is(err, context.Canceled) {
			t.Fatalf("leader error = %v, want context.Canceled", err)
		}
		if err := <-err3Ch; err != nil {
			t.Fatalf("waiter 3 error = %v, want nil", err)
		}
		if got := <-res3Ch; got != "fresh-tree" {
			t.Fatalf("waiter 3 got %q, want fresh-tree", got)
		}
	})
}

func TestInFlightInvalidatePreventsPostWriteJoiningPreWriteFlight(t *testing.T) {
	var group todolist.InFlight[string, string]
	preStarted := make(chan struct{})
	releasePre := make(chan struct{})
	preDone := make(chan string, 1)

	go func() {
		val, _, err := group.Do(context.Background(), "key", func(context.Context) (string, error) {
			close(preStarted)
			<-releasePre
			return "pre-write", nil
		})
		if err != nil {
			t.Errorf("pre-write read failed: %v", err)
		}
		preDone <- val
	}()
	<-preStarted

	// Write happens and invalidates active flights.
	group.Invalidate()

	// Post-write read must NOT join the still-running pre-write flight.
	postVal, shared, err := group.Do(context.Background(), "key", func(context.Context) (string, error) {
		return "post-write", nil
	})
	if err != nil || shared || postVal != "post-write" {
		t.Fatalf("post-write read = (%q, %v, %v), want (post-write, false, nil)", postVal, shared, err)
	}

	close(releasePre)
	if got := <-preDone; got != "pre-write" {
		t.Fatalf("pre-write read got %q, want pre-write", got)
	}
}

func TestCollectMissingArchivedRowsStopsImmediatelyOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	want := map[string]bool{"s1": true, "s2": true, "s3": true, "s4": true, "s5": true}
	var reads atomic.Int32
	var logs atomic.Int32

	got, err := todolist.CollectMissingArchivedRows(ctx, nil, want, func(_ context.Context, sid string) (proto.Session, bool, error) {
		n := reads.Add(1)
		if n == 1 {
			cancel()
			return proto.Session{}, false, context.Canceled
		}
		return proto.Session{SessionID: sid}, true, nil
	}, func(string, ...any) {
		logs.Add(1)
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected nil/empty list on cancel, got %d rows", len(got))
	}
	if reads.Load() != 1 {
		t.Fatalf("expected early exit after 1 canceled read, got %d reads", reads.Load())
	}
	if logs.Load() != 0 {
		t.Fatalf("expected 0 log lines on context.Canceled, got %d", logs.Load())
	}
}

func TestInFlightRecoversPanicAndUnblocksWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var group todolist.InFlight[string, string]
		started := make(chan struct{}, 1)
		release := make(chan struct{})

		var wg sync.WaitGroup
		var panics atomic.Int32
		errs := make([]error, 3)
		for i := range errs {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				// Simulate net/http / hub recoverPanics on each request goroutine.
				defer func() {
					if r := recover(); r != nil {
						panics.Add(1)
					}
				}()
				_, _, err := group.Do(context.Background(), "panic-key", func(context.Context) (string, error) {
					select {
					case started <- struct{}{}:
					default:
					}
					<-release
					panic("synthetic inflight panic")
				})
				errs[idx] = err
			}(i)
		}

		<-started
		synctest.Wait()
		close(release)
		wg.Wait()

		if panics.Load() != 1 {
			t.Fatalf("leader panics unwound to caller boundary = %d, want 1", panics.Load())
		}
		abortedWaiters := 0
		for _, err := range errs {
			if err != nil && strings.Contains(err.Error(), "aborted") {
				abortedWaiters++
			}
		}
		if abortedWaiters != 2 {
			t.Fatalf("sibling waiters receiving abort error = %d, want 2 (errs=%v)", abortedWaiters, errs)
		}

		// Subsequent call must execute fresh without poisoned flight state.
		got, shared, err := group.Do(context.Background(), "panic-key", func(context.Context) (string, error) {
			return "recovered-ok", nil
		})
		if err != nil || shared || got != "recovered-ok" {
			t.Fatalf("post-panic call = (%q, %v, %v), want (recovered-ok, false, nil)", got, shared, err)
		}
	})
}
