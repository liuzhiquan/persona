package larksync

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/larksyncwire"
)

// The owner's identity for a meeting (docs/extensions/bots.md "When Feishu refuses the bot's audio"): Feishu refuses
// some meetings' live audio to the bot's app identity (121005) and opens it to a person who may see the meeting. The
// meeting bot then asks as the owner, with the owner's user access token for the primary bot's app.
//
// That token is the primary bot's binding for the owner's account: the same grant the daily sync reads with, kept
// sealed in bots.feishu.sync.bindings and refreshed by accessToken under the binding's one refresh lock, so the meeting
// and the sync never refresh one grant twice (the platform rotates the refresh token; two holders of one grant knock
// each other out). The hub never reads or copies lark-cli's grant: lark-cli's authorization is a grant of its own.
//
// When there is no such grant, or it lacks the meeting's scope, or its refresh token was refused, the owner authorizes
// with one tap: AskOwner starts a device authorization (no redirect URL, no Persona sign-in in Feishu's browser) for
// the meeting's scope, plus offline_access, the scopes the owner's own binding already has, and those needed by
// another pending ask. It polls in the background while a meeting waits for it. A binding it makes is not synced
// daily until the owner turns that on.
//
// The same grant reads the owner's Feishu calendar for the meetings they may send the bot to (the meeting bot's
// calendar scope, meeting_join.go there): OwnerToken takes one scope and AskOwner takes alternative sets of scopes.
// An authorization under way is shared only by callers for whom it asks for a complete set.
//
// The authorization is kept as a pending binding (ownerAskKey: the device code and its page sealed, whose it is, the
// scopes it asks for, when it runs out), so a hub restarted while it runs polls the same one again for the meetings it
// recovers (AwaitOwner), and the page on a card already sent still completes it. Each waiting meeting holds its place for as long as its
// context lives; when the last one ends the polling stops (the pending binding stays until it runs out, and the
// remind sweep drops it then).

// MeetingScope is the user scope the realtime meeting endpoint needs when it is asked as the owner.
const MeetingScope = "vc:meeting.bot.realtime:write"

// CalendarScope is the fallback user scope meetings ask for to read the owner's calendar; CalendarScopes lists every
// scope of a grant that reads it, kept when sync is authorized again.
const CalendarScope = "calendar:calendar:readonly"

var CalendarScopes = []string{CalendarScope, "calendar:calendar:read", "calendar:calendar.event:read", "calendar:calendar"}

// scopeOffline is the scope that brings a refresh token.
const scopeOffline = "offline_access"

// ownerAskKey is the pending binding of the meetings' device authorization of the owner.
const ownerAskKey = larksyncwire.PrimaryBot + "~meeting"

const (
	// ownerPollMin is the least wait between two polls of the owner's device authorization.
	ownerPollMin = 5 * time.Second
	// ownerShareMin is how long an authorization under way must still run for a fresh device ask to share its page;
	// one closer to its end is replaced by a new one.
	ownerShareMin = 2 * time.Minute
)

// ownerAsk is the owner's device authorization this hub polls: its page, whose it is, the scopes it asks for, when it
// runs out, the meetings waiting for it (by a number of their own), and how to stop polling it.
type ownerAsk struct {
	link, owner      string
	scopes           []string
	started, expires time.Time
	waiters          map[int]ownerWaiter
	stop             context.CancelFunc
}

// ownerWaiter is one caller waiting for an authorization: what to call once it is in, and its life (moved with it onto
// a newer authorization that covers it).
type ownerWaiter struct {
	done func()
	ctx  context.Context
}

// OwnerToken is the owner's user access token for the primary bot's app when the owner's grant there holds scope:
// refreshed first when it ends soon or is refused (the token a call saw refused), silently. ok is false, err nil, when
// there is no such grant to use (never given, given without scope, or its refresh token refused or run out): the
// caller may ask the owner (AskOwner). err is a failure worth trying again later (the network, the database).
func (s *Service) OwnerToken(ctx context.Context, ownerOpenID, scope, refused string) (token string, ok bool, err error) {
	if !s.available() || strings.TrimSpace(ownerOpenID) == "" {
		return "", false, nil
	}
	st, err := s.load(ctx)
	if err != nil {
		return "", false, err
	}
	b := st.ownerBinding(ownerOpenID)
	if b == nil || !b.authorized() || b.Health == larksyncwire.HealthNeedsReauth || !slices.Contains(b.GrantedScopes, scope) {
		return "", false, nil
	}
	tok, err := s.accessToken(ctx, b.Key, refused)
	if err != nil {
		if errorKindOf(err) == larksyncwire.ErrKindInvalidGrant {
			return "", false, nil
		}
		return "", false, err
	}
	return tok, true, nil
}

// ownerBinding is the primary bot's binding for the account whose open id is ownerOpenID, nil when there is none.
func (st *syncState) ownerBinding(ownerOpenID string) *syncBinding {
	return findPtr(st.bindings, func(b *syncBinding) bool {
		a := st.account(b.AccountID)
		return b.BotID == larksyncwire.PrimaryBot && !b.pending() && a != nil && a.OpenID == ownerOpenID
	})
}

// AskOwner starts the owner's authorization of the primary bot's app for one of the scope sets, or joins the one
// under way when it asks for a complete set, and gives the page that completes it with one tap. The first set is
// the fallback. done is called once the grant is in (on its own goroutine) while ctx, the waiting meeting's life,
// has not ended; when ctx ends the meeting stops waiting. It fails when the device flow is not offered.
func (s *Service) AskOwner(ctx context.Context, ownerOpenID string, sets [][]string, done func()) (string, error) {
	if !s.available() || s.getUserAuth() == nil || strings.TrimSpace(ownerOpenID) == "" || len(sets) == 0 {
		return "", errUnavailable
	}
	s.ownerBegin.Lock()
	defer s.ownerBegin.Unlock()
	if len(sets) == 1 {
		if link, ok := s.joinOwnerAsk(ctx, ownerOpenID, sets, done, ownerShareMin); ok {
			return link, nil
		}
	}
	st, err := s.load(ctx)
	if err != nil {
		return "", err
	}
	app, err := s.app(ctx, &st, larksyncwire.PrimaryBot)
	if err != nil {
		return "", err
	}
	if app.Tokens != nil {
		return "", errTokensFromExtension
	}
	p := st.binding(ownerAskKey)
	grant := s.planOwnerGrant(ctx, &st, app, ownerOpenID, sets, p)
	if len(sets) > 1 && !grant.replaceCoarse && p.matchesOwnerAsk(ownerOpenID, sets, s.clock().Add(ownerShareMin)) {
		if link, ok := s.joinOwnerAsk(ctx, ownerOpenID, sets, done, ownerShareMin); ok {
			return link, nil
		}
	}
	// Only what is needed: the caller's scope set and a refresh token, plus what the owner's own grant on this app
	// already holds, so authorizing again never narrows what the daily sync reads with (another account's scopes are
	// not the owner's to ask for), and the scopes an authorization of the owner still under way needs (the calendar's
	// while a meeting's runs, say), so the replacement can serve both callers.
	scopes, _ := grant.ownerGrantScopes(sets, false)
	callCtx, cancel := context.WithTimeout(ctx, settingsReadTimeout*3)
	ch, err := s.getUserAuth().DeviceBegin(callCtx, app, scopes)
	cancel()
	if err != nil {
		return "", err
	}
	now := s.clock()
	expires := deviceExpiry(ch.ExpiresIn, authFor)
	interval := max(ch.Interval, registerInterval)
	sealedCode, err := s.seal(ch.DeviceCode)
	if err != nil {
		return "", err
	}
	sealedLink, err := s.seal(ch.URL)
	if err != nil {
		return "", err
	}
	if err := s.putPending(ctx, syncBinding{Key: ownerAskKey, BotID: larksyncwire.PrimaryBot, AuthMode: modeDevice,
		AuthStartedAt: now, AuthDeviceEnc: sealedCode, AuthLinkEnc: sealedLink, AuthOwner: ownerOpenID,
		AuthInterval: interval, AuthExpiresAt: now.Add(expires), AuthScopes: scopes}); err != nil {
		return "", err
	}
	s.host.Audit(ctx, auditAuthorize, map[string]any{"bot_id": larksyncwire.PrimaryBot, "mode": modeDevice, "purpose": "meeting"})
	// This one is the one new meetings share from now on. An older one that needs a scope this one does not cover
	// is left to run out on its own (a card may still show its page).
	s.ownerMu.Lock()
	a := &ownerAsk{link: ch.URL, owner: ownerOpenID, scopes: scopes, started: now, expires: now.Add(expires), waiters: map[int]ownerWaiter{}}
	id := s.addOwnerWaiterLocked(ctx, a, done) // before the poller starts: it never finds the ask without its first meeting
	// An older authorization of the owner that this one covers is replaced by it: its callers wait for this one, its
	// polling stops, and only this one is kept (the pending binding was just overwritten). The new page asks for all
	// the older one's scopes, except an ungranted coarse calendar scope replaced by the fine pair. So no grant the
	// older page gives later overwrites this one's wider scopes, and a caller of the older one is told once this one is in.
	moved := map[int]ownerWaiter{}
	if old := s.ownerAsk; old != nil && old != a && old.owner == ownerOpenID && coversScopes(a.scopes, grant.keepPendingScopes(old.scopes)) {
		for wid, w := range old.waiters {
			a.waiters[wid] = w
			moved[wid] = w
		}
		old.waiters = map[int]ownerWaiter{}
		if old.stop != nil {
			old.stop()
		}
	}
	s.startOwnerPollLocked(a, app, ch.DeviceCode, time.Duration(interval)*time.Second)
	s.ownerMu.Unlock()
	s.watchOwnerWaiter(ctx, a, id)
	for wid, w := range moved {
		s.watchOwnerWaiter(w.ctx, a, wid)
	}
	return a.link, nil
}

// coversScopes reports whether have holds every scope of want.
func coversScopes(have, want []string) bool {
	return !slices.ContainsFunc(want, func(sc string) bool { return !slices.Contains(have, sc) })
}

// Prefer a complete owner grant before consulting the app. Sets run from coarse to fine.
func chooseOwnerScopeSet(sets [][]string, granted []string, browser bool, openedScopes func() ([]string, error)) []string {
	fallback := sets[0]
	if len(sets) == 1 {
		return fallback
	}
	for _, set := range sets {
		if coversScopes(granted, set) {
			return set
		}
	}
	opened, err := openedScopes()
	if err != nil {
		return fallback
	}
	available := slices.Concat(granted, opened)
	for _, set := range sets {
		if slices.ContainsFunc(set, func(sc string) bool { return slices.Contains(granted, sc) }) &&
			coversScopes(available, set) {
			return set
		}
	}
	for _, set := range slices.Backward(sets) {
		if coversScopes(opened, set) {
			return set
		}
	}
	if browser {
		return sets[len(sets)-1] // ConfigureRedirect can request missing user scopes and publish them.
	}
	return fallback
}

// OwnerAskLink is the page of an authorization of the owner that asks for one of the scope sets and is still open
// (one this hub polls, or one a restart left kept), up to the moment it runs out; ok is false when there is none.
// It only reads: the meeting picker shows "waiting for you to allow it" with this page, so reloading it never starts
// another authorization (AskOwner replaces one with ownerShareMin or less left, and stops polling the page the owner
// may be on).
func (s *Service) OwnerAskLink(ctx context.Context, ownerOpenID string, sets [][]string) (link string, ok bool) {
	if !s.available() || strings.TrimSpace(ownerOpenID) == "" {
		return "", false
	}
	now := s.clock()
	s.ownerMu.Lock()
	if a := s.ownerAsk; a != nil && a.owner == ownerOpenID && coversScopeSet(a.scopes, sets) && now.Before(a.expires) {
		link := a.link
		s.ownerMu.Unlock()
		return link, true
	}
	s.ownerMu.Unlock()
	st, err := s.load(ctx)
	if err != nil {
		return "", false
	}
	for _, key := range []string{ownerAskKey, pendingKey(larksyncwire.PrimaryBot)} {
		if p := st.binding(key); p.matchesOwnerAsk(ownerOpenID, sets, now) {
			if link, err := s.open(p.AuthLinkEnc); err == nil && link != "" {
				return link, true
			}
		}
	}
	return "", false
}

func (s *Service) primaryApp(ctx context.Context) (larksyncwire.App, bool) {
	if !s.available() {
		return larksyncwire.App{}, false
	}
	st, err := s.load(ctx)
	if err != nil {
		return larksyncwire.App{}, false
	}
	app, err := s.app(ctx, &st, larksyncwire.PrimaryBot)
	return app, err == nil
}

// CanAskOwner reports whether AskOwner can start an authorization of the owner here (app holds its own secret).
func (s *Service) CanAskOwner(ctx context.Context) bool {
	app, ok := s.primaryApp(ctx)
	return ok && app.Tokens == nil
}

// CanAskOwnerInBrowser reports whether the owner can grant scope through browser OAuth (/lark-oauth), used when an
// extension supplies the primary bot's tokens and the device flow cannot run.
func (s *Service) CanAskOwnerInBrowser(ctx context.Context) bool {
	app, ok := s.primaryApp(ctx)
	return ok && app.Tokens != nil
}

type ownerGrantPlan struct {
	granted, pending []string
	opened           func() ([]string, error)
	replaceCoarse    bool
}

func (s *Service) planOwnerGrant(ctx context.Context, st *syncState, app larksyncwire.App, ownerOpenID string, sets [][]string, asks ...*syncBinding) ownerGrantPlan {
	plan := ownerGrantPlan{opened: sync.OnceValues(func() ([]string, error) {
		return s.getUserAuth().GrantedUserScopes(ctx, app)
	})}
	if b := st.ownerBinding(ownerOpenID); b != nil && b.authorized() {
		plan.granted = b.GrantedScopes
	}
	s.ownerMu.Lock()
	if a := s.ownerAsk; a != nil && a.owner == ownerOpenID {
		plan.pending = slices.Clone(a.scopes)
	}
	s.ownerMu.Unlock()
	if len(sets) == 1 {
		return plan
	}
	// Calendar asks also preserve pending scopes across a restart.
	now := s.clock()
	for _, p := range asks {
		if p != nil && p.AuthOwner == ownerOpenID && now.Before(p.AuthExpiresAt) {
			plan.pending = appendUnique(plan.pending, askedScopes(p))
		}
	}
	// A scope that is absent from the app's granted list can still belong to the owner's saved grant.
	if slices.Contains(plan.pending, CalendarScope) && !slices.Contains(plan.granted, CalendarScope) {
		opened, err := plan.opened()
		plan.replaceCoarse = err == nil && !slices.Contains(opened, CalendarScope) && coversScopes(opened, sets[1])
	}
	return plan
}

func (p ownerGrantPlan) keepPendingScopes(scopes []string) []string {
	if !p.replaceCoarse {
		return scopes
	}
	return slices.DeleteFunc(slices.Clone(scopes), func(scope string) bool {
		return scope == CalendarScope
	})
}

// ownerGrantScopes builds the minimal scope list for an owner's meeting or calendar grant: a scope set the caller can
// use, offline_access, the scopes the owner's own binding on the primary bot already holds (never another account's),
// and the scopes of an in-flight owner authorization. A replaced coarse scope the app refuses is omitted.
func (p ownerGrantPlan) ownerGrantScopes(sets [][]string, browser bool) ([]string, bool) {
	want := chooseOwnerScopeSet(sets, p.granted, browser, p.opened)
	scopes := appendUnique(appendUnique(slices.Clone(want), []string{scopeOffline}), p.granted)
	return appendUnique(scopes, p.keepPendingScopes(p.pending)), !coversScopes(p.granted, want)
}

// AskOwnerInBrowser joins or starts the primary bot's browser authorization for one of the scope sets, offline_access,
// and the scopes the owner's own grant already holds (without enabling daily sync or changing binding tier), and
// returns the URL to open; /lark-oauth completes it via callback.
// Concurrent taps are serialized so the second can reuse the first page.
func (s *Service) AskOwnerInBrowser(ctx context.Context, ownerOpenID, redirect string, sets [][]string) (string, error) {
	if !s.CanAskOwnerInBrowser(ctx) || strings.TrimSpace(ownerOpenID) == "" || len(sets) == 0 {
		return "", errUnavailable
	}
	s.ownerBegin.Lock()
	defer s.ownerBegin.Unlock()
	out, err := s.authorizeWith(ctx, larksyncwire.PrimaryBot, redirect, "", ownerOpenID, sets)
	if err != nil || out.URL == "" {
		return "", cmp.Or(err, errUnavailable)
	}
	return out.URL, nil
}

// AwaitOwner joins the owner's authorization for the meeting's scope under way without starting one: the meeting
// recovered after a restart, or a second session of a meeting that already asked, waits for the page it was sent.
// false when none is under way.
func (s *Service) AwaitOwner(ctx context.Context, ownerOpenID string, done func()) bool {
	if !s.available() || s.getUserAuth() == nil || strings.TrimSpace(ownerOpenID) == "" {
		return false
	}
	_, ok := s.joinOwnerAsk(ctx, ownerOpenID, [][]string{{MeetingScope}}, done, 0)
	return ok
}

// askedScopes are the scopes a kept authorization asks for: one an older hub kept names none, and asked for the
// meeting's scope only.
func askedScopes(p *syncBinding) []string {
	if len(p.AuthScopes) == 0 {
		return []string{MeetingScope}
	}
	return p.AuthScopes
}

func coversScopeSet(have []string, sets [][]string) bool {
	return slices.ContainsFunc(sets, func(want []string) bool { return coversScopes(have, want) })
}

func (p *syncBinding) matchesOwnerAsk(owner string, sets [][]string, after time.Time) bool {
	return p != nil && p.AuthOwner == owner && p.AuthLinkEnc != "" && after.Before(p.AuthExpiresAt) && coversScopeSet(askedScopes(p), sets)
}

// joinOwnerAsk adds done to the owner's authorization under way that asks for one of the scope sets with at least
// left to run: the one this hub polls, or the one a restart left kept (polled again from here). It gives its page.
func (s *Service) joinOwnerAsk(ctx context.Context, ownerOpenID string, sets [][]string, done func(), left time.Duration) (string, bool) {
	now := s.clock()
	s.ownerMu.Lock()
	if a := s.ownerAsk; a != nil && a.owner == ownerOpenID && coversScopeSet(a.scopes, sets) && now.Add(left).Before(a.expires) {
		// Joined under the lock that stopping the ask takes too: a meeting never waits on one that was stopped.
		id := s.addOwnerWaiterLocked(ctx, a, done)
		s.ownerMu.Unlock()
		if s.ownerJoined != nil {
			s.ownerJoined() // tests: whatever happens once the lock is let go
		}
		s.watchOwnerWaiter(ctx, a, id)
		return a.link, true
	}
	s.ownerMu.Unlock()

	st, err := s.load(ctx)
	if err != nil {
		return "", false
	}
	p := st.binding(ownerAskKey)
	if !p.matchesOwnerAsk(ownerOpenID, sets, now.Add(left)) {
		return "", false
	}
	code, err := s.open(p.AuthDeviceEnc)
	if err != nil || code == "" {
		return "", false
	}
	link, err := s.open(p.AuthLinkEnc)
	if err != nil || link == "" {
		return "", false
	}
	app, err := s.app(ctx, &st, larksyncwire.PrimaryBot)
	if err != nil {
		return "", false
	}
	s.ownerMu.Lock()
	a := s.ownerAsk
	if a == nil || a.owner != ownerOpenID || a.link != link {
		a = &ownerAsk{link: link, owner: ownerOpenID, scopes: slices.Clone(askedScopes(p)), started: p.AuthStartedAt, expires: p.AuthExpiresAt, waiters: map[int]ownerWaiter{}}
		id := s.addOwnerWaiterLocked(ctx, a, done)
		s.startOwnerPollLocked(a, app, code, time.Duration(max(p.AuthInterval, registerInterval))*time.Second)
		s.ownerMu.Unlock()
		s.host.Logf("lark sync: polling the owner's meeting authorization again")
		s.watchOwnerWaiter(ctx, a, id)
		return a.link, true
	}
	id := s.addOwnerWaiterLocked(ctx, a, done)
	s.ownerMu.Unlock()
	s.watchOwnerWaiter(ctx, a, id)
	return a.link, true
}

// startOwnerPollLocked makes a the authorization this hub polls and starts polling it (s.ownerMu held).
func (s *Service) startOwnerPollLocked(a *ownerAsk, app larksyncwire.App, deviceCode string, interval time.Duration) {
	base := cmp.Or(s.host.RunContext(), context.Background())
	pctx, stop := context.WithCancel(base)
	a.stop, s.ownerAsk = stop, a
	if s.ownerPoll > 0 {
		interval = s.ownerPoll // tests
	} else {
		interval = max(interval, ownerPollMin)
	}
	go s.pollOwner(pctx, a, app, deviceCode, interval)
}

// addOwnerWaiterLocked has done wait for a for as long as ctx lives and gives its place (s.ownerMu held, so a is not
// stopped meanwhile: stopping it takes the lock too). watchOwnerWaiter ends the wait with its meeting.
func (s *Service) addOwnerWaiterLocked(ctx context.Context, a *ownerAsk, done func()) int {
	if done == nil {
		done = func() {}
	}
	s.ownerSeq++
	a.waiters[s.ownerSeq] = ownerWaiter{done: done, ctx: ctx}
	return s.ownerSeq
}

// watchOwnerWaiter ends waiter id's wait for a once ctx ends; the last meeting to stop waiting stops the polling (the
// authorization stays kept until it runs out, for a restart's meetings or a later one).
func (s *Service) watchOwnerWaiter(ctx context.Context, a *ownerAsk, id int) {
	context.AfterFunc(ctx, func() {
		s.ownerMu.Lock()
		defer s.ownerMu.Unlock()
		if _, ok := a.waiters[id]; !ok {
			return // told already, the ask done
		}
		delete(a.waiters, id)
		if len(a.waiters) == 0 {
			a.stop()
			if s.ownerAsk == a {
				s.ownerAsk = nil
			}
		}
	})
}

// pollOwner polls the owner's device authorization a until it is done, refused or runs out, or ctx ends (no meeting
// waits for it any more, or the hub stops). Done binds the grant to the primary bot when it is the owner's (a new
// binding is not synced daily) and tells the meetings waiting.
func (s *Service) pollOwner(ctx context.Context, a *ownerAsk, app larksyncwire.App, deviceCode string, interval time.Duration) {
	// finish ends a for good: the kept authorization is dropped and the waiters are given back.
	finish := func() []func() {
		_, _ = s.change(context.WithoutCancel(ctx), func(st *syncState) error {
			st.bindings = slices.DeleteFunc(st.bindings, func(b syncBinding) bool {
				return b.Key == ownerAskKey && b.AuthStartedAt.Equal(a.started)
			})
			return nil
		})
		s.ownerMu.Lock()
		defer s.ownerMu.Unlock()
		if s.ownerAsk == a {
			s.ownerAsk = nil
		}
		a.stop()
		waiters := make([]func(), 0, len(a.waiters))
		for _, w := range a.waiters {
			waiters = append(waiters, w.done)
		}
		a.waiters = map[int]ownerWaiter{}
		return waiters
	}
	wait := interval
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if !s.clock().Before(a.expires) {
			finish()
			s.host.Logf("lark sync: the owner's meeting authorization ran out untapped")
			return
		}
		wait = interval
		res, err := s.getUserAuth().DevicePoll(ctx, app, deviceCode)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			// the network, or a rate limit: asked again on the next poll, after the wait a rate limit names
			var le *larksyncwire.Error
			if errors.As(err, &le) && le.RetryAfter > wait {
				wait = le.RetryAfter
			}
		case res.Status == larksyncwire.DevicePending:
		case res.Status == larksyncwire.DeviceSlowDown:
			interval += 5 * time.Second
			wait = interval
		case res.Status == larksyncwire.DeviceDone:
			if res.Token.OpenID != a.owner {
				// Someone else opened the page (it was forwarded): their grant is not the owner's, and is not kept.
				finish()
				s.host.Logf("lark sync: the meeting authorization was given by someone other than the owner; not kept")
				return
			}
			if ctx.Err() != nil {
				return // replaced while it was asked (a newer authorization that covers it keeps the grant)
			}
			if _, err := s.adoptAs(context.WithoutCancel(ctx), larksyncwire.PrimaryBot, "", "", app, res.Token, false); err != nil {
				finish()
				s.host.Logf("lark sync: keeping the owner's meeting authorization failed: %v", err)
				return
			}
			s.host.Logf("lark sync: the owner authorized meetings (scopes %d)", len(res.Token.Scopes))
			for _, w := range finish() {
				go w()
			}
			return
		default: // expired, denied or failed: the meeting goes on as the app
			finish()
			s.host.Logf("lark sync: the owner's meeting authorization ended: %s", res.Status)
			return
		}
		timer.Reset(wait)
	}
}
