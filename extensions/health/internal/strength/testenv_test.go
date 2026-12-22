package strength

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

var testNow = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

type testEnv struct {
	t         *testing.T
	store     *memoryStore
	clock     *testClock
	catalog   *fakeCatalog
	projector *recordingProjector
	strength  *Strength
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	store := newMemoryStore()
	clock := newTestClock(testNow)
	catalog := &fakeCatalog{entries: map[CatalogKey]CatalogEntry{
		"barbell_bench_press": {
			Key:       "barbell_bench_press",
			Name:      LocalizedText{En: "Barbell bench press", Ja: "バーベルベンチプレス", ZhHans: "杠铃卧推"}, // i18n-ignore: catalog fixture
			Equipment: "barbell", Primary: []string{"chest"}, Secondary: []string{"triceps"},
			Instructions: []LocalizedText{{En: "Lower to the chest.", Ja: "胸まで下ろします。", ZhHans: "下放到胸部。"}}, // i18n-ignore: catalog fixture
			Images:       []MediaAsset{{Ref: "bench-start.png", Width: 640, Height: 480}},
			License: AssetLicense{
				SPDX: "MIT", Attribution: "Example Muscle Atlas",
				NoticeURL: "https://example.com/atlas/license",
			},
		},
		"dumbbell_bench_press": {
			Key: "dumbbell_bench_press", Name: LocalizedText{En: "Dumbbell bench press"},
			Equipment: "dumbbell", Primary: []string{"chest"},
		},
	}}
	projector := &recordingProjector{}
	strength, err := New(Options{
		Store: store, Catalog: catalog, Clock: clock, Location: time.UTC, Locale: "en", Cards: projector,
	})
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{t: t, store: store, clock: clock, catalog: catalog, projector: projector, strength: strength}
	store.seedExercise(Exercise{
		ID: "ex-bench", Name: "Bench press", Aliases: []string{"bench"},
		PrimaryMuscles: []string{"chest"}, SecondaryMuscles: []string{"triceps"},
		Equipment: "barbell", CatalogKey: "barbell_bench_press",
	})
	store.seedExercise(Exercise{
		ID: "ex-squat", Name: "Back squat", PrimaryMuscles: []string{"quads", "glutes"},
		Equipment: "barbell",
	})
	return env
}

func (e *testEnv) seedCardDraft(id DraftID, sets ...DraftSet) Draft {
	e.t.Helper()
	if len(sets) == 0 {
		sets = []DraftSet{{ExerciseID: "ex-bench", WeightKg: 60, Reps: 10}}
	}
	return e.store.seedDraft(Draft{
		ID: id, Kind: DraftWorkout, Status: DraftOpen, Revision: 1,
		Body: DraftBody{Sets: sets},
		Card: CardReference{
			ID: CardID("card-" + string(id)), ConversationID: "conversation-" + string(id),
			MachineID: "machine-private", Version: 7, Revision: 1,
		},
	})
}

func (e *testEnv) seedPageDraft(id DraftID, sets ...DraftSet) Draft {
	e.t.Helper()
	if len(sets) == 0 {
		sets = []DraftSet{{ExerciseID: "ex-bench", WeightKg: 60, Reps: 10}}
	}
	return e.store.seedDraft(Draft{
		ID: id, Kind: DraftWorkout, Status: DraftOpen, Revision: 1,
		Body: DraftBody{Sets: sets},
	})
}

func pageRequest(lang, state string, access healthapi.Access) healthapi.PageRequest {
	return healthapi.PageRequest{
		UIRequest: &ext.UIRequest{UIParams: wire.UIParams{Locale: lang, State: state}},
		Access:    access,
	}
}

func writeAccess() healthapi.Access {
	return healthapi.AccessFunc(func(capability healthapi.Capability) bool {
		return capability == healthapi.CapabilityStrengthWrite
	})
}

func renderOK(t *testing.T, ctx context.Context, strength *Strength, lang, state string, access healthapi.Access) *wire.View {
	t.Helper()
	view, err := strength.Render(ctx, pageRequest(lang, state, access))
	if err != nil {
		t.Fatalf("Render(%s, %s): %v", lang, state, err)
	}
	if err := wire.CheckView(view); err != nil {
		t.Fatalf("CheckView: %v", err)
	}
	assertViewContract(t, view)
	return view
}

func actionOK(t *testing.T, ctx context.Context, strength *Strength, lang, state, action string, values map[string]string, access healthapi.Access) *wire.ActionResult {
	t.Helper()
	req := pageRequest(lang, state, access)
	req.Action = action
	req.Values = values
	result, err := strength.Action(ctx, req)
	if err != nil {
		t.Fatalf("Action(%s): %v", action, err)
	}
	if result.View != nil {
		if err := wire.CheckView(result.View); err != nil {
			t.Fatalf("Action(%s) CheckView: %v", action, err)
		}
		assertViewContract(t, result.View)
	}
	if result.Conversation != nil {
		t.Fatalf("Action(%s) started or opened a conversation", action)
	}
	if messageKeyPattern.MatchString(strings.TrimSpace(result.Toast)) {
		t.Fatalf("Action(%s) returned untranslated toast %q", action, result.Toast)
	}
	return result
}

// assertViewContract duplicates the issue's explicit invariants so a future
// wire relaxation cannot silently weaken them.
func assertViewContract(t *testing.T, view *wire.View) {
	t.Helper()
	if view == nil {
		t.Fatal("nil view")
	}
	keys := map[string]bool{}
	for _, section := range view.Sections {
		for _, component := range section.Items {
			if component.Key != "" {
				if keys[component.Key] {
					t.Fatalf("duplicate component key %q", component.Key)
				}
				keys[component.Key] = true
			}
			if component.Control != nil && component.Key == "" {
				t.Fatalf("control row %q has no key", component.Title)
			}
			if component.Role == wire.ButtonRoleDestructive && (component.Action == nil || component.Action.Confirm == "") {
				t.Fatalf("destructive button %q lacks confirmation", component.Title)
			}
			for _, rowAction := range component.Actions {
				if rowAction.Role == wire.ButtonRoleDestructive && rowAction.Action.Confirm == "" {
					t.Fatalf("destructive row action %q lacks confirmation", rowAction.Title)
				}
			}
		}
	}
}

func allActionIDs(view *wire.View) []string {
	actions := wire.Actions(view)
	ids := make([]string, 0, len(actions))
	for _, action := range actions {
		ids = append(ids, action.ID)
	}
	return ids
}

func resultPageState(t *testing.T, result *wire.ActionResult) pageState {
	t.Helper()
	if result == nil || result.View == nil {
		t.Fatal("action returned no view")
	}
	state, err := parsePageState(result.View.State)
	if err != nil {
		t.Fatalf("parse result state: %v", err)
	}
	return state
}
