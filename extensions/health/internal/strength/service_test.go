package strength

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

func TestFeatureRegistrationAndWriteCapability(t *testing.T) {
	env := newTestEnv(t)
	feature := env.strength.Feature()
	if feature.Area != healthapi.AreaStrength || feature.Page == nil || feature.Status == nil {
		t.Fatalf("feature = %+v", feature)
	}
	registry := healthapi.NewRegistry()
	if err := registry.Register(feature); err != nil {
		t.Fatal(err)
	}
	if _, ok := registry.Feature(healthapi.AreaStrength); !ok {
		t.Fatal("strength not registered")
	}
	var page healthapi.WritePage = env.strength
	for _, action := range []string{
		"exercise.create", "exercise.update", "exercise.delete", "catalog.link",
		"draft.new", "draft.add_set", "draft.remove_set", "draft.save",
		"draft.settle", "draft.discard", "draft.warmup", "save", "discard",
	} {
		capability, write := page.WriteCapability(action)
		if !write || capability != healthapi.CapabilityStrengthWrite {
			t.Fatalf("WriteCapability(%q) = %q, %v", action, capability, write)
		}
	}
	for _, action := range []string{"", "back", "exercises", "exercise.open", "workouts", "workout.open", "plans", "report", "report.range", "draft.open"} {
		if capability, write := page.WriteCapability(action); write || capability != "" {
			t.Fatalf("WriteCapability(%q) = %q, %v, want read-only", action, capability, write)
		}
	}
}

func TestStatusIsCountOnlyAndLocalized(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	draft := env.seedCardDraft("draft-status", DraftSet{
		ExerciseID: "ex-bench", WeightKg: 60, Reps: 10,
	})
	draft.Body.Note = "private note: bench programming"
	if _, err := env.store.SaveDraft(ctx, draft.ID, draft.Revision, draft.Body, testNow); err != nil {
		t.Fatal(err)
	}
	_, err := env.strength.Settle(ctx, SettlementCommand{
		DraftID: draft.ID, CardID: draft.Card.ID, CommandID: "cmd-status", Action: SettleSave,
		ExpectedRevision: 2, ExpectedCardVersion: 7, At: testNow.Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	status, err := env.strength.HealthStatus(ctx, healthapi.StatusRequest{Locale: "en", Now: testNow, Access: healthapi.NoAccess})
	if err != nil {
		t.Fatal(err)
	}
	if !status.Ready || status.Value != "1 set" || status.Detail != "1 workout" {
		t.Fatalf("status = %+v", status)
	}
	joined := status.Value + " " + status.Detail
	for _, secret := range []string{
		"Bench press", "private note", "conversation-", "machine-private", "card-", "draft-", "/home/", "token",
	} {
		if strings.Contains(joined, secret) {
			t.Fatalf("status leaked %q: %q", secret, joined)
		}
	}
	ja, err := env.strength.HealthStatus(ctx, healthapi.StatusRequest{Locale: "ja", Now: testNow})
	if err != nil || ja.Value != "1セット" { // i18n-ignore: expected Japanese fixture
		t.Fatalf("ja status = %+v, err=%v", ja, err)
	}
}

func TestExerciseSoftDeleteAndCatalogLinkPreservation(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	changed, err := env.strength.LinkCatalog(ctx, "ex-bench", "barbell_bench_press", "dumbbell_bench_press")
	if err != nil || !changed {
		t.Fatalf("link changed=%v err=%v", changed, err)
	}
	changed, err = env.strength.LinkCatalog(ctx, "ex-bench", "barbell_bench_press", "")
	if err != nil || changed {
		t.Fatalf("stale link changed=%v err=%v, want false", changed, err)
	}
	updated, err := env.strength.UpdateExercise(ctx, "ex-bench", ExerciseInput{Name: "Bench press renamed"})
	if err != nil {
		t.Fatal(err)
	}
	if updated.CatalogKey != "dumbbell_bench_press" {
		t.Fatalf("rename overwrote catalog key: %q", updated.CatalogKey)
	}
	deleted, err := env.strength.DeleteExercise(ctx, "ex-bench")
	if err != nil || deleted.DeletedAt == nil || deleted.CatalogKey != "dumbbell_bench_press" {
		t.Fatalf("deleted = %+v err=%v", deleted, err)
	}
	active, err := env.strength.Exercises(ctx, false)
	if err != nil || len(active) != 1 || active[0].ID != "ex-squat" {
		t.Fatalf("active = %+v err=%v", active, err)
	}
	all, err := env.strength.Exercises(ctx, true)
	if err != nil || len(all) != 2 {
		t.Fatalf("all = %+v err=%v", all, err)
	}
	for _, exercise := range all {
		if exercise.ID == "ex-bench" && exercise.DeletedAt == nil {
			t.Fatal("soft-deleted exercise lost tombstone")
		}
	}
}

func TestSettlementReportExcludesWarmupsAndIsDeterministic(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	draft := env.seedCardDraft("draft-report",
		DraftSet{ExerciseID: "ex-bench", WeightKg: 100, Reps: 5},
		DraftSet{ExerciseID: "ex-bench", WeightKg: 80, Reps: 10},
		DraftSet{ExerciseID: "ex-bench", WeightKg: 40, Reps: 10, Warmup: true},
	)
	result, err := env.strength.Settle(ctx, SettlementCommand{
		DraftID: draft.ID, CardID: draft.Card.ID, CommandID: "cmd-report", Action: SettleSave,
		ExpectedRevision: 1, ExpectedCardVersion: 7, At: testNow.Add(-time.Minute),
	})
	if err != nil || result.Outcome != SettlementApplied {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	report, err := env.strength.Report(ctx, ReportQuery{Days: 30})
	if err != nil {
		t.Fatal(err)
	}
	if report.Workouts != 1 || report.Sets != 2 || report.Reps != 15 || report.VolumeKg != 1300 {
		t.Fatalf("report totals = %+v", report)
	}
	if len(report.Exercises) != 1 {
		t.Fatalf("exercises = %+v", report.Exercises)
	}
	got := report.Exercises[0]
	if got.Name != "Bench press" || got.BestWeightKg != 100 || got.EstimatedOneRMKg != 116.7 {
		t.Fatalf("exercise report = %+v", got)
	}
	again, err := env.strength.Report(ctx, ReportQuery{Days: 30})
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Exercises) != 1 || again.Exercises[0] != got {
		t.Fatalf("report not deterministic: %+v vs %+v", again.Exercises[0], got)
	}
}

func TestReportPageIsLocalizedInAllThreeLanguages(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	seedWorkout(t, env)
	want := map[string]string{
		"en":      "Strength report",
		"ja":      "筋力レポート", // i18n-ignore: expected report title
		"zh-Hans": "力量报告",   // i18n-ignore: expected report title
	}
	for _, lang := range []string{"en", "ja", "zh-Hans"} {
		view := renderOK(t, ctx, env.strength, lang, `{"page":"strength.report","days":30}`, healthapi.NoAccess)
		if view.Title != want[lang] {
			t.Fatalf("%s title = %q, want %q", lang, view.Title, want[lang])
		}
		foundVolume := false
		for _, section := range view.Sections {
			for _, component := range section.Items {
				if component.Key == "report-volume" && component.Value == "600.0" {
					foundVolume = true
				}
			}
		}
		if !foundVolume {
			t.Fatalf("%s report is missing the aggregated volume row", lang)
		}
	}
}

func TestInvalidExerciseAndDraftInputs(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	if _, err := env.strength.CreateExercise(ctx, ExerciseInput{Name: "   "}); !errors.Is(err, ErrInvalidExercise) {
		t.Fatalf("blank exercise err = %v", err)
	}
	if _, err := env.strength.CreateExercise(ctx, ExerciseInput{Name: "Bench press"}); !errors.Is(err, ErrExerciseNameExists) {
		t.Fatalf("duplicate exercise err = %v", err)
	}
	draft := env.seedPageDraft("draft-invalid", DraftSet{ExerciseID: "ex-bench", WeightKg: 60, Reps: 10})
	if _, err := env.strength.SaveDraft(ctx, draft.ID, 1, DraftBody{Sets: []DraftSet{
		{ExerciseID: "missing", WeightKg: 60, Reps: 10},
	}}); !errors.Is(err, ErrInvalidSet) {
		t.Fatalf("unknown exercise err = %v", err)
	}
	if _, err := env.strength.Settle(ctx, SettlementCommand{
		DraftID: draft.ID, CommandID: "cmd-invalid", Action: SettleSave,
		ExpectedRevision: 1, ExpectedCardVersion: 0, At: testNow,
	}); err != nil {
		t.Fatalf("valid settle unexpectedly failed: %v", err)
	}
	if env.store.setCount() != 1 {
		t.Fatalf("sets = %d", env.store.setCount())
	}
}

func TestRenameRejectsAnotherActiveExerciseName(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	_, err := env.strength.UpdateExercise(ctx, "ex-bench", ExerciseInput{Name: "Back squat"})
	if !errors.Is(err, ErrExerciseNameExists) {
		t.Fatalf("rename to duplicate err = %v", err)
	}
	_, err = env.strength.UpdateExercise(ctx, "ex-bench", ExerciseInput{Name: "  back SQUAT "})
	if !errors.Is(err, ErrExerciseNameExists) {
		t.Fatalf("case-insensitive duplicate err = %v", err)
	}
	stored, _ := env.store.Exercise(ctx, "ex-bench")
	if stored.Name != "Bench press" || stored.CatalogKey != "barbell_bench_press" {
		t.Fatalf("failed rename changed exercise: %+v", stored)
	}
	// The store contract enforces the same rule independently of the service
	// pre-check.
	_, err = env.store.UpdateExercise(ctx, "ex-bench", ExerciseInput{Name: "Back squat"}, testNow)
	if !errors.Is(err, ErrExerciseNameExists) {
		t.Fatalf("store duplicate rename err = %v", err)
	}
	if _, err := env.strength.UpdateExercise(ctx, "ex-bench", ExerciseInput{Name: "Bench press"}); err != nil {
		t.Fatalf("rename to own name failed: %v", err)
	}
	if _, err := env.strength.DeleteExercise(ctx, "ex-squat"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.strength.UpdateExercise(ctx, "ex-bench", ExerciseInput{Name: "Back squat"}); err != nil {
		t.Fatalf("rename to a deleted exercise's name should be allowed: %v", err)
	}
}
