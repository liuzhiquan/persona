package intake

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

func testLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("load %s: %v", name, err)
	}
	return loc
}

func TestLogReplayAndUndoPreserveIdentitySequenceAndTimezone(t *testing.T) {
	loc := time.FixedZone("JST", 9*60*60)
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	ctx := t.Context()
	at := time.Date(2026, 12, 22, 23, 59, 0, 0, loc)
	amount, err := ParseAmount(KindWater, "250.5 ml")
	if err != nil {
		t.Fatal(err)
	}
	command := AddEntry{
		Operation: "op-replay-1", Kind: KindWater, Amount: amount, At: at, Note: "private note",
	}
	first, changed, err := env.intake.Log(ctx, command)
	if err != nil || !changed {
		t.Fatalf("first Log = (%+v, %v, %v)", first, changed, err)
	}
	if first.ID != operationEntryID("op-replay-1") || first.Seq != 1 || first.CreatedAt.IsZero() {
		t.Fatalf("first identity/sequence not assigned: %+v", first)
	}
	if first.At.Format("-07:00") != "+09:00" || first.Zone != "JST" || first.Note != "private note" {
		t.Fatalf("original timestamp/zone/precision/note not retained: %+v", first)
	}

	second, changed, err := env.intake.Log(ctx, command)
	if err != nil || changed {
		t.Fatalf("retry Log changed=%v err=%v", changed, err)
	}
	if second.ID != first.ID || second.Seq != first.Seq || second.Amount != first.Amount {
		t.Fatalf("retry did not return original row: first=%+v second=%+v", first, second)
	}
	conflict := command
	conflict.Amount, _ = NewAmount(KindWater, 300)
	if _, _, err := env.intake.Log(ctx, conflict); !errors.Is(err, ErrOperationConflict) {
		t.Fatalf("same operation with another amount = %v, want ErrOperationConflict", err)
	}

	undone, changed, err := env.intake.Undo(ctx, first.ID)
	if err != nil || !changed || undone == nil || undone.DeletedAt == nil || undone.Seq != 2 {
		t.Fatalf("first undo = (%+v, %v, %v)", undone, changed, err)
	}
	repeated, changed, err := env.intake.Undo(ctx, first.ID)
	if err != nil || changed || repeated == nil || repeated.Seq != 2 {
		t.Fatalf("repeat undo = (%+v, %v, %v), want unchanged seq 2", repeated, changed, err)
	}
	replayed, changed, err := env.intake.Log(ctx, command)
	if err != nil || changed || replayed.DeletedAt == nil || replayed.Seq != 2 {
		t.Fatalf("add replay after undo revived row: %+v changed=%v err=%v", replayed, changed, err)
	}
	if env.store.entryCount() != 1 {
		t.Fatalf("entries = %d, want 1", env.store.entryCount())
	}
}

func TestOperationIDRotatesOnlyAfterConfirmation(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	ctx := t.Context()
	access := healthapi.AccessFunc(func(capability healthapi.Capability) bool {
		return capability == healthapi.CapabilityIntakeWrite
	})
	req := healthapi.PageRequest{UIRequest: &ext.UIRequest{UIParams: wire.UIParams{Locale: "en"}}, Access: access}
	view, err := env.intake.Render(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := parsePageState(view.State)
	if err != nil || initial.Op == "" {
		t.Fatalf("render state %q: %v op=%q", view.State, err, initial.Op)
	}

	action := req
	action.UIRequest = &ext.UIRequest{UIParams: wire.UIParams{State: view.State, Action: "drink", Locale: "en"}}
	result, err := env.intake.Action(ctx, action)
	if err != nil {
		t.Fatal(err)
	}
	confirmed, err := parsePageState(result.View.State)
	if err != nil || confirmed.Op == initial.Op {
		t.Fatalf("confirmed op not rotated: initial=%q next=%q err=%v", initial.Op, confirmed.Op, err)
	}

	retry, err := env.intake.Action(ctx, action)
	if err != nil {
		t.Fatal(err)
	}
	if env.store.entryCount() != 1 {
		t.Fatalf("lost-response retry double logged: %d entries", env.store.entryCount())
	}
	retryState, err := parsePageState(retry.View.State)
	if err != nil || retryState.Op == initial.Op {
		t.Fatalf("retry did not rotate a fresh confirmation op: %+v %v", retryState, err)
	}
}

func TestCrossDayTotalsAndDSTBoundaries(t *testing.T) {
	loc := testLocation(t, "Asia/Tokyo")
	now := time.Date(2027, 1, 1, 0, 30, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	ctx := t.Context()
	logSeq := 0
	mustLog := func(at time.Time, ml int) {
		t.Helper()
		logSeq++
		_, _, err := env.intake.Log(ctx, AddEntry{
			Operation: OperationID("op-cross-day-" + strconv.Itoa(logSeq)),
			Kind:      KindWater,
			Amount:    AmountFromTenths(int64(ml) * 10),
			At:        at,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	mustLog(time.Date(2026, 12, 31, 23, 59, 0, 0, loc), 250)
	mustLog(time.Date(2027, 1, 1, 0, 1, 0, 0, loc), 300)
	mustLog(time.Date(2026, 12, 31, 15, 30, 0, 0, time.UTC), 400) // 2027-01-01 00:30 JST

	dashboard, err := env.intake.DashboardAt(ctx, now, loc, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(dashboard.Days) != 2 || dashboard.Days[0].Date != "2026-12-31" || dashboard.Days[1].Date != "2027-01-01" {
		t.Fatalf("days = %+v", dashboard.Days)
	}
	if got := dashboard.Days[0].Water.String(); got != "250" {
		t.Fatalf("previous day = %s, want 250", got)
	}
	if got := dashboard.Days[1].Water.String(); got != "700" {
		t.Fatalf("new year day = %s, want 700", got)
	}
	if got := dashboard.Water.Today.String(); got != "700" || len(dashboard.Water.Entries) != 2 {
		t.Fatalf("today summary = %+v", dashboard.Water)
	}

	ny := testLocation(t, "America/New_York")
	spring := time.Date(2026, 3, 8, 12, 0, 0, 0, ny)
	from, until := dayRange(spring, ny, 2)
	if from.UTC().Format(time.RFC3339) != "2026-03-07T05:00:00Z" ||
		until.UTC().Format(time.RFC3339) != "2026-03-09T04:00:00Z" {
		t.Fatalf("DST range = %s..%s", from.UTC(), until.UTC())
	}
	if until.Sub(from) != 47*time.Hour {
		t.Fatalf("spring-forward two-day length = %v, want 47h", until.Sub(from))
	}
}

func TestStatusContainsOnlyTotals(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	ctx := t.Context()
	entry, _, err := env.intake.Log(ctx, AddEntry{
		Operation: "op-status", Kind: KindWater, Amount: AmountFromTenths(2500),
		At: now, Note: "secret note and device-id-123",
	})
	if err != nil {
		t.Fatal(err)
	}
	status, err := env.intake.HealthStatus(ctx, healthapi.StatusRequest{Locale: "en", Now: now, Access: healthapi.NoAccess})
	if err != nil || !status.Ready {
		t.Fatalf("status = %+v, %v", status, err)
	}
	for _, secret := range []string{"secret", "device-id-123", string(entry.ID), entry.At.Format(time.RFC3339)} {
		if contains(status.Value, secret) || contains(status.Detail, secret) {
			t.Fatalf("status leaked %q: %q / %q", secret, status.Value, status.Detail)
		}
	}
	if status.Value != "Water 250 / 2000 ml" {
		t.Fatalf("status value = %q", status.Value)
	}
}

func contains(value, part string) bool {
	return strings.Contains(value, part)
}

func TestItemsRevisionUnknownPassthroughAndConcurrentSave(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	ctx := t.Context()
	stored := []ItemID{ItemWater, ItemProtein, "future.item", ItemWater, "future.item"}
	parsed, err := ParseStoredItems(stored, 1)
	if err != nil {
		t.Fatal(err)
	}
	env.store.items = parsed

	items, err := env.intake.Items(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(items.Items, []ItemID{ItemWater, ItemProtein}) ||
		!slices.Equal(items.Unknown, []ItemID{"future.item", "future.item"}) {
		t.Fatalf("loaded items = %+v", items)
	}
	saved, err := env.intake.SaveItems(ctx, 1, []ItemID{ItemProtein, ItemWater})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Revision != 2 || !slices.Equal(saved.StoredItems(), []ItemID{ItemProtein, ItemWater, "future.item", "future.item"}) {
		t.Fatalf("saved = %+v stored=%v", saved, saved.StoredItems())
	}
	if _, err := env.intake.SaveItems(ctx, 1, []ItemID{ItemWater}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale save error = %v", err)
	}
	if _, err := env.intake.SaveItems(ctx, 2, []ItemID{ItemWater, ItemWater}); !errors.Is(err, ErrInvalidItems) {
		t.Fatalf("duplicate items error = %v", err)
	}
	if _, err := env.intake.SaveItems(ctx, 2, []ItemID{"client.unknown"}); !errors.Is(err, ErrInvalidItems) {
		t.Fatalf("unknown client item error = %v", err)
	}

	env.store.mu.Lock()
	env.store.items, _ = ParseStoredItems([]ItemID{ItemWater, ItemProtein}, 7)
	env.store.mu.Unlock()
	start := make(chan struct{})
	errs := make(chan error, 2)
	for _, order := range [][]ItemID{{ItemWater, ItemProtein}, {ItemProtein, ItemWater}} {
		go func(order []ItemID) {
			<-start
			_, err := env.intake.SaveItems(context.Background(), 7, order)
			errs <- err
		}(order)
	}
	close(start)
	successes, conflicts := 0, 0
	for range 2 {
		err := <-errs
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrRevisionConflict):
			conflicts++
		default:
			t.Fatalf("concurrent save: %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes=%d conflicts=%d, want 1/1", successes, conflicts)
	}
}

func TestSettingsMinimumIntervalAndTranslations(t *testing.T) {
	settings := DefaultSettings()
	settings.Water.Interval = 4
	if err := settings.Validate(); !errors.Is(err, ErrInvalidSettings) {
		t.Fatalf("4-minute interval err = %v", err)
	}
	settings.Water.Interval = 5
	if err := settings.Validate(); err != nil {
		t.Fatalf("5-minute interval: %v", err)
	}
	base := translations["en"]
	for _, lang := range []string{"zh-Hans", "ja"} {
		if len(translations[lang]) != len(base) {
			t.Fatalf("%s has %d keys, en has %d", lang, len(translations[lang]), len(base))
		}
		for key := range base {
			if translations[lang][key] == "" {
				t.Fatalf("%s missing %s", lang, key)
			}
		}
	}
}
