package approvaldurable

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/outboundvoice"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/botcard"
	"github.com/nwverse/persona/server/internal/i18n"
)

// Composite one-shot bot-group follow-up grants (#34788): when the owner manually
// chooses a decision option carrying a previewed exact group message, the manager
// mints one short-lived, single-use authorization for that exact send. The book is
// the only place that consumes the grant: Candidates copies under the lock and
// ConsumeCandidate rechecks the parameter binding and expiry under the same lock
// before deleting, so concurrent or repeated sends can never reuse one grant.
//
// The todo/session scope and the owner-decision gates stay in the root, which knows
// the task and the accepted answer; this package owns the parameter binding, TTL,
// capacity and the atomic single-consume state machine.

const (
	CompositeOneShotTTL       = 30 * time.Minute
	CompositeOneShotMaxGrants = 256
)

// compositeBotMessage declares an exact downstream CLI bot group message previewed
// on a decision option and pre-approved as a single-use, short-TTL one-shot grant
// only when the owner manually chooses that option.
// P0 invariant: strictly channel="larkcli", identity="bot", exact oc_ group target.
type compositeBotMessage struct {
	Channel           string   `json:"channel"`
	Identity          string   `json:"identity"`
	Target            string   `json:"target"`
	Text              string   `json:"text"`
	PlainTextMentions []string `json:"plain_text_mentions,omitempty"`
}

// CompositeBotMessage names the previewed message for the root's acceptAsk shape.
type CompositeBotMessage = compositeBotMessage

func NormalizeCompositeMessageText(s string) string {
	return outboundvoice.NormalizeCompositeMessageText(s)
}

func ValidateCompositeBotMessage(m *CompositeBotMessage) (*CompositeBotMessage, error) {
	if m == nil {
		return nil, nil
	}
	target, wire, plainLabels, err := outboundvoice.ValidateCompositeBotMessageFields(m.Channel, m.Identity, m.Target, m.Text)
	if err != nil {
		return nil, err
	}
	return &CompositeBotMessage{Channel: "larkcli", Identity: "bot", Target: target, Text: wire, PlainTextMentions: plainLabels}, nil
}

func CloneCompositeBotMessages(in []*CompositeBotMessage) []*CompositeBotMessage {
	if len(in) == 0 {
		return nil
	}
	out := make([]*CompositeBotMessage, len(in))
	hasAny := false
	for i, m := range in {
		if m != nil {
			cp := *m
			cp.PlainTextMentions = slices.Clone(m.PlainTextMentions)
			out[i] = &cp
			hasAny = true
		}
	}
	if !hasAny {
		return nil
	}
	return out
}

func OptionFollowUpMessage(messages []*CompositeBotMessage, idx int) *CompositeBotMessage {
	if idx < 0 || idx >= len(messages) {
		return nil
	}
	return messages[idx]
}

func HasOptionFollowUps(messages []*CompositeBotMessage) bool {
	for _, m := range messages {
		if m != nil {
			return true
		}
	}
	return false
}

func FormatCompositeFollowUpPreview(l i18n.Lang, idx int, label string, m *CompositeBotMessage, targetDisplay string, markdown bool) string {
	if m == nil {
		return ""
	}
	var escape func(string) string
	if markdown {
		escape = botcard.EscapeMarkdown
	}
	return outboundvoice.FormatCompositeFollowUpPreview(l, idx, label, m.Channel, m.Identity, m.Target, m.Text, m.PlainTextMentions, targetDisplay, escape)
}

func FormatCompositeFollowUpCardNotice(l i18n.Lang, optionCount int, messages []*CompositeBotMessage, targetDisplay func(*CompositeBotMessage) string) string {
	if !HasOptionFollowUps(messages) {
		return ""
	}
	var targets []string
	for i := 0; i < optionCount; i++ {
		m := OptionFollowUpMessage(messages, i)
		if m == nil {
			continue
		}
		disp := m.Target
		if targetDisplay != nil {
			if resolved := targetDisplay(m); resolved != "" {
				disp = resolved
			}
		}
		if !slices.Contains(targets, disp) {
			targets = append(targets, disp)
		}
	}
	if len(targets) == 0 {
		return ""
	}
	return i18n.T(l, "assistant-reports.decision_follow_up_notice", i18n.Args{
		"targets": strings.Join(targets, ", "),
	})
}

func FormatCompositeFollowUpPlainLine(l i18n.Lang, m *CompositeBotMessage) string {
	if m == nil {
		return ""
	}
	return outboundvoice.FormatCompositeFollowUpPlainLine(l, m.Channel, m.Identity, m.Target, m.Text, m.PlainTextMentions)
}

// FormatCompositeFollowUpsSection renders every option-indexed preview. labelAt
// returns the visible label of option i; optionCount bounds the iteration exactly
// as the card's option list does.
func FormatCompositeFollowUpsSection(l i18n.Lang, optionCount int, labelAt func(int) string,
	messages []*CompositeBotMessage, targetDisplay func(*CompositeBotMessage) string, markdown bool) string {
	if !HasOptionFollowUps(messages) {
		return ""
	}
	var blocks []string
	for i := 0; i < optionCount; i++ {
		m := OptionFollowUpMessage(messages, i)
		if m == nil {
			continue
		}
		disp := m.Target
		if targetDisplay != nil {
			if resolved := targetDisplay(m); resolved != "" {
				disp = resolved
			}
		}
		label := ""
		if labelAt != nil {
			label = labelAt(i)
		}
		blocks = append(blocks, FormatCompositeFollowUpPreview(l, i, label, m, disp, markdown))
	}
	if len(blocks) == 0 {
		return ""
	}
	heading := i18n.T(l, "assistant-reports.decision_detail_follow_up_heading")
	if !markdown {
		heading = strings.Trim(heading, "*")
	}
	return heading + "\n" + strings.Join(blocks, "\n\n")
}

// oneShotGrant is a single-use, short-TTL, exact-parameter authorization issued
// when the human owner manually selects a decision option carrying a previewed
// larkcli bot group follow_up_message.
type oneShotGrant struct {
	ID                string
	TodoID            string
	DecisionID        string
	AskedAt           time.Time
	HubMachine        string
	OriginSession     string
	SupervisorSession string
	Channel           string
	Identity          string
	Target            string
	NormalizedText    string
	IssuedAt          time.Time
	ExpiresAt         time.Time
}

// CompositeOneShotGrant names the grant at the root's scope checks and tests.
type CompositeOneShotGrant = oneShotGrant

type oneShotBook struct {
	mu     sync.Mutex
	grants map[string]*oneShotGrant
	clock  func() time.Time // nil: time.Now().UTC(); tests override for TTL expiry
}

// CompositeOneShotBook is the Service-owned grant book. Its zero value is ready.
type CompositeOneShotBook = oneShotBook

// Now is the book's UTC clock.
func (b *oneShotBook) Now() time.Time {
	b.mu.Lock()
	clock := b.clock
	b.mu.Unlock()
	if clock != nil {
		return clock().UTC()
	}
	return time.Now().UTC()
}

// SetClock overrides the clock in tests. A nil clock restores wall time.
func (b *oneShotBook) SetClock(now func() time.Time) {
	b.mu.Lock()
	b.clock = now
	b.mu.Unlock()
}

// SeedGrant installs a grant under its ID for an integration test's fixed scenario.
// Production issuance goes through Issue; this keeps root white-box fixtures from
// reaching into the map.
func (b *oneShotBook) SeedGrant(g CompositeOneShotGrant) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.grants == nil {
		b.grants = map[string]*oneShotGrant{}
	}
	cp := g
	b.grants[g.ID] = &cp
}

// Issue stores a newly minted grant, replacing any unused grant for the same task
// and evicting the earliest-expiring entries at capacity. It returns the stored
// value copy.
func (b *oneShotBook) Issue(g CompositeOneShotGrant, now time.Time) CompositeOneShotGrant {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.grants == nil {
		b.grants = map[string]*oneShotGrant{}
	}
	b.pruneLocked(now)
	for id, old := range b.grants {
		if old.TodoID == g.TodoID {
			delete(b.grants, id)
		}
	}
	for len(b.grants) >= CompositeOneShotMaxGrants {
		var oldestID string
		var oldestExp time.Time
		for id, cur := range b.grants {
			if oldestExp.IsZero() || cur.ExpiresAt.Before(oldestExp) {
				oldestID, oldestExp = id, cur.ExpiresAt
			}
		}
		if oldestID == "" {
			break
		}
		delete(b.grants, oldestID)
	}
	cp := g
	b.grants[g.ID] = &cp
	return cp
}

func (b *oneShotBook) pruneLocked(now time.Time) {
	for id, g := range b.grants {
		if g == nil || !now.Before(g.ExpiresAt) {
			delete(b.grants, id)
		}
	}
}

// RevokeTodo drops every unused grant bound to todoID.
func (b *oneShotBook) RevokeTodo(todoID string) {
	if todoID == "" {
		return
	}
	b.mu.Lock()
	for id, g := range b.grants {
		if g == nil || g.TodoID == todoID {
			delete(b.grants, id)
		}
	}
	b.mu.Unlock()
}

func OneShotParamMatches(channel, identity, target, normText string, g *CompositeOneShotGrant) bool {
	if g == nil || channel != "larkcli" || identity != "bot" || !outboundvoice.ValidMessageChat(target) || normText == "" {
		return false
	}
	return g.Channel == "larkcli" &&
		g.Identity == "bot" &&
		outboundvoice.ValidMessageChat(g.Target) &&
		g.Target == target &&
		g.NormalizedText == normText
}

// Candidates returns unexpired grants matching the exact send parameters, oldest
// first. The returned values are copies; consuming one is a separate atomic step.
func (b *oneShotBook) Candidates(now time.Time, channel, identity, target, normText string) []CompositeOneShotGrant {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneLocked(now)
	var out []CompositeOneShotGrant
	for _, g := range b.grants {
		if !OneShotParamMatches(channel, identity, target, normText, g) {
			continue
		}
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b CompositeOneShotGrant) int {
		if a.IssuedAt.Before(b.IssuedAt) {
			return -1
		}
		if a.IssuedAt.After(b.IssuedAt) {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// ConsumeCandidate atomically rechecks the candidate's expiry and exact parameter
// binding, then deletes it. A false result means another sender consumed it, it
// expired, or its binding changed; the caller must not send.
func (b *oneShotBook) ConsumeCandidate(candidateID string, now time.Time, channel, identity, target, normText string) (CompositeOneShotGrant, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	g, exists := b.grants[candidateID]
	if !exists || g == nil || !now.Before(g.ExpiresAt) || !OneShotParamMatches(channel, identity, target, normText, g) {
		if exists && (g == nil || !now.Before(g.ExpiresAt)) {
			delete(b.grants, candidateID)
		}
		return CompositeOneShotGrant{}, false
	}
	cp := *g
	delete(b.grants, candidateID)
	return cp, true
}

// TodoScope answers whether the task behind todoID is still active and whether
// session may spend its grant for the current active todo. The root supplies
// it from its to-do book; one call performs one consistent task snapshot.
type TodoScope func(todoID string, g *CompositeOneShotGrant) (active, inScope bool)

// MatchScoped walks the exact-parameter candidates, skips or revokes tasks that
// are no longer active and applies the root's session/todo scope. With consume
// it atomically rechecks and deletes the winning grant, then rechecks that the
// task is still active before returning it. A false result never authorizes a send.
func (b *oneShotBook) MatchScoped(now time.Time, machine, session, channel, identity, target, normText, activeTodo string,
	scope TodoScope, revokeTodo func(string), consume bool) (CompositeOneShotGrant, bool) {
	for _, cand := range b.Candidates(now, channel, identity, target, normText) {
		active, inScope := scope(cand.TodoID, &cand)
		if !active {
			revokeTodo(cand.TodoID)
			continue
		}
		if !inScope {
			continue
		}
		if !consume {
			return cand, true
		}
		cp, ok := b.ConsumeCandidate(cand.ID, now, channel, identity, target, normText)
		if !ok {
			continue
		}
		if activeNow, _ := scope(cp.TodoID, &cp); !activeNow {
			revokeTodo(cp.TodoID)
			return CompositeOneShotGrant{}, false
		}
		return cp, true
	}
	return CompositeOneShotGrant{}, false
}

// OneShotSuppressed marks non-card / non-human decision settlement paths (such as
// AI task_decided, batch confirm, briefing buttons or chat-text matching) that can
// never mint a composite one-shot outbound send grant.
type noCompositeOneShotKey struct{}

func WithoutCompositeOneShot(ctx context.Context) context.Context {
	return context.WithValue(ctx, noCompositeOneShotKey{}, true)
}

func CompositeOneShotSuppressed(ctx context.Context) bool {
	suppressed, _ := ctx.Value(noCompositeOneShotKey{}).(bool)
	return suppressed
}

// CompositeBotOption selects the option whose dispatch target is target.
func CompositeBotOption(options []assistantwire.InboxOutboundOption, target string) (*assistantwire.InboxOutboundOption, bool) {
	return outboundvoice.CompositeBotOption(options, target)
}
