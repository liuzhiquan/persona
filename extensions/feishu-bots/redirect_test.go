package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/feishu-bots/internal/feishu"
	"github.com/nwverse/persona-extensions/extensions/feishu-bots/internal/hub"
)

// redirectTarget stands in for another listener on the same host (a
// different port) and records every request that reaches it.
type redirectTarget struct {
	srv    *httptest.Server
	hits   atomic.Int32
	mu     sync.Mutex
	auths  []string
	bodies []string
}

func newRedirectTarget(t *testing.T) *redirectTarget {
	t.Helper()
	target := &redirectTarget{}
	target.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target.hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		target.mu.Lock()
		target.auths = append(target.auths, r.Header.Get("Authorization"))
		target.bodies = append(target.bodies, string(body))
		target.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/open-apis/bot/v3/info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"bot":  map[string]string{"open_id": "ou_redirected", "app_name": "Redirected"},
			})
		case strings.Contains(r.URL.Path, "/tenant_access_token/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":                0,
				"tenant_access_token": "tok_redirected",
				"expire":              7200,
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":    "done",
				"last_text": "redirected answer",
			})
		}
	}))
	t.Cleanup(target.srv.Close)
	return target
}

func (t *redirectTarget) snapshot() (hits int32, auths, bodies []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.hits.Load(), append([]string(nil), t.auths...), append([]string(nil), t.bodies...)
}

func TestFeishuClientDoesNotFollowRedirects(t *testing.T) {
	const (
		appID     = "cli_redirect_test"
		appSecret = "sec_redirect_test"
		token     = "feishu-tenant-token-should-not-leak"
	)
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusFound} {
		t.Run(http.StatusText(code)+"/api", func(t *testing.T) {
			target := newRedirectTarget(t)
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code":                0,
						"tenant_access_token": token,
						"expire":              7200,
					})
					return
				}
				http.Redirect(w, r, target.srv.URL+r.URL.Path, code)
			}))
			defer origin.Close()

			info, err := feishu.NewClient(appID, appSecret, "feishu").WithBaseURL(origin.URL).BotInfo(context.Background())
			if err == nil {
				t.Fatalf("BotInfo succeeded across a %d redirect: info=%+v; want an error", code, info)
			}
			if !strings.Contains(err.Error(), "HTTP "+strconv.Itoa(code)) {
				t.Fatalf("BotInfo error = %v; want it to report HTTP %d", err, code)
			}
			hits, auths, _ := target.snapshot()
			if hits != 0 {
				t.Fatalf("redirect target received %d request(s); want 0", hits)
			}
			for _, auth := range auths {
				if strings.Contains(auth, token) {
					t.Fatalf("redirect target received Authorization header carrying the Feishu tenant token")
				}
			}
		})

		t.Run(http.StatusText(code)+"/tenant_token", func(t *testing.T) {
			target := newRedirectTarget(t)
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/open-apis/bot/v3/info" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 0,
						"bot":  map[string]string{"open_id": "ou_origin", "app_name": "Origin"},
					})
					return
				}
				http.Redirect(w, r, target.srv.URL+r.URL.Path, code)
			}))
			defer origin.Close()

			_, err := feishu.NewClient(appID, appSecret, "feishu").WithBaseURL(origin.URL).BotInfo(context.Background())
			if err == nil {
				t.Fatalf("BotInfo succeeded across a %d token-endpoint redirect; want an error", code)
			}
			if !strings.Contains(err.Error(), "HTTP "+strconv.Itoa(code)) {
				t.Fatalf("BotInfo error = %v; want it to report HTTP %d", err, code)
			}
			hits, _, bodies := target.snapshot()
			if hits != 0 {
				t.Fatalf("redirect target received %d request(s); want 0", hits)
			}
			for _, body := range bodies {
				if strings.Contains(body, appSecret) {
					t.Fatalf("redirect target received request body carrying the Feishu app secret")
				}
			}
		})
	}
}

func TestHubClientDoesNotFollowRedirects(t *testing.T) {
	const token = "hub-scoped-token-should-not-leak"
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusFound} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			target := newRedirectTarget(t)
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.srv.URL+r.URL.Path, code)
			}))
			defer origin.Close()

			client := hub.New(origin.URL, token)
			ref := hub.SessionRef{MachineID: "machine-1", SessionID: "session-1"}
			info, err := client.GetSessionInfo(context.Background(), ref)
			if err == nil {
				t.Fatalf("GetSessionInfo succeeded across a %d redirect: info=%+v; want an error", code, info)
			}
			if !strings.Contains(err.Error(), "HTTP "+strconv.Itoa(code)) {
				t.Fatalf("GetSessionInfo error = %v; want it to report HTTP %d", err, code)
			}
			started, err := client.StartConversation(context.Background(), hub.StartRequest{Prompt: "hello"})
			if err == nil {
				t.Fatalf("StartConversation succeeded across a %d redirect: ref=%+v; want an error", code, started)
			}
			if !strings.Contains(err.Error(), "HTTP "+strconv.Itoa(code)) {
				t.Fatalf("StartConversation error = %v; want it to report HTTP %d", err, code)
			}
			hits, auths, _ := target.snapshot()
			if hits != 0 {
				t.Fatalf("redirect target received %d request(s); want 0", hits)
			}
			for _, auth := range auths {
				if strings.Contains(auth, token) {
					t.Fatalf("redirect target received Authorization header carrying the Hub token")
				}
			}
		})
	}
}
