package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
	"github.com/nwverse/persona-extensions/extensions/health/internal/healthtest"
)

func TestHomeRendersAllLanguagesAsUnavailableWithoutPretendingZero(t *testing.T) {
	svc := newTestService(t, nil, nil)
	titles := map[string]string{"en": "Health", "ja": "ヘルス", "zh-Hans": "健康"}
	for lang, title := range titles {
		t.Run(lang, func(t *testing.T) {
			view, err := svc.render(t.Context(), uiRequest(lang, "", ""))
			if err != nil {
				t.Fatal(err)
			}
			if view.Title != title || !view.NoCache || view.State != "" {
				t.Fatalf("title=%q no_cache=%v state=%q", view.Title, view.NoCache, view.State)
			}
			rows := view.Sections[1].Items
			if len(rows) != len(healthapi.Areas()) {
				t.Fatalf("got %d area rows, want %d", len(rows), len(healthapi.Areas()))
			}
			for _, area := range healthapi.Areas() {
				row := rowByKey(t, view, string(area))
				if row.Value != text(lang, "status.not_connected") {
					t.Errorf("%s value = %q, want not-connected label", area, row.Value)
				}
				if row.Action != nil {
					t.Errorf("%s advertises an action without a registered page: %+v", area, row.Action)
				}
			}
			for _, section := range view.Sections {
				for _, item := range section.Items {
					if item.Type == "metric" || item.Type == "progress" {
						t.Errorf("home shows a numeric %s without a source: %+v", item.Type, item)
					}
				}
			}
			raw, err := json.Marshal(view)
			if err != nil {
				t.Fatal(err)
			}
			if err := exttest.CheckView(raw, false); err != nil {
				t.Fatalf("view contract: %v\n%s", err, raw)
			}
		})
	}
}

func TestHomeUsesFeatureStatusAndKeepsFailuresLocal(t *testing.T) {
	registry := healthapi.NewRegistry()
	intakeStatus := &healthtest.Status{Value: healthapi.Status{Ready: true, Value: "1,250 ml", Detail: "Today"}}
	intakePage := &healthtest.Page{}
	if err := registry.Register(healthapi.Feature{Area: healthapi.AreaIntake, Page: intakePage, Status: intakeStatus}); err != nil {
		t.Fatal(err)
	}
	strengthStatus := &healthtest.Status{Err: errors.New("source offline")}
	if err := registry.Register(healthapi.Feature{Area: healthapi.AreaStrength, Status: strengthStatus}); err != nil {
		t.Fatal(err)
	}
	archiveStatus := &healthtest.Status{Value: healthapi.Status{Ready: false}}
	if err := registry.Register(healthapi.Feature{Area: healthapi.AreaArchive, Status: archiveStatus}); err != nil {
		t.Fatal(err)
	}
	svc := newTestService(t, registry, nil)
	view, err := svc.render(t.Context(), uiRequest("en", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	intake := rowByKey(t, view, "intake")
	if intake.Value != "1,250 ml" || intake.Subtitle != "Today" || intake.Action == nil {
		t.Fatalf("ready intake row: %+v", intake)
	}
	if intake.Action.ID != "open:intake" || intake.Action.Push == nil || intake.Action.Push.State != `{"page":"intake"}` {
		t.Fatalf("intake navigation: %+v", intake.Action)
	}
	if strength := rowByKey(t, view, "strength"); strength.Value != text("en", "status.unavailable") {
		t.Fatalf("failed status should be unavailable, got %+v", strength)
	}
	if archive := rowByKey(t, view, "archive"); archive.Value != text("en", "status.unavailable") {
		t.Fatalf("not-ready empty status must not look like zero: %+v", archive)
	}
	lang, now := intakeStatus.LastRequest()
	if lang != "en" || !now.Equal(fixedNow) {
		t.Fatalf("status request locale=%q now=%v", lang, now)
	}
}

func TestOpenActionFallsBackForOldClientsAndMissingPages(t *testing.T) {
	registry := healthapi.NewRegistry()
	page := &healthtest.Page{}
	if err := registry.Register(healthapi.Feature{Area: healthapi.AreaIntake, Page: page}); err != nil {
		t.Fatal(err)
	}
	svc := newTestService(t, registry, nil)

	result, err := svc.action(t.Context(), uiRequest("en", "", "open:intake"))
	if err != nil {
		t.Fatal(err)
	}
	if result.View == nil || !result.View.NoCache {
		t.Fatalf("open result: %+v", result)
	}
	renders, _ := page.Calls()
	if len(renders) != 1 || renders[0] != `{"page":"intake"}` {
		t.Fatalf("feature render states %v", renders)
	}

	missing, err := svc.action(t.Context(), uiRequest("en", "", "open:archive"))
	if err != nil {
		t.Fatal(err)
	}
	if missing.View == nil || missing.Toast != text("en", "toast.unavailable") {
		t.Fatalf("missing page: %+v", missing)
	}

	unknown, err := svc.action(t.Context(), uiRequest("en", "", "drink"))
	if err != nil {
		t.Fatal(err)
	}
	if unknown.Toast != text("en", "toast.unknown_action") {
		t.Fatalf("unknown home action: %+v", unknown)
	}
}

func TestInvalidStateHasLocalizedRecovery(t *testing.T) {
	svc := newTestService(t, nil, nil)
	view, err := svc.render(t.Context(), uiRequest("ja", `{"page":`, ""))
	if err != nil {
		t.Fatal(err)
	}
	if view.Title != text("ja", "unavailable.title") || view.State != "" {
		t.Fatalf("recovery view: %+v", view)
	}
	if buttonWithID(view, "home") == nil {
		t.Fatal("recovery page has no home action")
	}
	result, err := svc.action(t.Context(), uiRequest("ja", `{"page":`, "home"))
	if err != nil || result.View.Title != text("ja", "home.title") {
		t.Fatalf("home recovery: %+v %v", result, err)
	}
}

func TestFeatureViewKeepsRouteAndCannotDisableNoCache(t *testing.T) {
	registry := healthapi.NewRegistry()
	page := &healthtest.Page{RenderFn: func(context.Context, healthapi.PageRequest) (*wire.View, error) {
		return &wire.View{Title: "Intake", Sections: []wire.Section{{Items: []wire.Component{{Type: "text", Text: "x"}}}}}, nil
	}}
	if err := registry.Register(healthapi.Feature{Area: healthapi.AreaIntake, Page: page}); err != nil {
		t.Fatal(err)
	}
	svc := newTestService(t, registry, nil)
	state := `{"page":"intake","kind":"water"}`
	view, err := svc.render(t.Context(), uiRequest("en", state, ""))
	if err != nil {
		t.Fatal(err)
	}
	if !view.NoCache || view.State != state {
		t.Fatalf("state=%q no_cache=%v", view.State, view.NoCache)
	}

	oversized := &healthtest.Page{RenderFn: func(context.Context, healthapi.PageRequest) (*wire.View, error) {
		return &wire.View{State: strings.Repeat("x", healthapi.MaxStateBytes+1)}, nil
	}}
	if err := registry.Register(healthapi.Feature{Area: healthapi.AreaArchive, Page: oversized}); err != nil {
		t.Fatal(err)
	}
	_, err = svc.render(t.Context(), uiRequest("en", healthapi.StateForArea(healthapi.AreaArchive), ""))
	if !errors.Is(err, healthapi.ErrInvalidState) {
		t.Fatalf("oversized feature state: %v", err)
	}
}

func TestWriteGateFailsClosedBeforeFeatureAction(t *testing.T) {
	page := &healthtest.Page{WriteFn: func(action string) (healthapi.Capability, bool) {
		switch action {
		case "log", "undo":
			return healthapi.CapabilityIntakeWrite, true
		default:
			return "", false
		}
	}}
	registry := healthapi.NewRegistry()
	if err := registry.Register(healthapi.Feature{Area: healthapi.AreaIntake, Page: page}); err != nil {
		t.Fatal(err)
	}
	state := healthapi.StateForArea(healthapi.AreaIntake)
	denied := newTestService(t, registry, healthtest.Access{})
	_, err := denied.action(t.Context(), uiRequest("en", state, "log"))
	var wireErr *ext.Error
	if !errors.As(err, &wireErr) || wireErr.Code != wire.ErrorCodePermissionDenied {
		t.Fatalf("denied write: %v", err)
	}
	if _, actions := page.Calls(); len(actions) != 0 {
		t.Fatalf("denied action reached the feature: %v", actions)
	}

	if _, err := denied.action(t.Context(), uiRequest("en", state, "edit")); err != nil {
		t.Fatalf("read-only action should pass without a write grant: %v", err)
	}
	allowed := newTestService(t, registry, healthtest.Allow(healthapi.CapabilityIntakeWrite))
	if _, err := allowed.action(t.Context(), uiRequest("en", state, "log")); err != nil {
		t.Fatalf("allowed write: %v", err)
	}
	_, actions := page.Calls()
	if len(actions) != 2 || actions[0] != "edit" || actions[1] != "log" {
		t.Fatalf("forwarded actions %v", actions)
	}
}

func TestPageRenderSeesAccessBeforeDrawingWriteControls(t *testing.T) {
	canWrite := true
	page := &healthtest.Page{RenderFn: func(_ context.Context, req healthapi.PageRequest) (*wire.View, error) {
		canWrite = req.Can(healthapi.CapabilityIntakeWrite)
		view := healthtest.PageView("Intake")
		if canWrite {
			view.Sections[0].Items = append(view.Sections[0].Items, wire.Component{
				Type: "button", Title: "Record", Action: &wire.Action{ID: "log"},
			})
		}
		return view, nil
	}}
	registry := healthapi.NewRegistry()
	if err := registry.Register(healthapi.Feature{Area: healthapi.AreaIntake, Page: page}); err != nil {
		t.Fatal(err)
	}
	state := healthapi.StateForArea(healthapi.AreaIntake)

	denied := newTestService(t, registry, healthtest.Access{})
	view, err := denied.render(t.Context(), uiRequest("en", state, ""))
	if err != nil {
		t.Fatal(err)
	}
	if canWrite || buttonWithID(view, "log") != nil {
		t.Fatalf("denied render advertised a write action: canWrite=%v view=%+v", canWrite, view)
	}

	allowed := newTestService(t, registry, healthtest.Allow(healthapi.CapabilityIntakeWrite))
	view, err = allowed.render(t.Context(), uiRequest("en", state, ""))
	if err != nil {
		t.Fatal(err)
	}
	if !canWrite || buttonWithID(view, "log") == nil {
		t.Fatalf("allowed render did not receive access: canWrite=%v view=%+v", canWrite, view)
	}
}
