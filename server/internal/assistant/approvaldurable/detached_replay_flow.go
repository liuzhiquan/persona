// Persona: layer application

package approvaldurable

import (
	"context"
	"fmt"

	"github.com/nwverse/persona/server/internal/assistant/cardpolicy"
	"github.com/nwverse/persona/server/internal/proto"
)

// DetachedReplayPort is what the recovered original-hook replay takes from the
// root. It extends the recovery port with fleet restore, waiting classification
// and the recorded occurrence/outcome reads. It is a local seam, not Host.
type DetachedReplayPort interface {
	RecoveryPort

	RestoreInteractions(ctx context.Context)
	RetainDetachedWaiting(ctx context.Context, entry JournalEntry) (bool, error)
	OwnsDetachedWaiting(entry JournalEntry) bool
	RecoverManagerApprovalJournals()
	RetryRecovery()
	CheckRecordedOccurrence(ctx context.Context, ix proto.Interaction) error
	// ReplayStoredOccurrence reads ix.ID's full stored interaction when the
	// store records interactions. ok is false without a recorder; same reports
	// whether the record is the occurrence ix names.
	ReplayStoredOccurrence(ctx context.Context, ix proto.Interaction) (stored proto.Interaction, same, ok bool, err error)
	LocalPreparedCard(id string) bool
	ReplayOutcome(id string) (proto.Resolution, bool)
	OriginalOutcomeStatus(ctx context.Context, id string) (string, error)
}

// ReplayJournal finds ix's own entry, falling back to a legacy entry that has
// only the update-time cutoff. The original node can replay with a fresh display
// timestamp, so the exact stored call's creation time decides the match.
func (f *journalFlow) ReplayJournal(p DetachedReplayPort, ctx context.Context, ix proto.Interaction) (JournalEntry, bool, error) {
	entry, found, err := f.Record(p, ctx, ix)
	if found || err != nil {
		return entry, found, err
	}
	legacy, found, err := f.Find(p, ctx, func(a JournalEntry) bool {
		return a.ID == ix.ID && a.MachineID == ix.MachineID && a.SessionID == ix.SessionID &&
			a.CreatedAt.IsZero() && a.Fingerprint == ""
	})
	if !found || err != nil {
		return JournalEntry{}, false, err
	}
	rec, same, ok, readErr := p.ReplayStoredOccurrence(ctx, ix)
	if !ok || readErr != nil || !same {
		return JournalEntry{}, false, readErr
	}
	// This is the legacy fallback: the entry has no explicit occurrence time or
	// fingerprint. Match the stored call by the original update-time cutoff, not
	// by MatchesStored's WaitingUntil/CreatedAt equality, which rejects every
	// normal timestamp for a zero CreatedAt even though the old record is valid.
	return legacy, legacy.Matches(rec), nil
}

// JournaledDetachedReplay handles a recovered original before it can reach an
// Always rule or register a fresh executable operation. An active process-local
// prepared approval is not recovered: its reconnecting hook keeps the ordinary
// prepared waiter. The returned resolution is always non-executing, even if an
// older terminal database row contained an Allow.
func (f *journalFlow) JournaledDetachedReplay(p DetachedReplayPort, ctx context.Context, ix proto.Interaction) (proto.Resolution, bool, error) {
	entry, found, err := f.ReplayJournal(p, ctx, ix)
	if err != nil || !found {
		return proto.Resolution{}, false, err
	}
	// An original hook may reconnect before either startup pass. It has
	// already released its turn and must never spend the continuation itself.
	if !entry.Live && entry.UnansweredDetached() {
		waiting, err := p.RetainDetachedWaiting(ctx, entry)
		if err == nil && waiting && !p.OwnsDetachedWaiting(entry) {
			// An original hook can arrive before either startup pass. Complete
			// journal finalization before asking fleet restore to expose the card.
			f.Mu.Lock()
			ready := f.RecoveryDone
			f.Mu.Unlock()
			if ready {
				p.RestoreInteractions(ctx)
			} else {
				p.RecoverManagerApprovalJournals()
			}
			// Restoration may have taken the card past its original deadline or
			// observed a terminal row while finalizing the batch.
			waiting, err = p.RetainDetachedWaiting(ctx, entry)
		}
		if err != nil {
			p.Logf("defer restoring detached approval %s: %v", ix.ID, err)
			p.RetryRecovery()
		}
		if err != nil || waiting {
			if p.OwnsDetachedWaiting(entry) {
				return cardpolicy.WaitingResolution(ix.ID), true, nil
			}
			return proto.Resolution{Dismiss: true, Pending: true, ApprovalID: ix.ID,
				Message: "The approval is being restored. The command has not executed. Wait for the owner’s decision."}, true, nil
		}
	}
	if err := p.CheckRecordedOccurrence(ctx, ix); err != nil {
		return proto.Resolution{}, true, err
	}
	if p.LocalPreparedCard(ix.ID) {
		return proto.Resolution{}, false, nil
	}
	f.Mu.Lock()
	done := f.RecoveryDone
	if !done {
		// Recovery will release delivery after its complete batch is final. Until
		// then, finalizing this replay must not start a drain of its siblings.
		f.Recovering = true
	}
	f.Mu.Unlock()
	if !done {
		if err := f.FinishRecoveredEntry(p, entry); err != nil {
			return proto.Resolution{}, true, err
		}
	}
	r, ended := p.ReplayOutcome(ix.ID)
	if !ended {
		r = proto.Resolution{Reason: "assistant_restarted"}
	}
	r.Allow, r.Approve, r.Pending = nil, nil, false
	r.Dismiss, r.ApprovalID = true, ix.ID
	if entry.Continuation && entry.Status == "approved" {
		r.Reason = proto.ReasonDetachedApproved
	}
	return r, true, nil
}

// DetachedOriginalReplay identifies the original resumable request whose card has
// a late grant or any recorded terminal outcome. The unused grant is enough
// while the outcome write is still in flight; history then prevents an Always
// rule from replacing the original Allow, Deny, expiry or failed outcome.
func (f *journalFlow) DetachedOriginalReplay(p DetachedReplayPort, ctx context.Context, ix proto.Interaction) (bool, error) {
	if !ix.Resumable {
		return false, nil
	}
	unused, err := f.Detached.Has(ctx, p.Store(), ix.ID)
	if err != nil {
		return false, err
	}
	if unused {
		return true, nil
	}
	_, journaled, err := f.Record(p, ctx, ix)
	if err != nil {
		return false, err
	}
	if journaled {
		return true, nil
	}
	status, err := p.OriginalOutcomeStatus(ctx, ix.ID)
	if err != nil {
		return false, fmt.Errorf("read the original detached approval outcome: %w", err)
	}
	return status != "" && status != "pending", nil
}

// NodeEndAfterRelease reports whether a late release acknowledgement found the
// pending detachable command's durable journal.
func NodeEndAfterRelease(ix proto.Interaction, entry JournalEntry, found bool) bool {
	return found && entry.MatchesStored(ix) &&
		(entry.CanResumeDetached(ix) || entry.Status == "applying" || entry.Result != "")
}
