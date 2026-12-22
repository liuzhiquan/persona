// Persona: layer application

package approvaldurable

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	approvalops "github.com/nwverse/persona/server/internal/approval"
	"github.com/nwverse/persona/server/internal/assistant/commandgate"
	"github.com/nwverse/persona/server/internal/assistant/outboundtext"
	"github.com/nwverse/persona/server/internal/assistant/outboundvoice"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// MessageSendInput is one approved outward message_send's canonical arguments.
type messageSendInput struct {
	Channel           string                 `json:"channel"`
	Target            string                 `json:"target"`
	Text              string                 `json:"text"`
	Mentions          []outboundtext.Mention `json:"mentions,omitempty"`
	ReplyTo           string                 `json:"reply_to,omitempty"`
	ReplyInThread     bool                   `json:"reply_in_thread,omitempty"`
	SourceAccount     string                 `json:"source_account,omitempty"`
	Key               string                 `json:"idempotency_key"`
	MsgType           string                 `json:"msg_type,omitempty"`
	SingleAsk         string                 `json:"single_ask,omitempty"`
	SourceFacts       []string               `json:"source_facts,omitempty"`
	PriorThreadRef    string                 `json:"prior_thread_ref,omitempty"`
	AllowLong         bool                   `json:"allow_long,omitempty"`
	AllowTruncatedURL bool                   `json:"allow_truncated_url,omitempty"`
	Purpose           string                 `json:"purpose,omitempty"`
	Verbatim          bool                   `json:"verbatim,omitempty"`
}

// MessageSendInput names the root's message_send arguments while the live card
// builder still lives there. The concrete struct stays unexported for the
// application-record ratchet.
type MessageSendInput = messageSendInput

type messageSendDurableMeta struct {
	SendID                string                              `json:"send_id"`
	EventID               string                              `json:"outbound_event_id,omitempty"`
	Identity              string                              `json:"identity"`
	Scenario              string                              `json:"scenario"`
	PlainBotGroupRequest  bool                                `json:"plain_bot_group_request,omitempty"`
	NeedsPrivacyReview    bool                                `json:"needs_privacy_review,omitempty"`
	PrepHasCapOutbound    bool                                `json:"prep_has_cap_outbound,omitempty"`
	PrepErr               bool                                `json:"prep_err,omitempty"`
	DefaultSender         proto.SenderKey                     `json:"default_sender,omitempty"`
	PrepOptions           []assistantwire.InboxOutboundOption `json:"prep_options,omitempty"`
	PrepCanonicalTargets  []string                            `json:"prep_canonical_targets,omitempty"`
	LintReport            *proto.VoiceLintReport              `json:"lint_report,omitempty"`
	TelemetryLintReport   *proto.VoiceLintReport              `json:"telemetry_lint_report,omitempty"`
	ComposeAnnotated      bool                                `json:"compose_annotated,omitempty"`
	DraftSHA256           string                              `json:"draft_sha256,omitempty"`
	PayloadHashVersion    int                                 `json:"payload_hash_version,omitempty"`
	DraftRendererVersion  string                              `json:"draft_renderer_version,omitempty"`
	FrozenEditableText    string                              `json:"frozen_editable_text,omitempty"`
	FrozenDraftMentions   []connectorwire.OutboundMention     `json:"frozen_draft_mentions,omitempty"`
	BaselineDraftHash     string                              `json:"baseline_draft_hash,omitempty"`
	DraftPayloadHash      string                              `json:"draft_payload_hash,omitempty"`
	ApprovedPayloadHash   string                              `json:"approved_payload_hash,omitempty"`
	ApprovedOptions       []outboundvoice.FrozenOptionPayload `json:"approved_options,omitempty"`
	UnresolvedEntityCount int                                 `json:"unresolved_entity_count,omitempty"`
	SourceFacts           string                              `json:"source_facts,omitempty"`
	ToneCard              proto.ToneCardRef                   `json:"tone_card,omitzero"`
}

// MessageSendDurableMeta names the frozen preparation/audit metadata at the root's
// card builder and wire adapter.
type MessageSendDurableMeta = messageSendDurableMeta

// outboundApprovalState is the audit identity of one approved send, carried on the
// context to the transport boundary and recorded with the outbound row.
type outboundApprovalState struct {
	ID, Kind, Surface, Scenario, Identity, Machine, Session, Thread, EditedFrom, SelectedSender, Decision, Todo, ReplyTo, Recipient, Draft string
	AccountScope, RendererVersion, DraftPayloadHash, ApprovedPayloadHash, SentPayloadHash, EventID, ResolvedTarget, InboxItemID            string
	UnresolvedEntityCount, SuggestionVersion                                                                                               int
	ReplyInThread, LegacyNoPayloadHash                                                                                                     bool
	TargetKind                                                                                                                             connectorwire.TargetKind
	OriginKind                                                                                                                             connectorwire.SentOriginKind
	VoiceTier                                                                                                                              connectorwire.VoiceTier
	LintReport                                                                                                                             *proto.VoiceLintReport
	EditReason                                                                                                                             proto.VoiceLintEditReason
	ToneCard                                                                                                                               proto.ToneCardRef
}

// OutboundApproval names the audit payload at the root's transport and tests.
type OutboundApproval = outboundApprovalState

type outboundApprovalKey struct{}

// OutboundApprovalKey is the context key the root's send path and tests use.
type OutboundApprovalKey = outboundApprovalKey

// WithOutboundApproval attaches the approved send's audit identity to a transport ctx.
func WithOutboundApproval(ctx context.Context, a OutboundApproval) context.Context {
	return context.WithValue(ctx, outboundApprovalKey{}, a)
}

// OutboundApprovalFromContext returns the approved send audit identity on ctx.
func OutboundApprovalFromContext(ctx context.Context) (OutboundApproval, bool) {
	a, ok := ctx.Value(outboundApprovalKey{}).(OutboundApproval)
	return a, ok
}

// MessageSendPort is what the approved message-send execution takes from the root:
// fresh configuration, the transport and the audit sender, and the conversation
// policy/rule side effects. It is a local seam, not the capped Host interface.
type MessageSendPort interface {
	platform.Base

	OutboundSendBlocked(ctx context.Context, machine, session string) bool
	InboxConfigFresh(ctx context.Context) (assistantwire.InboxConfig, error)
	OutboundIdentity(ctx context.Context) (string, error)
	OutboundPreTransportError(err error) bool
	ToneCardFor(text string, card proto.ToneCardRef) proto.ToneCardRef
	OwnerMessageSendDecided(ctx context.Context, machine, session, channel, target, scenario, identity string, approved bool, interactionID string)
	StandingLock()
	StandingUnlock()
	ConnectorReply(ctx context.Context, source string, reply connector.InboxReply, sendID string) (bool, error)
	SendPreparedOutbound(ctx context.Context, chosen *assistantwire.InboxOutboundOption, channel, dispatchTarget, sendText, auditText, sendID string, mentions []connectorwire.OutboundMention, replyTo string, replyInThread bool, approval OutboundApproval) (bool, error)
}

type messageSendFlow struct{}

// MessageSendFlow is the stateless approved message-send execution.
type MessageSendFlow = messageSendFlow

func (f messageSendFlow) Apply(p MessageSendPort,
	applyCtx context.Context,
	machine, session, cardID string,
	in MessageSendInput,
	meta MessageSendDurableMeta,
	prepared outboundtext.Message,
	res proto.Resolution,
	liveCard bool,
	recordFailure func(error),
) (string, error) {
	fail := func(err error) {
		if recordFailure != nil {
			recordFailure(err)
		}
	}
	if p.OutboundSendBlocked(applyCtx, machine, session) {
		err := errors.New("this conversation cannot send outward messages")
		fail(err)
		return "", fmt.Errorf("%w: %w", approvalops.ErrNotApplied, err)
	}
	autonomousSend := !meta.NeedsPrivacyReview && meta.Identity == "bot" && proto.AutonomousAllowed(outboundvoice.MessageSendAutonomousInteraction(meta.NeedsPrivacyReview, meta.PrepOptions, meta.DefaultSender), res, time.Now())
	if (!res.UserAllowed() && !autonomousSend) || (meta.NeedsPrivacyReview && res.Remembered) {
		err := errors.New("the owner did not approve: nothing was sent.")
		fail(err)
		return "", fmt.Errorf("%w: %w", approvalops.ErrNotApplied, err)
	}
	legacyNoHash := !liveCard && meta.PayloadHashVersion == 0 && meta.DraftRendererVersion == "" && meta.FrozenEditableText == "" && meta.DraftPayloadHash == "" && meta.ApprovedPayloadHash == "" && len(meta.ApprovedOptions) == 0 && meta.UnresolvedEntityCount == 0
	if legacyNoHash {
		p.Logf("outbound: legacy durable message_send %s has no payload hash commitment", cardID)
	}
	baselineEditable, vErr := outboundvoice.ValidatePreparedMessageSendResolution(
		legacyNoHash, in.Channel, in.Target, in.ReplyTo, in.ReplyInThread, string(meta.DefaultSender), in.SourceAccount,
		meta.DraftSHA256, prepared.EditableText, meta.DraftRendererVersion, meta.FrozenEditableText, meta.FrozenDraftMentions,
		meta.ApprovedPayloadHash, meta.LintReport, meta.SourceFacts, res,
	)
	if vErr != nil {
		fail(vErr)
		return "", fmt.Errorf("%w: %w", approvalops.ErrNotApplied, vErr)
	}
	chosen, optErr := outboundvoice.ResolveMessageSendOptionForApproval(meta.PrepOptions, res.SelectedSender, meta.DefaultSender, autonomousSend, ErrInvalidSenderSelection)
	if optErr != nil {
		fail(optErr)
		return "", fmt.Errorf("%w: %w", approvalops.ErrNotApplied, optErr)
	}
	freshCfg, freshErr := p.InboxConfigFresh(applyCtx)
	if freshErr != nil {
		err := i18n.Err("assistant-outbound.prepare_failed")
		fail(err)
		return "", fmt.Errorf("%w: %w", approvalops.ErrNotApplied, err)
	}
	if outboundvoice.MessageSendExcludedNow(freshCfg.Visibility, in.Channel, in.Target, meta.PrepCanonicalTargets, meta.PrepOptions, chosen) {
		err := i18n.Err("assistant-outbound.larkcli_chat_excluded")
		fail(err)
		return "", fmt.Errorf("%w: %w", approvalops.ErrNotApplied, err)
	}
	initialMentions := outboundtext.PreparedMentions(prepared.Bindings)
	if !legacyNoHash {
		initialMentions = slices.Clone(meta.FrozenDraftMentions)
	}
	finalEditableText, finalWireText, survivingMentions, edited, editErr := outboundvoice.ApplyMessageSendEdit(
		prepared, baselineEditable, initialMentions, chosen, res.EditedText,
		res.Remembered, res.PlainAllowWithEditedText(), ErrInvalidEditedAnswer,
	)
	if editErr != nil {
		fail(editErr)
		return "", fmt.Errorf("%w: %w", approvalops.ErrNotApplied, editErr)
	}

	approvalKind := "card"
	if autonomousSend {
		approvalKind = "autonomous"
	}
	a := OutboundApproval{
		ID:         cardID,
		EventID:    meta.EventID,
		Kind:       approvalKind,
		Scenario:   meta.Scenario,
		Identity:   meta.Identity,
		Machine:    machine,
		Session:    session,
		LintReport: outboundvoice.TelemetryLintReportForCard(meta.TelemetryLintReport, meta.LintReport, meta.ComposeAnnotated),
		ToneCard:   p.ToneCardFor(finalEditableText, meta.ToneCard), // a tone adaptation's text names its card
	}
	if edited && res.EditReason.Valid() {
		a.EditReason = res.EditReason
	}
	var (
		already        bool
		sendErr        error
		actualChannel  = in.Channel
		actualTarget   = in.Target
		actualIdentity = meta.Identity
	)
	if len(meta.PrepOptions) == 0 {
		sendApproval := a
		sendApproval.AccountScope = in.SourceAccount
		sendApproval.DraftPayloadHash = meta.DraftPayloadHash
		sendApproval.UnresolvedEntityCount = meta.UnresolvedEntityCount
		sendApproval.LegacyNoPayloadHash = legacyNoHash
		if edited {
			sendApproval.EditedFrom = prepared.WireText
		}
		sendText := finalWireText
		if !legacyNoHash {
			resolvedText, _, rendererVer, approvedHash, editedUnresolved, hErr := outboundvoice.ResolveMessageSendApproval(in.Channel, in.Target, "", false, meta.Identity, in.SourceAccount, nil, finalEditableText, finalWireText, survivingMentions, edited, meta.ApprovedOptions)
			if hErr != nil {
				fail(hErr)
				return "", fmt.Errorf("%w: %w", approvalops.ErrNotApplied, hErr)
			}
			sendText = resolvedText
			sendApproval.RendererVersion = rendererVer
			sendApproval.ApprovedPayloadHash = approvedHash
			if edited {
				sendApproval.UnresolvedEntityCount = editedUnresolved
			}
		}
		msg := outboundConnectorMessage(in.Target, sendText)
		p.StandingLock()
		sendCtx := context.WithValue(applyCtx, outboundApprovalKey{}, sendApproval)
		already, sendErr = p.ConnectorReply(sendCtx, in.Channel, msg, meta.SendID)
		p.StandingUnlock()
	} else {
		if res.SelectedSender == "" {
			p.StandingLock()
			curIdentity, idErr := p.OutboundIdentity(applyCtx)
			p.StandingUnlock()
			if idErr != nil {
				if edited {
					idErr = commandgate.WrapEditedExecutionError(idErr, finalEditableText)
				}
				fail(idErr)
				return "", fmt.Errorf("%w: %w", approvalops.ErrNotApplied, idErr)
			}
			if curIdentity != meta.Identity {
				staleErr := i18n.Err("assistant-outbound.scope_changed")
				if edited {
					staleErr = commandgate.WrapEditedExecutionError(staleErr, finalEditableText)
				}
				fail(staleErr)
				return "", fmt.Errorf("%w: %w", approvalops.ErrStale, staleErr)
			}
		}
		sendReplyTo, sendReplyInThread, dispatchTarget, sendText, auditText, editedFrom, sendMentions, rendererVer, approvedHash, editedUnresolved, dErr := outboundvoice.ResolvePreparedMessageSendDelivery(
			legacyNoHash, in.Channel, in.Target, in.ReplyTo, in.ReplyInThread, meta.Identity, in.SourceAccount,
			chosen, prepared, baselineEditable, finalEditableText, finalWireText, survivingMentions, edited, meta.ApprovedOptions,
		)
		if dErr != nil {
			fail(dErr)
			return "", fmt.Errorf("%w: %w", approvalops.ErrNotApplied, dErr)
		}
		sendApproval := a
		sendApproval.Identity, sendApproval.SelectedSender = string(chosen.Identity), string(chosen.Key)
		sendApproval.ReplyTo, sendApproval.ReplyInThread = sendReplyTo, sendReplyInThread
		sendApproval.AccountScope, sendApproval.DraftPayloadHash = in.SourceAccount, meta.DraftPayloadHash
		sendApproval.UnresolvedEntityCount, sendApproval.LegacyNoPayloadHash = meta.UnresolvedEntityCount, legacyNoHash
		if edited {
			sendApproval.EditedFrom = editedFrom
		}
		if !legacyNoHash {
			sendApproval.RendererVersion, sendApproval.ApprovedPayloadHash = rendererVer, approvedHash
			if edited {
				sendApproval.UnresolvedEntityCount = editedUnresolved
			}
		}
		actualChannel, actualTarget, actualIdentity = chosen.Connector, dispatchTarget, string(chosen.Identity)
		already, sendErr = p.SendPreparedOutbound(applyCtx, chosen, in.Channel, dispatchTarget, sendText, auditText, meta.SendID, sendMentions, sendReplyTo, sendReplyInThread, sendApproval)
	}
	if sendErr != nil {
		if edited {
			sendErr = commandgate.WrapEditedExecutionError(sendErr, finalEditableText)
		}
		fail(sendErr)
		if outboundScopeChanged(sendErr) {
			return "", fmt.Errorf("%w: %w", approvalops.ErrStale, sendErr)
		}
		if p.OutboundPreTransportError(sendErr) {
			return "", fmt.Errorf("%w: %w", approvalops.ErrNotApplied, sendErr)
		}
		return "", sendErr
	}
	if already {
		dupErr := i18n.Err("assistant-outbound.already_delivered")
		fail(dupErr)
		return "", fmt.Errorf("%w: %w", approvalops.ErrNotApplied, dupErr)
	}
	if res.UserAllowed() && meta.PlainBotGroupRequest && !meta.PrepErr && !meta.NeedsPrivacyReview && !edited && res.EditedText == "" &&
		actualChannel == "larkcli" && actualIdentity == "bot" && actualTarget == in.Target &&
		((!meta.PrepHasCapOutbound && chosen == nil) || (chosen != nil && !outboundvoice.IsBotInviteOption(*chosen) && chosen.ChatScope == connectorwire.OutboundChatScopeGroup)) {
		p.OwnerMessageSendDecided(applyCtx, machine, session, actualChannel, actualTarget, meta.Scenario, actualIdentity, true, cardID)
	}
	if edited {
		out, _ := json.Marshal(struct {
			Sent   bool   `json:"sent"`
			Edited bool   `json:"edited"`
			Text   string `json:"text"`
		}{Sent: true, Edited: true, Text: res.EditedText})
		return string(out), nil
	}
	return `{"sent":true}`, nil
}

func outboundConnectorMessage(target, text string) connector.InboxReply {
	return connector.InboxReply{Thread: "larkcli:chat:" + target, Text: text}
}

func outboundScopeChanged(err error) bool {
	var msg *i18n.Message
	return errors.As(err, &msg) && msg.Key == "assistant-outbound.scope_changed"
}

// BuildMessageSendDurable freezes a prepared message_send's canonical arguments and
// metadata into the durable approval descriptor.
func BuildMessageSendDurable(machine, session string, in MessageSendInput, meta MessageSendDurableMeta,
	ix proto.Interaction, replacement, denied, unanswered string) *approvalops.Durable {
	rawArgs, err := json.Marshal(in)
	if err != nil {
		return nil
	}
	rawMeta, err := json.Marshal(meta)
	if err != nil {
		return nil
	}
	return outboundvoice.BuildMessageSendDurable(machine, session, rawArgs, rawMeta, meta.SendID, meta.NeedsPrivacyReview, ix, replacement, denied, unanswered)
}

// ExecuteDurableMessageSend re-reads the frozen descriptor and executes it.
func (f messageSendFlow) ExecuteDurable(p MessageSendPort, ctx context.Context, d approvalops.Durable, r proto.Resolution) (string, error) {
	if !r.UserAllowed() || (d.Private() && r.Remembered) {
		return "", fmt.Errorf("%w: owner confirmation is required", approvalops.ErrNotApplied)
	}
	var in MessageSendInput
	if err := json.Unmarshal(d.CanonicalArgs(), &in); err != nil {
		return "", fmt.Errorf("%w: invalid durable message_send args: %v", approvalops.ErrNotApplied, err)
	}
	var meta MessageSendDurableMeta
	if err := json.Unmarshal(d.Meta(), &meta); err != nil || meta.SendID == "" {
		return "", fmt.Errorf("%w: invalid durable message_send metadata", approvalops.ErrNotApplied)
	}
	prepared, err := outboundtext.Prepare(in.Text, in.Mentions)
	if err != nil {
		return "", fmt.Errorf("%w: %v", approvalops.ErrNotApplied, err)
	}
	return f.Apply(p, ctx, d.MachineID(), d.SessionID(), d.InteractionID(), in, meta, prepared, r, false, nil)
}

// DiscardDurableMessageSend records the owner's decline for a denied send card.
func DiscardDurableMessageSend(p MessageSendPort, ctx context.Context, d approvalops.Durable, status string) {
	if status != "denied" {
		return
	}
	var in MessageSendInput
	var meta MessageSendDurableMeta
	if json.Unmarshal(d.CanonicalArgs(), &in) != nil || json.Unmarshal(d.Meta(), &meta) != nil {
		return
	}
	RecordMessageSendDecline(p, ctx, d.MachineID(), d.SessionID(), d.InteractionID(), in, meta)
}

// RecordMessageSendDecline teaches the rule suggestion that this exact target was
// denied; invalid descriptors simply record nothing.
func RecordMessageSendDecline(p MessageSendPort, ctx context.Context, machine, session, cardID string,
	in MessageSendInput, meta MessageSendDurableMeta) {
	for _, target := range MessageSendDeclineTargets(meta.PlainBotGroupRequest, meta.NeedsPrivacyReview, in.Target, meta.PrepOptions, outboundvoice.ValidMessageChat) {
		p.OwnerMessageSendDecided(ctx, machine, session, "larkcli", target, meta.Scenario, "bot", false, cardID)
	}
}
