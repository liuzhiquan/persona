package hub

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

// trackingBody counts Close calls on a response body.
type trackingBody struct {
	io.ReadCloser
	closes *atomic.Int32
}

func (b *trackingBody) Close() error {
	b.closes.Add(1)
	return b.ReadCloser.Close()
}

// trackingTransport wraps a RoundTripper so a test can see whether the client closed the response body.
type trackingTransport struct {
	base   http.RoundTripper
	closes *atomic.Int32
}

func (t *trackingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = &trackingBody{ReadCloser: resp.Body, closes: t.closes}
	return resp, nil
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusFound} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var targetHits atomic.Int32
			var targetAuthMu sync.Mutex
			var targetAuth []string
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetHits.Add(1)
				targetAuthMu.Lock()
				targetAuth = append(targetAuth, r.Header.Get("Authorization"))
				targetAuthMu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"machines":[{"id":"m1","name":"leaked","online":true}]}`))
			}))
			defer target.Close()

			var sourceHits atomic.Int32
			var sourceAuth atomic.Value
			source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sourceHits.Add(1)
				sourceAuth.Store(r.Header.Get("Authorization"))
				http.Redirect(w, r, target.URL+r.URL.Path, code)
			}))
			defer source.Close()

			c := New(source.URL, "secret-token", nil)
			var closes atomic.Int32
			c.http.Transport = &trackingTransport{base: http.DefaultTransport, closes: &closes}

			_, err := c.Machines(context.Background())
			if sourceHits.Load() != 1 {
				t.Fatalf("redirect source got %d requests, want 1", sourceHits.Load())
			}
			if got, _ := sourceAuth.Load().(string); got != "Bearer secret-token" {
				t.Fatalf("redirect source got Authorization %q, want the hub token", got)
			}
			if err == nil {
				t.Fatal("Machines() succeeded on a redirect, want a non-2xx error")
			}
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("Machines() error is %T, want *Error", err)
			}
			if e.Status != code {
				t.Fatalf("Machines() error status is %d, want %d", e.Status, code)
			}
			if hits := targetHits.Load(); hits != 0 {
				targetAuthMu.Lock()
				auth := append([]string(nil), targetAuth...)
				targetAuthMu.Unlock()
				t.Fatalf("redirect target was contacted %d times with Authorization %q, want 0 hits and no Authorization", hits, auth)
			}
			if closes.Load() == 0 {
				t.Fatal("redirect response body was not closed")
			}
		})
	}
}
