package managerhost

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/conversationhistory"
	"github.com/nwverse/persona/server/internal/devices"
	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/wireids"
)

const (
	usagePersonaSessionWindow = 60 * 24 * time.Hour
	usageLaunchMinuteSlack    = 2 * time.Minute
)

type agentStartTimeKey struct{}

// WithAgentStartTime records the pre-launch timestamp on ctx so linking the
// newly started session uses the launch moment as LinkedAt, preventing a
// cross-minute start (for example :55 start, :02 link) from dropping its first
// minute of usage attribution.
func WithAgentStartTime(ctx context.Context, at time.Time) context.Context {
	if at.IsZero() {
		return ctx
	}
	return context.WithValue(ctx, agentStartTimeKey{}, at.UTC())
}

// EffectiveLinkTime returns the pre-launch timestamp carried on ctx when it is
// non-zero, no later than now and within the launch slack; otherwise it returns now.
func EffectiveLinkTime(ctx context.Context, now time.Time) time.Time {
	if ctx != nil {
		if at, ok := ctx.Value(agentStartTimeKey{}).(time.Time); ok && !at.IsZero() && !at.After(now) && now.Sub(at) <= usageLaunchMinuteSlack {
			return at.UTC()
		}
	}
	return now
}

// UsageMembership joins a batch of local session counts to the manager's
// directions. Neither a launcher, a directory nor a session ID alone proves
// ownership. Only registered directions, including ended ones, can own usage.
type UsageMembership struct {
	known           map[string]bool
	leaders         map[[2]string]wireids.ConversationID
	filed           map[[2]string]string
	links           []usageLink
	personaSessions map[[2]string]time.Time
}

type usageLink struct {
	machine, session, direction, legacy string
	from, until                         time.Time
}

func NewUsageMembership(main string, special map[[2]string]bool, known map[string]bool) *UsageMembership {
	m := &UsageMembership{known: known, leaders: map[[2]string]wireids.ConversationID{}, filed: map[[2]string]string{}}
	for key := range special {
		switch {
		case key[1] == main && main != "":
			m.leaders[key] = devicewire.UsageMain
		case known[key[1]]:
			m.leaders[key] = wireids.ConversationID(key[1])
		}
	}
	return m
}

// NewUsageMembershipWithStore constructs a UsageMembership and, when store
// exposes PersonaStartedSessions, loads the recent Persona-started sessions so
// unassigned usage distinguishes platform-started sessions (unknown) from
// standalone terminal sessions (manual).
func NewUsageMembershipWithStore(ctx context.Context, store any, main string, special map[[2]string]bool, known map[string]bool, scope map[string][]string, aliases func(string) []string) (*UsageMembership, error) {
	m := NewUsageMembership(main, special, known)
	if reader, ok := store.(interface {
		PersonaStartedSessions(context.Context, time.Time, []string, []string) (map[[2]string]time.Time, error)
	}); ok {
		machines, ids := map[string]bool{"server": true}, map[string]bool{}
		for machine, sessions := range scope {
			machines[machine] = true
			for _, session := range sessions {
				ids[session] = true
			}
		}
		for _, machine := range slices.Sorted(maps.Keys(machines)) {
			for _, alias := range aliases(machine) {
				machines[alias] = true
			}
		}
		sessions, err := reader.PersonaStartedSessions(ctx, time.Now().UTC().Add(-usagePersonaSessionWindow),
			slices.Sorted(maps.Keys(machines)), slices.Sorted(maps.Keys(ids)))
		if err != nil {
			return nil, err
		}
		m.SetPersonaSessions(sessions)
	}
	return m, nil
}

// SetPersonaSessions records the authoritative set of sessions started by
// Persona (mapped to their known started_at timestamp, or zero when unknown).
// Setting a non-nil map enables manual vs unknown separation on unassigned
// sessions.
func (m *UsageMembership) SetPersonaSessions(sessions map[[2]string]time.Time) {
	if sessions == nil {
		m.personaSessions = nil
		return
	}
	cp := make(map[[2]string]time.Time, len(sessions))
	for k, v := range sessions {
		cp[k] = v
	}
	m.personaSessions = cp
}

// File ignores tombstones retained only for undo.
func (m *UsageMembership) File(key [2]string, direction string, live bool) {
	if live {
		m.filed[key] = direction
	}
}

// Link includes released assignments so replaying an old minute still
// finds the worker's then-current task. Only legacy tasks need inference.
func (m *UsageMembership) Link(machine, session, task, direction string, stored bool, from time.Time, ends ...*time.Time) {
	if machine == "" || session == "" || direction == "" && (stored || task == "") {
		return
	}
	link := usageLink{machine: machine, session: session, direction: direction, legacy: task, from: from}
	for _, end := range ends {
		if end != nil && (link.until.IsZero() || end.Before(link.until)) {
			link.until = *end
		}
	}
	m.links = append(m.links, link)
}

// Lookup is for one serial batch writer. Canonicalize outside the task
// lock, resolve each logical root once and build the legacy task projection
// only when this batch actually contains one of its workers.
func (m *UsageMembership) Lookup(canonical func(string) string, root conversationhistory.LogicalLookup, legacy func(map[string]string) map[string]string) devices.UsageOwnerLookup {
	machines := map[string]string{}
	keyOf := func(machine, session string) [2]string {
		if _, ok := machines[machine]; !ok {
			machines[machine] = canonical(machine)
		}
		return [2]string{machines[machine], session}
	}
	links := map[[2]string][]usageLink{}
	for _, link := range m.links {
		key := keyOf(link.machine, link.session)
		links[key] = append(links[key], link)
	}
	m.links = nil
	earliestLink := map[[2]string]time.Time{}
	for key, list := range links {
		for _, link := range list {
			if link.from.IsZero() {
				continue
			}
			if prev, ok := earliestLink[key]; !ok || link.from.Before(prev) {
				earliestLink[key] = link.from
			}
		}
	}
	hasPersona := m.personaSessions != nil
	var persona map[[2]string]time.Time
	if hasPersona {
		persona = make(map[[2]string]time.Time, len(m.personaSessions))
		for rawKey, startedAt := range m.personaSessions {
			ck := keyOf(rawKey[0], rawKey[1])
			if prev, ok := persona[ck]; !ok || (!startedAt.IsZero() && (prev.IsZero() || startedAt.Before(prev))) {
				persona[ck] = startedAt
			}
		}
	}
	effective := sync.OnceValue(func() map[string]string {
		directions := make(map[string]string, len(m.known))
		for id := range m.known {
			directions[id] = id
		}
		return legacy(directions)
	})
	roots := map[[2]string][2]string{}
	hasRoot := map[[2]string]bool{}
	unassignedUnknown := devicewire.UsageOwner{DirectionID: devicewire.UsageUnassigned, Role: devicewire.UsageUnknown}
	unassignedManual := devicewire.UsageOwner{DirectionID: devicewire.UsageUnassigned, Role: devicewire.UsageManual}
	unassigned := func(isPersona bool) devicewire.UsageOwner {
		if !hasPersona {
			return devicewire.UsageOwner{}
		}
		if isPersona {
			return unassignedUnknown
		}
		return unassignedManual
	}
	return func(machine, session string, minute int64) devicewire.UsageOwner {
		physical := [2]string{machine, session}
		physicalKey := keyOf(machine, session)
		key, seen := roots[physical]
		if !seen {
			c, err := root(machine, session)
			if err != nil || c != nil && c.Deleted {
				return unassigned(true)
			}
			if c != nil {
				machine, session = c.MachineID, c.SessionID
				hasRoot[physical] = true
			}
			key = keyOf(machine, session)
			roots[physical] = key
		}
		if id := m.leaders[key]; id != "" {
			return devicewire.UsageOwner{DirectionID: id, Role: devicewire.UsageLeader}
		}
		startedAt, physPersona := persona[physicalKey]
		rootStartedAt, rootPersona := persona[key]
		if startedAt.IsZero() || (!rootStartedAt.IsZero() && rootStartedAt.Before(startedAt)) {
			startedAt = rootStartedAt
		}
		isPersona := physPersona || rootPersona || hasRoot[physical]
		// Task placement precedes filing. A minute straddling two different
		// assignments cannot be split honestly.
		start := time.Unix(minute, 0)
		firstFrom := earliestLink[key]
		var owner string
		for _, link := range links[key] {
			linkFrom := link.from
			if !startedAt.IsZero() && !linkFrom.IsZero() && linkFrom.Equal(firstFrom) &&
				!linkFrom.Before(startedAt) && linkFrom.Sub(startedAt) <= usageLaunchMinuteSlack {
				linkFrom = startedAt
			}
			if !linkFrom.Before(start.Add(time.Minute)) || !link.until.IsZero() && !link.until.After(start) {
				continue
			}
			id := link.direction
			if id == "" {
				id = effective()[link.legacy]
			}
			if id == "" {
				continue
			}
			if owner != "" && owner != id {
				return unassigned(true)
			}
			owner = id
		}
		if owner == "" {
			owner = m.filed[key]
		}
		if !m.known[owner] {
			return unassigned(isPersona)
		}
		return devicewire.UsageOwner{DirectionID: wireids.ConversationID(owner), Role: devicewire.UsageWorker}
	}
}

// DeferredUsageOwners reads the service slot when invoked, not while the manager
// is being assembled. Calls before initialization return an error so ingestion
// preserves its last confirmed attribution checkpoint until the service is ready.
func DeferredUsageOwners[T any](service **T, lookup func(*T, context.Context, map[string][]string) (devices.UsageOwnerLookup, error)) func(context.Context, map[string][]string) (devices.UsageOwnerLookup, error) {
	return func(ctx context.Context, sessions map[string][]string) (devices.UsageOwnerLookup, error) {
		if service == nil || *service == nil {
			return nil, errors.New("usage owner service is not initialized")
		}
		return lookup(*service, ctx, sessions)
	}
}
