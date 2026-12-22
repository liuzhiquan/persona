package intake

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

// legacyWaterState decodes the whole old state, including auxiliary reminder
// fields and their timestamps. Unknown fields are ignored for forward
// compatibility, but a wrong type in any known field rejects the snapshot.
type legacyWaterState struct {
	Zone     string `json:"zone"`
	Sequence uint64 `json:"sequence"`
	Records  []struct {
		ID string    `json:"id"`
		At time.Time `json:"at"`
		ML int       `json:"ml"`
	} `json:"records"`
	LastReminder time.Time            `json:"last_reminder"`
	Snooze       time.Time            `json:"snooze"`
	Seen         map[string]time.Time `json:"seen"`
	Reason       string               `json:"reason"`
	Pending      *struct {
		At       time.Time `json:"at"`
		RetryAt  time.Time `json:"retry_at"`
		Attempts int       `json:"attempts"`
		Notice   struct {
			Title   string              `json:"title"`
			Body    string              `json:"body"`
			UI      string              `json:"ui"`
			ID      string              `json:"id"`
			Level   string              `json:"level"`
			State   string              `json:"state"`
			Actions []wire.NotifyAction `json:"actions"`
		} `json:"notice"`
	} `json:"pending"`
}

type parsedLegacyWater struct {
	Rows     []Entry
	Reminder ReminderState
	Zone     string
	IDs      map[EntryID]struct{}
}

func parseLegacyWater(snapshot LegacyWaterSnapshot, stage ImportStage) (parsedLegacyWater, error) {
	var state legacyWaterState
	raw := bytes.TrimSpace(snapshot.State)
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &state) != nil {
		return parsedLegacyWater{}, &ImportError{
			Stage: stage, Reason: "state must be one valid water object with valid timestamps",
			Version: snapshot.Version, Digest: DigestSnapshot(snapshot),
		}
	}
	if p := state.Pending; p != nil && (p.At.IsZero() || p.RetryAt.IsZero() ||
		p.Attempts < 1 || p.Attempts > 3 || p.Notice.UI != "water" || p.Notice.ID != "water-reminder") {
		return parsedLegacyWater{}, &ImportError{
			Stage: stage, Reason: "pending reminder is invalid",
			Version: snapshot.Version, Digest: DigestSnapshot(snapshot),
		}
	}
	out := parsedLegacyWater{
		Rows: make([]Entry, 0, len(state.Records)),
		Reminder: ReminderState{
			Last: state.LastReminder, Snooze: state.Snooze, Reason: ReminderReason(state.Reason),
		},
		Zone: state.Zone,
		IDs:  make(map[EntryID]struct{}, len(state.Records)),
	}
	amounts := make(map[EntryID]int, len(state.Records))
	for i, record := range state.Records {
		if record.ID == "" || record.At.IsZero() || record.ML < 1 || record.ML > 3000 {
			return parsedLegacyWater{}, importError(stage, i+1,
				"an id, a timestamp and 1–3000 ml are required", snapshot)
		}
		id := LegacyWaterEntryID(snapshot.StorageKey, record.ID, record.At)
		if old, exists := amounts[id]; exists {
			if old != record.ML {
				return parsedLegacyWater{}, importError(stage, i+1,
					"duplicate identity conflicts with another record at the same time", snapshot)
			}
			continue
		}
		amounts[id] = record.ML
		out.IDs[id] = struct{}{}
		out.Rows = append(out.Rows, Entry{
			ID:     id,
			Kind:   KindWater,
			Amount: AmountFromTenths(int64(record.ML) * 10),
			// Keep the parsed offset and the source zone instead of normalizing
			// the original occurrence to UTC.
			At:   record.At,
			Zone: state.Zone,
		})
		if record.At.After(out.Reminder.Last) {
			out.Reminder.Last = record.At
		}
	}
	return out, nil
}

func parseLegacySettings(snapshot LegacyWaterSnapshot, protein ProteinSettings) (Settings, error) {
	settings := DefaultSettings()
	// The old extension's untouched reminder switch defaulted to on.
	settings.Water.Remind = true
	if raw := bytes.TrimSpace(snapshot.Config); len(raw) != 0 {
		if raw[0] != '{' || json.Unmarshal(raw, &settings.Water) != nil {
			return Settings{}, &ImportError{
				Stage: ImportStageConfig, Reason: "configuration is not a valid water settings object",
				Version: snapshot.Version, Digest: DigestSnapshot(snapshot),
			}
		}
	}
	settings.Water.Remind = settings.Water.Remind && snapshot.Enabled
	settings.Protein = protein
	if settings.Validate() != nil {
		return Settings{}, &ImportError{
			Stage: ImportStageConfig, Reason: "configuration is outside the supported limits",
			Version: snapshot.Version, Digest: DigestSnapshot(snapshot),
		}
	}
	return settings, nil
}

// ImportResult describes one explicit conversion attempt.
type ImportResult struct {
	Imported int
	Total    int
	Already  bool
	Receipt  ImportReceipt
}

// ImportWater performs the owner-triggered conversion. access must allow the
// private intake write capability and confirmed must be the explicit second
// step. No legacy read occurs before both checks pass.
func (in *Intake) ImportWater(ctx context.Context, access healthapi.Access, confirmed bool) (ImportResult, error) {
	if access == nil || !access.Allows(healthapi.CapabilityIntakeWrite) {
		return ImportResult{}, ErrPermission
	}
	if !confirmed {
		return ImportResult{}, ErrImportConfirmation
	}
	if in.store == nil {
		return ImportResult{}, ErrUnavailable
	}
	if in.legacy == nil {
		return ImportResult{}, ErrLegacyUnavailable
	}

	in.commandMu.Lock()
	defer in.commandMu.Unlock()
	in.sendMu.Lock()
	defer in.sendMu.Unlock()

	currentSettings, err := in.loadSettings(ctx)
	if err != nil {
		return ImportResult{}, err
	}
	currentReminder, err := in.store.LoadReminder(ctx)
	if err != nil {
		return ImportResult{}, err
	}
	receipt, migrated, err := in.store.LoadImportReceipt(ctx)
	if err != nil {
		return ImportResult{}, err
	}

	before, err := in.legacy.ReadWater(ctx)
	if err != nil {
		return ImportResult{}, ErrLegacyUnavailable
	}
	if migrated {
		if err := verifyReceipt(receipt, before); err != nil {
			return ImportResult{}, err
		}
	}
	beforeRows, err := parseLegacyWater(before, ImportStageBefore)
	if err != nil {
		return ImportResult{}, err
	}
	legacySettings, err := parseLegacySettings(before, currentSettings.Protein)
	if err != nil {
		return ImportResult{}, err
	}

	// Validate the complete first snapshot and settings before the first write.
	added, err := in.store.ImportEntries(ctx, beforeRows.Rows)
	if err != nil {
		return ImportResult{}, err
	}

	// Stop and wait for the old writer, then read the final snapshot. A tail
	// write between the first read and shutdown is accepted once; an identity
	// or configuration change is not.
	if err := in.legacy.StopWater(ctx, before.StorageKey); err != nil {
		return ImportResult{}, &ImportError{
			Stage: ImportStageVerify, Reason: "the old water writer did not stop cleanly",
			Version: before.Version, Digest: DigestSnapshot(before),
		}
	}
	after, err := in.legacy.ReadWater(ctx)
	if err != nil {
		return ImportResult{}, &ImportError{
			Stage: ImportStageAfter, Reason: "the final snapshot could not be read",
			Version: before.Version, Digest: DigestSnapshot(before),
		}
	}
	if after.StorageKey != before.StorageKey || after.Version != before.Version ||
		!bytes.Equal(after.Config, before.Config) || after.Enabled {
		return ImportResult{}, &ImportError{
			Stage:   ImportStageVerify,
			Reason:  "source key, version or configuration changed, or the old extension is still enabled",
			Version: after.Version, Digest: DigestSnapshot(after), Conflicts: true,
		}
	}
	afterRows, err := parseLegacyWater(after, ImportStageAfter)
	if err != nil {
		return ImportResult{}, err
	}
	for id := range beforeRows.IDs {
		if _, ok := afterRows.IDs[id]; !ok {
			return ImportResult{}, &ImportError{
				Stage:   ImportStageVerify,
				Reason:  "the final snapshot is missing records present before shutdown",
				Version: after.Version, Digest: DigestSnapshot(after), Conflicts: true,
			}
		}
	}
	addedFinal, err := in.store.ImportEntries(ctx, afterRows.Rows)
	if err != nil {
		return ImportResult{}, err
	}
	added += addedFinal

	// Re-read current values after the potentially slow stop/read sequence so
	// a completed retry or a concurrent owner action is never overwritten by a
	// stale snapshot from the start of the import.
	currentSettings, err = in.loadSettings(ctx)
	if err != nil {
		return ImportResult{}, err
	}
	currentReminder, err = in.store.LoadReminder(ctx)
	if err != nil {
		return ImportResult{}, err
	}
	settings := legacySettings
	reminder := afterRows.Reminder
	if migrated && !before.Enabled {
		// A completed retry must not reset the owner's current goals or snooze.
		settings = currentSettings
		reminder = currentReminder
	} else {
		mergeCurrentReminder(&reminder, currentReminder)
	}

	if migrated {
		if receipt.StorageKey == "" {
			receipt.StorageKey = before.StorageKey
		}
		if receipt.Version == "" {
			receipt.Version = before.Version
		}
		if receipt.Records < len(afterRows.Rows) {
			receipt.Records = len(afterRows.Rows)
		}
		// Bind older receipts that did not carry a digest. A later digest
		// mismatch is rejected by verifyReceipt before any write.
		receipt.Digest = DigestSnapshot(after)
	} else {
		receipt = ImportReceipt{
			At:         in.clock.Now().UTC(),
			Records:    len(afterRows.Rows),
			Version:    before.Version,
			StorageKey: before.StorageKey,
			Digest:     DigestSnapshot(after),
		}
	}
	if err := in.store.FinishWaterImport(ctx, settings, reminder, receipt); err != nil {
		return ImportResult{}, err
	}
	in.wakeScheduler()
	return ImportResult{
		Imported: added,
		Total:    len(afterRows.Rows),
		Already:  migrated,
		Receipt:  receipt,
	}, nil
}

func verifyReceipt(receipt ImportReceipt, snapshot LegacyWaterSnapshot) error {
	if receipt.StorageKey != "" && receipt.StorageKey != snapshot.StorageKey {
		return &ImportError{
			Stage: ImportStageReceipt, Reason: "receipt belongs to a different water source",
			Version: snapshot.Version, Digest: DigestSnapshot(snapshot), Conflicts: true,
		}
	}
	if receipt.Version != "" && snapshot.Version != "" && receipt.Version != snapshot.Version {
		return &ImportError{
			Stage: ImportStageReceipt, Reason: "source version does not match the completed import",
			Version: snapshot.Version, Digest: DigestSnapshot(snapshot), Conflicts: true,
		}
	}
	// Older receipts have no digest and remain retry-compatible. Once bound,
	// any post-completion write is unexpected and needs manual review.
	if receipt.Digest != "" && !snapshot.Enabled && receipt.Digest != DigestSnapshot(snapshot) {
		return &ImportError{
			Stage: ImportStageReceipt, Reason: "stopped source changed after the completed import",
			Version: snapshot.Version, Digest: DigestSnapshot(snapshot), Conflicts: true,
		}
	}
	return nil
}

func mergeCurrentReminder(next *ReminderState, current ReminderState) {
	if current.Last.After(next.Last) {
		next.Last = current.Last
		if current.Snooze.After(next.Snooze) {
			next.Snooze = current.Snooze
		}
	}
	if current.Pending != nil && !current.Last.Before(next.Last) {
		next.Pending = current.Pending
		if current.Reason != ReasonNone {
			next.Reason = current.Reason
		}
	}
}

// SafeImportReason maps a rejection to a short stable toast category without
// exposing source details. It is used by the page and tests.
func SafeImportReason(err error) (stage string, record int, conflict bool, ok bool) {
	var detail *ImportError
	if !errors.As(err, &detail) {
		return "", 0, false, false
	}
	return string(detail.Stage), detail.Record, detail.Conflicts, true
}
