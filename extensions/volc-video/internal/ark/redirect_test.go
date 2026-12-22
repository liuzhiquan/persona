package ark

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

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
		"http_proxy", "https_proxy", "all_proxy", "no_proxy"} {
		t.Setenv(name, "")
	}
}

// TestRedirectDoesNotForwardAPIKey: a 3xx from Ark must not be followed, so another listener on the same host
// (a different port) is never contacted, never sees the API key, the call fails with the redirect's status, and the
// redirect response's body is closed.
func TestRedirectDoesNotForwardAPIKey(t *testing.T) {
	clearProxyEnv(t)
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusFound} {
		for _, tc := range []struct {
			name   string
			client func() *http.Client
		}{
			{"default client", func() *http.Client { return nil }},
			{"caller client", func() *http.Client { return &http.Client{Timeout: 20 * time.Second} }},
		} {
			t.Run(http.StatusText(status)+"/"+tc.name, func(t *testing.T) {
				var mu sync.Mutex
				targetHits := 0
				targetAuth := ""
				target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					targetHits++
					targetAuth = r.Header.Get("Authorization")
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"items":[],"total":0}`)
				}))
				t.Cleanup(target.Close)

				var originMu sync.Mutex
				originHits := 0
				originAuth := ""
				origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					originMu.Lock()
					originHits++
					originAuth = r.Header.Get("Authorization")
					originMu.Unlock()
					http.Redirect(w, r, target.URL+r.URL.Path, status)
				}))
				t.Cleanup(origin.Close)

				client, err := New(origin.URL, testKey, tc.client())
				if err != nil {
					t.Fatal(err)
				}
				tracker := &closeTrackingTransport{base: client.http.Transport}
				if tracker.base == nil {
					tracker.base = http.DefaultTransport
				}
				client.http.Transport = tracker

				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				err = client.CheckKey(ctx)

				originMu.Lock()
				gotOriginHits, gotOriginAuth := originHits, originAuth
				originMu.Unlock()
				mu.Lock()
				gotTargetHits, gotTargetAuth := targetHits, targetAuth
				mu.Unlock()

				if gotOriginHits != 1 {
					t.Fatalf("origin hits = %d, want 1", gotOriginHits)
				}
				if gotOriginAuth != "Bearer "+testKey {
					t.Fatalf("origin Authorization = %q, want the API key", gotOriginAuth)
				}
				if gotTargetHits != 0 {
					t.Fatalf("redirect target was contacted %d times with Authorization %q; want 0", gotTargetHits, gotTargetAuth)
				}
				var apiErr *Error
				if !errors.As(err, &apiErr) {
					t.Fatalf("CheckKey error = %v (%T), want *Error", err, err)
				}
				if apiErr.Status != status {
					t.Fatalf("CheckKey error status = %d, want %d", apiErr.Status, status)
				}
				if apiErr.Kind != KindRequest {
					t.Fatalf("CheckKey error kind = %q, want %q", apiErr.Kind, KindRequest)
				}
				opened, closed := tracker.counts()
				if opened != 1 || closed != 1 {
					t.Fatalf("response bodies opened = %d, closed = %d; want 1 and 1", opened, closed)
				}
			})
		}
	}
}
