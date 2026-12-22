// Persona: layer application

package approvaldurable

import (
	"context"
	"fmt"
	"time"

	approvalops "github.com/nwverse/persona/server/internal/approval"
	"github.com/nwverse/persona/server/internal/assistant/cardanswer"
	"github.com/nwverse/persona/server/internal/assistant/cardpolicy"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

// RecoveryPort is the resolve flow plus the bounded history read the recovery
// finalizer needs. The root's resolvePort implements it; it is a local seam, not
// the capped Host.
type RecoveryPort interface {
	ResolvePort
	HistoryTimeout() time.Duration
	// InstallRecoveredPrepared attaches the synthetic restart-cancelled state to
	// a live card that had none, under the fleet lock.
	InstallRecoveredPrepared(card ClarifyCard, prepared *Prepared)
}

// FinishRecoveredEntry closes only the journal's occurrence. A different live
// occurrence is never claimed. With no matching live card, the fleet mutex stays
// held through the strict database write so restoreInteractions cannot validate a
// pending snapshot and then reinstall it after recovery closes it. A live owner
// claim wins over restart-generated delivery text; recovery then retries after
// that claim's honest outcome is durable instead of writing a competing
// cancellation or blocking the complete delivery batch forever.
func (f *journalFlow) FinishRecoveredEntry(p RecoveryPort, entry JournalEntry) error {
	current, found, err := f.Current(p, context.Background(), entry)
	if err != nil || !found {
		return err
	}
	if current.Finalized {
		return nil
	}
	entry = current
	id := entry.ID
	historyStatus, journalStatus, text, restartCancelled := RecoveredOutcome(entry)
	r := proto.Resolution{Dismiss: true, Reason: "assistant_restarted"}
	if journalStatus == "denied" {
		allow := false
		r = proto.Resolution{Allow: &allow, Reason: "assistant_restarted"}
	}
	if historyStatus == "expired" {
		// Match live finishPrepared expiry semantics. Persisting the synthetic
		// restart dismissal here would replay an expired card as merely dismissed.
		r = proto.Resolution{Dismiss: true, Reason: proto.DismissedExpired}
	}
	by := cardanswer.EndedBy(historyStatus, &r)
	if restartCancelled {
		by = db.EndedByCleared
	}
	p.FleetLock()
	card := p.CardByID(id)
	if card != nil && !entry.MatchesStored(*card.IxPtr()) {
		card = nil
	}
	if card == nil {
		candidate := entry.JournalInteraction()
		if recorder, ok := p.Store().(interactionRecorder); ok {
			readCtx, cancel := context.WithTimeout(context.Background(), p.HistoryTimeout())
			rec, readErr := recorder.InteractionRecord(readCtx, entry.ID)
			cancel()
			if readErr != nil {
				p.FleetUnlock()
				return readErr
			}
			if rec != nil && entry.MatchesStored(rec.Interaction) {
				// Use the complete stored call when it is the same occurrence. A
				// tombstone deliberately has no tool arguments and must not be
				// mistaken for a different fingerprint.
				candidate = rec.Interaction
				if rec.Status != "pending" {
					matches := rec.Status == historyStatus
					if rec.Status == "resolved" {
						matches = cardpolicy.RecoveredTerminalStatus(rec.Interaction, rec.Status, rec.Resolution) == journalStatus
					}
					if !matches && !(journalStatus == "failed" && rec.Status == "cancelled") {
						entry, err = f.AdoptRecoveredTerminal(p, context.Background(), entry, rec.Interaction, rec.Status, rec.Resolution)
						if err != nil {
							p.FleetUnlock()
							return err
						}
					}
					p.FleetUnlock()
					return f.Finalized(p, context.Background(), entry)
				}
			}
		}
		err := p.RecordEndOccurrenceStrictBy(candidate, historyStatus, by, &r)
		p.FleetUnlock()
		if err != nil {
			return err
		}
		return f.Finalized(p, context.Background(), entry)
	}
	p.FleetUnlock()
	p.FleetLock()
	if !p.CardCurrent(card) {
		p.FleetUnlock()
		return fmt.Errorf("interaction %s changed occurrence during recovery", id)
	}
	if card.Claimed() {
		p.FleetUnlock()
		return fmt.Errorf("interaction %s has an owner claim still finalizing", id)
	}
	if card.Prepared() != nil {
		p.FleetUnlock()
		if !(ResolveFlow{}).EndPreparedIfBy(p, card, historyStatus, "", text, nil, by) {
			return fmt.Errorf("interaction %s has an owner claim still finalizing", id)
		}
	} else {
		a := &Prepared{Terminal: true, Clarified: true, Result: r,
			Outcome: approvalops.Outcome{Text: text}, ReportStatus: journalStatus, FinalStatus: historyStatus}
		card.SetClaimed(true)
		card.SetResolution(&r)
		card.SetEndedBy(by)
		card.SetExpired(historyStatus == "expired")
		if card.Resolved() == nil {
			card.SetResolved(make(chan struct{}))
		}
		p.InstallRecoveredPrepared(card, a)
		p.FleetUnlock()
		_ = ResolveFlow{}.FinishPrepared(p, card, historyStatus)
	}
	if err := p.RecordEndOccurrenceStrictBy(*card.IxPtr(), historyStatus, by, &r); err != nil {
		return err
	}
	return f.Finalized(p, context.Background(), entry)
}
