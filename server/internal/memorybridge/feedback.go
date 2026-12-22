package memorybridge

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/extmgr"
)

const (
	// TriggerTopicClose is a resolved conversation topic or a board version
	// change that carries a resolution. It is delayed, never per chat turn.
	TriggerTopicClose = "topic_close"
	// TriggerPreCompact flushes resolved topics before a context compaction.
	TriggerPreCompact = "pre_compact"

	feedbackBatchMost = 32
)

// Record delivers resolved decisions in delayed batches. It never sends
// mid-discussion turns: callers may use only topic_close or pre_compact. Replays
// of a concluded decision return replayed > 0 and do not call the provider.
// Transport failures are returned for the caller's audit log but never affect
// the conversation send path.
func (s *Service) Record(ctx context.Context, trigger string, decisions []Decision) (sent, replayed int, err error) {
	if trigger != TriggerTopicClose && trigger != TriggerPreCompact {
		return 0, 0, ErrInvalidTrigger
	}
	byConversation := map[string][]Decision{}
	conversations := make([]string, 0)
	for _, decision := range decisions {
		if !decision.grant.valid {
			return 0, 0, ErrInvalidDecision
		}
		if !s.spaceAllowed(ctx, decision.grant.space) {
			continue
		}
		if decision.grant.domain == "life" && !decision.grant.ownerPrivate {
			continue
		}
		id := decision.grant.conversationID
		if _, seen := byConversation[id]; !seen {
			conversations = append(conversations, id)
		}
		byConversation[id] = append(byConversation[id], decision)
	}
	sort.Strings(conversations)
	for _, conversation := range conversations {
		group := byConversation[conversation]
		for start := 0; start < len(group); start += feedbackBatchMost {
			end := min(start+feedbackBatchMost, len(group))
			chunk := group[start:end]
			for _, verified := range []bool{true, false} {
				authGroup := make([]Decision, 0, len(chunk))
				for _, decision := range chunk {
					if decision.ownerVerified == verified {
						authGroup = append(authGroup, decision)
					}
				}
				if len(authGroup) == 0 {
					continue
				}
				n, repeated, callErr := s.recordGroup(ctx, trigger, conversation, authGroup, verified)
				sent += n
				replayed += repeated
				if callErr != nil {
					err = errors.Join(err, callErr)
				}
			}
		}
	}
	return sent, replayed, err
}

func (s *Service) recordGroup(ctx context.Context, trigger, conversation string, decisions []Decision, verified bool) (sent, replayed int, err error) {
	release, err := s.acquireSession(ctx, conversation)
	if err != nil {
		return 0, replayed, err
	}
	defer release()

	book, err := s.loadReceipts(ctx, conversation)
	if err != nil {
		return 0, 0, err
	}
	pending := make([]Decision, 0, len(decisions))
	keys := make([]string, 0, len(decisions))
	seen := make(map[string]bool, len(decisions))
	for _, decision := range decisions {
		key := decision.eventKey()
		if doneReceipt(book[key]) || seen[key] {
			replayed++
			continue
		}
		seen[key] = true
		pending = append(pending, decision)
		keys = append(keys, key)
	}
	if len(pending) == 0 {
		return 0, replayed, nil
	}

	events := make([]wire.MemoryLedgerFeedbackEvent, 0, len(pending))
	for i, decision := range pending {
		domain := decision.grant.domain
		if domain == "" {
			domain = "general"
		}
		event := wire.MemoryLedgerFeedbackEvent{
			IdempotencyKey: keys[i],
			EventType:      wire.MemoryFeedbackEventTypeConfirmedDecision,
			Domain:         domain,
			OriginSpace:    decision.grant.space,
			RecordedAt:     decision.recordedAt.Format(time.RFC3339),
			SourceRef:      decision.sourceRef(),
			ConfirmedDecision: &wire.MemoryConfirmedDecision{
				Topic:       decision.topic(),
				Proposition: decision.proposition(),
				Commitment:  "hard_decision",
				SpeechAct:   "decide",
			},
		}
		if verified {
			event.OwnerQuote = oneLine(decision.ownerQuote, 240)
		}
		events = append(events, event)
	}

	auth := wire.MemoryFeedbackAuth{HubVerified: verified}
	if verified {
		auth.ActorRole = wire.MemoryFeedbackActorRoleOwner
		auth.OriginType = wire.MemoryFeedbackOriginTypeDirectUserTurn
	} else {
		auth.ActorRole = wire.MemoryFeedbackActorRoleAssistant
		auth.OriginType = wire.MemoryFeedbackOriginTypeAssistantSummary
	}
	params := wire.MemoryLedgerFeedbackParams{
		BatchID:   wire.MemoryBatchID(feedbackBatchID(trigger, keys)),
		SessionID: wire.MemoryBriefSessionID(sessionCoordinate(conversation)),
		Trigger:   wire.MemoryFeedbackTrigger(trigger),
		EmittedAt: s.now().UTC().Format(time.RFC3339),
		Auth:      auth,
		Events:    events,
	}
	provider := s.provider()
	if provider == nil {
		return 0, replayed, nil
	}
	result, callErr := provider.MemoryLedgerFeedback(ctx, "", params)
	if callErr != nil {
		switch {
		case errors.Is(callErr, extmgr.ErrMemoryProviderMissing),
			errors.Is(callErr, extmgr.ErrMemoryMethodUndeclared),
			errors.Is(callErr, extmgr.ErrMemoryMethodUnknown):
			// Older programs and providers that never declared feedback stay
			// silent and are not retried inside this trigger.
			return 0, replayed, nil
		default:
			s.logf("memory feedback delivery failed (trigger=%s): %v", trigger, callErr)
			for _, key := range keys {
				book[key] = receiptValue(s.now(), "failed", 0, 0)
			}
			if auditErr := s.saveReceipts(ctx, conversation, book); auditErr != nil {
				err = errors.Join(callErr, auditErr)
			} else {
				err = callErr
			}
			return 0, replayed, err
		}
	}

	switch result.Mode {
	case "shadow", "on":
		// The receipt below makes later topic-close and pre-compact triggers
		// replay-only. Rejected events are terminal for this same payload too.
	default:
		// off and unknown future modes are forward-compatible: no error and no
		// terminal receipt, so a later enabled generation can accept the same
		// deterministic batch and event keys.
		return 0, replayed, nil
	}

	if result.Accepted == 0 && result.Deduped == 0 && len(result.Rejected) == 0 {
		callErr := fmt.Errorf("%w: empty feedback receipt", extmgr.ErrMemoryResponseInvalid)
		s.logf("memory feedback rejected an empty receipt (trigger=%s)", trigger)
		for _, key := range keys {
			book[key] = receiptValue(s.now(), "failed", 0, 0)
		}
		auditErr := s.saveReceipts(ctx, conversation, book)
		return 0, replayed, errors.Join(callErr, auditErr)
	}

	for _, key := range keys {
		book[key] = receiptValue(s.now(), "done", result.Accepted, result.Deduped)
	}
	if auditErr := s.saveReceipts(ctx, conversation, book); auditErr != nil {
		return len(pending), replayed, auditErr
	}
	s.logf("memory feedback delivered (trigger=%s, events=%d, accepted=%d, deduped=%d, rejected=%d, mode=%s)",
		trigger, len(pending), result.Accepted, result.Deduped, len(result.Rejected), result.Mode)
	return len(pending), replayed, nil
}

func feedbackBatchID(trigger string, keys []string) string {
	sorted := append([]string(nil), keys...)
	sort.Strings(sorted)
	parts := append([]string{"batch", trigger}, sorted...)
	return "memfb_" + digest(parts...)[:48]
}
