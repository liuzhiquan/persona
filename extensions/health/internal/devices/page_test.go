package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

func requireValidView(t *testing.T, view *wire.View) {
	t.Helper()
	if err := wire.CheckView(view); err != nil {
		raw, _ := json.Marshal(view)
		t.Fatalf("wire.CheckView: %v\n%s", err, raw)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if err := exttest.CheckView(raw, false); err != nil {
		t.Fatalf("exttest.CheckView: %v\n%s", err, raw)
	}
}

func viewText(view *wire.View) string {
	var b strings.Builder
	b.WriteString(view.Title)
	for _, section := range view.Sections {
		b.WriteString(section.Title)
		b.WriteString(section.Footer)
		for _, item := range section.Items {
			b.WriteString(item.Title)
			b.WriteString(item.Subtitle)
			b.WriteString(item.Text)
			b.WriteString(item.Value)
		}
	}
	return b.String()
}

func actionIDs(view *wire.View) []string {
	var ids []string
	for _, section := range view.Sections {
		for _, item := range section.Items {
			if item.Action != nil {
				ids = append(ids, item.Action.ID)
			}
			if item.Control != nil {
				ids = append(ids, item.Control.Action.ID)
			}
			for _, rowAction := range item.Actions {
				ids = append(ids, rowAction.Action.ID)
			}
		}
	}
	return ids
}

func containsAction(view *wire.View, id string) bool {
	for _, candidate := range actionIDs(view) {
		if candidate == id {
			return true
		}
	}
	return false
}

func componentCount(view *wire.View) int {
	count := 0
	for _, section := range view.Sections {
		for _, item := range section.Items {
			count += max(1, len(item.Tiles)+len(item.Nodes)+len(item.Pins)+len(item.Markers))
		}
	}
	return count
}

func assertInteractionKeys(t *testing.T, view *wire.View) {
	t.Helper()
	seen := make(map[string]bool)
	for _, section := range view.Sections {
		for _, item := range section.Items {
			interactive := item.Action != nil || item.Control != nil || len(item.Actions) > 0
			if interactive && item.Key == "" {
				t.Fatalf("interactive component without key: %+v", item)
			}
			if item.Key != "" {
				if seen[item.Key] {
					t.Fatalf("duplicate component key %q", item.Key)
				}
				seen[item.Key] = true
			}
		}
	}
}

func seedTell(t *testing.T, env *testEnv, clientID string, state TellState) Tell {
	t.Helper()
	ctx := context.Background()
	received, err := env.devices.tells.Receive(ctx, testCaller(t), TellRequest{ClientID: clientID, Text: "private entry text"})
	if err != nil {
		t.Fatal(err)
	}
	tell := received.Tell
	if state == TellDelivered || state == TellExecuted {
		tell, err = env.store.MarkTellDelivered(ctx, tell.ID, "delivery-1", testNow)
		if err != nil {
			t.Fatal(err)
		}
	}
	if state == TellExecuted {
		tell, err = env.store.MarkTellExecuted(ctx, tell.ID, "execution-1", testNow)
		if err != nil {
			t.Fatal(err)
		}
	}
	return tell
}

func seedWorkoutReceipt(t *testing.T, env *testEnv, id string) WorkoutReceipt {
	t.Helper()
	report := testWorkoutReport(id)
	day, err := report.TrainingDay("UTC")
	if err != nil {
		t.Fatal(err)
	}
	receipt := WorkoutReceipt{
		Key: IdempotencyKey(id), WorkoutID: id, TaskID: TaskID(id), TrainingDay: day, AcceptedAt: testNow,
	}
	if _, _, err := env.store.SaveWorkoutReceipt(context.Background(), receipt); err != nil {
		t.Fatal(err)
	}
	return receipt
}

func TestNoAccessStripsWriteControlsAndActionsFailClosed(t *testing.T) {
	env := newTestEnv(t, func(options *Options) { options.Delivery = &fakeTellDelivery{} })
	tell := seedTell(t, env, "client-1", TellReceived)
	ctx := context.Background()
	detailState := fmt.Sprintf(`{"page":"tell","id":%q}`, tell.ID)

	view, err := env.devices.Render(ctx, pageRequest("en", detailState, "", healthapi.NoAccess))
	if err != nil {
		t.Fatal(err)
	}
	if containsAction(view, actionTellRetry) || containsAction(view, actionDeviceSelect) {
		t.Fatalf("NoAccess view has write actions: %v", actionIDs(view))
	}
	requireValidView(t, view)

	_, err = env.devices.Action(ctx, pageRequest("en", detailState, actionTellRetry, healthapi.NoAccess))
	if extErrorCode(err) != wire.ErrorCodePermissionDenied {
		t.Fatalf("retry without access: %v code=%q", err, extErrorCode(err))
	}
	_, err = env.devices.Action(ctx, pageRequest("en", healthapi.StateForArea(healthapi.AreaDevices), actionDeviceSelect, healthapi.NoAccess))
	if extErrorCode(err) != wire.ErrorCodePermissionDenied {
		t.Fatalf("select without access: %v code=%q", err, extErrorCode(err))
	}

	allowed, err := env.devices.Render(ctx, pageRequest("en", detailState, "", readyAccess()))
	if err != nil || !containsAction(allowed, actionTellRetry) {
		t.Fatalf("allowed retry action missing: view=%+v err=%v", allowed, err)
	}
	requireValidView(t, allowed)
}

type failingWorkoutLister struct {
	*MemoryStore
}

func (f *failingWorkoutLister) ListWorkoutReceipts(context.Context, WorkoutReceiptQuery) (WorkoutReceiptPage, error) {
	return WorkoutReceiptPage{}, errors.New("receipt store unavailable")
}

func TestWorkoutListFailureDoesNotShowZeroTotal(t *testing.T) {
	env := newTestEnv(t, nil)
	env.devices.workouts.store = &failingWorkoutLister{MemoryStore: env.store}
	view, err := env.devices.Render(context.Background(), pageRequest("en", `{"page":"workouts"}`, "", healthapi.NoAccess))
	if err != nil {
		t.Fatal(err)
	}
	requireValidView(t, view)
	text := viewText(view)
	if strings.Contains(text, "0") {
		t.Fatalf("failed receipt read rendered a zero count: %s", text)
	}
	if !strings.Contains(text, tr("en", "error.unavailable")) {
		t.Fatalf("failed receipt read did not explain unavailability: %s", text)
	}
}

func TestTellDetailUsesDistinctStateAndSourceLabels(t *testing.T) {
	env := newTestEnv(t, nil)
	tell := seedTell(t, env, "client-labels-1", TellReceived)
	state := fmt.Sprintf(`{"page":"tell","id":%q}`, tell.ID)
	for _, lang := range []string{"en", "ja", "zh-Hans"} {
		view, err := env.devices.Render(context.Background(), pageRequest(lang, state, "", healthapi.NoAccess))
		if err != nil {
			t.Fatal(err)
		}
		requireValidView(t, view)
		titles := map[string]string{}
		for _, section := range view.Sections {
			for _, item := range section.Items {
				if item.Key == "tell-detail-state" || item.Key == "tell-detail-source" {
					titles[item.Key] = item.Title
				}
			}
		}
		if titles["tell-detail-state"] != tr(lang, "tell.state") {
			t.Fatalf("%s state title=%q", lang, titles["tell-detail-state"])
		}
		if titles["tell-detail-source"] != tr(lang, "tell.source") {
			t.Fatalf("%s source title=%q", lang, titles["tell-detail-source"])
		}
		if titles["tell-detail-state"] == titles["tell-detail-source"] {
			t.Fatalf("%s state and source labels are not distinct", lang)
		}
	}
}

func TestEveryLocaleAndPageModePassesBothViewChecks(t *testing.T) {
	env := newTestEnv(t, func(options *Options) { options.Delivery = &fakeTellDelivery{} })
	ctx := context.Background()
	received := seedTell(t, env, "client-received", TellReceived)
	delivered := seedTell(t, env, "client-delivered", TellDelivered)
	executed := seedTell(t, env, "client-executed", TellExecuted)
	workout := seedWorkoutReceipt(t, env, "workout-page-1")

	states := []struct {
		name  string
		state string
	}{
		{name: "devices", state: `{"page":"devices"}`},
		{name: "tell list", state: `{"page":"tell"}`},
		{name: "tell received", state: fmt.Sprintf(`{"page":"tell","id":%q}`, received.ID)},
		{name: "tell delivered", state: fmt.Sprintf(`{"page":"tell","id":%q}`, delivered.ID)},
		{name: "tell executed", state: fmt.Sprintf(`{"page":"tell","id":%q}`, executed.ID)},
		{name: "tell missing", state: `{"page":"tell","id":"tell_missing"}`},
		{name: "workouts list", state: `{"page":"workouts"}`},
		{name: "workout detail", state: fmt.Sprintf(`{"page":"workouts","id":%q}`, workout.WorkoutID)},
		{name: "workout missing", state: `{"page":"workouts","id":"workout-missing"}`},
	}
	for _, lang := range []string{"en", "ja", "zh-Hans"} {
		for _, test := range states {
			for _, access := range []healthapi.Access{healthapi.NoAccess, readyAccess()} {
				name := fmt.Sprintf("%s/%s/access=%v", lang, test.name, access != nil)
				t.Run(name, func(t *testing.T) {
					view, err := env.devices.Render(ctx, pageRequest(lang, test.state, "", access))
					if err != nil {
						t.Fatal(err)
					}
					requireValidView(t, view)
					assertInteractionKeys(t, view)
					if componentCount(view) >= wire.ItemsMost {
						t.Fatalf("component count %d is not safely below %d", componentCount(view), wire.ItemsMost)
					}
				})
			}
		}
	}

	for _, availability := range []Availability{AvailabilityOffline, AvailabilityPermissionDenied, AvailabilityPermissionRequired, AvailabilityUnsupported, AvailabilityNoDevice, AvailabilityUnpaired} {
		switch availability {
		case AvailabilityNoDevice:
			env.devices.mu.Lock()
			env.devices.selectedDevice = ""
			env.devices.mu.Unlock()
		case AvailabilityUnpaired:
			env.devices.mu.Lock()
			env.devices.selectedDevice = "phone-removed"
			env.devices.mu.Unlock()
		default:
			device := testDevice("phone-selected", availability != AvailabilityOffline, PermissionGranted)
			if availability == AvailabilityPermissionDenied {
				device.Permission = PermissionDenied
			}
			if availability == AvailabilityPermissionRequired {
				device.Permission = PermissionUnknown
			}
			if availability == AvailabilityUnsupported {
				device.ProtocolVersions = nil
			}
			env.transport.SetDevices([]Device{device})
		}
		view, err := env.devices.Render(ctx, pageRequest("en", `{"page":"devices"}`, "", healthapi.NoAccess))
		if err != nil {
			t.Fatalf("%s: %v", availability, err)
		}
		requireValidView(t, view)
		text := viewText(view)
		if !strings.Contains(text, "unavailable") && availability != AvailabilityNoDevice && availability != AvailabilityUnpaired {
			t.Fatalf("%s view does not explain unavailability: %s", availability, text)
		}
	}
}

func TestActionResultViewsPassBothChecks(t *testing.T) {
	env := newTestEnv(t, func(options *Options) { options.Delivery = &fakeTellDelivery{} })
	ctx := context.Background()
	tell := seedTell(t, env, "client-action", TellReceived)
	workout := seedWorkoutReceipt(t, env, "workout-action-1")
	tests := []struct {
		action string
		state  string
		values map[string]string
	}{
		{action: actionDevicesOpen, state: `{"page":"tell"}`},
		{action: actionTellOpen, state: `{"page":"devices"}`},
		{action: actionWorkoutsOpen, state: `{"page":"tell"}`},
		{action: actionDevicesFetch, state: `{"page":"devices"}`},
		{action: actionDeviceSelect, state: `{"page":"devices"}`, values: map[string]string{"device": "phone-selected"}},
		{action: actionTellDetail, state: `{"page":"tell"}`, values: map[string]string{"id": tell.ID}},
		{action: actionTellBack, state: fmt.Sprintf(`{"page":"tell","id":%q}`, tell.ID)},
		{action: actionTellRetry, state: fmt.Sprintf(`{"page":"tell","id":%q}`, tell.ID), values: map[string]string{"id": tell.ID}},
		{action: actionWorkoutOpen, state: `{"page":"workouts"}`, values: map[string]string{"id": workout.WorkoutID}},
		{action: actionWorkoutBack, state: fmt.Sprintf(`{"page":"workouts","id":%q}`, workout.WorkoutID)},
		{action: actionWorkoutFind, state: `{"page":"workouts"}`, values: map[string]string{"workout_id": workout.WorkoutID}},
	}
	for _, test := range tests {
		result, err := env.devices.Action(ctx, pageRequestWithValues("ja", test.state, test.action, test.values, readyAccess()))
		if err != nil {
			t.Fatalf("%s: %v", test.action, err)
		}
		if result.View == nil {
			t.Fatalf("%s returned no view", test.action)
		}
		requireValidView(t, result.View)
	}
}

func TestLongListsStayFarBelowWireItemsMost(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := context.Background()
	const total = 1000
	for i := 0; i < total; i++ {
		_, _, err := env.store.CreateTell(ctx, Tell{
			ID: fmt.Sprintf("tell_bulk_%04d", i), InstallationID: "install-1",
			ClientID: fmt.Sprintf("client-%04d", i), Text: "bulk entry", Source: SourceTool,
			ReceivedAt: testNow.Add(time.Duration(i) * time.Second),
		})
		if err != nil {
			t.Fatal(err)
		}
		workoutID := fmt.Sprintf("workout-bulk-%04d", i)
		_, _, err = env.store.SaveWorkoutReceipt(ctx, WorkoutReceipt{
			Key: IdempotencyKey(workoutID), WorkoutID: workoutID, TaskID: TaskID(workoutID),
			TrainingDay: TrainingDay{Date: "2026-12-23", Timezone: "UTC"}, AcceptedAt: testNow,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	devices := make([]Device, 0, total)
	for i := 0; i < total; i++ {
		device := testDevice(fmt.Sprintf("phone-bulk-%04d", i), true, PermissionGranted)
		devices = append(devices, device)
	}
	env.transport.SetDevices(devices)

	view, err := env.devices.Render(ctx, pageRequest("en", `{"page":"devices"}`, "", readyAccess()))
	if err != nil {
		t.Fatal(err)
	}
	requireValidView(t, view)
	if componentCount(view) > UIPageSize*2+10 {
		t.Fatalf("device list not capped: %d", componentCount(view))
	}

	assertPagedViews := func(initialState, nextAction, listName string) {
		t.Helper()
		state := initialState
		pages := 0
		for {
			result, err := env.devices.Action(ctx, pageRequest("en", state, "", readyAccess()))
			if err != nil {
				t.Fatalf("%s render page %d: %v", listName, pages, err)
			}
			view := result.View
			requireValidView(t, view)
			if componentCount(view) >= wire.ItemsMost {
				t.Fatalf("%s page %d has %d components", listName, pages, componentCount(view))
			}
			pages++
			var cursor string
			for _, section := range view.Sections {
				for _, item := range section.Items {
					if item.Action != nil && item.Action.ID == nextAction {
						cursor = item.Action.Values["cursor"]
					}
				}
			}
			if cursor == "" {
				break
			}
			actionResult, err := env.devices.Action(ctx, pageRequestWithValues("en", view.State, nextAction, map[string]string{"cursor": cursor}, readyAccess()))
			if err != nil {
				t.Fatalf("%s next: %v", listName, err)
			}
			view = actionResult.View
			requireValidView(t, view)
			if componentCount(view) >= wire.ItemsMost {
				t.Fatalf("%s next page has %d components", listName, componentCount(view))
			}
			state = view.State
			if pages > total/UIPageSize+2 {
				t.Fatalf("%s did not terminate", listName)
			}
		}
		if pages < total/UIPageSize {
			t.Fatalf("%s pages=%d, want full bounded traversal", listName, pages)
		}
	}
	assertPagedViews(`{"page":"tell"}`, actionTellNext, "tells")
	assertPagedViews(`{"page":"workouts"}`, actionWorkoutNext, "workouts")
}

func TestLocaleKeysAndPlaceholdersMatch(t *testing.T) {
	base := translations["en"]
	for _, lang := range []string{"ja", "zh-Hans"} {
		other := translations[lang]
		baseKeys := make([]string, 0, len(base))
		for key := range base {
			baseKeys = append(baseKeys, key)
		}
		sort.Strings(baseKeys)
		for _, key := range baseKeys {
			if other[key] == "" {
				t.Fatalf("%s missing %q", lang, key)
			}
			if placeholders(base[key]) != placeholders(other[key]) {
				t.Fatalf("%s %q placeholders differ: %q vs %q", lang, key, base[key], other[key])
			}
		}
		for key := range other {
			if base[key] == "" {
				t.Fatalf("%s has extra key %q", lang, key)
			}
		}
	}
}

func placeholders(value string) string {
	var found []string
	for {
		start := strings.Index(value, "{")
		if start < 0 {
			break
		}
		end := strings.Index(value[start:], "}")
		if end < 0 {
			break
		}
		found = append(found, value[start:start+end+1])
		value = value[start+end+1:]
	}
	sort.Strings(found)
	return strings.Join(found, ",")
}
