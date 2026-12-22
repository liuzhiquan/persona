package larksync

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/larksyncwire"
	"github.com/nwverse/persona/server/internal/modules/lark/larkauth"
)

func newTokenSourceWorld(t *testing.T) *serviceWorld {
	t.Helper()
	w := newServiceWorld(t)
	w.host.primaryApp = larksyncwire.App{AppID: "cli_primary", Domain: "feishu", Tokens: &primaryTokens{}}
	w.ua.configure = larksyncwire.RedirectReport{Configured: true}
	return w
}

func lastAuthReq(t *testing.T, w *serviceWorld) larksyncwire.AuthRequest {
	t.Helper()
	w.ua.mu.Lock()
	defer w.ua.mu.Unlock()
	if len(w.ua.authorized) == 0 {
		t.Fatal("no authorization request recorded")
	}
	return w.ua.authorized[len(w.ua.authorized)-1]
}

func TestCalendarBrowserAskReplacesUnavailableCoarseScope(t *testing.T) {
	w := newTokenSourceWorld(t)
	ctx := t.Context()
	old, err := w.svc.AskOwnerInBrowser(ctx, "ou_owner", testRedirect, [][]string{{CalendarScope, MeetingScope}})
	if err != nil {
		t.Fatal(err)
	}
	oldReq := lastAuthReq(t, w)
	again := NewService(w.host)
	again.userAuth, again.now = w.ua, w.now
	w.ua.openedScopes = calendarAskSets[1]
	link, err := again.AskOwnerInBrowser(ctx, "ou_owner", testRedirect, calendarAskSets)
	if err != nil || link == old {
		t.Fatalf("replacement = %q, %v, want a new page", link, err)
	}
	want := append(slices.Clone(calendarAskSets[1]), scopeOffline, MeetingScope)
	if got := lastAuthReq(t, w).Scopes; !slices.Equal(got, want) {
		t.Fatalf("replacement scopes = %v, want %v", got, want)
	}
	if err := again.callback(ctx, oldReq.State, "old-code"); !errors.Is(err, errState) {
		t.Fatalf("old callback = %v, want errState", err)
	}
	if got, ok := again.OwnerAskLink(ctx, "ou_owner", calendarAskSets); !ok || got != link {
		t.Fatalf("pending page after old callback = %q, %v, want %q", got, ok, link)
	}
}

func primaryPending(t *testing.T, w *serviceWorld) *syncBinding {
	t.Helper()
	st, err := w.svc.load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b := st.binding(pendingKey(larksyncwire.PrimaryBot)); b != nil {
		c := *b
		return &c
	}
	return nil
}

func setBindingGranted(t *testing.T, w *serviceWorld, key string, scopes []string, tier string) {
	t.Helper()
	if _, err := w.svc.change(context.Background(), func(st *syncState) error {
		b := st.binding(key)
		b.GrantedScopes = slices.Clone(scopes)
		if tier != "" {
			b.Tier = tier
		}
		st.prefs.PrimaryRedirect, st.prefs.PrimaryApproval = testRedirect, larksyncwire.ApprovalReady
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// ADV-1: invalid redirects start nothing (no link, no pending binding, no app patch, no reload link).
func TestBrowserGrantRejectsBadRedirects(t *testing.T) {
	bad := []string{
		"",
		"https://evil.example/steal",
		"https://hub.example/lark-oauth?next=https://evil.example/",
		"https://hub.example/lark-oauth#frag",
		"https://user:pw@hub.example/lark-oauth",
		"javascript://hub.example/lark-oauth",
		"ftp://hub.example/lark-oauth",
		"//hub.example/lark-oauth",
		"/lark-oauth",
		"https://hub.example/x/../lark-oauth",
		"https:///lark-oauth",
	}
	for _, redirect := range bad {
		t.Run(redirect, func(t *testing.T) {
			w := newTokenSourceWorld(t)
			w.adopt(t, larksyncwire.PrimaryBot, "ou_owner", "acc", "ref", time.Hour)
			link, err := w.svc.AskOwnerInBrowser(t.Context(), "ou_owner", redirect, [][]string{{CalendarScope}})
			if err == nil || link != "" {
				t.Fatalf("AskOwnerInBrowser(%q) = %q, %v; want refused", redirect, link, err)
			}
			if p := primaryPending(t, w); p != nil {
				t.Fatalf("pending kept for refused redirect: %+v", p)
			}
			w.ua.mu.Lock()
			configured := slices.Clone(w.ua.configured)
			w.ua.mu.Unlock()
			if len(configured) != 0 {
				t.Fatalf("app redirect configured for refused redirect: %v", configured)
			}
			if l, ok := w.svc.OwnerAskLink(t.Context(), "ou_owner", [][]string{{CalendarScope}}); ok {
				t.Fatalf("reload link %q shown for refused redirect", l)
			}
		})
	}
}

// ADV-2: browser grant callback enforces state binding, expiry, PKCE verifier/redirect, and single-use replay rejection.
func TestBrowserGrantCallbackState(t *testing.T) {
	w := newTokenSourceWorld(t)
	w.adopt(t, larksyncwire.PrimaryBot, "ou_owner", "acc", "ref", time.Hour)
	if _, err := w.svc.AskOwnerInBrowser(t.Context(), "ou_owner", testRedirect, [][]string{{CalendarScope}}); err != nil {
		t.Fatal(err)
	}
	req := lastAuthReq(t, w)
	if len(req.State) != 64 || len(req.Verifier) < 43 {
		t.Fatalf("state %q / verifier len %d: want 64-hex state and PKCE verifier", req.State, len(req.Verifier))
	}
	tok := larksyncwire.Token{AccessToken: "acc-new", RefreshToken: "ref-new", ExpiresAt: w.now().Add(time.Hour),
		OpenID: "ou_owner", TenantKey: "t1", Name: "Owner", Scopes: append(larksyncwire.ScopesFor(larksyncwire.TierDocs), CalendarScope)}
	w.ua.mu.Lock()
	w.ua.exchange["code-1"] = tok
	w.ua.mu.Unlock()

	for _, c := range []struct{ state, code string }{
		{"", "code-1"}, {req.State, ""}, {strings.Repeat("0", 64), "code-1"}, {req.State[:63] + "x", "code-1"},
	} {
		if err := w.svc.callback(t.Context(), c.state, c.code); !errors.Is(err, errState) {
			t.Fatalf("callback(%q, %q) = %v, want errState", c.state, c.code, err)
		}
	}
	w.advance(authFor + time.Second)
	if err := w.svc.callback(t.Context(), req.State, "code-1"); !errors.Is(err, errState) {
		t.Fatalf("callback after expiry = %v, want errState", err)
	}
	if l, ok := w.svc.OwnerAskLink(t.Context(), "ou_owner", [][]string{{CalendarScope}}); ok {
		t.Fatalf("expired browser grant still shown: %q", l)
	}

	if _, err := w.svc.AskOwnerInBrowser(t.Context(), "ou_owner", testRedirect, [][]string{{CalendarScope}}); err != nil {
		t.Fatal(err)
	}
	req2 := lastAuthReq(t, w)
	if req2.State == req.State {
		t.Fatal("new ask reused old state")
	}
	// Complete via HTTP POST /oauth and verify oauth_purpose == "calendar".
	code, out := w.do(t, "POST", "/api/v1/bots/feishu/sync/oauth", `{"state":"`+req2.State+`","code":"code-1"}`)
	if code != http.StatusOK || out["oauth_purpose"] != "calendar" {
		t.Fatalf("POST /oauth = %d %v, want 200 with oauth_purpose=calendar", code, out)
	}
	w.ua.mu.Lock()
	exchanged := slices.Clone(w.ua.exchanged)
	w.ua.mu.Unlock()
	if want := "code-1 " + testRedirect + " " + req2.Verifier; len(exchanged) != 1 || exchanged[0] != want {
		t.Fatalf("exchanged %v, want [%q]", exchanged, want)
	}
	if err := w.svc.callback(t.Context(), req2.State, "code-1"); !errors.Is(err, errState) {
		t.Fatalf("replayed callback = %v, want errState", err)
	}
}

// ADV-3: sync re-authorization preserves granted calendar scopes (secret & token modes) without inflating ungranted ones.
func TestReauthScopeMerge(t *testing.T) {
	docs := larksyncwire.ScopesFor(larksyncwire.TierDocs)
	isCal := func(s string) bool { return strings.HasPrefix(s, "calendar:") }
	ask := func(t *testing.T, tokenMode bool, granted []string) []string {
		t.Helper()
		w := newServiceWorld(t)
		if tokenMode {
			w.host.primaryApp = larksyncwire.App{AppID: "cli_primary", Domain: "feishu", Tokens: &primaryTokens{}}
		}
		key, _ := w.adopt(t, larksyncwire.PrimaryBot, "ou_owner", "acc", "ref", time.Hour)
		setBindingGranted(t, w, key, granted, "")
		if _, err := w.svc.authorize(t.Context(), larksyncwire.PrimaryBot, testRedirect, ""); err != nil {
			t.Fatal(err)
		}
		return lastAuthReq(t, w).Scopes
	}
	for _, mode := range []struct {
		name  string
		token bool
	}{{"secret", false}, {"token", true}} {
		t.Run(mode.name, func(t *testing.T) {
			t.Run("keeps-each-granted-calendar-scope", func(t *testing.T) {
				for _, sc := range CalendarScopes {
					got := ask(t, mode.token, append(slices.Clone(docs), sc))
					if !slices.Contains(got, sc) {
						t.Fatalf("re-auth asks %v, drops granted %s", got, sc)
					}
				}
			})
			t.Run("coarse-only-not-inflated", func(t *testing.T) {
				got := ask(t, mode.token, append(slices.Clone(docs), "calendar:calendar"))
				for _, sc := range got {
					if isCal(sc) && sc != "calendar:calendar" {
						t.Fatalf("re-auth asks %v: %s was never granted", got, sc)
					}
				}
			})
			t.Run("none-not-inflated", func(t *testing.T) {
				got := ask(t, mode.token, slices.Clone(docs))
				if slices.ContainsFunc(got, isCal) {
					t.Fatalf("re-auth asks %v: unexpected calendar scope", got)
				}
			})
			t.Run("unchanged-without-calendar", func(t *testing.T) {
				granted := append(slices.Clone(docs), MeetingScope)
				got := ask(t, mode.token, granted)
				want := append(larksyncwire.RequestScopesFor(larksyncwire.TierDocs, granted), MeetingScope)
				if !slices.Equal(got, want) {
					t.Fatalf("re-auth asks %v, want %v", got, want)
				}
			})
		})
	}
}

// ADV-4 (M1): browser calendar grant asks only for calendar + offline_access + already-granted owner scopes, never
// enables daily sync, and never narrows or rewrites a wider binding tier.
func TestBrowserGrantScopesAndSideEffects(t *testing.T) {
	t.Run("no-sync-binding-asks-only-calendar", func(t *testing.T) {
		w := newTokenSourceWorld(t)
		if _, err := w.svc.AskOwnerInBrowser(t.Context(), "ou_owner", testRedirect, [][]string{{CalendarScope}}); err != nil {
			t.Fatal(err)
		}
		req := lastAuthReq(t, w)
		var extra []string
		for _, sc := range req.Scopes {
			if sc != CalendarScope && sc != scopeOffline {
				extra = append(extra, sc)
			}
		}
		if len(extra) > 0 {
			t.Fatalf("calendar-only grant asks for %d ungranted scopes: %v", len(extra), extra)
		}
	})
	t.Run("no-sync-binding-does-not-turn-on-daily-sync", func(t *testing.T) {
		w := newTokenSourceWorld(t)
		if _, err := w.svc.AskOwnerInBrowser(t.Context(), "ou_owner", testRedirect, [][]string{{CalendarScope}}); err != nil {
			t.Fatal(err)
		}
		req := lastAuthReq(t, w)
		w.ua.mu.Lock()
		w.ua.exchange["code-1"] = larksyncwire.Token{AccessToken: "acc", RefreshToken: "ref", ExpiresAt: w.now().Add(time.Hour),
			OpenID: "ou_owner", TenantKey: "t1", Name: "Owner", Scopes: slices.Clone(req.Scopes)}
		w.ua.mu.Unlock()
		if err := w.svc.callback(t.Context(), req.State, "code-1"); err != nil {
			t.Fatal(err)
		}
		key := bindingKey(larksyncwire.PrimaryBot, accountID(brand("feishu"), "t1", "ou_owner"))
		if b := w.binding(t, key); b.Enabled {
			t.Fatalf("calendar grant switched daily sync on (enabled=true, tier=%q)", b.Tier)
		}
	})
	t.Run("binding-tier-full-not-narrowed-or-rewritten", func(t *testing.T) {
		w := newTokenSourceWorld(t)
		key, _ := w.adopt(t, larksyncwire.PrimaryBot, "ou_owner", "acc", "ref", time.Hour)
		full := larksyncwire.ScopesFor(larksyncwire.TierFull)
		setBindingGranted(t, w, key, full, larksyncwire.TierFull)
		if _, err := w.svc.AskOwnerInBrowser(t.Context(), "ou_owner", testRedirect, [][]string{{CalendarScope}}); err != nil {
			t.Fatal(err)
		}
		req := lastAuthReq(t, w)
		for _, sc := range full {
			if !slices.Contains(req.Scopes, sc) {
				t.Fatalf("calendar grant asks %v and drops %s", req.Scopes, sc)
			}
		}
		w.ua.mu.Lock()
		w.ua.exchange["code-full"] = larksyncwire.Token{AccessToken: "acc2", RefreshToken: "ref2", ExpiresAt: w.now().Add(time.Hour),
			OpenID: "ou_owner", TenantKey: "t1", Name: "Owner", Scopes: slices.Clone(req.Scopes)}
		w.ua.mu.Unlock()
		if err := w.svc.callback(t.Context(), req.State, "code-full"); err != nil {
			t.Fatal(err)
		}
		if b := w.binding(t, key); b.Tier != larksyncwire.TierFull || !b.Enabled {
			t.Fatalf("binding after calendar grant = tier %q enabled %v, want %q enabled true", b.Tier, b.Enabled, larksyncwire.TierFull)
		}
	})
}

type fakeExtTokenSource struct {
	mu     sync.Mutex
	grants []larksyncwire.UserTokenGrant
	scope  string
}

func (e *fakeExtTokenSource) TenantToken(context.Context) (string, time.Duration, error) {
	return "synthetic-tenant", time.Hour, nil
}
func (e *fakeExtTokenSource) Endpoint(context.Context) (string, time.Duration, error) {
	return "", 0, errors.New("not here")
}
func (e *fakeExtTokenSource) UserToken(_ context.Context, g larksyncwire.UserTokenGrant) (larksyncwire.UserTokenAnswer, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.grants = append(e.grants, g)
	if g.GrantType != larksyncwire.GrantAuthorizationCode || g.Code != "code-from-feishu" {
		return larksyncwire.UserTokenAnswer{}, &larksyncwire.Error{Kind: larksyncwire.ErrKindInvalidGrant, Op: "token", Msg: "bad grant"}
	}
	return larksyncwire.UserTokenAnswer{AccessToken: "u-access", ExpiresIn: 7200, RefreshToken: "u-refresh",
		RefreshExpiresIn: 86400 * 30, Scope: e.scope}, nil
}

// ADV-5: end-to-end browser calendar grant with real larkauth client and extension user-token exchange (no App Secret).
func TestExtensionTokenEndToEndBrowserCalendarGrant(t *testing.T) {
	for _, patchOK := range []bool{true, false} {
		name := map[bool]string{true: "redirect-configured", false: "patch-refused-manual"}[patchOK]
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if strings.Contains(string(body), "secret") || strings.Contains(r.URL.RawQuery, "secret") {
					t.Errorf("%s carries a secret", r.URL.Path)
				}
				rw.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/open-apis/application/v6/scopes":
					if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic-tenant" {
						t.Error("scope list must use the extension's tenant token")
					}
					_, _ = io.WriteString(rw, `{"code":0,"data":{"scopes":[
						{"scope_name":"calendar:calendar:read","scope_type":"user","grant_status":1},
						{"scope_name":"calendar:calendar.event:read","scope_type":"user","grant_status":1}
					]}}`)
				case "/open-apis/application/v7/applications/cli_primary/config":
					if !patchOK {
						rw.WriteHeader(http.StatusBadRequest)
						_ = json.NewEncoder(rw).Encode(map[string]any{"code": 99991672,
							"msg": "Access denied. One of the following scopes is required: [application:application:patch]"})
						return
					}
					_ = json.NewEncoder(rw).Encode(map[string]any{"code": 0})
				case "/open-apis/application/v7/applications/cli_primary/publish":
					_ = json.NewEncoder(rw).Encode(map[string]any{"code": 0, "data": map[string]any{}})
				case "/open-apis/authen/v1/user_info":
					_ = json.NewEncoder(rw).Encode(map[string]any{"code": 0, "data": map[string]any{
						"open_id": "ou_owner", "union_id": "on_owner", "tenant_key": "t1", "name": "Owner"}})
				case "/open-apis/authen/v2/oauth/token":
					t.Errorf("hub called token endpoint directly without app secret: %s", body)
					rw.WriteHeader(http.StatusBadRequest)
				default:
					http.NotFound(rw, r)
				}
			}))
			defer srv.Close()

			w := newServiceWorld(t)
			fine := calendarAskSets[1]
			ext := &fakeExtTokenSource{scope: strings.Join(append(slices.Clone(fine), scopeOffline), " ")}
			w.host.primaryApp = larksyncwire.App{AppID: "cli_primary", Domain: "feishu", Tokens: ext}
			w.svc.userAuth = larkauth.NewUserAuth(srv.URL, srv.URL, srv.Client())

			link, err := w.svc.AskOwnerInBrowser(t.Context(), "ou_owner", testRedirect, calendarAskSets)
			if err != nil || link == "" {
				t.Fatalf("AskOwnerInBrowser = %q, %v", link, err)
			}
			u, err := url.Parse(link)
			if err != nil {
				t.Fatal(err)
			}
			q := u.Query()
			if u.Path != "/open-apis/authen/v1/authorize" || q.Get("client_id") != "cli_primary" || q.Get("redirect_uri") != testRedirect ||
				q.Get("code_challenge_method") != "S256" || !slices.Equal(strings.Fields(q.Get("scope")), append(slices.Clone(fine), scopeOffline)) {
				t.Fatalf("unexpected authorize link: %q", link)
			}
			if err := w.svc.callback(t.Context(), q.Get("state"), "code-from-feishu"); err != nil {
				t.Fatalf("callback: %v", err)
			}
			ext.mu.Lock()
			grants := slices.Clone(ext.grants)
			ext.mu.Unlock()
			if len(grants) != 1 {
				t.Fatalf("extension called %d times, want 1", len(grants))
			}
			sum := sha256.Sum256([]byte(grants[0].CodeVerifier))
			if grants[0].RedirectURI != testRedirect || base64.RawURLEncoding.EncodeToString(sum[:]) != q.Get("code_challenge") {
				t.Fatalf("extension exchange redirect/verifier mismatch")
			}
			for _, scope := range fine {
				if tok, ok, err := w.svc.OwnerToken(t.Context(), "ou_owner", scope, ""); !ok || err != nil || tok != "u-access" {
					t.Fatalf("OwnerToken(%s) = %q %v %v", scope, tok, ok, err)
				}
			}
		})
	}
}

// MF-1 (ADV-9): with multiple Feishu accounts bound to the primary bot, AskOwnerInBrowser asks only for calendar,
// offline_access, and the owner's own granted scopes — never scopes granted only by another account.
func TestBrowserGrantIgnoresOtherAccountsScopes(t *testing.T) {
	w := newTokenSourceWorld(t)
	ownerKey, _ := w.adopt(t, larksyncwire.PrimaryBot, "ou_owner", "acc", "ref", time.Hour)
	setBindingGranted(t, w, ownerKey, larksyncwire.ScopesFor(larksyncwire.TierDocs), larksyncwire.TierDocs)
	otherKey, _ := w.adopt(t, larksyncwire.PrimaryBot, "ou_other", "acc2", "ref2", time.Hour)
	setBindingGranted(t, w, otherKey, larksyncwire.ScopesFor(larksyncwire.TierFull), larksyncwire.TierFull)

	if _, err := w.svc.AskOwnerInBrowser(t.Context(), "ou_owner", testRedirect, [][]string{{CalendarScope}}); err != nil {
		t.Fatal(err)
	}
	req := lastAuthReq(t, w)
	docs := larksyncwire.ScopesFor(larksyncwire.TierDocs)
	var extra []string
	for _, sc := range req.Scopes {
		if sc != CalendarScope && sc != scopeOffline && !slices.Contains(docs, sc) {
			extra = append(extra, sc)
		}
	}
	if len(extra) > 0 {
		t.Fatalf("calendar grant asks owner for %d scopes granted only by another account: %v", len(extra), extra)
	}
	if l, ok := w.svc.OwnerAskLink(t.Context(), "ou_other", [][]string{{CalendarScope}}); ok {
		t.Fatalf("OwnerAskLink returned owner's pending link to another account: %q", l)
	}
}

// MF-1 (ADV-10): AskOwnerInBrowser keeps every scope already granted to the owner even when a prior sync error named it.
func TestBrowserGrantKeepsScopeNamedInSyncError(t *testing.T) {
	const legacy = "drive:drive:readonly"
	w := newTokenSourceWorld(t)
	key, _ := w.adopt(t, larksyncwire.PrimaryBot, "ou_owner", "acc", "ref", time.Hour)
	setBindingGranted(t, w, key, append(larksyncwire.ScopesFor(larksyncwire.TierDocs), legacy), larksyncwire.TierDocs)
	if _, err := w.svc.change(t.Context(), func(st *syncState) error {
		b := st.binding(key)
		b.Health = larksyncwire.HealthScopeMissing
		b.LastError = "Access denied. One of the following scopes is required: [sheets:spreadsheet:readonly, " + legacy + "]"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.AskOwnerInBrowser(t.Context(), "ou_owner", testRedirect, [][]string{{CalendarScope}}); err != nil {
		t.Fatal(err)
	}
	if req := lastAuthReq(t, w); !slices.Contains(req.Scopes, legacy) {
		t.Fatalf("calendar grant dropped granted scope %s named in sync error: asks %v", legacy, req.Scopes)
	}
}

// N3 (ADV-11): when someone other than the paired owner completes the browser calendar callback, the grant is
// discarded (not saved), the callback refuses it (not 200 / oauth_purpose=calendar), and the pending slot is dropped.
func TestBrowserGrantBySomeoneElseIsDiscarded(t *testing.T) {
	w := newTokenSourceWorld(t)
	w.adopt(t, larksyncwire.PrimaryBot, "ou_owner", "acc", "ref", time.Hour)
	if _, err := w.svc.AskOwnerInBrowser(t.Context(), "ou_owner", testRedirect, [][]string{{CalendarScope}}); err != nil {
		t.Fatal(err)
	}
	req := lastAuthReq(t, w)
	w.ua.mu.Lock()
	w.ua.exchange["code-other"] = larksyncwire.Token{AccessToken: "acc-other", RefreshToken: "ref-other", ExpiresAt: w.now().Add(time.Hour),
		OpenID: "ou_someone_else", TenantKey: "t1", Name: "Other", Scopes: slices.Clone(req.Scopes)}
	w.ua.mu.Unlock()
	code, out := w.do(t, "POST", "/api/v1/bots/feishu/sync/oauth", `{"state":"`+req.State+`","code":"code-other"}`)
	if code == http.StatusOK || out["oauth_purpose"] == "calendar" {
		t.Fatalf("callback for non-owner = %d %v, want non-200 failure", code, out)
	}
	if _, ok, _ := w.svc.OwnerToken(t.Context(), "ou_owner", CalendarScope, ""); ok {
		t.Fatal("owner unexpectedly got calendar token from another account")
	}
	st, err := w.svc.load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	otherKey := bindingKey(larksyncwire.PrimaryBot, accountID(brand("feishu"), "t1", "ou_someone_else"))
	if st.binding(otherKey) != nil {
		t.Fatalf("non-owner binding %q was kept", otherKey)
	}
	if p := primaryPending(t, w); p != nil {
		t.Fatalf("pending slot was not dropped after non-owner callback: %+v", p)
	}
	if !strings.Contains(strings.Join(w.host.logged(), "\n"), "someone other than the owner") {
		t.Fatalf("expected non-owner discard log, got: %v", w.host.logged())
	}
}

type failNthSealHost struct {
	Host
	n     int
	calls int
}

func (h *failNthSealHost) SealSecret(plain string) (string, error) {
	h.calls++
	if h.calls == h.n {
		return "", errors.New("seal unavailable")
	}
	return h.Host.SealSecret(plain)
}

// N4: failing to seal the browser calendar authorization link returns an error directly and never writes a pending
// slot that callback would treat as a daily-sync authorization.
func TestBrowserGrantSealFailureDoesNotFallBackToSync(t *testing.T) {
	w := newTokenSourceWorld(t)
	w.svc.host = &failNthSealHost{Host: w.host, n: 2} // #1 seals PKCE verifier; #2 seals authURL
	link, err := w.svc.AskOwnerInBrowser(t.Context(), "ou_owner", testRedirect, [][]string{{CalendarScope}})
	if err == nil || link != "" {
		t.Fatalf("AskOwnerInBrowser on link seal failure = %q, %v; want error", link, err)
	}
	if p := primaryPending(t, w); p != nil {
		t.Fatalf("pending slot was written on link seal failure (would fall back to sync auth): %+v", p)
	}
}
