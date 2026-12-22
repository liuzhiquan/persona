package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// closeTrackingTransport wraps responses so a test can tell whether their body was closed.
type closeTrackingTransport struct {
	base   http.RoundTripper
	mu     sync.Mutex
	opened int
	closed int
}

func (t *closeTrackingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	t.opened++
	t.mu.Unlock()
	resp.Body = &closeTrackingBody{ReadCloser: resp.Body, t: t}
	return resp, nil
}

func (t *closeTrackingTransport) counts() (opened, closed int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.opened, t.closed
}

type closeTrackingBody struct {
	io.ReadCloser
	t    *closeTrackingTransport
	once sync.Once
}

func (b *closeTrackingBody) Close() error {
	b.once.Do(func() {
		b.t.mu.Lock()
		b.t.closed++
		b.t.mu.Unlock()
	})
	return b.ReadCloser.Close()
}

// TestRedirectDoesNotForwardBotToken: a 3xx from Discord must not be followed, so the redirect target is never
// contacted, never sees the Bot token, and the call fails with the redirect's status.
func TestRedirectDoesNotForwardBotToken(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			const token = "test-bot-token"
			var mu sync.Mutex
			targetHits := 0
			targetAuth := ""
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				targetHits++
				targetAuth = r.Header.Get("Authorization")
				mu.Unlock()
				writeJSON(w, http.StatusOK, map[string]any{"id": "1", "name": "leaked"})
			}))
			t.Cleanup(target.Close)

			originAuth := ""
			originHits := 0
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				originHits++
				originAuth = r.Header.Get("Authorization")
				mu.Unlock()
				http.Redirect(w, r, target.URL+"/leak", status)
			}))
			t.Cleanup(origin.Close)

			hc := network{}.httpClient()
			tracker := &closeTrackingTransport{base: hc.Transport}
			hc.Transport = tracker
			a := newAPI(origin.URL, token, "0.1.2", hc)

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := a.application(ctx)

			mu.Lock()
			gotOriginHits, gotOriginAuth, gotTargetHits, gotTargetAuth := originHits, originAuth, targetHits, targetAuth
			mu.Unlock()
			if gotOriginHits != 1 {
				t.Fatalf("origin hits = %d, want 1", gotOriginHits)
			}
			if gotOriginAuth != "Bot "+token {
				t.Fatalf("origin Authorization = %q, want Bot token", gotOriginAuth)
			}
			if gotTargetHits != 0 {
				t.Fatalf("redirect target was contacted %d times with Authorization %q; want 0", gotTargetHits, gotTargetAuth)
			}
			var apiErr *apiError
			if !errors.As(err, &apiErr) {
				t.Fatalf("application error = %v (%T), want *apiError", err, err)
			}
			if apiErr.Status != status {
				t.Fatalf("application error status = %d, want %d", apiErr.Status, status)
			}
			if statusOf(err) != status {
				t.Fatalf("statusOf(error) = %d, want %d", statusOf(err), status)
			}
			opened, closed := tracker.counts()
			if opened != 1 || closed != 1 {
				t.Fatalf("response bodies opened = %d, closed = %d; want 1 and 1", opened, closed)
			}
		})
	}
}
