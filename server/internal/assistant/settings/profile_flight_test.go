package settings_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/settings"
)

func TestProfileFlightCoalescesSpaceReadsAndHandlesPerCallerETag(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var flight settings.ProfileFlight
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		var builds atomic.Int32

		// First fetch the expected ETag using a single plain GET.
		probeReq := httptest.NewRequest(http.MethodGet, "/api/v1/assistant", nil)
		probeRec := httptest.NewRecorder()
		settings.WriteProfile(probeRec, probeReq, map[string]any{"main": "conv-1"}, false)
		wantETag := probeRec.Header().Get("ETag")
		if wantETag == "" {
			t.Fatal("expected ETag on plain profile response")
		}

		var wg sync.WaitGroup
		recs := make([]*httptest.ResponseRecorder, 4)
		for i := range recs {
			recs[i] = httptest.NewRecorder()
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				req := httptest.NewRequest(http.MethodGet, "/api/v1/assistant", nil)
				if idx == 0 {
					req.Header.Set("If-None-Match", wantETag)
				}
				flight.Serve(recs[idx], req, "", false, "", "", true, true, "en", func(w http.ResponseWriter, r *http.Request) {
					builds.Add(1)
					select {
					case started <- struct{}{}:
					default:
					}
					<-release
					settings.WriteProfile(w, r, map[string]any{"main": "conv-1"}, false)
				})
			}(i)
		}

		<-started
		synctest.Wait()
		close(release)
		wg.Wait()

		if builds.Load() != 1 {
			t.Fatalf("builds = %d, want 1", builds.Load())
		}
		if recs[0].Code != http.StatusNotModified || recs[0].Body.Len() != 0 {
			t.Fatalf("matching ETag caller got status=%d bodyLen=%d, want 304 empty", recs[0].Code, recs[0].Body.Len())
		}
		for i := 1; i < len(recs); i++ {
			if recs[i].Code != http.StatusOK || recs[i].Header().Get("ETag") != wantETag || recs[i].Body.Len() == 0 {
				t.Fatalf("caller %d got status=%d etag=%q bodyLen=%d", i, recs[i].Code, recs[i].Header().Get("ETag"), recs[i].Body.Len())
			}
		}
	})
}

func TestProfileFlightSeparatesSpacesAndInvalidatesAfterWrite(t *testing.T) {
	var flight settings.ProfileFlight
	started := make(chan struct{})
	release := make(chan struct{})
	var builds atomic.Int32

	preDone := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assistant?space=health", nil)
		rec := httptest.NewRecorder()
		flight.Serve(rec, req, "health", false, "", "", true, false, "en", func(w http.ResponseWriter, r *http.Request) {
			builds.Add(1)
			close(started)
			<-release
			settings.WriteProfile(w, r, map[string]any{"version": "before"}, false)
		})
		preDone <- rec.Code
	}()
	<-started

	// Different space does not join the health flight.
	otherReq := httptest.NewRequest(http.MethodGet, "/api/v1/assistant?space=work", nil)
	otherRec := httptest.NewRecorder()
	flight.Serve(otherRec, otherReq, "work", false, "", "", true, false, "en", func(w http.ResponseWriter, r *http.Request) {
		builds.Add(1)
		settings.WriteProfile(w, r, map[string]any{"space": "work"}, false)
	})
	if otherRec.Code != http.StatusOK {
		t.Fatalf("other space status = %d, want 200", otherRec.Code)
	}

	// Write invalidates active flights so a fresh read for health sees post-write data immediately.
	flight.Invalidate()
	afterReq := httptest.NewRequest(http.MethodGet, "/api/v1/assistant?space=health", nil)
	afterRec := httptest.NewRecorder()
	flight.Serve(afterRec, afterReq, "health", false, "", "", true, false, "en", func(w http.ResponseWriter, r *http.Request) {
		builds.Add(1)
		settings.WriteProfile(w, r, map[string]any{"version": "after"}, false)
	})
	if afterRec.Code != http.StatusOK || afterRec.Body.String() != "{\"version\":\"after\"}\n" {
		t.Fatalf("post-write health read got status=%d body=%q", afterRec.Code, afterRec.Body.String())
	}

	close(release)
	if code := <-preDone; code != http.StatusOK {
		t.Fatalf("pre-write read status = %d, want 200", code)
	}
	if builds.Load() != 3 {
		t.Fatalf("builds = %d, want 3", builds.Load())
	}
}

func TestProfileFlightCancelsSharedBuildWhenLastWaiterDisconnects(t *testing.T) {
	var flight settings.ProfileFlight
	started := make(chan struct{})
	canceled := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		defer close(done)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assistant?space=health", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		flight.Serve(rec, req, "health", false, "", "", true, false, "en", func(w http.ResponseWriter, r *http.Request) {
			close(started)
			<-r.Context().Done()
			close(canceled)
		})
	}()

	<-started
	cancel()
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("shared profile build was not canceled when its only caller disconnected")
	}
	<-done
}

func TestProfileFlightRecoversPanicAndUnblocksWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var flight settings.ProfileFlight
		started := make(chan struct{}, 1)
		release := make(chan struct{})

		var wg sync.WaitGroup
		var panics atomic.Int32
		recs := make([]*httptest.ResponseRecorder, 3)
		for i := range recs {
			recs[i] = httptest.NewRecorder()
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				// Simulate net/http / hub recoverPanics on each request goroutine.
				defer func() {
					if r := recover(); r != nil {
						panics.Add(1)
						recs[idx].WriteHeader(http.StatusInternalServerError)
					}
				}()
				req := httptest.NewRequest(http.MethodGet, "/api/v1/assistant?space=health", nil)
				flight.Serve(recs[idx], req, "health", false, "", "", true, false, "en", func(w http.ResponseWriter, r *http.Request) {
					select {
					case started <- struct{}{}:
					default:
					}
					<-release
					panic("synthetic profile panic")
				})
			}(i)
		}

		<-started
		synctest.Wait()
		close(release)
		wg.Wait()

		if panics.Load() != 1 {
			t.Fatalf("leader panics unwound to HTTP boundary = %d, want 1", panics.Load())
		}
		for i, rec := range recs {
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("waiter %d got status %d, want 500 after panic unwind", i, rec.Code)
			}
		}

		// Subsequent request must not see stale or poisoned flight state.
		nextReq := httptest.NewRequest(http.MethodGet, "/api/v1/assistant?space=health", nil)
		nextRec := httptest.NewRecorder()
		flight.Serve(nextRec, nextReq, "health", false, "", "", true, false, "en", func(w http.ResponseWriter, r *http.Request) {
			settings.WriteProfile(w, r, map[string]any{"ok": true}, false)
		})
		if nextRec.Code != http.StatusOK {
			t.Fatalf("post-panic status = %d, want 200", nextRec.Code)
		}
	})
}
