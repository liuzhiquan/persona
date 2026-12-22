package intake

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

type legacyTestRecord struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
	ML int       `json:"ml"`
}

type legacyTestState struct {
	Zone         string             `json:"zone"`
	Sequence     uint64             `json:"sequence"`
	Records      []legacyTestRecord `json:"records"`
	LastReminder time.Time          `json:"last_reminder"`
	Snooze       time.Time          `json:"snooze"`
	Reason       string             `json:"reason"`
}

func marshalLegacyState(t *testing.T, state legacyTestState) []byte {
	t.Helper()
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func importAccess() healthapi.Access {
	return healthapi.AccessFunc(func(capability healthapi.Capability) bool {
		return capability == healthapi.CapabilityIntakeWrite
	})
}

func attachLegacy(env *testEnv, snapshot LegacyWaterSnapshot) *fakeLegacy {
	legacy := &fakeLegacy{snapshot: snapshot}
	env.intake.legacy = legacy
	return legacy
}

func validLegacySnapshot(t *testing.T, records []legacyTestRecord) LegacyWaterSnapshot {
	t.Helper()
	return LegacyWaterSnapshot{
		StorageKey: "water-installation",
		Version:    "1.4.0",
		Enabled:    true,
		State: marshalLegacyState(t, legacyTestState{
			Zone: "Asia/Tokyo", Sequence: uint64(len(records)), Records: records,
		}),
	}
}

func TestLegacyImportImportsTailAndIsIdempotent(t *testing.T) {
	loc := testLocation(t, "Asia/Tokyo")
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	ctx := t.Context()
	at1 := time.Date(2026, 12, 22, 23, 59, 0, 0, loc)
	at2 := time.Date(2026, 12, 23, 0, 5, 0, 0, loc)
	first := validLegacySnapshot(t, []legacyTestRecord{{ID: "old-1", At: at1, ML: 250}})
	final := validLegacySnapshot(t, []legacyTestRecord{
		{ID: "old-1", At: at1, ML: 250},
		{ID: "old-2", At: at2, ML: 300},
	})
	legacy := attachLegacy(env, first)
	legacy.stopHook = func(snapshot *LegacyWaterSnapshot) { snapshot.State = final.State }

	result, err := env.intake.ImportWater(ctx, importAccess(), true)
	if err != nil {
		t.Fatal(err)
	}
	if result.Imported != 2 || result.Total != 2 || result.Already {
		t.Fatalf("result = %+v", result)
	}
	if result.Receipt.Records != 2 || result.Receipt.StorageKey != "water-installation" || result.Receipt.Digest == "" {
		t.Fatalf("receipt = %+v", result.Receipt)
	}
	if env.store.entryCount() != 2 {
		t.Fatalf("entries = %d, want 2", env.store.entryCount())
	}
	id := LegacyWaterEntryID("water-installation", "old-1", at1)
	entry := env.store.entry(id)
	if entry.Amount.String() != "250" || entry.At.Format("-07:00") != "+09:00" || entry.Zone != "Asia/Tokyo" {
		t.Fatalf("imported entry lost semantics: %+v", entry)
	}
	if !env.store.settings.Water.Remind {
		t.Fatal("enabled legacy reminder default was not preserved")
	}
	reminder, _ := env.store.LoadReminder(ctx)
	if !reminder.Last.Equal(at2) {
		t.Fatalf("reminder last = %v, want %v", reminder.Last, at2)
	}

	// A completed retry keeps the current owner settings and snooze.
	env.store.mu.Lock()
	env.store.settings.Water.Goal = 2500
	env.store.reminder.Snooze = now.Add(45 * time.Minute)
	env.store.mu.Unlock()
	retry, err := env.intake.ImportWater(ctx, importAccess(), true)
	if err != nil {
		t.Fatal(err)
	}
	if retry.Imported != 0 || !retry.Already || retry.Total != 2 {
		t.Fatalf("retry result = %+v", retry)
	}
	if env.store.entryCount() != 2 {
		t.Fatalf("retry duplicated records: %d", env.store.entryCount())
	}
	if env.store.settings.Water.Goal != 2500 {
		t.Fatalf("retry reset current goal to %d", env.store.settings.Water.Goal)
	}
	reminder, _ = env.store.LoadReminder(ctx)
	if !reminder.Snooze.Equal(now.Add(45 * time.Minute)) {
		t.Fatalf("retry reset snooze: %v", reminder.Snooze)
	}
}

func TestLegacyImportRejectsMalformedSamplesBeforeWriting(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	at := now.Add(-time.Hour)
	tests := []struct {
		name   string
		state  []byte
		record int
	}{
		{
			name: "bad sample amount",
			state: marshalLegacyState(t, legacyTestState{Records: []legacyTestRecord{
				{ID: "good", At: at, ML: 250},
				{ID: "bad", At: at, ML: 0},
			}}),
			record: 2,
		},
		{
			name:   "invalid json",
			state:  []byte(`{"records":`),
			record: 0,
		},
		{
			name: "missing timestamp",
			state: marshalLegacyState(t, legacyTestState{Records: []legacyTestRecord{
				{ID: "bad", ML: 250},
			}}),
			record: 1,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			env := newTestEnv(t, now, loc)
			snapshot := LegacyWaterSnapshot{StorageKey: "legacy", Version: "1", Enabled: true, State: test.state}
			legacy := attachLegacy(env, snapshot)
			_, err := env.intake.ImportWater(t.Context(), importAccess(), true)
			var detail *ImportError
			if !errors.As(err, &detail) || detail.Stage != ImportStageBefore {
				t.Fatalf("error = %v, want before ImportError", err)
			}
			if detail.Record != test.record || detail.Digest == "" {
				t.Fatalf("detail = %+v, want record %d and digest", detail, test.record)
			}
			if _, stops := legacy.counts(); stops != 0 {
				t.Fatalf("stop calls = %d, want 0", stops)
			}
			if env.store.entryCount() != 0 {
				t.Fatalf("malformed snapshot wrote %d entries", env.store.entryCount())
			}
			if _, found, _ := env.store.LoadImportReceipt(t.Context()); found {
				t.Fatal("malformed snapshot wrote a receipt")
			}
		})
	}
}

func TestLegacyImportRejectsMalformedFinalTailWithoutReceipt(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	at := now.Add(-time.Hour)
	before := validLegacySnapshot(t, []legacyTestRecord{{ID: "old-1", At: at, ML: 250}})
	badFinal := marshalLegacyState(t, legacyTestState{Records: []legacyTestRecord{
		{ID: "old-1", At: at, ML: 250},
		{ID: "tail-bad", At: at, ML: 9999},
	}})
	legacy := attachLegacy(env, before)
	legacy.stopHook = func(snapshot *LegacyWaterSnapshot) { snapshot.State = badFinal }

	_, err := env.intake.ImportWater(t.Context(), importAccess(), true)
	var detail *ImportError
	if !errors.As(err, &detail) || detail.Stage != ImportStageAfter || detail.Record != 2 {
		t.Fatalf("error = %v, want after record 2", err)
	}
	if env.store.entryCount() != 1 {
		t.Fatalf("valid pre-stop batch count = %d, want 1", env.store.entryCount())
	}
	if _, found, _ := env.store.LoadImportReceipt(t.Context()); found {
		t.Fatal("rejected final tail wrote a completion receipt")
	}
}

func TestLegacyImportRejectsChangedSourceAndReceiptMismatch(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	at := now.Add(-time.Hour)

	t.Run("source version changed", func(t *testing.T) {
		env := newTestEnv(t, now, loc)
		legacy := attachLegacy(env, validLegacySnapshot(t, []legacyTestRecord{{ID: "old", At: at, ML: 250}}))
		legacy.stopHook = func(snapshot *LegacyWaterSnapshot) { snapshot.Version = "9.9.9" }
		_, err := env.intake.ImportWater(t.Context(), importAccess(), true)
		if !errors.Is(err, ErrSourceChanged) {
			t.Fatalf("error = %v, want ErrSourceChanged", err)
		}
		if _, found, _ := env.store.LoadImportReceipt(t.Context()); found {
			t.Fatal("source conflict wrote a receipt")
		}
	})

	t.Run("receipt belongs to another source", func(t *testing.T) {
		env := newTestEnv(t, now, loc)
		legacy := attachLegacy(env, validLegacySnapshot(t, []legacyTestRecord{{ID: "old", At: at, ML: 250}}))
		env.store.hasReceipt = true
		env.store.receipt = ImportReceipt{StorageKey: "other-installation", Version: "1.4.0"}
		_, err := env.intake.ImportWater(t.Context(), importAccess(), true)
		if !errors.Is(err, ErrReceiptMismatch) {
			t.Fatalf("error = %v, want ErrReceiptMismatch", err)
		}
		reads, stops := legacy.counts()
		if reads != 1 || stops != 0 {
			t.Fatalf("reads=%d stops=%d, want 1/0", reads, stops)
		}
		if env.store.entryCount() != 0 {
			t.Fatal("receipt mismatch imported records")
		}
	})
}

func TestLegacyImportRequiresExplicitOwnerConfirmationBeforeRead(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	legacy := attachLegacy(env, validLegacySnapshot(t, nil))

	if _, err := env.intake.ImportWater(t.Context(), nil, true); !errors.Is(err, ErrPermission) {
		t.Fatalf("nil access error = %v", err)
	}
	if _, err := env.intake.ImportWater(t.Context(), importAccess(), false); !errors.Is(err, ErrImportConfirmation) {
		t.Fatalf("unconfirmed error = %v", err)
	}
	if reads, _ := legacy.counts(); reads != 0 {
		t.Fatalf("legacy reads = %d before authorization, want 0", reads)
	}
}
