package intake

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

func TestWriteCapabilityDistinguishesNavigationAndMutations(t *testing.T) {
	mutations := []string{
		"drink", "log", "undo", "undo:entry-1", "save", "settings.save", "snooze",
		"reminder.snooze", "reminder.drink", "reminder.log", "items.save", "item.move", "item.add", "item.remove", "import.water",
	}
	readOnly := []string{"", "settings", "items", "import", "close", "back", "range", "older", "latest", "kind.water"}
	in := &Intake{}
	for _, action := range mutations {
		capability, write := in.WriteCapability(action)
		if !write || capability != healthapi.CapabilityIntakeWrite {
			t.Fatalf("WriteCapability(%q) = %q, %v", action, capability, write)
		}
	}
	for _, action := range readOnly {
		if capability, write := in.WriteCapability(action); write || capability != "" {
			t.Fatalf("WriteCapability(%q) = %q, %v, want read-only", action, capability, write)
		}
	}
}

func TestNoAccessOmitsControlsAndEveryWriteActionFailsClosed(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	ctx := t.Context()
	legacy := attachLegacy(env, validLegacySnapshot(t, nil))
	req := healthapi.PageRequest{
		UIRequest: &ext.UIRequest{UIParams: wire.UIParams{Locale: "en"}},
		Access:    healthapi.NoAccess,
	}
	view, err := env.intake.Render(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range viewActionIDs(view) {
		if isWriteAction(id) {
			t.Fatalf("read-only render contains write action %q", id)
		}
	}

	mutations := []string{
		"drink", "log", "undo", "undo:entry-1", "save", "snooze",
		"reminder.drink", "reminder.log", "items.save", "item.move", "item.add", "item.remove", "import.water",
	}
	for _, action := range mutations {
		actionReq := req
		actionReq.UIRequest = &ext.UIRequest{UIParams: wire.UIParams{State: view.State, Action: action, Locale: "en"}}
		_, err := env.intake.Action(ctx, actionReq)
		var rpcErr *ext.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != wire.ErrorCodePermissionDenied {
			t.Fatalf("NoAccess Action(%q) error = %v, want permission_denied", action, err)
		}
	}
	if env.store.entryCount() != 0 {
		t.Fatalf("denied actions wrote %d entries", env.store.entryCount())
	}
	if reads, _ := legacy.counts(); reads != 0 {
		t.Fatalf("denied import read legacy %d times", reads)
	}
}

func TestAllowedRenderAndExplicitImportConfirmation(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	ctx := t.Context()
	access := importAccess()
	req := healthapi.PageRequest{
		UIRequest: &ext.UIRequest{UIParams: wire.UIParams{Locale: "en"}},
		Access:    access,
	}
	view, err := env.intake.Render(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	foundDrink := false
	for _, id := range viewActionIDs(view) {
		foundDrink = foundDrink || id == "drink"
	}
	if !foundDrink {
		t.Fatal("allowed render omitted drink control")
	}

	legacy := attachLegacy(env, validLegacySnapshot(t, nil))
	actionReq := req
	actionReq.UIRequest = &ext.UIRequest{UIParams: wire.UIParams{State: view.State, Action: "import.water", Locale: "en"}}
	if _, err := env.intake.Action(ctx, actionReq); err == nil {
		t.Fatal("import without confirm succeeded")
	} else {
		var rpcErr *ext.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
			t.Fatalf("unconfirmed import error = %v", err)
		}
	}
	if reads, _ := legacy.counts(); reads != 0 {
		t.Fatalf("unconfirmed page action read legacy %d times", reads)
	}
}

func TestFeatureRegistersIntakeArea(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	env := newTestEnv(t, now, loc)
	registry := healthapi.NewRegistry()
	if err := registry.Register(env.intake.Feature()); err != nil {
		t.Fatal(err)
	}
	feature, ok := registry.Feature(healthapi.AreaIntake)
	if !ok || feature.Page == nil || feature.Status == nil {
		t.Fatalf("registered feature = %+v, ok=%v", feature, ok)
	}
	if _, ok := feature.Page.(healthapi.WritePage); !ok {
		t.Fatal("intake page does not implement WritePage")
	}
}

func TestLegacyPageStateAndInvalidState(t *testing.T) {
	state, err := parsePageState(`{"kind":"protein","days":30,"offset":0,"edit":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if state.Kind != "protein" || state.Days != 30 || !state.Edit {
		t.Fatalf("legacy state = %+v", state)
	}
	encoded, err := encodePageState(state)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(encoded, `"page":"intake"`) || !strings.Contains(encoded, `"kind":"protein"`) {
		t.Fatalf("encoded state = %s", encoded)
	}
	if _, err := parsePageState(`{"kind":"sleep"}`); !errors.Is(err, healthapi.ErrInvalidState) {
		t.Fatalf("unknown kind error = %v", err)
	}
	if _, err := parsePageState(`{"page":"intake.future"}`); !errors.Is(err, healthapi.ErrInvalidState) {
		t.Fatalf("unknown page error = %v", err)
	}
	if _, err := parsePageState(strings.Repeat(" ", healthapi.MaxStateBytes+1)); !errors.Is(err, healthapi.ErrInvalidState) {
		t.Fatalf("oversized state error = %v", err)
	}
}

func TestEveryRenderedModePassesWireCheckView(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, loc)
	modes := []struct {
		name  string
		state string
	}{
		{name: "today", state: ""},
		{name: "protein", state: `{"kind":"protein","days":30}`},
		{name: "items", state: `{"panel":"items"}`},
		{name: "settings", state: `{"edit":true}`},
		{name: "legacy-edit", state: `{"kind":"water","days":7,"edit":true}`},
		{name: "import", state: `{"panel":"import"}`},
		{name: "legacy-water", state: `{"kind":"water","days":7,"offset":0,"edit":false}`},
	}
	languages := []string{"en", "zh-Hans", "ja"}
	scenarios := []string{"empty", "populated", "no-items"}

	for _, scenario := range scenarios {
		env := newTestEnv(t, now, loc)
		ctx := t.Context()
		if scenario == "populated" {
			for _, entry := range []struct {
				op     OperationID
				kind   Kind
				amount int64
			}{
				{op: "op-view-water", kind: KindWater, amount: 2500},
				{op: "op-view-protein", kind: KindProtein, amount: 200},
			} {
				if _, _, err := env.intake.Log(ctx, AddEntry{
					Operation: entry.op, Kind: entry.kind, Amount: AmountFromTenths(entry.amount), At: now.Add(-time.Hour),
				}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := env.intake.SaveItems(ctx, 0, []ItemID{
				ItemWater, ItemProtein, ItemStrength, ItemActivity, ItemTrends,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if scenario == "no-items" {
			if _, err := env.intake.SaveItems(ctx, 0, []ItemID{}); err != nil {
				t.Fatal(err)
			}
		}

		for _, mode := range modes {
			for _, lang := range languages {
				for _, writable := range []bool{false, true} {
					name := scenario + "/" + mode.name + "/" + lang + "/readonly"
					access := healthapi.NoAccess
					if writable {
						name = scenario + "/" + mode.name + "/" + lang + "/write"
						access = importAccess()
					}
					t.Run(name, func(t *testing.T) {
						req := healthapi.PageRequest{
							UIRequest: &ext.UIRequest{UIParams: wire.UIParams{State: mode.state, Locale: lang}},
							Access:    access,
						}
						view, err := env.intake.Render(ctx, req)
						if err != nil {
							t.Fatalf("Render: %v", err)
						}
						if err := wire.CheckView(view); err != nil {
							t.Fatalf("CheckView: %v\nview=%+v", err, view)
						}
					})
				}
			}
		}
	}
}

func viewActionIDs(view *wire.View) []string {
	if view == nil {
		return nil
	}
	var ids []string
	for _, section := range view.Sections {
		for _, component := range section.Items {
			if component.Action != nil {
				ids = append(ids, component.Action.ID)
			}
			for _, row := range component.Actions {
				ids = append(ids, row.Action.ID)
			}
			if component.Control != nil {
				ids = append(ids, component.Control.Action.ID)
			}
		}
	}
	return ids
}
