package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The API clients must never follow 3xx responses: a redirect to another
// listener on the same host would resend the bearer token there.
func TestMain(m *testing.M) {
	for _, k := range []string{
		"http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY",
		"all_proxy", "ALL_PROXY",
	} {
		_ = os.Unsetenv(k)
	}
	os.Exit(m.Run())
}

// redirectTarget records every request that reaches another listener on the
// same host (a different port).
type redirectTarget struct {
	srv   *httptest.Server
	hits  atomic.Int32
	mu    sync.Mutex
	auths []string
}

func newRedirectTarget(t *testing.T, body map[string]any) *redirectTarget {
	t.Helper()
	rt := &redirectTarget{}
	rt.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rt.hits.Add(1)
		rt.mu.Lock()
		rt.auths = append(rt.auths, r.Header.Get("Authorization"))
		rt.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(rt.srv.Close)
	return rt
}

func (rt *redirectTarget) seenAuth() []string {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return append([]string(nil), rt.auths...)
}

type redirectRoundTripper func(*http.Request) (*http.Response, error)

func (f redirectRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type bodyCloser struct {
	io.ReadCloser
	closed *atomic.Int32
}

func (b *bodyCloser) Close() error {
	b.closed.Add(1)
	return b.ReadCloser.Close()
}

// trackBodies wraps the client's transport and counts response bodies opened
// and closed so the test can assert every 3xx body is closed by the caller.
func trackBodies(c *http.Client) (opened, closed *atomic.Int32) {
	opened, closed = &atomic.Int32{}, &atomic.Int32{}
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.Transport = redirectRoundTripper(func(req *http.Request) (*http.Response, error) {
		resp, err := base.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		opened.Add(1)
		resp.Body = &bodyCloser{ReadCloser: resp.Body, closed: closed}
		return resp, nil
	})
	return opened, closed
}

func TestOpenClientDoesNotFollowRedirects(t *testing.T) {
	const token = "open-access-token-should-not-leak"
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusFound} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			// The target answers 200 with a valid share response, so a client
			// that follows the redirect would silently succeed using it.
			target := newRedirectTarget(t, map[string]any{
				"share_id": "leaked", "share_url": "https://www.alipan.com/s/leaked", "share_pwd": "zzzz",
			})
			// The first hop answers 3xx pointing at the other listener.
			src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.srv.URL+r.URL.Path, code)
			}))
			defer src.Close()

			dir := t.TempDir()
			store := &tokenStore{path: filepath.Join(dir, "official-token.json")}
			if err := store.saveOpen(&openTokenRecord{AccessToken: token, ExpireAt: time.Now().Add(time.Hour)}); err != nil {
				t.Fatal(err)
			}
			c := newOpenClient(openCredentials{AppID: "app"}, store)
			c.base = src.URL
			opened, closed := trackBodies(c.http)

			share, err := c.createShare(context.Background(), "drive1", []string{"f1"}, "ab12")
			if err == nil {
				t.Fatalf("createShare succeeded across a %d redirect: share=%+v; want a non-2xx error", code, share)
			}
			var ae *apiError
			if !errors.As(err, &ae) {
				t.Fatalf("createShare error = %v (%T); want *apiError", err, err)
			}
			if ae.Status != code {
				t.Fatalf("apiError.Status = %d; want %d", ae.Status, code)
			}
			if hits := target.hits.Load(); hits != 0 {
				t.Fatalf("redirect target received %d request(s); want 0", hits)
			}
			for _, a := range target.seenAuth() {
				if strings.Contains(a, token) {
					t.Fatalf("redirect target received Authorization header carrying the access token")
				}
			}
			if opened.Load() != 1 || closed.Load() != 1 {
				t.Fatalf("bodies opened=%d closed=%d; want 1/1", opened.Load(), closed.Load())
			}
		})
	}
}

func TestWebClientDoesNotFollowRedirects(t *testing.T) {
	const token = "web-access-token-should-not-leak"
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusFound} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			target := newRedirectTarget(t, map[string]any{
				"share_id": "leaked", "share_url": "https://www.alipan.com/s/leaked", "share_pwd": "zzzz",
			})
			src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.srv.URL+r.URL.Path, code)
			}))
			defer src.Close()

			dir := t.TempDir()
			store := &tokenStore{path: filepath.Join(dir, "official-token.json")}
			if err := store.saveWeb(&webTokenRecord{
				AccessToken: token, DefaultDrive: "drive1", ExpireAt: time.Now().Add(time.Hour),
			}); err != nil {
				t.Fatal(err)
			}
			c := newWebClient(store)
			c.apiBase = src.URL
			c.userBase = src.URL
			c.refreshURL = src.URL + "/token/refresh"
			opened, closed := trackBodies(c.http)

			raw, _, err := c.do(context.Background(), src.URL+"/adrive/v2/share_link/create", map[string]any{"drive_id": "drive1"})
			if err == nil {
				t.Fatalf("share call succeeded across a %d redirect: raw=%s; want a non-2xx error", code, raw)
			}
			var ae *apiError
			if !errors.As(err, &ae) {
				t.Fatalf("share call error = %v (%T); want *apiError", err, err)
			}
			if ae.Status != code {
				t.Fatalf("apiError.Status = %d; want %d", ae.Status, code)
			}
			if hits := target.hits.Load(); hits != 0 {
				t.Fatalf("redirect target received %d request(s); want 0", hits)
			}
			for _, a := range target.seenAuth() {
				if strings.Contains(a, token) {
					t.Fatalf("redirect target received Authorization header carrying the access token")
				}
			}
			if opened.Load() != 1 || closed.Load() != 1 {
				t.Fatalf("bodies opened=%d closed=%d; want 1/1", opened.Load(), closed.Load())
			}
		})
	}
}
