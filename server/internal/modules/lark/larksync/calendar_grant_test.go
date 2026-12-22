package larksync

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/larksyncwire"
)

const calendarScope = "calendar:calendar:readonly"

var calendarAskSets = [][]string{{calendarScope}, {"calendar:calendar:read", "calendar:calendar.event:read"}}

func TestCalendarGrantSelectsAppScopes(t *testing.T) {
	coarse, fine := calendarAskSets[0], calendarAskSets[1]
	both := slices.Concat(coarse, fine)
	for _, tc := range []struct {
		name                 string
		opened, held         []string
		wantDevice, wantWeb  []string
		unreadable, skipList bool
	}{
		{name: "fine only", opened: fine, wantDevice: fine, wantWeb: fine},
		{name: "coarse only", opened: coarse, wantDevice: coarse, wantWeb: coarse},
		{name: "both", opened: both, wantDevice: fine, wantWeb: fine},
		{name: "neither", wantDevice: coarse, wantWeb: fine},
		{name: "unreadable", unreadable: true, wantDevice: coarse, wantWeb: coarse},
		{name: "owner coarse", opened: fine, held: coarse, wantDevice: coarse, wantWeb: coarse, skipList: true},
		{name: "owner fine", opened: coarse, held: fine, wantDevice: fine, wantWeb: fine, skipList: true},
		{name: "owner partial can be completed", opened: slices.Concat(coarse, fine[1:]), held: fine[:1], wantDevice: fine, wantWeb: fine},
		{name: "owner partial cannot be completed", opened: coarse, held: fine[:1], wantDevice: coarse, wantWeb: coarse},
	} {
		for _, mode := range []string{"device", "browser"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				w, _, deviceScopes, _ := newOwnerWorld(t)
				w.svc.ownerPoll = time.Hour
				w.ua.openedScopes = tc.opened
				if tc.unreadable {
					w.ua.scopeListErr = errors.New("scope list unavailable")
				}
				key, _ := w.adopt(t, larksyncwire.PrimaryBot, "ou_owner", "acc", "ref", time.Hour)
				held := append(slices.Clone(tc.held), MeetingScope)
				setBindingGranted(t, w, key, held, "")
				want := tc.wantDevice
				var got []string
				if mode == "device" {
					if _, err := w.svc.AskOwner(t.Context(), "ou_owner", calendarAskSets, nil); err != nil {
						t.Fatal(err)
					}
					got = *deviceScopes
				} else {
					w.host.primaryApp = larksyncwire.App{AppID: "cli_primary", Domain: "feishu", Tokens: &primaryTokens{}}
					w.ua.configure = larksyncwire.RedirectReport{Configured: true}
					if _, err := w.svc.AskOwnerInBrowser(t.Context(), "ou_owner", testRedirect, calendarAskSets); err != nil {
						t.Fatal(err)
					}
					got, want = lastAuthReq(t, w).Scopes, tc.wantWeb
					if tc.name == "neither" && !coversScopes(w.ua.configuredScopes, fine) {
						t.Fatalf("ConfigureRedirect received %v, want the fine set", w.ua.configuredScopes)
					}
				}
				expect := appendUnique(append(slices.Clone(want), scopeOffline), held)
				if !slices.Equal(got, expect) {
					t.Fatalf("asked for %v, want %v", got, expect)
				}
				if n := w.ua.scopesListed.Load(); (tc.skipList && n != 0) || (!tc.skipList && n != 1) {
					t.Fatalf("scope list read %d times (skip=%v)", n, tc.skipList)
				}
			})
		}
	}
}

func TestCalendarGrantReusesPendingScopeSets(t *testing.T) {
	for _, set := range calendarAskSets {
		for _, mode := range []string{"device", "browser"} {
			t.Run(set[0]+"/"+mode, func(t *testing.T) {
				w, auth := newTwoCodeWorld(t)
				w.svc.ownerPoll = time.Hour
				browser := mode == "browser"
				if browser {
					w.host.primaryApp = larksyncwire.App{AppID: "cli_primary", Domain: "feishu", Tokens: &primaryTokens{}}
					w.ua.configure = larksyncwire.RedirectReport{Configured: true}
				}
				w.ua.openedScopes = set
				ask := func(s *Service, sets [][]string, done func()) (string, error) {
					if browser {
						return s.AskOwnerInBrowser(t.Context(), "ou_owner", testRedirect, sets)
					}
					return s.AskOwner(t.Context(), "ou_owner", sets, done)
				}
				link, err := ask(w.svc, [][]string{set}, nil)
				if err != nil || link == "" {
					t.Fatalf("start = %q, %v", link, err)
				}
				again := NewService(w.host)
				again.userAuth, again.now, again.ownerPoll = w.svc.userAuth, w.now, 10*time.Millisecond
				told := make(chan struct{}, 1)
				for _, svc := range []*Service{w.svc, again} {
					before := w.ua.scopesListed.Load()
					if got, ok := svc.OwnerAskLink(t.Context(), "ou_owner", calendarAskSets); !ok || got != link {
						t.Fatalf("pending page = %q, %v, want %q", got, ok, link)
					}
					if w.ua.scopesListed.Load() != before {
						t.Fatal("reading a pending page read the app's scopes")
					}
					if got, err := ask(svc, calendarAskSets, func() { told <- struct{}{} }); err != nil || got != link {
						t.Fatalf("joined page = %q, %v, want %q", got, err, link)
					}
				}
				var wantReads int32
				if slices.Contains(set, CalendarScope) {
					wantReads = 2 // Each explicit ask checks whether the coarse page needs replacement.
				}
				if n := w.ua.scopesListed.Load(); n != wantReads {
					t.Fatalf("scope list read %d times, want %d", n, wantReads)
				}
				if browser {
					if len(w.ua.authorized) != 1 {
						t.Fatal("started a second browser authorization")
					}
					req := lastAuthReq(t, w)
					w.ua.exchange["calendar-code"] = larksyncwire.Token{AccessToken: "acc", RefreshToken: "ref",
						OpenID: "ou_owner", TenantKey: "t1", ExpiresAt: w.now().Add(time.Hour), Scopes: req.Scopes}
					if purpose, err := again.callbackWithPurpose(t.Context(), req.State, "calendar-code"); err != nil || purpose != "calendar" {
						t.Fatalf("restarted browser callback = %q, %v", purpose, err)
					}
				} else {
					if auth.begunCount() != 1 {
						t.Fatal("started a second device authorization")
					}
					auth.complete("device_1")
					select {
					case <-told:
					case <-time.After(5 * time.Second):
						t.Fatal("the restarted poll did not complete the pending authorization")
					}
				}
				if !grantHolds(t, w, set...) {
					t.Fatal("the completed authorization did not grant the set")
				}
			})
		}
	}
}

func TestCalendarDeviceAskReplacesNearExpiry(t *testing.T) {
	w, auth := newTwoCodeWorld(t)
	w.svc.ownerPoll = time.Hour
	w.ua.openedScopes = calendarAskSets[1]
	before, err := w.svc.AskOwner(t.Context(), "ou_owner", calendarAskSets, nil)
	if err != nil {
		t.Fatal(err)
	}
	w.advance(4 * time.Minute) // One minute remains.
	if got, ok := w.svc.OwnerAskLink(t.Context(), "ou_owner", calendarAskSets); !ok || got != before {
		t.Fatalf("pending page = %q, %v, want %q", got, ok, before)
	}
	if got, err := w.svc.AskOwner(t.Context(), "ou_owner", calendarAskSets, nil); err != nil || got == before || auth.begunCount() != 2 {
		t.Fatalf("fresh ask near expiry = %q, %v (%d pages), want a new page", got, err, auth.begunCount())
	}
	want := append(slices.Clone(calendarAskSets[1]), scopeOffline)
	if got := auth.asked("device_2"); !slices.Equal(got, want) {
		t.Fatalf("replacement scopes = %v, want %v", got, want)
	}
}

func TestCalendarDeviceAskReplacesUnavailableCoarseScope(t *testing.T) {
	w, auth := newTwoCodeWorld(t)
	ctx := t.Context()
	told := make(chan struct{}, 1)
	old, err := w.svc.AskOwner(ctx, "ou_owner", [][]string{{CalendarScope, MeetingScope}}, func() { told <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	w.advance(time.Second)
	w.ua.scopeListErr = errors.New("scope list unavailable")
	if got, err := w.svc.AskOwner(ctx, "ou_owner", calendarAskSets, nil); err != nil || got != old {
		t.Fatalf("ask without evidence = %q, %v, want the pending page", got, err)
	}
	w.ua.scopeListErr = nil
	w.ua.openedScopes = calendarAskSets[1]
	link, err := w.svc.AskOwner(ctx, "ou_owner", calendarAskSets, nil)
	if err != nil || link == old || auth.begunCount() != 2 {
		t.Fatalf("replacement = %q, %v (%d pages), want a new page", link, err, auth.begunCount())
	}
	want := append(slices.Clone(calendarAskSets[1]), scopeOffline, MeetingScope)
	if got := auth.asked("device_2"); !slices.Equal(got, want) {
		t.Fatalf("replacement scopes = %v, want %v", got, want)
	}
	auth.complete("device_2")
	select {
	case <-told:
	case <-time.After(5 * time.Second):
		t.Fatal("the meeting waiting on the old page did not receive the new grant")
	}
}

func TestCalendarDeviceReplacementKeepsBothRequestedSets(t *testing.T) {
	for i, first := range calendarAskSets {
		t.Run(first[0], func(t *testing.T) {
			w, auth := newTwoCodeWorld(t)
			w.svc.ownerPoll = time.Hour
			second := calendarAskSets[1-i]
			if coversScopes(first, second) || coversScopes(second, first) {
				t.Fatal("a replacement requires literal coverage of the old page")
			}
			if _, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{first}, nil); err != nil {
				t.Fatal(err)
			}
			w.advance(time.Second)
			if _, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{second}, nil); err != nil {
				t.Fatal(err)
			}
			if got := auth.asked("device_2"); !coversScopes(got, slices.Concat(first, second)) {
				t.Fatalf("replacement asks for %v, want both sets", got)
			}
		})
	}
	t.Run("expired meeting page with a poll in flight", func(t *testing.T) {
		w, auth := newTwoCodeWorld(t)
		w.ua.openedScopes = calendarAskSets[1]
		polling, told := make(chan struct{}), make(chan struct{}, 1)
		auth.holdFirstPoll = func(ctx context.Context) {
			close(polling)
			<-ctx.Done()
		}
		if _, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{MeetingScope}}, func() { told <- struct{}{} }); err != nil {
			t.Fatal(err)
		}
		select {
		case <-polling:
		case <-time.After(5 * time.Second):
			t.Fatal("the meeting's page was not polled")
		}
		w.advance(6 * time.Minute) // The page expired, but its poll is still in flight.
		if _, err := w.svc.AskOwner(t.Context(), "ou_owner", calendarAskSets, nil); err != nil {
			t.Fatal(err)
		}
		want := append(slices.Clone(calendarAskSets[1]), scopeOffline, MeetingScope)
		if got := auth.asked("device_2"); !slices.Equal(got, want) {
			t.Fatalf("replacement asks for %v, want %v", got, want)
		}
		auth.complete("device_2")
		select {
		case <-told:
		case <-time.After(5 * time.Second):
			t.Fatal("the meeting's waiter was not told by the replacement")
		}
	})
}

func TestMeetingGrantCompletesDuringCalendarScopeRead(t *testing.T) {
	w, auth := newTwoCodeWorld(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	held := &heldScopeListAuth{twoCodeAuth: auth, reading: make(chan struct{}), release: make(chan struct{})}
	w.svc.userAuth = held
	w.ua.openedScopes = calendarAskSets[1]
	meetingDone := make(chan struct{}, 1)
	if _, err := w.svc.AskOwner(ctx, "ou_owner", [][]string{{MeetingScope}}, func() { meetingDone <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	calendarErr := make(chan error, 1)
	go func() {
		_, err := w.svc.AskOwner(ctx, "ou_owner", calendarAskSets, nil)
		calendarErr <- err
	}()
	select {
	case <-held.reading:
	case <-time.After(5 * time.Second):
		t.Fatal("the calendar ask did not start reading app scopes")
	}
	auth.complete("device_1")
	select {
	case <-meetingDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the meeting grant did not complete while the calendar scope read was blocked")
	}
	close(held.release)
	select {
	case err := <-calendarErr:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the calendar ask did not finish after the scope read")
	}
	if !grantHolds(t, w, MeetingScope) {
		t.Fatal("the meeting grant was not kept")
	}
}

func TestMeetingAskIgnoresKeptCalendarScopesAfterRestart(t *testing.T) {
	w, auth := newTwoCodeWorld(t)
	w.svc.ownerPoll = time.Hour
	w.ua.openedScopes = calendarAskSets[1]
	const held = "docx:document:readonly"
	key, _ := w.adopt(t, larksyncwire.PrimaryBot, "ou_owner", "acc", "ref", time.Hour)
	setBindingGranted(t, w, key, []string{held}, "")
	if _, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{CalendarScope}}, nil); err != nil {
		t.Fatal(err)
	}
	again := NewService(w.host)
	again.userAuth, again.now, again.ownerPoll = auth, w.now, time.Hour
	if _, ok := again.OwnerAskLink(t.Context(), "ou_owner", calendarAskSets); !ok {
		t.Fatal("the restarted hub did not find the kept calendar page")
	}
	if _, err := again.AskOwner(t.Context(), "ou_owner", [][]string{{MeetingScope}}, nil); err != nil {
		t.Fatal(err)
	}
	want := []string{MeetingScope, scopeOffline, held}
	if got := auth.asked("device_2"); !slices.Equal(got, want) {
		t.Fatalf("meeting ask scopes = %v, want %v", got, want)
	}
}

// The calendar's ask and the meeting's share the owner's one grant: an ask under way for one scope is not shared by a
// caller that needs another (its page would not grant it), a new ask carries the scopes of the one under way, so
// whichever completes last leaves both granted, and a restart finds each by its scopes.
func TestOwnerAskIsSharedOnlyForItsScopes(t *testing.T) {
	w, begun, scopes, _ := newOwnerWorld(t)
	w.svc.ownerPoll = time.Hour
	meetingLink, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{MeetingScope}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	calendarLink, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{calendarScope}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if begun.Load() != 2 || calendarLink == "" || meetingLink == "" { // the fake gives every authorization the same page
		t.Fatalf("device authorizations begun = %d, want a second one for the calendar", begun.Load())
	}
	if !slices.Contains(*scopes, calendarScope) || !slices.Contains(*scopes, MeetingScope) || !slices.Contains(*scopes, scopeOffline) {
		t.Fatalf("the calendar's ask = %v, want the calendar's scope with the meeting's under way and offline_access", *scopes)
	}
	// A meeting now shares the calendar's ask, which asks for its scope too; another calendar ask shares it as well.
	if link, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{MeetingScope}}, nil); err != nil || link != calendarLink {
		t.Fatalf("meeting ask after the calendar's = %q, %v; want the calendar's page", link, err)
	}
	if link, _ := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{calendarScope}}, nil); link != calendarLink || begun.Load() != 2 {
		t.Fatalf("second calendar ask = %q (%d begun), want the same page", link, begun.Load())
	}

	// After a restart the kept ask still says its scopes: the meeting's AwaitOwner joins it, a scope it lacks does not.
	again := NewService(w.host)
	again.userAuth, again.now, again.ownerPoll = w.svc.userAuth, w.now, time.Hour
	if _, ok := again.joinOwnerAsk(t.Context(), "ou_owner", [][]string{{"im:message:readonly"}}, nil, 0); ok {
		t.Fatal("an ask was shared with a caller whose scope it does not ask for")
	}
	if !again.AwaitOwner(t.Context(), "ou_owner", nil) {
		t.Fatal("the meeting did not find the kept ask that asks for its scope")
	}
}

// An authorization an older hub kept names no scopes: it asked for the meeting's alone.
func TestOwnerAskKeptByAnOlderHubIsTheMeetings(t *testing.T) {
	w, _, _, _ := newOwnerWorld(t)
	w.svc.ownerPoll = time.Hour
	if _, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{MeetingScope}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.change(context.Background(), func(st *syncState) error {
		st.binding(ownerAskKey).AuthScopes = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	again := NewService(w.host)
	again.userAuth, again.now, again.ownerPoll = w.svc.userAuth, w.now, time.Hour
	if _, ok := again.joinOwnerAsk(t.Context(), "ou_owner", [][]string{{calendarScope}}, nil, 0); ok {
		t.Fatal("the calendar shared an older hub's ask that never asked for it")
	}
	if !again.AwaitOwner(t.Context(), "ou_owner", nil) {
		t.Fatal("the meeting did not find the older hub's ask")
	}
}

func TestCanAskOwner(t *testing.T) {
	w, _, _, _ := newOwnerWorld(t)
	if !w.svc.CanAskOwner(t.Context()) {
		t.Fatal("the device flow is offered here")
	}
	if (&Service{}).CanAskOwner(t.Context()) {
		t.Fatal("a service without its host asks nobody")
	}
	key, _ := w.adopt(t, larksyncwire.PrimaryBot, "ou_owner", "acc", "ref", time.Hour)
	if tok, ok, err := w.svc.OwnerToken(t.Context(), "ou_owner", calendarScope, ""); ok || tok != "" || err != nil {
		t.Fatalf("a grant without the calendar's scope gave %q %v %v", tok, ok, err)
	}
	if _, err := w.svc.change(context.Background(), func(st *syncState) error {
		st.binding(key).GrantedScopes = append(st.binding(key).GrantedScopes, calendarScope)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if tok, ok, err := w.svc.OwnerToken(t.Context(), "ou_owner", calendarScope, ""); !ok || tok != "acc" || err != nil {
		t.Fatalf("the calendar's grant = %q %v %v, want acc", tok, ok, err)
	}
}

// twoCodeAuth gives each device authorization a code of its own and completes each only when the test says so, with
// the scopes that authorization asked for (as Feishu grants them).
type twoCodeAuth struct {
	*fakeUserAuth
	mu     sync.Mutex
	begun  int
	scopes map[string][]string
	done   map[string]bool
	polls  map[string]int
	// holdFirst, when set, holds the first DeviceBegin's answer until it is closed.
	holdFirst chan struct{}
	// holdFirstPoll, when set, can block a poll of the first page.
	holdFirstPoll func(context.Context)
}

type heldScopeListAuth struct {
	*twoCodeAuth
	reading, release chan struct{}
}

func (a *heldScopeListAuth) GrantedUserScopes(ctx context.Context, app larksyncwire.App) ([]string, error) {
	close(a.reading)
	select {
	case <-a.release:
		return a.twoCodeAuth.GrantedUserScopes(ctx, app)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (a *twoCodeAuth) DeviceBegin(_ context.Context, _ larksyncwire.App, scopes []string) (larksyncwire.DeviceChallenge, error) {
	a.mu.Lock()
	a.begun++
	n := a.begun
	code := fmt.Sprintf("device_%d", n)
	a.scopes[code] = slices.Clone(scopes)
	hold := a.holdFirst
	a.mu.Unlock()
	if n == 1 && hold != nil {
		<-hold // the first authorization's answer is late
	}
	return larksyncwire.DeviceChallenge{DeviceCode: code, URL: "https://accounts.example.com/device?code=" + code,
		UserCode: code, ExpiresIn: 300, Interval: 5}, nil
}

func (a *twoCodeAuth) begunCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.begun
}

func (a *twoCodeAuth) DevicePoll(ctx context.Context, _ larksyncwire.App, code string) (larksyncwire.DevicePoll, error) {
	if code == "device_1" && a.holdFirstPoll != nil {
		a.holdFirstPoll(ctx)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.polls[code]++
	if !a.done[code] {
		return larksyncwire.DevicePoll{Status: larksyncwire.DevicePending}, nil
	}
	return larksyncwire.DevicePoll{Status: larksyncwire.DeviceDone, Token: larksyncwire.Token{AccessToken: "acc-" + code,
		RefreshToken: "ref-" + code, ExpiresAt: time.Now().Add(2 * time.Hour), OpenID: "ou_owner", TenantKey: "t1",
		Scopes: slices.Clone(a.scopes[code])}}, nil
}

func (a *twoCodeAuth) complete(code string) {
	a.mu.Lock()
	a.done[code] = true
	a.mu.Unlock()
}

func (a *twoCodeAuth) asked(code string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.scopes[code])
}

func (a *twoCodeAuth) pollsOf(code string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.polls[code]
}

func newTwoCodeWorld(t *testing.T) (*serviceWorld, *twoCodeAuth) {
	t.Helper()
	w := newServiceWorld(t)
	a := &twoCodeAuth{fakeUserAuth: w.ua, scopes: map[string][]string{}, done: map[string]bool{}, polls: map[string]int{}}
	w.svc.userAuth, w.svc.ownerPoll = a, 5*time.Millisecond
	return w, a
}

// grantHolds reports whether the owner's grant now holds every scope.
func grantHolds(t *testing.T, w *serviceWorld, scopes ...string) bool {
	t.Helper()
	for _, sc := range scopes {
		if _, ok, err := w.svc.OwnerToken(t.Context(), "ou_owner", sc, ""); err != nil || !ok {
			return false
		}
	}
	return true
}

// S6: a newer authorization that covers an older one replaces it. Asked meeting then calendar, the newer page is
// completed first and the older one afterwards: the meeting's caller is told by the newer grant, nothing polls the
// older code any more, and the grant keeps both scopes.
func TestNewerOwnerAskReplacesTheOlderOneItCovers(t *testing.T) {
	w, a := newTwoCodeWorld(t)
	meetingTold, calendarTold := make(chan struct{}, 1), make(chan struct{}, 1)
	if _, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{MeetingScope}}, func() { meetingTold <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the meeting's ask to be polled", func() bool { return a.pollsOf("device_1") > 0 })
	if _, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{calendarScope}}, func() { calendarTold <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	if got := a.asked("device_2"); !slices.Contains(got, MeetingScope) || !slices.Contains(got, calendarScope) {
		t.Fatalf("the calendar's ask = %v, want it to cover the meeting's", got)
	}
	stoppedAt := a.pollsOf("device_1")
	a.complete("device_2")
	for name, told := range map[string]chan struct{}{"meeting": meetingTold, "calendar": calendarTold} {
		select {
		case <-told:
		case <-time.After(5 * time.Second):
			t.Fatalf("the %s's caller was not told the newer grant came in", name)
		}
	}
	if !grantHolds(t, w, MeetingScope, calendarScope) {
		t.Fatal("the grant does not hold both scopes after the newer authorization")
	}
	a.complete("device_1")              // the owner also completes the older page now
	<-time.After(50 * time.Millisecond) // ten poll intervals: a poller of the older code would have taken it by now
	if n := a.pollsOf("device_1"); n > stoppedAt+1 {
		t.Fatalf("the older code was polled %d more times after it was replaced", n-stoppedAt)
	}
	if !grantHolds(t, w, MeetingScope, calendarScope) {
		t.Fatal("completing the older page narrowed the grant")
	}
}

// S6, the other order: asked calendar then meeting, the older page completed first (nobody polls it any more) and the
// newer one afterwards: both callers are told and both scopes held.
func TestOlderOwnerAskCompletedFirstChangesNothing(t *testing.T) {
	w, a := newTwoCodeWorld(t)
	meetingTold, calendarTold := make(chan struct{}, 1), make(chan struct{}, 1)
	if _, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{calendarScope}}, func() { calendarTold <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{MeetingScope}}, func() { meetingTold <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	if got := a.asked("device_2"); !slices.Contains(got, MeetingScope) || !slices.Contains(got, calendarScope) {
		t.Fatalf("the meeting's ask = %v, want it to cover the calendar's", got)
	}
	a.complete("device_1")
	<-time.After(50 * time.Millisecond) // ten poll intervals: the replaced code is not taken
	if grantHolds(t, w, calendarScope) {
		t.Fatal("the replaced older authorization was still taken")
	}
	a.complete("device_2")
	for name, told := range map[string]chan struct{}{"meeting": meetingTold, "calendar": calendarTold} {
		select {
		case <-told:
		case <-time.After(5 * time.Second):
			t.Fatalf("the %s's caller was not told", name)
		}
	}
	if !grantHolds(t, w, MeetingScope, calendarScope) {
		t.Fatal("the grant does not hold both scopes")
	}
}

// OwnerAskLink gives the page of an authorization that asks for the scope and is open, here or kept for a restart,
// until it runs out.
func TestOwnerAskLink(t *testing.T) {
	w, _ := newTwoCodeWorld(t)
	w.svc.ownerPoll = time.Hour
	if _, ok := w.svc.OwnerAskLink(t.Context(), "ou_owner", [][]string{{calendarScope}}); ok {
		t.Fatal("open before any ask")
	}
	asked, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{calendarScope}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if link, ok := w.svc.OwnerAskLink(t.Context(), "ou_owner", [][]string{{calendarScope}}); !ok || link != asked {
		t.Fatalf("the owner's open ask = %q %v, want its page %q", link, ok, asked)
	}
	if _, ok := w.svc.OwnerAskLink(t.Context(), "ou_other", [][]string{{calendarScope}}); ok {
		t.Fatal("reported for someone else")
	}
	if _, ok := w.svc.OwnerAskLink(t.Context(), "ou_owner", [][]string{{"im:message:readonly"}}); ok {
		t.Fatal("open for a scope it does not ask for")
	}
	again := NewService(w.host)
	again.userAuth, again.now = w.svc.userAuth, w.now
	if link, ok := again.OwnerAskLink(t.Context(), "ou_owner", [][]string{{calendarScope}}); !ok || link != asked {
		t.Fatalf("a restarted hub reads the kept ask's page as %q %v, want %q", link, ok, asked)
	}
	w.advance(6 * time.Minute)
	if _, ok := again.OwnerAskLink(t.Context(), "ou_owner", [][]string{{calendarScope}}); ok {
		t.Fatal("still open after it ran out")
	}
}

// F1: the picker reloaded in an authorization's last 2 minutes (when AskOwner would replace it) reads its page and
// starts nothing: no second device code, and the page the owner is on is still polled and completes it.
func TestOwnerAskLinkInItsLastMinutesStartsNothing(t *testing.T) {
	w, a := newTwoCodeWorld(t)
	told := make(chan struct{}, 1)
	asked, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{calendarScope}}, func() { told <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	w.advance(4 * time.Minute) // 1 of its 5 minutes left: under ownerShareMin
	for range 3 {
		if link, ok := w.svc.OwnerAskLink(t.Context(), "ou_owner", [][]string{{calendarScope}}); !ok || link != asked {
			t.Fatalf("reload = %q %v, want the open page %q", link, ok, asked)
		}
	}
	if n := a.begunCount(); n != 1 {
		t.Fatalf("device authorizations begun = %d, want the one the owner is on", n)
	}
	before := a.pollsOf("device_1")
	waitFor(t, "the open page to be polled on", func() bool { return a.pollsOf("device_1") > before })
	a.complete("device_1")
	select {
	case <-told:
	case <-time.After(5 * time.Second):
		t.Fatal("the page the owner completed was not polled to the end")
	}
	if !grantHolds(t, w, calendarScope) {
		t.Fatal("the grant does not hold the calendar")
	}
}

// F4: two authorizations asked at once for different scopes (the meeting's and the calendar's) start one after the
// other: the second asks for the first's scopes too and replaces it, so one page grants both and both callers hear it.
func TestOwnerAsksStartedAtOnceCoverEachOther(t *testing.T) {
	w, a := newTwoCodeWorld(t)
	a.holdFirst = make(chan struct{})
	meetingTold, calendarTold := make(chan struct{}, 1), make(chan struct{}, 1)
	errs := make(chan error, 2)
	go func() {
		_, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{MeetingScope}}, func() { meetingTold <- struct{}{} })
		errs <- err
	}()
	waitFor(t, "the meeting's ask to begin", func() bool { return a.begunCount() == 1 })
	go func() {
		_, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{calendarScope}}, func() { calendarTold <- struct{}{} })
		errs <- err
	}()
	// The calendar's ask may not begin while the meeting's has not answered yet.
	deadline := time.After(100 * time.Millisecond)
	for waiting := true; waiting; {
		select {
		case <-deadline:
			waiting = false
		case <-time.After(2 * time.Millisecond):
			if a.begunCount() > 1 {
				t.Fatal("a second authorization began beside the one under way")
			}
		}
	}
	close(a.holdFirst)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if got := a.asked("device_2"); !slices.Contains(got, MeetingScope) || !slices.Contains(got, calendarScope) {
		t.Fatalf("the second authorization asked for %v, want both scopes", got)
	}
	a.complete("device_2")
	for _, ch := range []chan struct{}{meetingTold, calendarTold} {
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("a caller was not told when the page granting both was completed")
		}
	}
	if !grantHolds(t, w, MeetingScope, calendarScope) {
		t.Fatal("the grant does not hold both scopes")
	}
}

// Root-cause repro: when tokens come from an extension, the device flow is refused and CanAskOwner is false.
func TestCalendarGrantUnreachableViaDeviceWithTokenSource(t *testing.T) {
	w := newServiceWorld(t)
	w.host.primaryApp = larksyncwire.App{AppID: "cli_primary", Domain: "feishu", Tokens: &primaryTokens{}}
	w.adopt(t, larksyncwire.PrimaryBot, "ou_owner", "acc", "ref", time.Hour)
	if _, ok, err := w.svc.OwnerToken(t.Context(), "ou_owner", CalendarScope, ""); ok || err != nil {
		t.Fatalf("OwnerToken(calendar) ok=%v err=%v, want no grant", ok, err)
	}
	if w.svc.CanAskOwner(t.Context()) {
		t.Fatal("CanAskOwner = true, want false with tokens from an extension")
	}
	if _, err := w.svc.AskOwner(t.Context(), "ou_owner", [][]string{{CalendarScope}}, nil); !errors.Is(err, errTokensFromExtension) {
		t.Fatalf("AskOwner(calendar) err = %v, want errTokensFromExtension", err)
	}
}

// Fix: with tokens from an extension, the owner grants calendar access through browser OAuth (/lark-oauth),
// keeping daily sync scopes and offline_access, surfacing the pending link across polls, and clearing it on callback.
func TestCalendarGrantInBrowserWithTokenSource(t *testing.T) {
	w := newServiceWorld(t)
	w.host.primaryApp = larksyncwire.App{AppID: "cli_primary", Domain: "feishu", Tokens: &primaryTokens{}}
	w.adopt(t, larksyncwire.PrimaryBot, "ou_owner", "acc", "ref", time.Hour)
	w.ua.configure = larksyncwire.RedirectReport{Configured: true}
	if !w.svc.CanAskOwnerInBrowser(t.Context()) {
		t.Fatal("CanAskOwnerInBrowser = false with tokens from an extension")
	}
	link, err := w.svc.AskOwnerInBrowser(t.Context(), "ou_owner", testRedirect, [][]string{{CalendarScope}})
	if err != nil || link == "" {
		t.Fatalf("AskOwnerInBrowser = %q, %v", link, err)
	}
	if pending, ok := w.svc.OwnerAskLink(t.Context(), "ou_owner", [][]string{{CalendarScope}}); !ok || pending != link {
		t.Fatalf("OwnerAskLink while pending = %q %v, want %q", pending, ok, link)
	}
	w.ua.mu.Lock()
	req := w.ua.authorized[len(w.ua.authorized)-1]
	w.ua.mu.Unlock()
	if !slices.Contains(req.Scopes, CalendarScope) || !slices.Contains(req.Scopes, "offline_access") || !slices.Contains(req.Scopes, "docx:document:readonly") {
		t.Fatalf("browser authorization asks %v, want calendar, offline_access, and sync scopes", req.Scopes)
	}
	granted := append(larksyncwire.ScopesFor(larksyncwire.TierDocs), CalendarScope)
	w.ua.mu.Lock()
	w.ua.exchange["code-1"] = larksyncwire.Token{AccessToken: "acc2", RefreshToken: "ref2", ExpiresAt: w.now().Add(time.Hour),
		OpenID: "ou_owner", TenantKey: "t1", Name: "Owner", Scopes: granted}
	w.ua.mu.Unlock()
	if err := w.svc.callback(t.Context(), req.State, "code-1"); err != nil {
		t.Fatalf("callback: %v", err)
	}
	if tok, ok, err := w.svc.OwnerToken(t.Context(), "ou_owner", CalendarScope, ""); !ok || err != nil || tok == "" {
		t.Fatalf("OwnerToken(calendar) after browser grant = %q %v %v", tok, ok, err)
	}
	if pending, ok := w.svc.OwnerAskLink(t.Context(), "ou_owner", [][]string{{CalendarScope}}); ok {
		t.Fatalf("OwnerAskLink after callback = %q, want cleared", pending)
	}
}

// Re-authorizing Feishu sync preserves already-granted calendar scopes (both coarse and fine-grained).
func TestSyncAuthorizeKeepsGrantedCalendarScopes(t *testing.T) {
	for _, sc := range CalendarScopes {
		t.Run(sc, func(t *testing.T) {
			w := newServiceWorld(t)
			key, _ := w.adopt(t, larksyncwire.PrimaryBot, "ou_owner", "acc", "ref", time.Hour)
			if _, err := w.svc.change(context.Background(), func(st *syncState) error {
				st.binding(key).GrantedScopes = append(st.binding(key).GrantedScopes, sc)
				st.prefs.PrimaryRedirect, st.prefs.PrimaryApproval = testRedirect, larksyncwire.ApprovalReady
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := w.svc.authorize(t.Context(), larksyncwire.PrimaryBot, testRedirect, ""); err != nil {
				t.Fatal(err)
			}
			w.ua.mu.Lock()
			asked := w.ua.authorized[len(w.ua.authorized)-1].Scopes
			w.ua.mu.Unlock()
			if !slices.Contains(asked, sc) {
				t.Fatalf("sync re-authorization asks %v and drops granted %s", asked, sc)
			}
		})
	}
}
