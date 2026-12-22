package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// redirectTargetServer stands in for another listener on the same host (a
// different port) and records every request that reaches it.
type redirectTargetServer struct {
	srv    *httptest.Server
	hits   atomic.Int32
	mu     sync.Mutex
	auths  []string
	status int
}

func newRedirectTargetServer(t *testing.T) *redirectTargetServer {
	t.Helper()
	ts := &redirectTargetServer{status: http.StatusOK}
	ts.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ts.hits.Add(1)
		ts.mu.Lock()
		ts.auths = append(ts.auths, r.Header.Get("Authorization"))
		ts.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(ts.status)
		if ts.status == http.StatusOK {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tracks": []Track{{Slug: "leaked", Title: "Should never be read"}},
			})
		}
	}))
	t.Cleanup(ts.srv.Close)
	return ts
}

func (ts *redirectTargetServer) seenAuth() []string {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return append([]string(nil), ts.auths...)
}

func TestClientDoesNotFollowHubRedirects(t *testing.T) {
	const token = "hub-scoped-token-should-not-leak"
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusFound} {
		name := http.StatusText(code)
		t.Run(name, func(t *testing.T) {
			target := newRedirectTargetServer(t)
			src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.srv.URL+r.URL.Path, code)
			}))
			defer src.Close()

			c := NewClient(src.URL, token)
			// Track whether the 3xx response body returned to call is closed.
			var opened, closed atomic.Int32
			base := c.http.Transport
			if base == nil {
				base = http.DefaultTransport
			}
			c.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				resp, err := base.RoundTrip(req)
				if err != nil {
					return nil, err
				}
				opened.Add(1)
				resp.Body = &closeTrackingBody{ReadCloser: resp.Body, closed: &closed}
				return resp, nil
			})

			tracks, err := c.Tracks(context.Background())
			if err == nil {
				t.Fatalf("Tracks succeeded across a %d redirect: tracks=%+v; want a non-2xx HTTPError", code, tracks)
			}
			var he *HTTPError
			if !errors.As(err, &he) {
				t.Fatalf("Tracks error = %v (%T); want *HTTPError with status %d", err, err, code)
			}
			if he.Status != code {
				t.Fatalf("HTTPError.Status = %d; want %d", he.Status, code)
			}
			if missingRoute(err) {
				t.Fatalf("missingRoute(%v) = true; a redirect must not look like a missing route", err)
			}
			if hits := target.hits.Load(); hits != 0 {
				t.Fatalf("redirect target received %d request(s); want 0", hits)
			}
			for _, a := range target.seenAuth() {
				if strings.Contains(a, token) {
					t.Fatalf("redirect target received Authorization header carrying the Hub token")
				}
			}
			if opened.Load() != 1 {
				t.Fatalf("transport saw %d response(s); want 1 (only the first hop)", opened.Load())
			}
			if closed.Load() != opened.Load() {
				t.Fatalf("response body closed %d time(s) out of %d opened; want all closed", closed.Load(), opened.Load())
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type closeTrackingBody struct {
	io.ReadCloser
	closed *atomic.Int32
}

func (b *closeTrackingBody) Close() error {
	b.closed.Add(1)
	return b.ReadCloser.Close()
}
