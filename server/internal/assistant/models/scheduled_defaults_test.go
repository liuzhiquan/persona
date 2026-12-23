package models

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/dispatchcap"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

func resolved(t *testing.T, s *Component, id string) assistantwire.ModelBinding {
	t.Helper()
	b, err := s.ResolveModel(context.Background(), id)
	if err != nil {
		t.Fatalf("resolve %s: %v", id, err)
	}
	return b
}

// scheduledDefaultsFixture is the inheritance fixture: the main chat on launcher "shared" and model
// "gemini-pro-orchestrator", the morning routine with a model of its own and the evening routine with none.
func scheduledDefaultsFixture(t *testing.T) (*Component, *usageStoreL3) {
	t.Helper()
	c, _, st := newInheritanceTestHost(t)
	return c, st
}

func saveScheduledDefault(t *testing.T, st *usageStoreL3, id string, b assistantwire.ModelBinding) {
	t.Helper()
	putInheritanceSetting(t, st, ModelRecordKey(id), ModelRecord{Revision: 1, Binding: b})
}

// An unconfigured hub keeps today's behavior: a model-less scheduled task follows the main conversation.
func TestScheduledDefaultFollowsMainChatUntilSet(t *testing.T) {
	c, _ := scheduledDefaultsFixture(t)
	for _, id := range []string{PurposeScheduleDefault, PurposeWorkoutReport, "task.evening"} {
		if got := resolved(t, c, id); got.Provider != "launcher.shared" || got.Model != "gemini-pro-orchestrator" {
			t.Fatalf("%s = %+v, want the main chat's binding", id, got)
		}
	}
}

// Setting the scheduled default moves model-less tasks only: the main chat, the workout analysis and a task with a
// model of its own stay where they were.
func TestScheduledDefaultMovesModelessTasksOnly(t *testing.T) {
	c, st := scheduledDefaultsFixture(t)
	saveScheduledDefault(t, st, PurposeScheduleDefault, assistantwire.ModelBinding{Model: "cheap-model"})
	if got := resolved(t, c, "task.evening"); got.Model != "cheap-model" || got.Provider != "launcher.shared" || got.PermissionMode != "acceptEdits" {
		t.Fatalf("model-less task = %+v, want the scheduled default with its own permission mode", got)
	}
	if got := resolved(t, c, "assistant"); got.Model != "gemini-pro-orchestrator" {
		t.Fatalf("main chat moved: %+v", got)
	}
	if got := resolved(t, c, PurposeWorkoutReport); got.Model != "gemini-pro-orchestrator" {
		t.Fatalf("workout analysis moved with the scheduled default: %+v", got)
	}
	if got := resolved(t, c, "task.morning"); got.Model != "gemini-morning" {
		t.Fatalf("task with its own model = %+v", got)
	}
}

// The workout analysis has its own record and does not follow the scheduled default.
func TestWorkoutReportModelIsIndependent(t *testing.T) {
	c, st := scheduledDefaultsFixture(t)
	saveScheduledDefault(t, st, PurposeWorkoutReport, assistantwire.ModelBinding{Model: "workout-model"})
	if got := resolved(t, c, PurposeWorkoutReport); got.Model != "workout-model" {
		t.Fatalf("workout analysis = %+v", got)
	}
	for _, id := range []string{"assistant", PurposeScheduleDefault, "task.evening"} {
		if got := resolved(t, c, id); got.Model != "gemini-pro-orchestrator" {
			t.Fatalf("%s moved with the workout analysis: %+v", id, got)
		}
	}
}

// A task id decides which purpose its baseline comes from; every other id follows the scheduled default.
func TestTaskBaselinePurposeByTaskID(t *testing.T) {
	for id, want := range map[string]string{
		WorkoutTaskIDPrefix + "w1": PurposeWorkoutReport,
		"morning":                  PurposeScheduleDefault,
		"my-workout-plan":          PurposeScheduleDefault,
	} {
		p := TaskModelPurpose(id, "m1")
		if p.Parent != want || p.modelParent != want || p.CategoryID != "assistant" || p.LaunchForm() != "headless" {
			t.Errorf("%s: parent %q model parent %q category %q launch %q, want %q", id, p.Parent, p.modelParent, p.CategoryID, p.LaunchForm(), want)
		}
	}
	for _, id := range []string{PurposeScheduleDefault, PurposeWorkoutReport} {
		p, ok := builtinModelPurpose(id)
		if !ok || p.Parent != "assistant" || p.Kind != "launcher" || p.LaunchForm() != "headless" || !OwnModelRecord(id) {
			t.Errorf("%s: %+v", id, p)
		}
		if slices.Contains(ModelConfigIDs, id) {
			t.Errorf("%s must not be added to legacy ModelConfigIDs", id)
		}
		if !dispatchcap.TraexChatPurpose(id) {
			t.Errorf("%s must be allowed by TraexChatPurpose", id)
		}
	}
}

func TestScheduledDefaultsHTTPAndSettingsGroupRoundTrip(t *testing.T) {
	s, _, _ := modelService(t)
	ctx := context.Background()
	key, err := s.SealKey("synthetic-launcher-key")
	if err != nil {
		t.Fatal(err)
	}
	putLaunchers(t, s,
		StoredLauncher{KeySealed: key, ManagedLauncher: proto.ManagedLauncher{Name: "main-gw", Kind: "launcher", Agent: "claude", BaseURL: "https://main.example.invalid", Model: "main-model"}},
		StoredLauncher{KeySealed: key, ManagedLauncher: proto.ManagedLauncher{Name: "cheap-gw", Kind: "launcher", Agent: "codex", BaseURL: "https://cheap.example.invalid", Model: "cheap-model"}},
		StoredLauncher{KeySealed: key, ManagedLauncher: proto.ManagedLauncher{Name: "fit-gw", Kind: "launcher", Agent: "codex", BaseURL: "https://fit.example.invalid", Model: "fit-model"}},
		StoredLauncher{KeySealed: key, ManagedLauncher: proto.ManagedLauncher{Name: "api-only", Kind: "api", API: "chat", BaseURL: "https://api.example.invalid", Model: "api-model"}},
	)
	if w := modelRequest(s, http.MethodPatch, "assistant", `{"revision":0,"provider":"launcher.main-gw","model":"main-model"}`); w.Code != http.StatusOK {
		t.Fatalf("patch assistant: %d %s", w.Code, w.Body.String())
	}

	// Both purposes are exposed via persona_settings model-group helpers and use conversation-override semantics.
	groupIDs := SettingsModelGroupIDs()
	for _, id := range []string{PurposeScheduleDefault, PurposeWorkoutReport} {
		if !slices.Contains(groupIDs, id) || !IsConversationModelGroup(id) {
			t.Fatalf("%s missing from SettingsModelGroupIDs / IsConversationModelGroup", id)
		}
		if got := ModelRecordKey(id); got != "model_config."+id {
			t.Fatalf("ModelRecordKey(%q) = %q", id, got)
		}
		raw, err := s.ModelGroupSetting(ctx, id)
		if err != nil {
			t.Fatalf("ModelGroupSetting(%s): %v", id, err)
		}
		var out struct {
			Key     string       `json:"key"`
			Purpose ModelPurpose `json:"purpose"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("unmarshal %s: %v", id, err)
		}
		if out.Key != ModelKey(id) || out.Purpose.Effective.Provider != "launcher.main-gw" || out.Purpose.Effective.Model != "main-model" {
			t.Fatalf("%s unset view = %+v", id, out)
		}
	}

	// Invalid / unknown providers and malformed payloads fail closed.
	if _, _, err := s.PrepareGroupSetting(ctx, PurposeScheduleDefault, json.RawMessage(`{"provider":"launcher.api-only"}`)); err == nil {
		t.Fatal("expected chat API-only provider to be rejected for schedule.default")
	}
	if _, _, err := s.PrepareGroupSetting(ctx, PurposeScheduleDefault, json.RawMessage(`{"provider":"launcher.nonexistent"}`)); err == nil {
		t.Fatal("expected unknown provider to be rejected for schedule.default")
	}
	if _, _, err := s.PrepareGroupSetting(ctx, PurposeWorkoutReport, json.RawMessage(`{"unknown_field":1}`)); err == nil {
		t.Fatal("expected unknown field to be rejected for health.workout")
	}
	if w := modelRequest(s, http.MethodPatch, PurposeWorkoutReport, `{"revision":0,"provider":"launcher.api-only"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("PATCH api-only on health.workout = %d %s, want 400", w.Code, w.Body.String())
	}

	// Save schedule.default via persona_settings (PrepareGroupSetting + ApplyModelGroupPatch).
	prep, unchanged, err := s.PrepareGroupSetting(ctx, PurposeScheduleDefault, json.RawMessage(`{"provider":"launcher.cheap-gw","model":"cheap-custom","effort":"low"}`))
	if err != nil || unchanged != "" {
		t.Fatalf("prepare schedule.default: unchanged=%q err=%v", unchanged, err)
	}
	if _, err := s.ApplyModelGroupPatch(ctx, prep); err != nil {
		t.Fatalf("apply schedule.default: %v", err)
	}
	if got := resolved(t, s, PurposeScheduleDefault); got.Provider != "launcher.cheap-gw" || got.Model != "cheap-custom" || got.Effort != "low" {
		t.Fatalf("schedule.default = %+v", got)
	}
	if got := resolved(t, s, "assistant"); got.Provider != "launcher.main-gw" || got.Model != "main-model" {
		t.Fatalf("assistant changed after schedule.default write: %+v", got)
	}
	if got := resolved(t, s, PurposeWorkoutReport); got.Provider != "launcher.main-gw" {
		t.Fatalf("health.workout changed after schedule.default write: %+v", got)
	}

	// Save health.workout via HTTP PATCH route.
	if w := modelRequest(s, http.MethodPatch, PurposeWorkoutReport, `{"revision":0,"provider":"launcher.fit-gw","model":"fit-custom","effort":"medium"}`); w.Code != http.StatusOK {
		t.Fatalf("PATCH health.workout: %d %s", w.Code, w.Body.String())
	}
	if got := resolved(t, s, PurposeWorkoutReport); got.Provider != "launcher.fit-gw" || got.Model != "fit-custom" || got.Effort != "medium" {
		t.Fatalf("health.workout = %+v", got)
	}
	if got := resolved(t, s, "assistant"); got.Provider != "launcher.main-gw" || got.Model != "main-model" {
		t.Fatalf("assistant changed after health.workout write: %+v", got)
	}

	// Provider delete protection covers both new own-record purposes when overridden.
	l := s.RequestCtxLang(ctx)
	if uses, err := s.ProviderModelUses(ctx, "launcher.cheap-gw"); err != nil || !slices.Contains(uses, PurposeName(l, PurposeScheduleDefault)) {
		t.Fatalf("cheap-gw uses = %v, err = %v", uses, err)
	}
	if uses, err := s.ProviderModelUses(ctx, "launcher.fit-gw"); err != nil || !slices.Contains(uses, PurposeName(l, PurposeWorkoutReport)) {
		t.Fatalf("fit-gw uses = %v, err = %v", uses, err)
	}

	// Clearing via persona_settings null restores inheritance from main chat.
	for _, id := range []string{PurposeScheduleDefault, PurposeWorkoutReport} {
		resetPrep, resetUnchanged, err := s.PrepareGroupSetting(ctx, id, json.RawMessage(`null`))
		if err != nil || resetUnchanged != "" {
			t.Fatalf("prepare reset %s: unchanged=%q err=%v", id, resetUnchanged, err)
		}
		if _, err := s.ApplyModelGroupPatch(ctx, resetPrep); err != nil {
			t.Fatalf("apply reset %s: %v", id, err)
		}
		if got := resolved(t, s, id); got.Provider != "launcher.main-gw" || got.Model != "main-model" {
			t.Fatalf("%s after reset = %+v, want main chat", id, got)
		}
	}
}

func TestScheduledDefaultsTrilingualI18nAndNoBrands(t *testing.T) {
	forbiddenBrands := []string{"claude", "opus", "sonnet", "haiku", "fable", "gpt", "gemini", "openai", "anthropic"}
	for _, id := range []string{PurposeScheduleDefault, PurposeWorkoutReport} {
		keySuffix := strings.ReplaceAll(id, ".", "_")
		for _, lang := range []i18n.Lang{i18n.En, i18n.ZhHans, i18n.Ja} {
			name := PurposeName(lang, id)
			desc := PurposeDescription(lang, id)
			if strings.TrimSpace(name) == "" || strings.Contains(name, "name_"+keySuffix) {
				t.Errorf("%s lang=%s missing PurposeName: %q", id, lang, name)
			}
			if strings.TrimSpace(desc) == "" || strings.Contains(desc, "desc_"+keySuffix) {
				t.Errorf("%s lang=%s missing PurposeDescription: %q", id, lang, desc)
			}
			low := strings.ToLower(name + " " + desc)
			for _, brand := range forbiddenBrands {
				if strings.Contains(low, brand) {
					t.Errorf("%s lang=%s copy must not mention model brand %q: name=%q desc=%q", id, lang, brand, name, desc)
				}
			}
		}
	}
}
