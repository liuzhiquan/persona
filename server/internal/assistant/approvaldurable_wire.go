package assistant

// This file is the root side of the prepared-approval component: the Host and
// local flow ports, the frozen message-send descriptor/executor wiring, and the
// fleet/todo/relay adapters for clarification, detached continuation, journal
// delivery and display mirrors. The state machines and pure rules live in
// internal/assistant/approvaldurable (#34788).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/nwverse/persona/server/internal/ai"
	approvalops "github.com/nwverse/persona/server/internal/approval"
	"github.com/nwverse/persona/server/internal/assistant/approvaldurable"
	"github.com/nwverse/persona/server/internal/assistant/askround"
	"github.com/nwverse/persona/server/internal/assistant/cardpolicy"
	"github.com/nwverse/persona/server/internal/assistant/commandgate"
	"github.com/nwverse/persona/server/internal/assistant/outboundtext"
	"github.com/nwverse/persona/server/internal/assistant/outboundvoice"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistant/repository"
	"github.com/nwverse/persona/server/internal/assistant/screencard"
	"github.com/nwverse/persona/server/internal/assistant/settings"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Component construction, Host adapters and approved message-send execution.
// The root's side of the durable prepared approvals (internal/assistant/approvaldurable, #21461): the component on
// first use and its Host, which answers its narrow questions from the rest of the root; the parts of a restored card
// that are the fleet's (its pending card, the journal's entry); and the families whose code is the root's: the
// executors of a repository's binding and of one of the assistant's own settings, and a message send's whole family
// (its descriptor, which outbound_messages.go builds, and its executor).

// approvalDurableRef is the Service field that holds the component (Service.durables), made on first use.
type approvalDurableRef = atomic.Pointer[approvaldurable.Component]

// approvalDurable is the Service's durable prepared approvals. A Service gets them at their first use, a Service a
// test builds as a literal too.
func (s *Service) approvalDurable() *approvaldurable.Component {
	if c := s.durables.Load(); c != nil {
		return c
	}
	s.durables.CompareAndSwap(nil, approvaldurable.New(approvaldurableHost{s, s}))
	return s.durables.Load()
}

// updatePreparedApprovalExpiry moves the deadline of pending card p's durable prepared approval, in its stored row
// (the component's SaveExpiry) and then in the card. It does nothing for a card without one.
func (s *Service) updatePreparedApprovalExpiry(ctx context.Context, p *pending, deadline time.Time) error {
	s.fleet.mu.Lock()
	if p == nil || p.prepared == nil || p.prepared.Durable == nil {
		s.fleet.mu.Unlock()
		return nil
	}
	d := *p.prepared.Durable
	ix := p.ix
	s.fleet.mu.Unlock()

	updated, err := s.approvalDurable().SaveExpiry(ctx, ix, d, deadline)
	if updated == nil || err != nil {
		return err
	}
	s.fleet.mu.Lock()
	if p.prepared != nil && p.prepared.Durable != nil {
		p.prepared.Durable = updated
	}
	s.fleet.mu.Unlock()
	return nil
}

func (s *Service) ownsDurableWaiting(entry approvaldurable.JournalEntry) bool {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	p := s.fleet.interactions[entry.ID]
	return p != nil && p.prepared != nil && p.prepared.Durable != nil && p.prepared.Waiting && entry.MatchesStored(p.ix)
}

// retainDurableWaiting says whether the journal's waiting durable card entry is still to be kept after a restart
// (the component's RetainWaiting).
func (s *Service) retainDurableWaiting(ctx context.Context, entry approvaldurable.JournalEntry) (bool, error) {
	return s.approvalDurable().RetainWaitingWithAbort(ctx, entry, func() bool { return s.ownsDurableWaiting(entry) }, s.approvalJournalAborted)
}

// prepareRestoredDurableLocked rehydrates a pending durable prepared card under s.fleet.mu (the component's
// RestoreLocked decides): the card p gets the operation that executes the owner's answer and its deadline, and waits
// for the answer again. It returns (keep, promotePreDetachDeadline, needsCleanup).
func (s *Service) prepareRestoredDurableLocked(p *pending, stored proto.Interaction, snap approvaldurable.RestoreSnapshot) (bool, time.Time, string) {
	return s.approvalDurable().RestoreLocked(stored, snap, func(op approvalops.Operation, deadline time.Time) {
		runCtx := s.runCtx()
		p.ix.CanClarify = true
		p.ix.ExpiresAt = deadline
		p.ix.Private = p.ix.Private || op.Durable.Private()
		a := &approvaldurable.Prepared{
			Op:               op,
			Durable:          op.Durable,
			Caller:           runCtx,
			Release:          make(chan struct{}),
			Deliveries:       map[string]approvaldurable.ClarifyDelivery{},
			Clarified:        true,
			Waiting:          true,
			DecisionDeadline: deadline,
		}
		close(a.Release)
		p.prepared = a
		a.DecisionTimer = time.AfterFunc(max(0, time.Until(deadline)), func() {
			if runCtx.Err() == nil {
				clarifyFlow.ExpirePreparedGen(clarifyPortFor(s), p, 0)
			}
		})
		s.armPreparedStaleTimerLocked(p)
	})
}

// buildAssistantSettingDurable is approvaldurable.BuildAssistantSetting under the name settings_tool.go calls it by.
func (s *Service) buildAssistantSettingDurable(call ToolCall, toolName, action, key string, value json.RawMessage, lang i18n.Lang, proposal, expectedDigest string, sensitive, applyChecksProposal bool, card proto.Interaction, replacement, denied, unanswered string) *approvalops.Durable {
	return approvaldurable.BuildAssistantSetting(call, toolName, action, key, value, lang, proposal, expectedDigest, sensitive, applyChecksProposal, card, replacement, denied, unanswered)
}

type repositoryAddDurableMeta struct {
	Binding RepositoryBinding `json:"binding"`
}

func buildRepositoryAddDurable(machine, session, tool string, in repositorySaveRequest, binding RepositoryBinding, card proto.Interaction, replacement, denied, unanswered string) *approvalops.Durable {
	return approvaldurable.BuildRepositoryAddDurable(machine, session, tool, in, binding, card, replacement, denied, unanswered)
}

// messageSendInput and messageSendDurableMeta are the frozen send descriptor's
// shapes, owned by approvaldurable with the execution flow.
type messageSendInput = approvaldurable.MessageSendInput
type messageSendDurableMeta = approvaldurable.MessageSendDurableMeta

func buildMessageSendDurable(
	machine, session string,
	in messageSendInput,
	meta messageSendDurableMeta,
	ix proto.Interaction,
	replacement, denied, unanswered string,
) *approvalops.Durable {
	return approvaldurable.BuildMessageSendDurable(machine, session, in, meta, ix, replacement, denied, unanswered)
}

func (s *Service) executeDurableMessageSend(ctx context.Context, d approvalops.Durable, r proto.Resolution) (string, error) {
	return (approvaldurable.MessageSendFlow{}).ExecuteDurable(messageSendPortFor(s), ctx, d, r)
}

func (s *Service) discardDurableMessageSend(ctx context.Context, d approvalops.Durable, status string) {
	approvaldurable.DiscardDurableMessageSend(messageSendPortFor(s), ctx, d, status)
}

func (s *Service) recordMessageSendDecline(ctx context.Context, machine, session, cardID string, in messageSendInput, meta messageSendDurableMeta) {
	approvaldurable.RecordMessageSendDecline(messageSendPortFor(s), ctx, machine, session, cardID, in, meta)
}

func (s *Service) applyPreparedMessageSend(
	applyCtx context.Context,
	machine, session, cardID string,
	in messageSendInput,
	meta messageSendDurableMeta,
	prepared outboundtext.Message,
	res proto.Resolution,
	liveCard bool,
	recordFailure func(error),
) (string, error) {
	return (approvaldurable.MessageSendFlow{}).Apply(messageSendPortFor(s), applyCtx, machine, session, cardID, in, meta, prepared, res, liveCard, recordFailure)
}

// messageSendPort is the root side of the approved send execution. It is a local
// seam, not the capped approvaldurable.Host interface.
type messageSendPort struct {
	platform.Base
	s *Service
}

var _ approvaldurable.MessageSendPort = messageSendPort{}

func messageSendPortFor(s *Service) approvaldurable.MessageSendPort {
	return messageSendPort{Base: s, s: s}
}

func (p messageSendPort) OutboundSendBlocked(ctx context.Context, machine, session string) bool {
	return p.s.outboundSendBlocked(ctx, machine, session)
}

func (p messageSendPort) InboxConfigFresh(ctx context.Context) (assistantwire.InboxConfig, error) {
	return p.s.inboxConfigFresh(ctx)
}

func (p messageSendPort) OutboundIdentity(ctx context.Context) (string, error) {
	return p.s.outboundIdentity(ctx)
}

func (p messageSendPort) OutboundPreTransportError(err error) bool {
	return isOutboundPreTransportError(err)
}

func (p messageSendPort) ToneCardFor(text string, card proto.ToneCardRef) proto.ToneCardRef {
	return p.s.ownerstyle().ToneCardFor(text, card)
}

func (p messageSendPort) OwnerMessageSendDecided(ctx context.Context, machine, session, channel, target, scenario, identity string, approved bool, interactionID string) {
	p.s.ownerMessageSendDecided(ctx, machine, session, channel, target, scenario, identity, approved, interactionID)
}

func (p messageSendPort) StandingLock()   { p.s.standingMu.Lock() }
func (p messageSendPort) StandingUnlock() { p.s.standingMu.Unlock() }

func (p messageSendPort) ConnectorReply(ctx context.Context, source string, reply connector.InboxReply, sendID string) (bool, error) {
	return p.s.connectorReply(ctx, source, reply, sendID)
}

func (p messageSendPort) SendPreparedOutbound(ctx context.Context, chosen *assistantwire.InboxOutboundOption, channel, dispatchTarget, sendText, auditText, sendID string, mentions []connectorwire.OutboundMention, replyTo string, replyInThread bool, approval approvaldurable.OutboundApproval) (bool, error) {
	return p.s.sendPreparedOutbound(ctx, chosen, channel, dispatchTarget, sendText, auditText, sendID, mentions, replyTo, replyInThread, approval)
}

// outboundApproval is the audit identity carried to the root's transport boundary.
type outboundApproval = approvaldurable.OutboundApproval
type outboundApprovalKey = approvaldurable.OutboundApprovalKey

// approvaldurableHost is the durable approvals' Host: the Service it forwards to, held in a field (platform_host.go
// says why).
type approvaldurableHost struct {
	platform.Base
	s *Service
}

var _ approvaldurable.Host = approvaldurableHost{}

// hubPreparedBridge is implemented by BusHub to apply or discard hub-retained settings across manager restarts.
type hubPreparedBridge interface {
	applyPreparedHub(ctx context.Context, interactionID string, r proto.Resolution) (string, error)
	discardPreparedHub(ctx context.Context, interactionID, status string)
}

func (h approvaldurableHost) ApplyHubSetting(ctx context.Context, interactionID string, r proto.Resolution) (string, error) {
	bridge, ok := h.s.hub.(hubPreparedBridge)
	if !ok {
		return "", fmt.Errorf("%w: hub prepared approval bridge is unavailable", approvalops.ErrNotApplied)
	}
	return bridge.applyPreparedHub(ctx, interactionID, r)
}

func (h approvaldurableHost) ApplyOwnSetting(ctx context.Context, call ToolCall, action, key string, value json.RawMessage, lang, proposal, expectedDigest string) (string, error) {
	s := h.s
	if err := s.checkPersonaSettingLocation(ctx, call, personaSettingsInput{Action: action, Key: key, Value: value}); err != nil {
		return "", fmt.Errorf("%w: %v", approvalops.ErrNotApplied, err)
	}
	o, found, err := s.lookupManagedOwnSetting(ctx, key)
	if err != nil {
		return "", fmt.Errorf("%w: %v", approvalops.ErrNotApplied, err)
	}
	if !found {
		return "", approvalops.ErrStale
	}
	fresh, err := s.prepareOwnSettingAction(ctx, o, action, value)
	if err != nil {
		return "", fmt.Errorf("%w: validate the approved operation against current state: %v", approvalops.ErrNotApplied, err)
	}
	if fresh == nil || fresh.apply == nil {
		return "", approvalops.ErrStale
	}
	l := i18n.Lang(lang)
	if l == "" {
		l = s.lang(ctx)
	}
	freshProposal := fresh.card(l)
	if freshProposal != proposal || fresh.effectiveDigest(o.Key, action, freshProposal) != expectedDigest {
		return "", approvalops.ErrStale
	}
	return fresh.apply(ctx)
}

func (h approvaldurableHost) ApprovalWaitingWindow() time.Duration { return approvalWaitingWindow }

func (h approvaldurableHost) BatchSettingsHooks(call ToolCall) settings.BatchHooks {
	return h.s.batchSettingsHooks(call)
}

func (h approvaldurableHost) DiscardHubSetting(ctx context.Context, interactionID, status string) {
	if bridge, ok := h.s.hub.(hubPreparedBridge); ok {
		bridge.discardPreparedHub(ctx, interactionID, status)
	}
}

func (h approvaldurableHost) DiscardMessageSend(ctx context.Context, d approvalops.Durable, status string) {
	h.s.discardDurableMessageSend(ctx, d, status)
}

func (h approvaldurableHost) ExecuteExternalSources(ctx context.Context, d approvalops.Durable, r proto.Resolution) (string, error) {
	return h.s.externalSources().ExecuteDurable(ctx, d, r)
}

func (h approvaldurableHost) ExecuteMessageSend(ctx context.Context, d approvalops.Durable, r proto.Resolution) (string, error) {
	return h.s.executeDurableMessageSend(ctx, d, r)
}

func (h approvaldurableHost) ExecuteRepositoryAdd(ctx context.Context, d approvalops.Durable, r proto.Resolution) (string, error) {
	if !r.UserAllowed() || (d.Private() && r.Remembered) {
		return "", fmt.Errorf("%w: owner confirmation is required", approvalops.ErrNotApplied)
	}
	var meta repositoryAddDurableMeta
	if err := json.Unmarshal(d.Meta(), &meta); err != nil {
		return "", fmt.Errorf("%w: invalid repository durable metadata: %v", approvalops.ErrNotApplied, err)
	}
	saved, err := h.s.saveRepository(ctx, "", meta.Binding)
	if errors.Is(err, repositoryProblem("duplicate")) {
		return "", approvalops.ErrStale
	}
	if err != nil {
		return "", h.s.repositoryToolError(ctx, err)
	}
	out, err := json.Marshal(struct {
		repositoryBindingView
		RepoID repository.RepositoryID `json:"repo_id"`
	}{saved.view(), repository.RepositoryID(saved.ID)})
	return string(out), err
}

func (h approvaldurableHost) FinishJournal(ctx context.Context, ix proto.Interaction, status, text string, finalized bool) {
	h.s.approvals.Finished(journalPort(h.s), ctx, ix, status, text, finalized)
}

func (h approvaldurableHost) HasApprovalJournal(ctx context.Context, ix proto.Interaction) (bool, error) {
	_, found, err := h.s.approvals.Record(journalPort(h.s), ctx, ix)
	return found, err
}

func (h approvaldurableHost) HistoryTimeout() time.Duration { return historyTimeout }

func (h approvaldurableHost) HubKeepsSettings() bool {
	_, ok := h.s.hub.(hubPreparedBridge)
	return ok
}

func (h approvaldurableHost) LivePreparedCreatedAt(id string) (time.Time, bool) {
	h.s.fleet.mu.Lock()
	defer h.s.fleet.mu.Unlock()
	p := h.s.fleet.interactions[id]
	if p == nil || p.prepared == nil || p.prepared.Durable == nil {
		return time.Time{}, false
	}
	return p.ix.CreatedAt, true
}

func (h approvaldurableHost) RecordEnd(ix proto.Interaction, status string, r *proto.Resolution) error {
	return h.s.recordEndOccurrenceStrict(ix, status, r)
}

func (h approvaldurableHost) RecordEndBy(ix proto.Interaction, status, by string, r *proto.Resolution) error {
	return h.s.recordEndOccurrenceStrictBy(ix, status, by, r)
}

func (h approvaldurableHost) RestoresItself(ix proto.Interaction) bool {
	return outboundSettingsCard(ix) || ownerActionProposal(ix)
}

func (h approvaldurableHost) TellResolved(done assistantwire.FleetResolved) { h.s.tellResolved(done) }

// journalFlowPort is the root's side of approvaldurable.JournalPort: it forwards
// the journal flow's fleet/relay/history effects to the Service. Like
// approvaldurableHost it holds platform.Base as a field ({s, s}) rather than
// embedding *Service, so the compiler does not generate wrappers for the
// Service's thousands of methods.
type journalFlowPort struct {
	platform.Base
	s *Service
}

var _ approvaldurable.JournalPort = journalFlowPort{}

// journalPort builds the journal flow port for s.
func journalPort(s *Service) approvaldurable.JournalPort {
	return journalFlowPort{Base: s, s: s}
}

func (p journalFlowPort) DeliverResult(ctx context.Context, entry approvaldurable.JournalEntry) error {
	return p.s.deliverApprovalResult(ctx, entry)
}

func (p journalFlowPort) LeaseContext() context.Context { return p.s.writerLease.Held() }

func (p journalFlowPort) FinishRecovered(entry approvaldurable.JournalEntry) error {
	return p.s.approvals.FinishRecoveredEntry(resolvePortFor(p.s), entry)
}

func (p journalFlowPort) RevokeDetachedGrant(ctx context.Context, entry approvaldurable.JournalEntry) error {
	return p.s.approvals.Detached.Revoke(ctx, p.s.store(), entry.ID, func(fingerprint string, createdAt time.Time) bool {
		return approvaldurable.DetachedGrantMatchesJournal(fingerprint, createdAt, entry.Fingerprint, entry.UpdatedAt, entry.Status)
	})
}

func (p journalFlowPort) RetainDetachedWaiting(ctx context.Context, entry approvaldurable.JournalEntry) (bool, error) {
	return p.s.retainDetachedWaiting(ctx, entry)
}

func (p journalFlowPort) RetainDurableWaiting(ctx context.Context, entry approvaldurable.JournalEntry) (bool, error) {
	return p.s.retainDurableWaiting(ctx, entry)
}

func (p journalFlowPort) OwnsDetachedWaiting(entry approvaldurable.JournalEntry) bool {
	return p.s.ownsDetachedWaiting(entry)
}

func (p journalFlowPort) OwnsDurableWaiting(entry approvaldurable.JournalEntry) bool {
	return p.s.ownsDurableWaiting(entry)
}

func (p journalFlowPort) RestoreInteractions(ctx context.Context) { p.s.restoreInteractions(ctx) }

func (p journalFlowPort) ReconcileInterrupted(ctx context.Context) {
	// #35551: interrupted/withdrawn rows abort their journal occurrence through the
	// root's locked handler rather than the nil-abort fail-close path.
	p.s.approvalDurable().ReconcileInterruptedWithAbort(ctx, p.s.approvalJournalAborted)
}

func (p journalFlowPort) HistoryTimeout() time.Duration { return historyTimeout }

// clarifyPort is the root's side of approvaldurable.ClarifyPort: it forwards
// the clarification flow's fleet lock/identity and journal/deadline/notification
// effects to the Service. Like journalFlowPort it holds platform.Base as a field.
type clarifyPort struct {
	platform.Base
	s *Service
}

var _ approvaldurable.ClarifyPort = clarifyPort{}

func clarifyPortFor(s *Service) approvaldurable.ClarifyPort {
	return clarifyPort{Base: s, s: s}
}

func (p clarifyPort) FleetLock()   { p.s.fleet.mu.Lock() }
func (p clarifyPort) FleetUnlock() { p.s.fleet.mu.Unlock() }

func (p clarifyPort) CardByID(id string) approvaldurable.ClarifyCard {
	pc := p.s.fleet.interactions[id]
	if pc == nil {
		return nil
	}
	return pc
}

func (p clarifyPort) CardCurrent(card approvaldurable.ClarifyCard) bool {
	pc, ok := card.(*pending)
	if !ok {
		return false
	}
	return p.s.fleet.interactions[pc.ix.ID] == pc
}

func (p clarifyPort) WaitingWindow() time.Duration { return approvalWaitingWindow }

func (p clarifyPort) InitialWait() time.Duration { return approvalInitialWait }

func (p clarifyPort) PersistentOwnerProposal(ix proto.Interaction) bool {
	return persistentOwnerProposal(ix)
}

func (p clarifyPort) DispatchConversationScheduled(ctx context.Context, machine, session string) bool {
	return p.s.dispatchConversationClass(ctx, machine, session) == dispatchClassScheduled
}

func (p clarifyPort) StartApprovalJournal(ctx context.Context, ix proto.Interaction, waitingUntil time.Time) error {
	return p.s.approvals.Start(journalPort(p.s), ctx, ix, waitingUntil)
}

func (p clarifyPort) UpdateInteractionDeadline(ctx context.Context, id string, createdAt time.Time, deadline time.Time) error {
	return p.s.updateInteractionDeadline(ctx, id, createdAt, deadline)
}

func (p clarifyPort) UpdatePreparedExpiry(ctx context.Context, card approvaldurable.ClarifyCard, deadline time.Time) error {
	pc, ok := card.(*pending)
	if !ok {
		return nil
	}
	return p.s.updatePreparedApprovalExpiry(ctx, pc, deadline)
}

func (p clarifyPort) JournalAborted(ctx context.Context, ix proto.Interaction) {
	p.s.approvals.Aborted(journalPort(p.s), ctx, ix)
}

func (p clarifyPort) OrphanLocked(card approvaldurable.ClarifyCard) bool {
	pc, ok := card.(*pending)
	if !ok {
		return false
	}
	return p.s.orphanLocked(pc)
}

func (p clarifyPort) EndPreparedIf(card approvaldurable.ClarifyCard, status, reason, text string, guard func(*approvaldurable.Prepared) bool) bool {
	pc, ok := card.(*pending)
	if !ok {
		return false
	}
	return resolveFlow.EndPreparedIfBy(resolvePortFor(p.s), pc, status, reason, text, guard, "")
}

func (p clarifyPort) ArmStaleTimer(card approvaldurable.ClarifyCard) {
	pc, ok := card.(*pending)
	if !ok {
		return
	}
	p.s.armPreparedStaleTimerLocked(pc)
}

func (p clarifyPort) ShowCard(ix proto.Interaction) { p.s.show(ix) }

func (p clarifyPort) ArmPendingReminder(ix proto.Interaction) { p.s.armPendingReminder(ix) }

func (p clarifyPort) JournalStarted(ctx context.Context, ix proto.Interaction) error {
	return p.s.approvals.Started(journalPort(p.s), ctx, ix)
}

func (p clarifyPort) PrepareClarifySend(ctx context.Context, ix proto.Interaction, text, clientMsgID, cardID string, origin *approvaldurable.ClarificationOrigin) (approvaldurable.ClarifySend, error) {
	return p.s.prepareClarifySend(ctx, ix, text, clientMsgID, cardID, origin)
}

func (p clarifyPort) UserSpoke(ctx context.Context, machine, session string) {
	p.s.UserSpoke(ctx, SessionRef{MachineID: machine, SessionID: session})
}

func (p clarifyPort) JustMeSent(machine, session string) { p.s.justMeSent(machine, session) }

func (p clarifyPort) PausePreparedLocked(card approvaldurable.ClarifyCard) bool {
	return clarifyFlow.PauseLocked(p, card, clarificationPauseBudget)
}

func (p clarifyPort) ResumePreparedLocked(card approvaldurable.ClarifyCard) (proto.Interaction, bool) {
	return clarifyFlow.ResumeLocked(p, card)
}

func (p clarifyPort) PrevWorking(machine, session string) bool {
	prev := p.s.fleet.prev[machine][session]
	return prev.Status == proto.StatusWorking || prev.WorkingBeforeUnknown
}

func (p clarifyPort) SameMachine(a, b string) bool { return p.s.sameMachine(a, b) }

func (p clarifyPort) SessionCardsLocked(session string, visit func(approvaldurable.ClarifyCard)) {
	p.s.fleet.mu.Lock()
	defer p.s.fleet.mu.Unlock()
	for _, pc := range p.s.fleet.interactions {
		if pc.prepared == nil || pc.ix.SessionID != session {
			continue
		}
		visit(pc)
	}
}

func (p clarifyPort) RandomHex(n int) string { return randomHex(n) }

func (p clarifyPort) RelayInDoubt(err error) bool { return relayInDoubt(err) }

func (p clarifyPort) TurnCardsLocked(machine, session string, visit func(approvaldurable.ClarifyCard)) {
	p.s.fleet.mu.Lock()
	defer p.s.fleet.mu.Unlock()
	for _, pc := range p.s.fleet.interactions {
		if pc.prepared == nil || pc.ix.MachineID != machine || pc.ix.SessionID != session {
			continue
		}
		visit(pc)
	}
}

// resolvePort extends clarifyPort with the resolve/terminal effects the moved
// resolve_flow.go needs. It is a local seam: only the interface literally named
// Host is counted by the Host width test.
type resolvePort struct {
	clarifyPort
}

var _ approvaldurable.ResolvePort = resolvePort{}

func resolvePortFor(s *Service) approvaldurable.RecoveryPort {
	return resolvePort{clarifyPort: clarifyPort{Base: s, s: s}}
}

func (p resolvePort) Durable() *approvaldurable.Component { return p.s.approvalDurable() }

func (p resolvePort) HistoryTimeout() time.Duration { return historyTimeout }

func (p resolvePort) InstallRecoveredPrepared(card approvaldurable.ClarifyCard, a *approvaldurable.Prepared) {
	if pc, ok := card.(*pending); ok {
		pc.prepared = a
	}
}

func (p resolvePort) AlreadyAnswered(id, status string, kept proto.Resolution) error {
	return &answeredJustNow{id: id, status: status, kept: kept}
}

func (p resolvePort) TerminalError(notice approvaldurable.TerminalNotice) error {
	return &answeredJustNow{
		id:     notice.ID,
		status: notice.Status,
		code:   notice.Code,
		reason: notice.Reason,
		msg:    notice.Msg,
		kept:   notice.Kept,
	}
}

func (p resolvePort) JournalApplying(ctx context.Context, ix proto.Interaction) error {
	return p.s.approvals.Applying(journalPort(p.s), ctx, ix)
}

func (p resolvePort) KeepAlways(ix proto.Interaction, r proto.Resolution) { p.s.keepAlways(ix, r) }

func (p resolvePort) RecordEndOccurrenceStrictBy(ix proto.Interaction, status, by string, kept *proto.Resolution) error {
	return p.s.recordEndOccurrenceStrictBy(ix, status, by, kept)
}

func (p resolvePort) RecordEndBy(id, status, by string, kept *proto.Resolution) {
	p.s.recordEndBy(id, status, by, kept)
}

func (p resolvePort) JournalFinished(ctx context.Context, ix proto.Interaction, status, text string, finalized bool) {
	_ = p.s.approvals.Finished(journalPort(p.s), ctx, ix, status, text, finalized)
}

func (p resolvePort) JournalAborted(ctx context.Context, ix proto.Interaction) {
	p.s.approvals.Aborted(journalPort(p.s), ctx, ix)
}

func (p resolvePort) ClearCardNotice(id string, createdAt time.Time) {
	p.s.approvalDurable().ClearCardNotice(id, createdAt)
}

func (p resolvePort) ChannelsEnded(ix proto.Interaction, kept *proto.Resolution) {
	p.s.channelsEnded(ix, kept)
}

func (p resolvePort) CardBurstResolved(ctx context.Context, ix proto.Interaction, kept proto.Resolution, status string) {
	p.s.cardBurstTracker().OnResolved(p.s.cardBurstScope(ctx, ix), ix, kept, status)
}

func (p resolvePort) InteractionResolvedSoon(ctx context.Context, ix proto.Interaction, r proto.Resolution, status string) {
	p.s.interactionResolvedSoon(ctx, InteractionResolved{Interaction: ix, Resolution: r, Status: status})
}

func (p resolvePort) FinishPending(card approvaldurable.ClarifyCard) {
	pc, ok := card.(*pending)
	if !ok {
		return
	}
	p.s.finishPending(pc)
}

// replayPort is the root side of detached original-hook replay. It embeds the
// resolve/recovery port so the moved state machine keeps the same fleet and
// journal effects.
type replayPort struct {
	resolvePort
}

func replayPortFor(s *Service) approvaldurable.DetachedReplayPort {
	return replayPort{resolvePort: resolvePortFor(s).(resolvePort)}
}

func (p replayPort) RestoreInteractions(ctx context.Context) { p.s.restoreInteractions(ctx) }

func (p replayPort) RetainDetachedWaiting(ctx context.Context, entry approvaldurable.JournalEntry) (bool, error) {
	return p.s.retainDetachedWaiting(ctx, entry)
}

func (p replayPort) OwnsDetachedWaiting(entry approvaldurable.JournalEntry) bool {
	return p.s.ownsDetachedWaiting(entry)
}

func (p replayPort) RecoverManagerApprovalJournals() { p.s.recoverManagerApprovalJournals() }

func (p replayPort) RetryRecovery() {
	p.s.approvals.Mu.Lock()
	p.s.approvals.RetryRecoveryLocked(journalPort(p.s))
	p.s.approvals.Mu.Unlock()
}

func (p replayPort) CheckRecordedOccurrence(ctx context.Context, ix proto.Interaction) error {
	return p.s.checkRecordedInteractionOccurrence(ctx, ix)
}

func (p replayPort) ReplayStoredOccurrence(ctx context.Context, ix proto.Interaction) (proto.Interaction, bool, bool, error) {
	st, ok := p.s.store().(interactionRecorder)
	if !ok {
		return proto.Interaction{}, false, false, nil
	}
	readCtx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	rec, err := st.InteractionRecord(readCtx, ix.ID)
	if err != nil {
		return proto.Interaction{}, false, true, err
	}
	if rec == nil {
		return proto.Interaction{}, false, true, nil
	}
	return rec.Interaction, sameApprovalOccurrence(ix, rec.Interaction), true, nil
}

func (p replayPort) LocalPreparedCard(id string) bool {
	p.s.fleet.mu.Lock()
	defer p.s.fleet.mu.Unlock()
	card := p.s.fleet.interactions[id]
	return card != nil && (card.local != nil || card.prepared != nil && !card.prepared.Terminal)
}

func (p replayPort) ReplayOutcome(id string) (proto.Resolution, bool) {
	_, r, ended := p.s.outcome(id)
	return r, ended
}

func (p replayPort) OriginalOutcomeStatus(ctx context.Context, id string) (string, error) {
	st := p.s.fleetStore()
	if st == nil {
		return "", nil
	}
	readCtx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	status, _, err := st.InteractionOutcome(readCtx, id)
	return status, err
}

// Composite one-shot bot-group grants and the sessionless wait path.
const (
	outboundApprovalCompositeOneShot = outboundvoice.KindCompositeOneShot
	compositeOneShotTTL              = approvaldurable.CompositeOneShotTTL
	compositeOneShotMaxGrants        = approvaldurable.CompositeOneShotMaxGrants
)

// The previewed message, its rendering and the single-use grant book live in
// approvaldurable/composite_one_shot.go (#34788). These names keep the decision
// card and outbound call sites in the root unchanged; the task/session scope and
// the owner-decision gates stay here because they read the root's to-do book.

type compositeBotMessage = approvaldurable.CompositeBotMessage
type compositeOneShotGrant = approvaldurable.CompositeOneShotGrant
type compositeOneShotBook = approvaldurable.CompositeOneShotBook

func withoutCompositeOneShot(ctx context.Context) context.Context {
	return approvaldurable.WithoutCompositeOneShot(ctx)
}

func compositeOneShotSuppressed(ctx context.Context) bool {
	return approvaldurable.CompositeOneShotSuppressed(ctx)
}

func normalizeCompositeMessageText(s string) string {
	return approvaldurable.NormalizeCompositeMessageText(s)
}

func validateCompositeBotMessage(m *compositeBotMessage) (*compositeBotMessage, error) {
	return approvaldurable.ValidateCompositeBotMessage(m)
}

func cloneCompositeBotMessages(in []*compositeBotMessage) []*compositeBotMessage {
	return approvaldurable.CloneCompositeBotMessages(in)
}

func optionFollowUpMessage(a *acceptAsk, idx int) *compositeBotMessage {
	if a == nil {
		return nil
	}
	return approvaldurable.OptionFollowUpMessage(a.OptionFollowUps, idx)
}

func hasOptionFollowUps(a *acceptAsk) bool {
	return a != nil && approvaldurable.HasOptionFollowUps(a.OptionFollowUps)
}

func formatCompositeFollowUpCardNotice(l i18n.Lang, a *acceptAsk, targetDisplay func(*compositeBotMessage) string) string {
	if a == nil {
		return ""
	}
	return approvaldurable.FormatCompositeFollowUpCardNotice(l, len(a.Options), a.OptionFollowUps, targetDisplay)
}

func formatCompositeFollowUpPlainLine(l i18n.Lang, m *compositeBotMessage) string {
	return approvaldurable.FormatCompositeFollowUpPlainLine(l, m)
}

func formatCompositeFollowUpsSection(l i18n.Lang, a *acceptAsk, targetDisplay func(*compositeBotMessage) string, markdown bool) string {
	if a == nil {
		return ""
	}
	return approvaldurable.FormatCompositeFollowUpsSection(l, len(a.Options),
		func(i int) string { return a.Options[i].Label }, a.OptionFollowUps, targetDisplay, markdown)
}

func (s *Service) oneShotNow() time.Time { return s.oneShot.Now() }

// issueCompositeOneShot mints a single-use, short-TTL, exact-parameter grant for an
// option's previewed bot group message. Never issues on auto-take defaults, outside
// decisions, suppressed non-card paths, or anything outside larkcli/bot/oc_ group.
func (s *Service) issueCompositeOneShot(ctx context.Context, t Todo, a *acceptAsk, optionIdx int, decisionID string) *compositeOneShotGrant {
	if compositeOneShotSuppressed(ctx) || a == nil || a.ByDefault || a.OutsideID != "" || t.ID == "" {
		return nil
	}
	raw := optionFollowUpMessage(a, optionIdx)
	if raw == nil {
		return nil
	}
	valid, err := validateCompositeBotMessage(raw)
	if err != nil || valid == nil {
		if err != nil {
			s.logf("task %s: composite one-shot skipped: %v", t.ID, err)
		}
		return nil
	}
	normText := normalizeCompositeMessageText(valid.Text)
	if normText == "" {
		return nil
	}
	hubMachine := strings.TrimSpace(s.settings(ctx).MachineID)
	originSession := strings.TrimSpace(t.Origin)
	supervisorSession := ""
	if t.Supervision != nil {
		supervisorSession = strings.TrimSpace(t.Supervision.Supervisor)
	}
	now := s.oneShotNow()
	grant := compositeOneShotGrant{
		ID:                "cos_" + randomHex(8),
		TodoID:            t.ID,
		DecisionID:        decisionID,
		AskedAt:           a.AskedAt,
		HubMachine:        hubMachine,
		OriginSession:     originSession,
		SupervisorSession: supervisorSession,
		Channel:           "larkcli",
		Identity:          "bot",
		Target:            valid.Target,
		NormalizedText:    normText,
		IssuedAt:          now,
		ExpiresAt:         now.Add(compositeOneShotTTL),
	}
	stored := s.oneShot.Issue(grant, now)
	return &stored
}

// revokeCompositeOneShotsForTodo drops any unused composite one-shot grants bound to todoID.
func (s *Service) revokeCompositeOneShotsForTodo(todoID string) {
	s.oneShot.RevokeTodo(todoID)
}

func (s *Service) compositeOneShotScopeMatches(machine, session, activeTodo string, g *compositeOneShotGrant, cur Todo) bool {
	if session == "" || g == nil || g.TodoID == "" {
		return false
	}
	if activeTodo != "" {
		if activeTodo != g.TodoID {
			return false
		}
		for _, ag := range cur.Agents {
			if ag.SessionID == session && (ag.MachineID == machine || s.sameMachine(machine, ag.MachineID)) {
				return ag.active()
			}
		}
		return true
	}
	isSupervisor := g.SupervisorSession != "" && session == g.SupervisorSession ||
		g.OriginSession != "" && session == g.OriginSession
	if isSupervisor {
		if g.HubMachine != "" {
			return machine != "" && s.sameMachine(machine, g.HubMachine)
		}
		return true
	}
	return false
}

func compositeOneShotTodoActive(cur Todo, ok bool) bool {
	return ok && !cur.Cancelled() && cur.Supervision.state(cur) != reviewCancelled
}

// compositeOneShotScope loads one task snapshot for the book's scan. active is
// false for a cancelled/gone task; inScope applies the session and supervisor
// binding to that snapshot.
func (s *Service) compositeOneShotScope(machine, session, activeTodo, todoID string, g *compositeOneShotGrant) (active, inScope bool) {
	cur, ok := s.todoNow(todoID)
	if !compositeOneShotTodoActive(cur, ok) {
		return false, false
	}
	return true, s.compositeOneShotScopeMatches(machine, session, activeTodo, g, cur)
}

func (s *Service) matchCompositeOneShot(machine, session, channel, identity, target, wireText string, consume bool) (compositeOneShotGrant, bool) {
	if session == "" || channel != "larkcli" || identity != "bot" || !validMessageChat(target) {
		return compositeOneShotGrant{}, false
	}
	normText := normalizeCompositeMessageText(wireText)
	if normText == "" {
		return compositeOneShotGrant{}, false
	}
	activeTodo := s.activeTodoOf(machine, session)
	return s.oneShot.MatchScoped(s.oneShotNow(), machine, session, channel, identity, target, normText, activeTodo,
		func(todoID string, g *compositeOneShotGrant) (bool, bool) {
			return s.compositeOneShotScope(machine, session, activeTodo, todoID, g)
		}, s.revokeCompositeOneShotsForTodo, consume)
}

// hasCompositeOneShot reports whether an unexpired, scope- and parameter-matched
// composite one-shot grant exists without consuming it.
func (s *Service) hasCompositeOneShot(machine, session, channel, identity, target, wireText string) (string, bool) {
	g, ok := s.matchCompositeOneShot(machine, session, channel, identity, target, wireText, false)
	return g.TodoID, ok
}

// consumeCompositeOneShot atomically matches and deletes a single-use composite
// one-shot grant so concurrent or repeated sends can never reuse it.
func (s *Service) consumeCompositeOneShot(machine, session, channel, identity, target, wireText string) (compositeOneShotGrant, bool) {
	return s.matchCompositeOneShot(machine, session, channel, identity, target, wireText, true)
}

func compositeBotOption(options []assistantwire.InboxOutboundOption, target string) (*assistantwire.InboxOutboundOption, bool) {
	return approvaldurable.CompositeBotOption(options, target)
}

// Prepared-card registration, staleness and the clarify send handle.
var (
	errApprovalClarifying = approvaldurable.ErrApprovalClarifying
	errClarifyUnavailable = approvaldurable.ErrClarifyUnavailable
	// clarifyFlow is the stateless clarify orchestration moved to the durable
	// package (#34788). It takes the per-Service port, so no Service field is needed.
	clarifyFlow = approvaldurable.ClarifyFlow{}
	// resolveFlow is the stateless resolve/terminal orchestration moved to durable.
	resolveFlow = approvaldurable.ResolveFlow{}
	// clarificationPauseBudget is cumulative per card, not per question.
	clarificationPauseBudget = 24 * time.Hour
	// clarifyQuestionRunes is the root name for the cardpolicy validation bound
	// (#34788); the deny-note sanitizer and white-box tests name it here.
	clarifyQuestionRunes = cardpolicy.ClarifyQuestionRunes
	// approvalInitialWait bounds how long a prepared tool call holds its conversation's turn before returning the
	// non-final waiting result. The owner still has the much longer waiting window to answer the retained card.
	approvalInitialWait = 75 * time.Second
	// approvalWaitingWindow is how long a prepared card stays pending after the original tool call returned unanswered.
	approvalWaitingWindow = 24 * time.Hour
	// approvalStaleNoticeAfter is how old a drafted prepared approval card must be before showing its drafted-age notice.
	approvalStaleNoticeAfter = cardpolicy.DraftAgeAfter
)

// ClarifyCard adapts the fleet pending card to approvaldurable.ClarifyCard.
// The pointer to ix keeps in-place deadline mutations faithful under fleet.mu.
func (p *pending) IxPtr() *proto.Interaction           { return &p.ix }
func (p *pending) Prepared() *approvaldurable.Prepared { return p.prepared }
func (p *pending) Claimed() bool                       { return p.claimed }
func (p *pending) SetClaimed(v bool)                   { p.claimed = v }
func (p *pending) Orphaned() bool                      { return p.orphaned != nil }
func (p *pending) HandedToOwner() bool                 { return p.handedToOwner }
func (p *pending) Resolution() *proto.Resolution       { return p.resolution }
func (p *pending) SetResolution(r *proto.Resolution)   { p.resolution = r }
func (p *pending) Resolved() chan struct{}             { return p.resolved }
func (p *pending) SetResolved(c chan struct{})         { p.resolved = c }
func (p *pending) Done() chan proto.Resolution         { return p.done }
func (p *pending) EndedBy() string                     { return p.endedBy }
func (p *pending) SetEndedBy(v string)                 { p.endedBy = v }
func (p *pending) Expired() bool                       { return p.expired }
func (p *pending) SetExpired(v bool)                   { p.expired = v }
func (p *pending) SetAnswered(by, reason string)       { p.answeredBy, p.answeredReason = by, reason }

// waitPreparedCard registers an authoritative prepared approval. The original
// caller returns either its final tool result or, on the first accepted
// question, a non-final Clarifying outcome while the card stays pending.
func (s *Service) waitPreparedCard(ctx context.Context, ix proto.Interaction, op approvalops.Operation) (approvalops.Outcome, error) {
	if reservedCard(ix) || ix.Kind != proto.IxPermission || op.Apply == nil {
		return approvalops.Outcome{}, errClarifyUnavailable
	}
	if proto.InternalMaintenanceApproval(ix) {
		approvaldurable.NotifyOnRegistered(ctx)
		return approvaldurable.WaitOneShotPreparedCard(ctx, ix, op, s.ask)
	}
	if out, ok, err := s.tryAutonomousPreparedCard(ctx, &ix, &op); ok {
		return out, err
	}
	state := &approvaldurable.Prepared{Op: op, Caller: ctx, Release: make(chan struct{}), Deliveries: map[string]approvaldurable.ClarifyDelivery{}, OneShot: !s.preparedCardHasLiveOrigin(ctx, ix.MachineID, ix.SessionID)}
	_, err := s.waitInteractionPrepared(ctx, s.ownCard(ctx, ix), state)
	if errors.Is(err, errApprovalClarifying) {
		s.fleet.mu.Lock()
		waiting := state.Waiting
		s.fleet.mu.Unlock()
		if waiting {
			return approvalops.Outcome{Clarifying: true, Text: approvalops.WaitingText}, nil
		}
		return approvalops.Outcome{Clarifying: true, Text: approvalops.ClarifyingText}, nil
	}
	if err != nil {
		return approvalops.Outcome{}, err
	}
	if state.Err != nil {
		return approvalops.Outcome{}, state.Err
	}
	return state.Outcome, nil
}

func (s *Service) preparedCardHasLiveOrigin(ctx context.Context, machine, session string) bool {
	if machine == "" || session == "" {
		return false
	}
	if err := s.conversationAvailable(ctx, machine, session); err == nil {
		s.fleet.mu.Lock()
		_, listed := s.fleet.prev[machine][session]
		s.fleet.mu.Unlock()
		if !listed {
			if _, ok := s.session(ctx, machine, session); !ok {
				return false
			}
		}
	}
	return true
}

// publishDetachedPreparedCard registers and announces an already-frozen prepared approval card
// once after background async composition finishes (clarified=true, waiting=true, closed release,
// 24h approvalWaitingWindow). The caller must have pre-written the approval journal entry with
// fixedCreatedAt before returning to the tool caller so crash/restart recovery remains lossless.
func (s *Service) publishDetachedPreparedCard(ctx context.Context, ix proto.Interaction, op approvalops.Operation, fixedCreatedAt time.Time) error {
	if reservedCard(ix) || ix.Kind != proto.IxPermission || op.Apply == nil {
		return errClarifyUnavailable
	}
	if s.fleetOn() {
		s.restoreInteractions(ctx)
	}
	unlockAdmission := s.lockInteractionAdmission(ix.ID)
	admissionHeld := true
	releaseAdmission := func() {
		if admissionHeld {
			admissionHeld = false
			unlockAdmission()
		}
	}
	defer releaseAdmission()
	ix = screencard.CleanTitle(s.ownCard(ctx, ix))
	ix.CanClarify, ix.NoHandBack = true, true
	ix.Private = ix.Private || s.justMeNow(ix.MachineID, ix.SessionID)
	ix.CreatedAt = fixedCreatedAt
	deadline := time.Now().Add(approvalWaitingWindow).UTC()
	ix.ExpiresAt = deadline
	if !ix.MirrorMain {
		if _, ok := s.mainApprovalMirror(ctx, ix); ok {
			ix.MirrorMain = true
		}
	}
	ix = s.bindInteractionTodo(ctx, ix)
	var durable *approvalops.Durable
	if op.Durable != nil {
		defer s.approvalDurable().ClearComposing(ix.ID)
		d, ok, promErr := s.approvalDurable().PromoteOrPersist(ctx, ix, op, s.physicalAliases)
		if promErr != nil {
			return promErr
		}
		if ok {
			durable = d
			ix.Resumable = true
		}
	}
	if burst := s.cardBurstTracker().Observe(s.cardBurstScope(ctx, ix), ix); burst.Tripped() {
		if res, ok := burst.FailClosedResolution(ix); ok {
			s.approvalDurable().Finish(ctx, ix, durable, db.PreparedApprovalCancelled)
			s.noteCardBurstTripped(ix, burst)
			return errors.New(res.Message)
		}
	} else if note := burst.CoalesceNote(); note != "" {
		ix.Reason = strings.TrimSpace(ix.Reason + " " + note)
	}
	var waitingUntil time.Time
	if ix.Resumable && durable != nil {
		waitingUntil = deadline
	}
	if err := s.approvals.Start(journalPort(s), ctx, ix, waitingUntil); err != nil {
		s.approvalDurable().Finish(ctx, ix, durable, db.PreparedApprovalCancelled)
		return err
	}
	release := make(chan struct{})
	close(release)
	state := &approvaldurable.Prepared{
		Op: op, Durable: durable, Caller: s.runCtx(), Release: release,
		Deliveries: map[string]approvaldurable.ClarifyDelivery{}, Clarified: true, Waiting: true, DecisionDeadline: deadline,
	}
	p := &pending{ix: ix, done: make(chan proto.Resolution, 1), resolved: make(chan struct{}), prepared: state, deadlineChanged: make(chan struct{}, 1)}
	var replaced *pending
	for {
		s.fleet.mu.Lock()
		var attempt *approvaldurable.ClarifyAttempt
		replaced, attempt = s.replaceClarifiedProposalLocked(ix, op.Replacement)
		if attempt != nil {
			s.fleet.mu.Unlock()
			<-attempt.Done
			continue
		}
		s.ixMapLocked()[ix.ID] = p
		state.DecisionGen++
		gen := state.DecisionGen
		state.DecisionTimer = time.AfterFunc(max(0, time.Until(deadline)), func() { clarifyFlow.ExpirePreparedGen(clarifyPortFor(s), p, gen) })
		s.armPreparedStaleTimerLocked(p)
		s.fleet.mu.Unlock()
		break
	}
	if replaced != nil {
		resolveFlow.FinishPrepared(resolvePortFor(s), replaced, "cancelled")
	}
	s.record(ix)
	releaseAdmission()
	s.fleet.mu.Lock()
	stillPending := s.fleet.interactions[ix.ID] == p && !p.claimed && !p.prepared.Terminal
	s.fleet.mu.Unlock()
	if stillPending {
		s.announce(ix)
		s.armPendingReminder(ix)
	}
	return nil
}

// replaceClarifiedProposalLocked delegates the superseded-proposal scan to
// approvaldurable/replace_flow.go (#34788). The caller holds fleet.mu.
func (s *Service) replaceClarifiedProposalLocked(ix proto.Interaction, replacement string) (*pending, *approvaldurable.ClarifyAttempt) {
	cards := make([]approvaldurable.ClarifyCard, 0, len(s.fleet.interactions))
	for _, old := range s.fleet.interactions {
		cards = append(cards, old)
	}
	card, attempt := clarifyFlow.ReplaceClarifiedProposal(cards, ix, replacement)
	if card == nil {
		return nil, attempt
	}
	return card.(*pending), attempt
}

func stopPreparedTimersLocked(a *approvaldurable.Prepared) {
	a.StopTimersLocked()
}

// armPreparedStaleTimerLocked schedules a silent card refresh at the next whole-hour mark
// after CreatedAt (starting at approvalStaleNoticeAfter) so live clients and the hub's cached
// pending card show an up-to-date "Drafted X hours ago" notice without sending a second push.
func (s *Service) armPreparedStaleTimerLocked(p *pending) {
	if p == nil || p.prepared == nil || p.claimed {
		return
	}
	p.prepared.ArmStaleTimerLocked(p.ix.CreatedAt, p.ix.Secret, approvalStaleNoticeAfter,
		persistentOwnerProposal(p.ix), time.Now(), func() { s.refreshPreparedStaleness(p) })
}

func (s *Service) refreshPreparedStaleness(p *pending) {
	if p == nil {
		return
	}
	s.fleet.mu.Lock()
	a := p.prepared
	if a == nil || a.Terminal || p.claimed || s.fleet.interactions[p.ix.ID] != p {
		s.fleet.mu.Unlock()
		return
	}
	ix := p.displayInteraction()
	s.armPreparedStaleTimerLocked(p)
	s.fleet.mu.Unlock()
	s.show(ix)
}

func (s *Service) withPreparedStaleness(ix proto.Interaction) proto.Interaction {
	if ix.Kind != proto.IxPermission || !ix.CanClarify || ix.CreatedAt.IsZero() || ix.Secret {
		return ix
	}
	lang := i18n.Default
	if s != nil && s.hub != nil {
		lang = s.lang(context.Background())
	}
	if s != nil && ix.ToolName == "message_send" {
		if notice := s.approvalDurable().CardNotice(ix.ID, ix.CreatedAt); notice != "" {
			ix = cardpolicy.ApplyCoordinationNotice(ix, lang, notice)
		}
	}
	return approvaldurable.ApplyStalenessNotice(ix, lang, time.Now())
}

type clarifyingCardKey struct{}

func withClarifyingCard(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, clarifyingCardKey{}, id)
}

func clarifyingCardOf(ctx context.Context) string {
	id, _ := ctx.Value(clarifyingCardKey{}).(string)
	return id
}

// The pause/resume/arm-budget locked transitions moved to
// approvaldurable/pause_flow.go (#34788); the clarifyPort adapters call them
// with the root's mutable clarificationPauseBudget so white-box budget tests
// keep overriding the window.

// clarifySendHandle keeps the wire params (a root map) and the optional Feishu
// run on the root side of the durable ClarifySend seam.
type clarifySendHandle struct {
	s       *Service
	machine string
	params  map[string]any
	run     *channel.Run
}

func (h *clarifySendHandle) Send(ctx context.Context) error {
	return h.s.sendOnce(ctx, h.machine, h.params)
}

func (h *clarifySendHandle) StartRun() {
	if h.run != nil {
		h.s.startChannelRun(h.run)
	}
}

func (h *clarifySendHandle) RunID() string {
	if h.run != nil {
		return h.run.ID
	}
	return ""
}

// prepareClarifySend builds the exact conversation send params and, for a
// Feishu origin, the channel watcher run. The param map stays in the root.
func (s *Service) prepareClarifySend(ctx context.Context, ix proto.Interaction, text, clientMsgID, id string, origin *approvaldurable.ClarificationOrigin) (approvaldurable.ClarifySend, error) {
	questionParams := map[string]any{"session_id": ix.SessionID, "text": text, "client_msg_id": clientMsgID}
	if token := assistantwire.ClarificationProofOf(ctx); token != "" {
		questionParams[assistantwire.ClarificationProofParam] = token
		questionParams[assistantwire.ClarificationInteractionParam] = id
	}
	params, err := s.SendParams(withClarifyingCard(ctx, id), SendParams{MachineID: ix.MachineID, SessionID: ix.SessionID, Params: questionParams, VerbatimText: true})
	if err != nil {
		return nil, err
	}
	var run *channel.Run
	if origin != nil && origin.Channel == channel.Feishu {
		// Base is captured before the owner's message, as for every channel run:
		// the watcher must read this question's answer, not an older turn.
		base := s.lastBase(ctx, ix.MachineID, ix.SessionID)
		run = &channel.Run{ID: "approval-" + id + "-" + randomHex(4), Channel: channel.Feishu,
			MachineID: ix.MachineID, SessionID: ix.SessionID, TargetKind: channel.TargetConversation,
			ReplyTo: origin.MessageID, Started: time.Now().UTC(), Base: base.seq, BaseHistory: base.history,
			MsgIDs: []string{clientMsgID}, Ext: map[string]string{"clarify": id, "chat": origin.ChatID}}
	}
	return &clarifySendHandle{s: s, machine: ix.MachineID, params: params, run: run}, nil
}

type approvalEndHandledKey struct{}

// Detached continuation consume and restored-card adapters.
// wrapEditedExecutionError appends the owner's approved edited_text notice to a downstream execution error.
var wrapEditedExecutionError = commandgate.WrapEditedExecutionError

// consumeDetachedGrant adapts the book's ordered matching and single-consume
// persistence to the root's approval journal and inline-result retirement.
func (s *Service) consumeDetachedGrant(ctx context.Context, ix proto.Interaction) (proto.Resolution, bool, error) {
	// The journal lookup records the winning candidate's entry so the inline
	// retire hook can remove that same record. Consume calls the lookup at most
	// once for the candidate it goes on to consume.
	var journal approvaldurable.JournalEntry
	return s.approvals.Detached.Consume(ctx, s.store(), ix,
		func(ctx context.Context, id, fingerprint string, createdAt time.Time) (string, string, bool, bool, error) {
			entry, found, err := s.approvals.GrantRecord(journalPort(s), ctx, id, fingerprint, createdAt)
			journal = entry
			return entry.Status, entry.Result, entry.Finalized, found, err
		},
		func(ctx context.Context, sessionID, id string, matchContinuation func(digest string, cutoff time.Time) bool) {
			s.retireInlineApprovalResult(ctx, sessionID, id, matchContinuation, journal)
		},
	)
}

// A late release acknowledgement can arrive while the manager still has only
// the durable card. Read the journal only for a pending detachable command.
func (s *Service) detachedNodeEndAfterRelease(ctx context.Context, ix proto.Interaction) (bool, error) {
	if !ix.Detachable || !ix.Resumable {
		return false, nil
	}
	entry, found, err := s.approvals.Record(journalPort(s), ctx, ix)
	return approvaldurable.NodeEndAfterRelease(ix, entry, found), err
}

// prepareRestoredDetached runs before the validated pending card is visible.
// Journaled commands use their retained deadline and late-decision path. Leave
// terminal and unreconstructable journal entries to the startup finalizer.
func (s *Service) prepareRestoredDetached(p *pending, stored proto.Interaction, entry approvaldurable.JournalEntry) bool {
	if !p.ix.Detachable || entry.ID == "" {
		return true
	}
	if !entry.MatchesStored(stored) {
		return true // another pending occurrence reused the runtime ID
	}
	if !p.ix.CreatedAt.Equal(stored.CreatedAt) || !entry.CanResumeDetached(stored) || !entry.WaitingUntil.After(time.Now()) {
		return false
	}
	p.ix.ExpiresAt = stored.ExpiresAt
	runCtx := s.runCtx()
	a := s.detachedApproval(runCtx, p.ix)
	a.Clarified, a.Waiting = true, true
	a.DecisionDeadline = p.ix.ExpiresAt
	close(a.Release)
	p.prepared = a
	a.DecisionTimer = time.AfterFunc(time.Until(a.DecisionDeadline), func() {
		if runCtx.Err() == nil {
			clarifyFlow.ExpirePreparedGen(clarifyPortFor(s), p, 0)
		}
	})
	return true
}

func (s *Service) detachedApproval(ctx context.Context, ix proto.Interaction) *approvaldurable.Prepared {
	state := &approvaldurable.Prepared{Caller: ctx, Release: make(chan struct{}), Deliveries: map[string]approvaldurable.ClarifyDelivery{}}
	state.Op = approvalops.Operation{
		Denied:     "The owner denied this command. Nothing was executed. Do not retry it or create another approval for the same call.",
		Unanswered: "The approval ended without an owner Allow. Nothing was executed; do not retry unless the owner asks.",
		Apply: func(applyCtx context.Context, r proto.Resolution) (string, error) {
			s.fleet.mu.Lock()
			continued := state.Clarified
			s.fleet.mu.Unlock()
			if !continued {
				if r.Remembered {
					return "A newer Always allow covers this exact command through the original hook.", nil
				}
				return "The owner allowed this exact command through the original hook.", nil
			}
			if r.Remembered {
				// A newer explicit Always decision covers this sibling card. Its
				// late card must not mint another one-time grant or ask the model to
				// repeat a call that a later owner turn may already have run.
				state.ReportStatus = "covered"
				return "A newer Always allow covers this exact call. This older card executed nothing and requests no automatic retry; check whether the call already ran before making a later explicit call.", nil
			}
			if err := s.approvals.Detached.Put(applyCtx, s.store(), ix, r); err != nil {
				return "", fmt.Errorf("%w: %v", approvalops.ErrNotApplied, err)
			}
			state.ReportStatus = "approved"
			return cardpolicy.DetachedContinuationText(ix, r), nil
		},
	}
	return state
}

// waitDetachedCard uses the prepared-approval coordinator for its first-answer-
// wins claim, clarification, durable result delivery and short initial wait.
// Apply creates a continuation grant only after the original caller was
// released. An immediate Allow returns through the original hook and leaves no
// unused second execution behind.
func (s *Service) waitDetachedCard(ctx context.Context, ix proto.Interaction) (proto.Resolution, error) {
	state := s.detachedApproval(ctx, ix)
	res, err := s.waitInteractionPrepared(ctx, ix, state)
	if errors.Is(err, errApprovalClarifying) {
		s.fleet.mu.Lock()
		waiting := state.Waiting
		s.fleet.mu.Unlock()
		if waiting {
			return cardpolicy.WaitingResolution(ix.ID), nil
		}
		text := approvalops.ClarifyingText
		return proto.Resolution{Dismiss: true, Pending: true, ApprovalID: ix.ID, Message: text}, nil
	}
	if err != nil {
		return proto.Resolution{}, err
	}
	if state.Err != nil {
		return proto.Resolution{}, state.Err
	}
	if res.ApprovalID != "" && res.Allow != nil && *res.Allow {
		// A detached Allow is a continuation fact, never an execution permit. The
		// only Allow for a late-approved call comes from consumeDetachedGrant.
		// This also closes a resumable interaction.create replay after its grant
		// was consumed; an immediate Allow has no ApprovalID and keeps the ordinary
		// resumable-hook behavior.
		r := proto.Resolution{Dismiss: true, ApprovalID: res.ApprovalID,
			Message: "The one-time continuation for this approval was already consumed or must be consumed by its exact retry; do not replay the original approval."}
		if !res.Remembered {
			r.Reason = proto.ReasonDetachedApproved
		}
		return r, nil
	}
	return res, nil
}

const detachedApprovalResultSummary = "Terminal"

// Approval result delivery, relay retention and waiting classification.
const approvalRestartCancelledText = prompts.ApprovalRestartCancelledText

var (
	// errApprovalConversationGone is the root name for the durable flow's sentinel;
	// the relay delivery and white-box tests name it here.
	errApprovalConversationGone = approvaldurable.ErrConversationGone
	// errApprovalExecutionUncertain distinguishes a durable interrupted/unknown
	// apply from an operation that is known not to have started. A restored owner
	// claim must never turn the former into a confident cancellation or run it again.
	// It is the durable approvals' own error (internal/assistant/approvaldurable), which their claim wraps.
	errApprovalExecutionUncertain = approvaldurable.ErrExecutionUncertain
)

// The journal book, its lock/flags and the delivery/recovery state machine live
// in approvaldurable.JournalFlow (approvaldurable/journal_flow.go, #34788). The
// *Service methods below are the root's thin entry points for the call sites and
// tests that name them; the fleet/relay/history side effects stay in the methods
// further down as the flow's JournalPort callbacks.

func (s *Service) approvalJournalAborted(ctx context.Context, ix proto.Interaction) {
	s.approvals.Aborted(journalPort(s), ctx, ix)
}

// Startup and a reconnect can both start this batch. Give it its own manager
// deadline independent of the hook and of preceding scheduler recovery work.
func (s *Service) recoverManagerApprovalJournals() {
	ctx, cancel := context.WithTimeout(s.runCtx(), taskFailTimeout)
	defer cancel()
	s.approvals.Recover(journalPort(s), ctx)
}

// deliverApprovalResult hands one finalized entry to the exact conversation or
// its durable relay queue, within ctx and the writer lease fence: once the fence
// ended it neither sends nor queues. This is the JournalPort.DeliverResult
// callback; the conversation/relay mechanics stay in the root.
func (s *Service) deliverApprovalResult(ctx context.Context, a approvaldurable.JournalEntry) error {
	ctx, unfence := s.writerLease.Bind(ctx)
	defer unfence()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if a.Continuation {
		// Serialize with grant consumption through the actual conversation/queue
		// handoff. If another call consumed first, the late result must not tell
		// the model to execute that same call again (especially under Always).
		s.approvals.Detached.Lock()
		defer s.approvals.Detached.Unlock()
		// An inline consumer can retire the result after the drain took its snapshot.
		if _, found, err := s.approvals.Find(journalPort(s), ctx, a.SameResult); err != nil || !found {
			return err
		}
		pending, err := s.approvals.Detached.ContinuationPendingLocked(ctx, s.store(), a.ID, a.Fingerprint, a.UpdatedAt)
		if err != nil {
			return fmt.Errorf("check detached continuation before delivery: %w", err)
		}
		if !pending {
			a.Result = approvaldurable.ConsumedContinuationText(a.ID)
			a.Status = "consumed"
		}
	}
	if _, deleted, err := s.deletedConversation(ctx, a.MachineID, a.SessionID); err != nil {
		return fmt.Errorf("check the originating conversation's deletion record: %w", err)
	} else if deleted {
		return errApprovalConversationGone
	}
	var res struct {
		OK bool `json:"ok"`
	}
	if err := s.call(ctx, a.MachineID, DeviceSessionGet, map[string]any{"session_id": a.SessionID}, &res); err != nil {
		return err
	}
	if !res.OK {
		// session.get reads the manager's current cache. A restart, an offline
		// node, or a list that has not arrived yet says nothing about deletion.
		return errors.New("the originating conversation is not currently listed")
	}
	title := "Approval result"
	if a.Kind == proto.IxQuestion {
		title = "Question result"
	}
	msg := relayMsg{From: approvalResultFrom + a.ID, FromTitle: title, Tool: askAnswerTool,
		Text: a.Result, ApprovalResultMarker: a.ResultMarker(), At: a.UpdatedAt, Private: a.Private,
		Continuation: a.Continuation, ContinuationDigest: a.Fingerprint}
	if msg.At.IsZero() {
		msg.At = time.Now().UTC()
	}
	if msg.Continuation && msg.OnceID == "" {
		msg.OnceID = relayMsgID(a.SessionID, msg)
	}
	working, placeholder := false, false
	if c, ok := s.session(ctx, a.MachineID, a.SessionID); ok {
		working = c.Status == proto.StatusWorking || c.Starting || (a.Continuation && c.Status == proto.StatusBlocked)
		placeholder = c.LogicalPlaceholder || (c.Assistant && c.Cwd == "" && c.Space == "" && s.logicalHistory().IsLogicalOfflineRow(c))
	}
	if !working {
		if err := s.tryDirectRelay(ctx, a.MachineID, a.SessionID, &msg); err == nil {
			return nil
		} else if lost := context.Cause(ctx); errors.Is(lost, db.ErrWriterLeaseLost) {
			return lost // the fence refused it: the journal keeps it for the next pass or manager, nothing is queued
		} else if s.refusedDirect(ctx, a.MachineID, a.SessionID, msg, err) {
			return nil // a runtime conversation that cannot take it: the owner was pushed (relayRefused)
		} else if !placeholder && relayFailureOf(err) == relayFailedGone {
			return errApprovalConversationGone
		} else if !relayInDoubt(err) && !refusedForGood(err) {
			// A transient send refusal may still be retried through the durable
			// queue; an actually missing conversation was rejected above.
			s.logf("approval result %s direct send: %v; queued", a.ID, err)
		}
	}
	if lost := context.Cause(ctx); errors.Is(lost, db.ErrWriterLeaseLost) {
		return lost
	}
	return s.queueApprovalResult(a.MachineID, a.SessionID, msg)
}

// tryQueuedApprovalRelay rechecks a detached continuation at the last possible
// boundary. Grant consumption stays excluded through the actual send, including
// when an Always rule would let the requested retry execute without a prompt.
func (s *Service) tryQueuedApprovalRelay(ctx context.Context, machine, to string, original *relayMsg) (relayMsg, time.Duration, error) {
	if !original.Continuation {
		return s.tryQueuedRelay(ctx, machine, to, original)
	}
	msg := *original
	s.approvals.Detached.Lock()
	defer s.approvals.Detached.Unlock()
	id := strings.TrimPrefix(msg.From, approvalResultFrom)
	pending, err := s.approvals.Detached.ContinuationPendingLocked(ctx, s.store(), id, msg.ContinuationDigest, msg.At)
	if err != nil {
		return msg, time.Minute, fmt.Errorf("recheck queued detached continuation: %w", err)
	}
	if !pending {
		msg.Text = approvaldurable.ConsumedContinuationText(id)
		msg.ApprovalResultMarker = prompts.ApprovalResultMarker(id, "consumed", "approval", detachedApprovalResultSummary)
	}
	return s.tryQueuedRelayText(ctx, machine, to, original, msg)
}

// retireInlineApprovalResult holds the detached grant book lock through both removals. The
// journal and relay locks are acquired separately. A drain that already read
// the queued head checks that head again under relays.mu before sending it.
// matchesContinuation tests a queued relay message against the consumed grant.
func (s *Service) retireInlineApprovalResult(ctx context.Context, to, id string, matchesContinuation func(digest string, cutoff time.Time) bool, a approvaldurable.JournalEntry) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), historyTimeout)
	defer cancel()
	if a.ID != "" {
		s.approvals.RetireResult(journalPort(s), ctx, a)
	}
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.relayLocked(ctx) {
		return
	}
	q := b.st.Queue[to]
	kept := slices.DeleteFunc(q, func(m relayMsg) bool {
		return m.Continuation && m.From == approvalResultFrom+id && matchesContinuation(m.ContinuationDigest, m.At)
	})
	if len(kept) == len(q) {
		return
	}
	b.st.Queue[to] = kept
	if len(kept) == 0 {
		delete(b.st.Queue, to)
	}
	s.saveRelayBestEffortLocked()
}

// queueApprovalResult deduplicates by the stable once_id before persisting.
func (s *Service) queueApprovalResult(machine, to string, msg relayMsg) error {
	if msg.Continuation && msg.OnceID == "" {
		msg.OnceID = relayMsgID(to, msg)
	}
	b := &s.relays
	b.mu.Lock()
	if !s.relayLocked(context.Background()) {
		b.mu.Unlock()
		return errors.New("the relay queue is unavailable")
	}
	id := relayMsgID(to, msg)
	for _, old := range b.st.Queue[to] {
		if relayMsgID(to, old) == id || sameLegacyContinuationRelay(old, msg) {
			b.mu.Unlock()
			return nil
		}
	}
	msg.QueuedAt, msg.Depth = time.Now().UTC(), len(b.st.Queue[to])+1
	b.st.Queue[to] = append(b.st.Queue[to], msg)
	if err := s.saveRelayLocked(); err != nil {
		// The journal still owns this result. Do not acknowledge an in-memory-only
		// queue entry that a restart could lose; let the durable journal retry it.
		q := b.st.Queue[to]
		if len(q) == 1 {
			delete(b.st.Queue, to)
		} else {
			b.st.Queue[to] = q[:len(q)-1]
		}
		b.mu.Unlock()
		return fmt.Errorf("persist approval result relay: %w", err)
	}
	b.mu.Unlock()
	if c, ok := s.session(context.Background(), machine, to); ok {
		s.drainRelays(machine, []proto.Session{c})
	}
	return nil
}

// retainDetachedWaiting is the JournalPort.RetainDetachedWaiting callback. It
// classifies a detached candidate against the interaction record and the live fleet.
func (s *Service) retainDetachedWaiting(ctx context.Context, entry approvaldurable.JournalEntry) (bool, error) {
	if s.ownsDetachedWaiting(entry) {
		return true, nil
	}
	recorder, ok := s.store().(interactionRecorder)
	if !ok {
		return false, nil
	}
	readCtx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	rec, err := recorder.InteractionRecord(readCtx, entry.ID)
	if err != nil {
		return false, err
	}
	if rec != nil && rec.Status == "pending" && entry.CanResumeDetached(rec.Interaction) && entry.WaitingUntil.After(time.Now()) {
		return true, nil
	}
	// A reconnect can install the card and claim a timely Allow during the read.
	return s.ownsDetachedWaiting(entry), nil
}

func (s *Service) ownsDetachedWaiting(entry approvaldurable.JournalEntry) bool {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	p := s.fleet.interactions[entry.ID]
	return p != nil && p.prepared != nil && p.prepared.Waiting && entry.MatchesStored(p.ix)
}

// Display mirrors and the approval explanation route.
var defaultApprovalMirrorTools = settings.DefaultApprovalMirrorTools()

// The read-only tool catalogues and the classification/copy rules moved to
// approvaldurable/mirror.go (#34788, Stage 2 APPR-1); the root keeps the Inbox
// policy catalogues and the *Service settings/extension gathering as the seam.

func approvalMirrorToolName(name string) string { return settings.ApprovalMirrorToolName(name) }

func cleanApprovalMirrorTools(names []string) []string {
	return settings.CleanApprovalMirrorTools(names)
}

func approvalMirrorToolNames(v Settings) []string {
	if v.ApprovalMirrorTools != nil {
		return cleanApprovalMirrorTools(*v.ApprovalMirrorTools)
	}
	return slices.Clone(defaultApprovalMirrorTools)
}

func (s *Service) approvalMirrorToolAllowed(ctx context.Context, ix proto.Interaction) bool {
	v := s.settings(ctx)
	name := approvalMirrorToolName(ix.ToolName)
	custom := []string(nil)
	hasCustom := v.ApprovalMirrorTools != nil
	if hasCustom {
		custom = cleanApprovalMirrorTools(*v.ApprovalMirrorTools)
	}
	extensionKnown, extensionReadOnly := false, false
	if name != "" && s.ext != nil {
		extensionKnown, extensionReadOnly = s.ext.ToolAccess(name)
	}
	return approvaldurable.MirrorToolAllowed(name, ix, inboxReadOnlyTools, inboxReadOnlyPhoneTools,
		custom, hasCustom, extensionKnown, extensionReadOnly)
}

// approvalMirrorMain controls display copies for new cards. Existing copies keep
// following their authoritative card until that card resolves.
func (s *Service) approvalMirrorMain(ctx context.Context) bool {
	return quietOn(s.settings(ctx).ApprovalMirrorMain)
}

// assistantApprovalMirrorEligible is the boundary that persisted display intent
// may never bypass: even an existing copy belongs only to an eligible Assistant
// permission, never to an Agent, a space the main conversation may not read,
// private, nested or server-owned exact proposal card. Exact replies must target
// the authoritative owner-action book.
func (s *Service) assistantApprovalMirrorEligible(ctx context.Context, ix proto.Interaction) bool {
	// Keep the structural short-circuit ahead of the policy lookups exactly as before.
	if ix.Kind != proto.IxPermission || ix.Private || ix.OwnerProposal || ix.SessionID == "" || ix.MirrorOf != "" {
		return false
	}
	return approvaldurable.MirrorEligible(ix, s.ixPolicy(ctx, ix).DenyMainRead, s.ixInAssistant(ctx, ix))
}

// nonMainAssistantPermission is the narrow routing boundary shared by the main
// conversation copy and the bot's direct chat. Only owner-decision write tools
// opt in. Agent sessions, private cards, spaces the main conversation may not
// read, questions and display copies themselves never opt in. Existing main
// copies bypass this new-card filter until their authoritative operation ends.
func (s *Service) nonMainAssistantPermission(ctx context.Context, ix proto.Interaction) bool {
	if !s.assistantApprovalMirrorEligible(ctx, ix) || !s.approvalMirrorToolAllowed(ctx, ix) {
		return false
	}
	v := s.settings(ctx)
	if v.Main == "" || ix.SessionID != v.Main {
		return true
	}
	mainMachine := s.confirmedMainMachine(ctx, v)
	return mainMachine != "" && ix.MachineID != mainMachine
}

// approvalMirrorHub reports whether this hub understands display-copy identity,
// validation, normalization and synchronized withdrawal. An older hub receives
// only the authoritative card and keeps its existing behavior.
func (s *Service) approvalMirrorHub(ctx context.Context) bool {
	hello, err := s.hub.Hello(ctx)
	return err == nil && hello.ApprovalMirrors
}

// mainApprovalMirror returns the display-only copy for ix. Only the hub keeps
// this copy; the manager's pending map, decision boundary and aggregate counts
// continue to contain just the authoritative interaction. MirrorMain preserves
// an already-created copy after the preference changes or either side restarts.
func (s *Service) mainApprovalMirror(ctx context.Context, ix proto.Interaction) (proto.Interaction, bool) {
	if !s.assistantApprovalMirrorEligible(ctx, ix) || !s.approvalMirrorHub(ctx) {
		return proto.Interaction{}, false
	}
	if !ix.MirrorMain && (!s.approvalMirrorMain(ctx) || !s.nonMainAssistantPermission(ctx, ix)) {
		return proto.Interaction{}, false
	}
	v := s.settings(ctx)
	mainMachine := s.confirmedMainMachine(ctx, v)
	if v.Main == "" || mainMachine == "" {
		return proto.Interaction{}, false
	}
	return approvaldurable.BuildMirrorInteraction(ix, mainMachine, v.Main), true
}

// sameApprovalOccurrence distinguishes a resumed card from a later operation whose runtime reused its ID.
func sameApprovalOccurrence(a, b proto.Interaction) bool { return askround.SameOccurrence(a, b) }

// sameDurableApprovalOccurrence is the strict-finalization counterpart.
func sameDurableApprovalOccurrence(a, b proto.Interaction) bool {
	return askround.SameDurableOccurrence(a, b)
}

// recordedApprovalMirrorIntent restores both true and false for the same
// pending occurrence, together with its canonical creation time for the display
// ID. A non-resumable node-listed dialog may be relisted after startup cleanup
// cancelled its row; only the identical timestamp with no owner answer restores
// that intent. Only a genuinely new card falls back to the current setting.
func (s *Service) recordedApprovalMirrorIntent(ctx context.Context, ix proto.Interaction) (intent bool, at time.Time, found bool) {
	return approvaldurable.RestoreMirrorIntent(ctx, ix, historyTimeout,
		func(id string) (proto.Interaction, bool, bool) {
			s.fleet.mu.Lock()
			defer s.fleet.mu.Unlock()
			p := s.fleet.interactions[id]
			if p == nil {
				return proto.Interaction{}, false, false
			}
			return p.ix, true, sameApprovalOccurrence(ix, p.ix)
		}, s.store())
}

// pendingDisplayInteractions is the reconnect snapshot: authoritative pending
// operations plus their display copies, adjacent and in the same order.
func (s *Service) pendingDisplayInteractions(ctx context.Context) []proto.Interaction {
	return approvaldurable.BuildPendingDisplayInteractions(s.pendingInteractions(),
		func(ix proto.Interaction) (proto.Interaction, bool) { return s.mainApprovalMirror(ctx, ix) })
}

// approvalExplanationInput returns arguments from a currently pending owner card.
func (s *Service) approvalExplanationInput(ctx context.Context, id string, created time.Time) (string, json.RawMessage) {
	if !s.approvalPlainExplainOn(ctx) {
		return "", nil
	}
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	p := s.fleet.interactions[id]
	if p == nil || p.claimed || !p.told || !p.ix.CreatedAt.Equal(created) {
		return "", nil
	}
	ix := p.ix
	if ix.Kind != proto.IxPermission || ix.Private || ix.Secret || len(ix.Fields) != 0 || ix.EditableText != "" {
		return "", nil
	}
	return ix.ToolName, ix.ToolInput
}

func (s *Service) approvalExplanationRoute() {
	s.handle(assistantwire.RouteApprovalExplanation, cardpolicy.Handler(fullRole, s.approvalExplanationInput,
		func(ctx context.Context, req ai.Request, out any) error {
			client, _, err := s.models().ResolveDirectPurposeClientFailFast(ctx, "inbox.triage", "approval_explanation")
			if err != nil {
				return err
			}
			if client == nil {
				return errors.New("approval explanation model unavailable")
			}
			return client.JSONRequest(ctx, req, out)
		}))
}

// Result-wording forwarders kept for the root's white-box approval tests.
func approvalResultText(id, status, text string) string {
	return cardpolicy.ApprovalResultText(id, status, text)
}

func approvalResultTextWithSummary(id, status, summary, text string) string {
	return cardpolicy.ApprovalResultTextWithSummary(id, status, summary, text)
}

func questionInvalidationResultText(id, summary string) string {
	return cardpolicy.QuestionInvalidationText(id, summary)
}

func safeInteractionSummary(ix proto.Interaction) string {
	return cardpolicy.SafeInteractionSummary(ix)
}

func shouldNotifyRestartInvalidated(ix proto.Interaction) bool {
	return cardpolicy.RestartInvalidationNotified(ix)
}

func detachedContinuationText(ix proto.Interaction, r proto.Resolution) string {
	return cardpolicy.DetachedContinuationText(ix, r)
}
