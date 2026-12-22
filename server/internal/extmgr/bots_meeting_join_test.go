package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/larkmeetingwire"
	"github.com/nwverse/persona/server/internal/meetingwire"
)

// doAsCaller is w.do as the caller p, as the hub's auth found it.
func (w *botWorld) doAsCaller(t *testing.T, p principal, method, path, body string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	w.mux.ServeHTTP(rec, req.WithContext(withPrincipal(req.Context(), p)))
	out := map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

var ownApp = principal{Role: roleFull, ID: "dev_phone", Name: "iPhone"}

// The apps offer the Feishu meeting only while the hub says lark_meeting_join: a paired bot with meetings turned on,
// on the owner's own hub. The report goes out again when that changes.
func TestLarkMeetingJoinFeature(t *testing.T) {
	w := newBotWorld(t)
	has := func() bool { return slices.Contains(w.h.features(), larkMeetingJoinFeature) }
	if has() {
		t.Fatal("lark_meeting_join without a paired bot")
	}
	w.pair(t)
	if has() {
		t.Fatal("lark_meeting_join with meetings off (the default)")
	}
	if code, out := w.do(t, "PUT", "/api/v1/bots/feishu", `{"features":{"meetings":true}}`); code != http.StatusOK {
		t.Fatalf("turn meetings on: %d %v", code, out)
	}
	if !has() {
		t.Fatal("no lark_meeting_join with a paired bot and meetings on")
	}
	w.h.isMemberNow.Store(true)
	if has() {
		t.Fatal("lark_meeting_join on a member's hub")
	}
	w.h.isMemberNow.Store(false)
	if err := w.h.unpairBot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if has() {
		t.Fatal("lark_meeting_join after unpairing")
	}
}

func TestLarkMeetingJoinRoutes(t *testing.T) {
	w := newBotWorld(t)
	w.h.larkMeetingJoinRoutes(w.mux.(*http.ServeMux))
	w.pair(t)
	svc := installFakeMeetingService(w.h)
	var asked []larkmeetingwire.LarkMeetingJoinRequest
	svc.joinByNumber = func(_ context.Context, req larkmeetingwire.LarkMeetingJoinRequest) (larkmeetingwire.LarkMeetingJoin, error) {
		asked = append(asked, req)
		if req.MeetingNo == "nope" {
			return larkmeetingwire.LarkMeetingJoin{}, larkmeetingwire.ErrBadMeetingNo
		}
		if req.Password == "too long" {
			return larkmeetingwire.LarkMeetingJoin{}, larkmeetingwire.ErrBadPassword
		}
		return larkmeetingwire.LarkMeetingJoin{RecordingID: "rec-1", State: larkmeetingwire.LarkMeetingJoinStateWaiting,
			Reason: larkmeetingwire.LarkMeetingJoinReasonNotStarted, Message: "not yet"}, nil
	}
	svc.joinStatus = func(_ context.Context, id larkmeetingwire.LarkJoinRecordingID) (larkmeetingwire.LarkMeetingJoin, bool) {
		return larkmeetingwire.LarkMeetingJoin{RecordingID: id, State: larkmeetingwire.LarkMeetingJoinStateJoined}, id == "rec-1"
	}
	svc.upcoming = func(context.Context) (larkmeetingwire.LarkUpcomingMeetings, error) {
		return larkmeetingwire.LarkUpcomingMeetings{Calendar: larkmeetingwire.LarkCalendarAccessNeedsGrant, Events: []larkmeetingwire.LarkUpcomingMeeting{}}, nil
	}
	grantErr := larkmeetingwire.ErrCalendarGrantUnavailable
	svc.calendarGrant = func(context.Context) (larkmeetingwire.LarkCalendarGrant, error) {
		if grantErr != nil {
			return larkmeetingwire.LarkCalendarGrant{}, grantErr
		}
		return larkmeetingwire.LarkCalendarGrant{Link: "https://accounts.example.com/device"}, nil
	}
	join := `{"meeting_no":"123 456 789","password":"2468","event_id":"ev_1"}`

	// Meetings off: refused before the service is asked.
	if code, out := w.doAsCaller(t, ownApp, "POST", "/api/v1/meetings/lark/join", join); code != http.StatusConflict || out["code"] != codeLarkMeetingJoinOff {
		t.Fatalf("meetings off: %d %v", code, out)
	}
	if code, out := w.doAsCaller(t, ownApp, "GET", "/api/v1/meetings/lark/upcoming", ""); code != http.StatusConflict || out["code"] != codeLarkMeetingJoinOff {
		t.Fatalf("meetings off, upcoming: %d %v", code, out)
	}
	if code, out := w.doAsCaller(t, ownApp, "GET", "/api/v1/meetings/lark/join/rec-1", ""); code != http.StatusConflict || out["code"] != codeLarkMeetingJoinOff {
		t.Fatalf("meetings off, status: %d %v", code, out)
	}
	if len(asked) != 0 {
		t.Fatal("the service was asked while meetings are off")
	}
	if code, _ := w.do(t, "PUT", "/api/v1/bots/feishu", `{"features":{"meetings":true}}`); code != http.StatusOK {
		t.Fatal("turn meetings on")
	}

	// Only the owner's own signed-in apps: not a pairing token, an extension, an answer-only device or the master token.
	for _, p := range []principal{
		{Role: roleFull, ID: "dev_paired", Paired: true},
		{Role: roleFull, ID: "dev_ext", Extension: "some.extension"},
		{Role: roleAnswer, ID: "dev_watch"},
		{Role: roleFull},
	} {
		for _, route := range [][2]string{{"POST", "/api/v1/meetings/lark/join"}, {"GET", "/api/v1/meetings/lark/join/rec-1"},
			{"GET", "/api/v1/meetings/lark/upcoming"}, {"POST", "/api/v1/meetings/lark/calendar-grant"}} {
			if code, out := w.doAsCaller(t, p, route[0], route[1], join); code != http.StatusForbidden || out["code"] != codeLarkMeetingJoinForbidden {
				t.Fatalf("%+v %s %s: %d %v, want 403", p, route[0], route[1], code, out)
			}
		}
	}

	code, out := w.doAsCaller(t, ownApp, "POST", "/api/v1/meetings/lark/join", join)
	if code != http.StatusOK || out["state"] != "waiting" || out["recording_id"] != "rec-1" || out["reason"] != "not_started" || out["message"] != "not yet" {
		t.Fatalf("join: %d %v", code, out)
	}
	if len(asked) != 1 || asked[0] != (larkmeetingwire.LarkMeetingJoinRequest{MeetingNo: "123 456 789", Password: "2468", EventID: "ev_1"}) {
		t.Fatalf("the service was asked %+v", asked)
	}
	if code, out := w.doAsCaller(t, ownApp, "POST", "/api/v1/meetings/lark/join", `{"meeting_no":"nope"}`); code != http.StatusBadRequest || out["code"] != codeInvalidMeetingNo {
		t.Fatalf("bad number: %d %v", code, out)
	}
	if code, out := w.doAsCaller(t, ownApp, "POST", "/api/v1/meetings/lark/join", `{"meeting_no":"123456789","password":"too long"}`); code != http.StatusBadRequest || out["code"] != codeInvalidMeetingNo || out["error"] == "" {
		t.Fatalf("a too long password: %d %v", code, out)
	}
	if code, out := w.doAsCaller(t, ownApp, "POST", "/api/v1/meetings/lark/join", `{"meeting_no":`); code != http.StatusBadRequest {
		t.Fatalf("bad body: %d %v", code, out)
	}
	if code, out := w.doAsCaller(t, ownApp, "GET", "/api/v1/meetings/lark/join/rec-1", ""); code != http.StatusOK || out["state"] != "joined" {
		t.Fatalf("status: %d %v", code, out)
	}
	if code, out := w.doAsCaller(t, ownApp, "GET", "/api/v1/meetings/lark/join/rec-2", ""); code != http.StatusNotFound || out["code"] != codeLarkMeetingJoinNotFound {
		t.Fatalf("unknown status: %d %v", code, out)
	}
	if code, out := w.doAsCaller(t, ownApp, "GET", "/api/v1/meetings/lark/upcoming", ""); code != http.StatusOK || out["calendar"] != "needs_grant" {
		t.Fatalf("upcoming: %d %v", code, out)
	} else if events, ok := out["events"].([]any); !ok || len(events) != 0 {
		t.Fatalf("upcoming events = %#v, want an empty list (never null)", out["events"])
	}
	if code, out := w.doAsCaller(t, ownApp, "POST", "/api/v1/meetings/lark/calendar-grant", ""); code != http.StatusServiceUnavailable || out["code"] != codeLarkCalendarGrantOff {
		t.Fatalf("grant not offered: %d %v", code, out)
	}
	grantErr = nil
	if code, out := w.doAsCaller(t, ownApp, "POST", "/api/v1/meetings/lark/calendar-grant", ""); code != http.StatusOK || out["link"] != "https://accounts.example.com/device" {
		t.Fatalf("grant: %d %v", code, out)
	}
	svc.upcoming = func(context.Context) (larkmeetingwire.LarkUpcomingMeetings, error) {
		return larkmeetingwire.LarkUpcomingMeetings{}, errors.New("feishu down")
	}
	if code, out := w.doAsCaller(t, ownApp, "GET", "/api/v1/meetings/lark/upcoming", ""); code != http.StatusBadGateway || out["code"] != codeLarkCalendarFailed {
		t.Fatalf("calendar failing: %d %v", code, out)
	}
}

// The owner's calendar token is any grant that reads both the primary calendar and its events.
func TestLarkMeetingHostCalendarToken(t *testing.T) {
	w := newBotWorld(t)
	w.pair(t)
	a := larkMeetingHost{w.h}
	if tok, ok, err := a.OwnerCalendarToken(context.Background(), "ou_me", ""); ok || tok != "" || err != nil {
		t.Fatalf("no grant: %q %v %v", tok, ok, err)
	}
}

// scopeGrants is an owner's grant holding some scopes (ownerGrants for the calendar's token).
type scopeGrants struct {
	held         []string
	refused      []string
	canDevice    bool
	canBrowser   bool
	browserLink  string
	gotOwner     string
	gotRedirect  string
	gotScopes    [][]string
	browserCalls int
}

func (g *scopeGrants) Routes(*http.ServeMux)              {}
func (g *scopeGrants) Connector() connectorwire.Connector { return nil }
func (g *scopeGrants) Loop(context.Context)               {}
func (g *scopeGrants) PrimaryTier(context.Context) string { return "" }
func (g *scopeGrants) OwnerToken(_ context.Context, owner, scope, refused string) (string, bool, error) {
	if refused != "" {
		g.refused = append(g.refused, refused)
	}
	if owner != "ou_owner" || !slices.Contains(g.held, scope) {
		return "", false, nil
	}
	return "u-owner", true, nil
}
func (g *scopeGrants) AskOwner(_ context.Context, owner string, scopes [][]string, _ func()) (string, error) {
	g.gotOwner, g.gotScopes = owner, scopes
	return "https://accounts.example.com/device", nil
}
func (g *scopeGrants) AwaitOwner(context.Context, string, func()) bool { return false }
func (g *scopeGrants) CanAskOwner(context.Context) bool                { return g.canDevice }
func (g *scopeGrants) CanAskOwnerInBrowser(context.Context) bool       { return g.canBrowser }
func (g *scopeGrants) AskOwnerInBrowser(_ context.Context, owner, redirect string, scopes [][]string) (string, error) {
	g.browserCalls++
	g.gotOwner, g.gotRedirect, g.gotScopes = owner, redirect, scopes
	if g.browserLink == "" {
		return "", errors.New("unavailable")
	}
	return g.browserLink, nil
}
func (g *scopeGrants) OwnerAskLink(_ context.Context, owner string, scopes [][]string) (string, bool) {
	g.gotOwner, g.gotScopes = owner, scopes
	return "", false
}

// The calendar is read only with a grant that opens both the primary calendar (calendar:calendar:read or :readonly)
// and its events (calendar:calendar, calendar:calendar.event:read or :readonly).
func TestOwnerCalendarTokenScopeSets(t *testing.T) {
	for _, c := range []struct {
		held []string
		ok   bool
	}{
		{[]string{"calendar:calendar:readonly"}, true},
		{[]string{"calendar:calendar:read", "calendar:calendar.event:read"}, true},
		{[]string{"calendar:calendar:read", "calendar:calendar"}, true},
		{[]string{"calendar:calendar"}, false},             // events, but not the primary calendar
		{[]string{"calendar:calendar.event:read"}, false},  // events only
		{[]string{"calendar:calendar:read"}, false},        // the calendar, not its events
		{[]string{"vc:meeting.bot.realtime:write"}, false}, // the meeting's scope only
		{nil, false},
	} {
		g := &scopeGrants{held: c.held}
		tok, ok, err := ownerCalendarToken(context.Background(), g, "ou_owner", "u-old")
		if err != nil || ok != c.ok || (ok && tok != "u-owner") {
			t.Errorf("held %v: %q %v %v, want ok %v", c.held, tok, ok, err, c.ok)
		}
		if len(g.refused) == 0 || g.refused[0] != "u-old" {
			t.Errorf("held %v: the refused token was not handed to the grant: %v", c.held, g.refused)
		}
	}
	if _, ok, _ := ownerCalendarToken(context.Background(), &scopeGrants{held: []string{"calendar:calendar:readonly"}}, "ou_other", ""); ok {
		t.Fatal("another account's open id got a token")
	}
}

// larkMeetingHost offers what the meeting service asks of a host for the joins the owner picks (meetingbot's
// joinStoreHost and calendarGrantHost): it finds them by type assertions, so a missing method would quietly keep the
// joins in memory only or show the calendar as unavailable.
var _ interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, v any) error
	SealSecret(plain string) (string, error)
	OpenSecret(sealed string) (string, error)
	OwnerCalendarToken(ctx context.Context, owner, refused string) (string, bool, error)
	CanAskOwnerCalendar(ctx context.Context) bool
	OwnerCalendarGrantLink(ctx context.Context) (string, bool)
	AskOwnerCalendarGrant(ctx context.Context, done func()) (string, error)
} = larkMeetingHost{}

// The joins an owner picked end, quietly, when they unpair (or another account pairs): the meeting service is told.
func TestUnpairingForgetsTheOwnersJoins(t *testing.T) {
	w := newBotWorld(t)
	svc := installFakeMeetingService(w.h)
	w.pair(t)
	svc.mu.Lock()
	afterPair := svc.forgotOwner
	svc.mu.Unlock()
	if afterPair != 1 {
		t.Fatalf("ForgetOwner calls after the first pairing = %d, want 1 (no owner before it)", afterPair)
	}
	if err := w.h.unpairBot(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.forgotOwner != 2 {
		t.Fatalf("ForgetOwner calls after unpairing = %d, want 2", svc.forgotOwner)
	}
}

// Token-source mode: device flow is unavailable, browser OAuth is offered. CanAskOwnerCalendar is true, and
// AskOwnerCalendarGrant falls back to AskOwnerInBrowser using the request redirect_uri (or public_url + /lark-oauth).
func TestLarkMeetingHostCalendarGrantBrowserFallback(t *testing.T) {
	w := newBotWorld(t)
	w.pair(t)
	w.h.opts.PublicURL = func() string { return "https://hub.example.com" }
	g := &scopeGrants{
		canDevice:   false,
		canBrowser:  true,
		browserLink: "https://accounts.feishu.cn/open-apis/authen/v1/authorize?state=s1",
	}
	w.h.bots.syncMu.Lock()
	w.h.bots.sync = g
	w.h.bots.syncMu.Unlock()

	host := larkMeetingHost{w.h}
	if !host.CanAskOwnerCalendar(t.Context()) {
		t.Fatal("CanAskOwnerCalendar = false, want true when browser grant is available")
	}
	doneCalled := false
	ctx := meetingwire.WithCalendarGrantRedirect(t.Context(), "https://web.example.com/persona/lark-oauth")
	link, err := host.AskOwnerCalendarGrant(ctx, func() { doneCalled = true })
	if err != nil || link != g.browserLink {
		t.Fatalf("AskOwnerCalendarGrant(explicit redirect) = %q, %v; want %q", link, err, g.browserLink)
	}
	want := [][]string{{"calendar:calendar:readonly"}, {"calendar:calendar:read", "calendar:calendar.event:read"}}
	if g.gotOwner != "ou_me" || g.gotRedirect != "https://web.example.com/persona/lark-oauth" ||
		!slices.EqualFunc(g.gotScopes, want, slices.Equal[[]string]) || !doneCalled {
		t.Fatalf("browser grant args = (%q, %q, %q, done=%v), want owner ou_me, explicit redirect and %q", g.gotOwner, g.gotRedirect, g.gotScopes, doneCalled, want)
	}

	// Without a request redirect_uri, derive it from the hub's public_url + /lark-oauth.
	link, err = host.AskOwnerCalendarGrant(t.Context(), nil)
	if err != nil || link != g.browserLink {
		t.Fatalf("AskOwnerCalendarGrant(fallback redirect) = %q, %v", link, err)
	}
	if g.gotRedirect != "https://hub.example.com/lark-oauth" {
		t.Fatalf("fallback redirect = %q, want https://hub.example.com/lark-oauth", g.gotRedirect)
	}
	// Non-/lark-oauth redirect is refused with meetingwire.ErrBadInput (N1).
	badCtx := meetingwire.WithCalendarGrantRedirect(t.Context(), "https://evil.example/steal")
	if _, err := host.AskOwnerCalendarGrant(badCtx, nil); !errors.Is(err, meetingwire.ErrBadInput) {
		t.Fatalf("AskOwnerCalendarGrant(non-lark redirect) err = %v, want ErrBadInput", err)
	}
}

func TestLarkMeetingHostCalendarGrantScopeSets(t *testing.T) {
	w := newBotWorld(t)
	w.pair(t)
	g := &scopeGrants{canDevice: true}
	w.h.bots.syncMu.Lock()
	w.h.bots.sync = g
	w.h.bots.syncMu.Unlock()
	host := larkMeetingHost{w.h}
	want := [][]string{{"calendar:calendar:readonly"}, {"calendar:calendar:read", "calendar:calendar.event:read"}}
	if _, err := host.AskOwnerCalendarGrant(t.Context(), nil); err != nil || !slices.EqualFunc(g.gotScopes, want, slices.Equal[[]string]) {
		t.Fatalf("device grant scopes = %v, error = %v, want %v", g.gotScopes, err, want)
	}
	g.gotScopes = nil
	host.OwnerCalendarGrantLink(t.Context())
	if !slices.EqualFunc(g.gotScopes, want, slices.Equal[[]string]) {
		t.Fatalf("pending grant lookup scopes = %v, want %v", g.gotScopes, want)
	}
}

// ADV-6 (N2): in browser mode, CanAskOwnerCalendar requires WebBase() != "" so native/chat callers without a
// redirect_uri never see a grant button that would fail to start.
func TestLarkMeetingHostCalendarGrantRequiresPublicURLInBrowserMode(t *testing.T) {
	w := newBotWorld(t)
	w.pair(t)
	w.h.opts.PublicURL = func() string { return "" }
	if w.h.cfg != nil {
		w.h.cfg.PublicURL = ""
	}
	g := &scopeGrants{canDevice: false, canBrowser: true, browserLink: "https://accounts.example.com/authorize"}
	w.h.bots.syncMu.Lock()
	w.h.bots.sync = g
	w.h.bots.syncMu.Unlock()

	host := larkMeetingHost{w.h}
	if host.CanAskOwnerCalendar(t.Context()) {
		t.Fatal("CanAskOwnerCalendar = true with empty public_url in browser mode, want false")
	}
	if why := host.CalendarGrantReason(t.Context()); !strings.Contains(why, "public_url") {
		t.Fatalf("CalendarGrantReason = %q, want mention of public_url", why)
	}
}

// ADV-7 (N5): legacy calendar-grant route accepts valid /lark-oauth redirect, rejects bad redirects with 400 invalid_request.
func TestLarkCalendarGrantRouteWithRedirect(t *testing.T) {
	w := newBotWorld(t)
	w.h.larkMeetingJoinRoutes(w.mux.(*http.ServeMux))
	w.pair(t)
	w.h.bots.mu.Lock()
	w.h.bots.set.Features.Meetings = true
	w.h.bots.mu.Unlock()
	svc := installFakeMeetingService(w.h)
	var gotRedirect string
	var calls int
	svc.calendarGrant = func(ctx context.Context) (larkmeetingwire.LarkCalendarGrant, error) {
		calls++
		gotRedirect = meetingwire.CalendarGrantRedirect(ctx)
		return larkmeetingwire.LarkCalendarGrant{Link: "https://accounts.example.com/authorize"}, nil
	}
	code, out := w.doAsCaller(t, ownApp, "POST", "/api/v1/meetings/lark/calendar-grant",
		`{"redirect_uri":"https://web.example.com/persona/lark-oauth"}`)
	if code != http.StatusOK || out["link"] != "https://accounts.example.com/authorize" || gotRedirect != "https://web.example.com/persona/lark-oauth" {
		t.Fatalf("with redirect: %d %v redirect=%q", code, out, gotRedirect)
	}
	beforeBad := calls
	for _, bad := range []string{
		"https://evil.example/steal",
		"https://hub.example/lark-oauth?next=x",
		"https://hub.example/lark-oauth#f",
		"https://u:p@hub.example/lark-oauth",
		"javascript:alert(1)//lark-oauth",
		"/lark-oauth",
		"ftp://hub.example/lark-oauth",
		"https://hub.example/a/../lark-oauth",
	} {
		code, out = w.doAsCaller(t, ownApp, "POST", "/api/v1/meetings/lark/calendar-grant", `{"redirect_uri":"`+bad+`"}`)
		if code != http.StatusBadRequest || out["code"] != codeLarkMeetingInvalidRequest {
			t.Fatalf("invalid redirect %q: %d %v, want 400 %s", bad, code, out, codeLarkMeetingInvalidRequest)
		}
	}
	if calls != beforeBad {
		t.Fatalf("meeting service called %d times for invalid redirects", calls-beforeBad)
	}
}
