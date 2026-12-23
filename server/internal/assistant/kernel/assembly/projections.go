package assembly

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/agentnaming"
	"github.com/nwverse/persona/server/internal/assistant/fleetlive"
	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistant/ports"
	"github.com/nwverse/persona/server/internal/assistant/readiness"
	"github.com/nwverse/persona/server/internal/assistant/suggestnext"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/domainkit/opt"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// FleetLivePorts are the root questions the fleet-live component asks. The exported alias names an unexported
// constructor record, keeping the composition API explicit without adding an exported-field record to the domain
// ratchet.
type FleetLivePorts = fleetLivePorts

type fleetLivePorts struct {
	Computers                 func() ports.Devices
	Cutoffs                   func() map[[2]string]time.Time
	DecoratedInto             func(machine string, buf []proto.Session, cutoffs map[[2]string]time.Time) []proto.Session
	FleetMachines             func() []fleetlive.Machine
	FleetOn                   func() bool
	ForgetCountsTold          func()
	HideAgentIntroducedUnread func(context.Context) bool
	Hub                       func() ports.Hub
	MachineName               func(id string) string
	MutedAs                   func(machineID, sessionID, space string) bool
	PruneRemovedFoldMachines  func()
	TellCounts                func(assistantwire.CountsView)
	TellTrays                 func(agents, quiet []fleetlive.Input, ixs []proto.Interaction)
	TodoCounts                func() opt.Option[assistantwire.TodoCounts]
	TurnStarts                func() func(key string) time.Time
	VisiblePendingCards       func(cutoffs map[[2]string]time.Time) ([]proto.Interaction, map[string]bool)
}

// NewFleetLive constructs the live-content component on the root's narrow fleet ports.
func NewFleetLive(base platform.Base, p FleetLivePorts) *fleetlive.Component {
	return fleetlive.New(fleetLiveHost{Base: base, fleetLivePorts: p})
}

type fleetLiveHost struct {
	platform.Base
	fleetLivePorts
}

func (h fleetLiveHost) Computers() ports.Devices { return h.fleetLivePorts.Computers() }

func (h fleetLiveHost) ReadRound() fleetlive.RoundReader {
	return &liveInventory{cutoffs: h.Cutoffs(), decoratedInto: h.DecoratedInto, visiblePendingCards: h.VisiblePendingCards}
}

func (h fleetLiveHost) FleetMachines() []fleetlive.Machine { return h.fleetLivePorts.FleetMachines() }
func (h fleetLiveHost) FleetOn() bool                      { return h.fleetLivePorts.FleetOn() }
func (h fleetLiveHost) ForgetCountsTold()                  { h.fleetLivePorts.ForgetCountsTold() }
func (h fleetLiveHost) HideAgentIntroducedUnread(ctx context.Context) bool {
	return h.fleetLivePorts.HideAgentIntroducedUnread(ctx)
}
func (h fleetLiveHost) Hub() ports.Hub               { return h.fleetLivePorts.Hub() }
func (h fleetLiveHost) MachineName(id string) string { return h.fleetLivePorts.MachineName(id) }
func (h fleetLiveHost) MutedAs(machine, session, space string) bool {
	return h.fleetLivePorts.MutedAs(machine, session, space)
}
func (h fleetLiveHost) PruneRemovedFoldMachines()             { h.fleetLivePorts.PruneRemovedFoldMachines() }
func (h fleetLiveHost) TellCounts(v assistantwire.CountsView) { h.fleetLivePorts.TellCounts(v) }
func (h fleetLiveHost) TellTrays(agents, quiet []fleetlive.Input, ixs []proto.Interaction) {
	h.fleetLivePorts.TellTrays(agents, quiet, ixs)
}
func (h fleetLiveHost) TodoCounts() opt.Option[assistantwire.TodoCounts] {
	return h.fleetLivePorts.TodoCounts()
}
func (h fleetLiveHost) TurnStarts() func(key string) time.Time { return h.fleetLivePorts.TurnStarts() }

type liveInventory struct {
	cutoffs             map[[2]string]time.Time
	decoratedInto       func(string, []proto.Session, map[[2]string]time.Time) []proto.Session
	visiblePendingCards func(map[[2]string]time.Time) ([]proto.Interaction, map[string]bool)
}

func (r *liveInventory) DecoratedInto(machine string, buf []proto.Session) []proto.Session {
	return r.decoratedInto(machine, buf, r.cutoffs)
}

func (r *liveInventory) VisiblePendingCards() ([]proto.Interaction, map[string]bool) {
	return r.visiblePendingCards(r.cutoffs)
}

// ReadinessPorts are the root questions the readiness component asks.
type ReadinessPorts = readinessPorts

type readinessPorts struct {
	HistoryTimeout          func() time.Duration
	LatestTurnError         func(proto.Session) (text, kind string)
	MainChat                func(context.Context) (machine, conversation string, replaced bool)
	MainLauncherNow         func(context.Context) string
	MainSession             func(context.Context, string, string) (proto.Session, bool)
	Models                  func() *models.Component
	NodeAnnounced           func(machine, capability string) bool
	PendingAssistantMachine func(context.Context) (assistantwire.Device, bool)
	SendModel               func(context.Context, string, string, map[string]any, i18n.Lang) error
	SessionTurnErrorCode    func(proto.Session) string
	TurnErrorCode           func(string) string
}

// NewReadiness constructs the main-conversation readiness component.
func NewReadiness(base platform.Base, routes platform.Routes, p ReadinessPorts) *readiness.Component {
	return readiness.New(readinessHost{Base: base, Routes: routes, readinessPorts: p})
}

type readinessHost struct {
	platform.Base
	platform.Routes
	readinessPorts
}

func (h readinessHost) HistoryTimeout() time.Duration { return h.readinessPorts.HistoryTimeout() }
func (h readinessHost) LatestTurnError(sess proto.Session) (string, string) {
	return h.readinessPorts.LatestTurnError(sess)
}
func (h readinessHost) MainChat(ctx context.Context) (string, string, bool) {
	return h.readinessPorts.MainChat(ctx)
}
func (h readinessHost) MainLauncherNow(ctx context.Context) string {
	return h.readinessPorts.MainLauncherNow(ctx)
}
func (h readinessHost) MainSession(ctx context.Context, machine, conversation string) (proto.Session, bool) {
	return h.readinessPorts.MainSession(ctx, machine, conversation)
}
func (h readinessHost) Models() *models.Component { return h.readinessPorts.Models() }
func (h readinessHost) NodeAnnounced(machine, capability string) bool {
	return h.readinessPorts.NodeAnnounced(machine, capability)
}
func (h readinessHost) PendingAssistantMachine(ctx context.Context) (assistantwire.Device, bool) {
	return h.readinessPorts.PendingAssistantMachine(ctx)
}
func (h readinessHost) SendModel(ctx context.Context, machine, sid string, p map[string]any, lang i18n.Lang) error {
	return h.readinessPorts.SendModel(ctx, machine, sid, p, lang)
}
func (h readinessHost) SessionTurnErrorCode(sess proto.Session) string {
	return h.readinessPorts.SessionTurnErrorCode(sess)
}
func (h readinessHost) TurnErrorCode(text string) string { return h.readinessPorts.TurnErrorCode(text) }

// AgentNamingPorts are the root questions the naming component asks.
type AgentNamingPorts = agentNamingPorts

type agentNamingPorts struct {
	ArchivedRow      func(context.Context, string, string) (proto.Session, bool, error)
	Ask              func(context.Context, proto.Interaction) (proto.Resolution, error)
	FindAgent        func(context.Context, string, string) (assistantwire.Device, proto.Session, error)
	FleetMachine     func(id string) (canonical string, isAssistant func(proto.Session) bool, found bool)
	FleetOn          func() bool
	InteractionPages func() agentnaming.InteractionPager
	IsMain           func(context.Context, string) bool
	Models           func() *models.Component
	NamingPrefs      func(context.Context) (agentnaming.Prefs, bool)
	PublishSessions  func(string)
	UseHerdrTabName  func(context.Context) bool
	UserSpoke        func(error) bool
}

// NewAgentNaming constructs the session-naming component on the root's narrow ports.
func NewAgentNaming(base platform.Base, routes platform.Routes, sessions platform.SessionLookup, p AgentNamingPorts) *agentnaming.Component {
	return agentnaming.New(agentNamingHost{Base: base, Routes: routes, SessionLookup: sessions, agentNamingPorts: p})
}

type agentNamingHost struct {
	platform.Base
	platform.Routes
	platform.SessionLookup
	agentNamingPorts
}

func (h agentNamingHost) ArchivedRow(ctx context.Context, machine, sid string) (proto.Session, bool, error) {
	return h.agentNamingPorts.ArchivedRow(ctx, machine, sid)
}
func (h agentNamingHost) Ask(ctx context.Context, ix proto.Interaction) (proto.Resolution, error) {
	return h.agentNamingPorts.Ask(ctx, ix)
}
func (h agentNamingHost) FindAgent(ctx context.Context, machine, id string) (assistantwire.Device, proto.Session, error) {
	return h.agentNamingPorts.FindAgent(ctx, machine, id)
}
func (h agentNamingHost) FleetMachine(id string) (string, func(proto.Session) bool, bool) {
	return h.agentNamingPorts.FleetMachine(id)
}
func (h agentNamingHost) FleetOn() bool { return h.agentNamingPorts.FleetOn() }
func (h agentNamingHost) InteractionPages() agentnaming.InteractionPager {
	return h.agentNamingPorts.InteractionPages()
}
func (h agentNamingHost) IsMain(ctx context.Context, id string) bool {
	return h.agentNamingPorts.IsMain(ctx, id)
}
func (h agentNamingHost) Models() *models.Component { return h.agentNamingPorts.Models() }
func (h agentNamingHost) NamingPrefs(ctx context.Context) (agentnaming.Prefs, bool) {
	return h.agentNamingPorts.NamingPrefs(ctx)
}
func (h agentNamingHost) PublishSessions(machine string) { h.agentNamingPorts.PublishSessions(machine) }
func (h agentNamingHost) UseHerdrTabName(ctx context.Context) bool {
	return h.agentNamingPorts.UseHerdrTabName(ctx)
}
func (h agentNamingHost) UserSpoke(err error) bool { return h.agentNamingPorts.UserSpoke(err) }

// SuggestNextPorts are the root questions the next-message suggestion component asks.
type SuggestNextPorts = suggestNextPorts

type suggestNextPorts struct {
	DeliveryCloseout  func(string) string
	FullItem          func(context.Context, string, string, string) (proto.Item, error)
	LastTurn          func([]proto.Item) []proto.Item
	Models            func() *models.Component
	NextSuggestionsOn func(context.Context) bool
	PublishSessions   func(string)
	SessionWatched    func(machine, sid string) bool
	TurnFailed        func(proto.Session) bool
}

// NewSuggestNext constructs the next-message suggestion component.
func NewSuggestNext(base platform.Base, p SuggestNextPorts) *suggestnext.Component {
	return suggestnext.New(suggestNextHost{Base: base, suggestNextPorts: p})
}

type suggestNextHost struct {
	platform.Base
	suggestNextPorts
}

func (h suggestNextHost) DeliveryCloseout(text string) string {
	return h.suggestNextPorts.DeliveryCloseout(text)
}
func (h suggestNextHost) FullItem(ctx context.Context, machine, sid, id string) (proto.Item, error) {
	return h.suggestNextPorts.FullItem(ctx, machine, sid, id)
}
func (h suggestNextHost) LastTurn(items []proto.Item) []proto.Item {
	return h.suggestNextPorts.LastTurn(items)
}
func (h suggestNextHost) Models() *models.Component { return h.suggestNextPorts.Models() }
func (h suggestNextHost) NextSuggestionsOn(ctx context.Context) bool {
	return h.suggestNextPorts.NextSuggestionsOn(ctx)
}
func (h suggestNextHost) PublishSessions(machine string) { h.suggestNextPorts.PublishSessions(machine) }
func (h suggestNextHost) SessionWatched(machine, sid string) bool {
	return h.suggestNextPorts.SessionWatched(machine, sid)
}
func (h suggestNextHost) TurnFailed(sess proto.Session) bool {
	return h.suggestNextPorts.TurnFailed(sess)
}
