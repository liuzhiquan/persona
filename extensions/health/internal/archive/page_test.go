package archive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
	"github.com/nwverse/persona-extensions/extensions/health/internal/healthtest"
)

func pageRequest(lang, state, action string, access healthapi.Access) healthapi.PageRequest {
	return healthapi.PageRequest{
		UIRequest: &ext.UIRequest{UIParams: wire.UIParams{Locale: lang, State: state, Action: action}},
		Access:    access,
	}
}

func actionIDs(view *wire.View) []string {
	var ids []string
	if view == nil {
		return ids
	}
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
	return slices.Contains(actionIDs(view), id)
}

func requireValidView(t *testing.T, view *wire.View) {
	t.Helper()
	if err := wire.CheckView(view); err != nil {
		raw, _ := json.Marshal(view)
		t.Fatalf("wire.CheckView: %v\n%s", err, raw)
	}
}

func viewText(view *wire.View) string {
	var b strings.Builder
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

func TestFeatureRegistrationAndSafeAggregateStatus(t *testing.T) {
	service, store, _ := newTestArchive(t)
	commitTestBatch(t, store, testBatch("b1", 1, 1), testNow)

	feature := service.Feature()
	if feature.Area != healthapi.AreaArchive || feature.Page == nil || feature.Status == nil {
		t.Fatalf("feature: %+v", feature)
	}
	registry := healthapi.NewRegistry()
	if err := registry.Register(feature); err != nil {
		t.Fatalf("register archive feature: %v", err)
	}
	if registered, ok := registry.Feature(healthapi.AreaArchive); !ok || registered.Page != feature.Page || registered.Status != feature.Status {
		t.Fatalf("registered feature: %+v %v", registered, ok)
	}
	status, err := service.HealthStatus(context.Background(), healthapi.StatusRequest{
		Locale: "en", Now: testNow, Access: healthapi.NoAccess,
	})
	if err != nil || !status.Ready || status.Value == "" {
		t.Fatalf("status: %+v %v", status, err)
	}
	for _, sensitive := range []string{
		string(testUUID(1)), "stream-a", "Example Watch", "com.example.health", "/tmp/archive", "credential-token",
	} {
		if strings.Contains(status.Value, sensitive) || strings.Contains(status.Detail, sensitive) {
			t.Fatalf("status exposed %q: %+v", sensitive, status)
		}
	}
}

func TestNoAccessOmitsWriteControlsAndActionsFailClosed(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	service, err := New(Options{Store: store, Locale: "en", Clock: healthtest.NewClock(testNow)})
	if err != nil {
		t.Fatal(err)
	}

	view, err := service.Render(ctx, pageRequest("en", healthapi.StateForArea(healthapi.AreaArchive), "", healthapi.NoAccess))
	if err != nil {
		t.Fatal(err)
	}
	if containsAction(view, actionEnable) || containsAction(view, actionDisable) {
		t.Fatalf("NoAccess view has a settings write: %v", actionIDs(view))
	}
	requireValidView(t, view)
	if !view.NoCache || len(view.State) > healthapi.MaxStateBytes {
		t.Fatalf("safe view state: nocache=%v bytes=%d", view.NoCache, len(view.State))
	}

	_, err = service.Action(ctx, pageRequest("en", view.State, actionEnable, healthapi.NoAccess))
	var wireErr *ext.Error
	if !errors.As(err, &wireErr) || wireErr.Code != wire.ErrorCodePermissionDenied {
		t.Fatalf("direct write without access: %v", err)
	}
	if settings, _ := store.ArchiveSettings(ctx); settings.Enabled || settings.Revision != 0 {
		t.Fatalf("denied write changed settings: %+v", settings)
	}

	allowed := healthtest.Allow(healthapi.CapabilityArchiveWrite)
	view, err = service.Render(ctx, pageRequest("en", view.State, "", allowed))
	if err != nil || !containsAction(view, actionEnable) {
		t.Fatalf("allowed view should offer explicit enable: %v %v", actionIDs(view), err)
	}
	result, err := service.Action(ctx, pageRequest("en", view.State, actionEnable, allowed))
	if err != nil {
		t.Fatal(err)
	}
	if !containsAction(result.View, actionDisable) {
		t.Fatalf("after enable: %v", actionIDs(result.View))
	}
	requireValidView(t, result.View)
	if settings, _ := store.ArchiveSettings(ctx); !settings.Enabled || settings.Revision != 1 {
		t.Fatalf("enabled settings: %+v", settings)
	}

	_, err = service.Action(ctx, pageRequest("en", result.View.State, actionDisable, healthapi.NoAccess))
	if !errors.As(err, &wireErr) || wireErr.Code != wire.ErrorCodePermissionDenied {
		t.Fatalf("disable without access: %v", err)
	}
	if settings, _ := store.ArchiveSettings(ctx); !settings.Enabled {
		t.Fatal("denied disable turned the archive off")
	}
}

func TestWriteCapabilityDistinguishesBrowsing(t *testing.T) {
	service, _, _ := newTestArchive(t)
	for _, action := range []string{"", "samples.open", "samples.next", "samples.show_deleted", "samples.live_only",
		"changes.open", "changes.next", "batch.open", "batch.find", "archive.overview", "home"} {
		if capability, write := service.WriteCapability(action); write || capability != "" {
			t.Fatalf("read-only action %q mapped to %q/%v", action, capability, write)
		}
	}
	for _, action := range []string{actionEnable, actionDisable, "archive.enable", "archive.disable"} {
		if capability, write := service.WriteCapability(action); !write || capability != healthapi.CapabilityArchiveWrite {
			t.Fatalf("write action %q mapped to %q/%v", action, capability, write)
		}
	}
}

func TestAllPagesRenderValidWireViewsInThreeLanguages(t *testing.T) {
	service, store, _ := newTestArchive(t)
	commitTestBatch(t, store, testBatch("b1", 1, 2), testNow)
	states := []string{
		`{"page":"archive"}`,
		`{"page":"archive","mode":"samples","type":"heart_rate"}`,
		`{"page":"archive","mode":"changes"}`,
		`{"page":"archive","mode":"batch","batch":"b1"}`,
		`{"page":"archive","seq":1}`,
	}
	for _, lang := range []string{"en", "ja", "zh-Hans"} {
		for _, state := range states {
			t.Run(lang+"/"+state, func(t *testing.T) {
				view, err := service.Render(context.Background(), pageRequest(lang, state, "", healthtest.Allow(healthapi.CapabilityArchiveWrite)))
				if err != nil {
					t.Fatal(err)
				}
				if view.Title == "" || view.State == "" || !view.NoCache {
					t.Fatalf("view shape: %+v", view)
				}
				requireValidView(t, view)
				raw, err := json.Marshal(view)
				if err != nil {
					t.Fatal(err)
				}
				if err := exttest.CheckView(raw, false); err != nil {
					t.Fatalf("wire contract: %v\n%s", err, raw)
				}
			})
		}
	}

	samples, err := service.Render(context.Background(), pageRequest("en", states[1], "", healthapi.NoAccess))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(viewText(samples), "61 count/min") {
		t.Fatalf("sample value missing: %s", viewText(samples))
	}
	batch, err := service.Render(context.Background(), pageRequest("en", states[3], "", healthapi.NoAccess))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(viewText(batch), "Inserted 2") {
		t.Fatalf("batch receipt missing: %s", viewText(batch))
	}

	if _, err := service.Render(context.Background(), pageRequest("en", `{"page":"future.thing"}`, "", healthapi.NoAccess)); !errors.Is(err, healthapi.ErrInvalidState) {
		t.Fatalf("unknown page: %v", err)
	}
	oversized := `{"page":"archive","batch":"` + strings.Repeat("a", healthapi.MaxStateBytes) + `"}`
	if _, err := service.Render(context.Background(), pageRequest("en", oversized, "", healthapi.NoAccess)); !errors.Is(err, healthapi.ErrInvalidState) {
		t.Fatalf("oversized state: %v", err)
	}
}

func TestBatchLookupActionIsReadOnlyAndValidatesID(t *testing.T) {
	service, store, _ := newTestArchive(t)
	commitTestBatch(t, store, testBatch("b1", 1, 1), testNow)
	access := healthapi.NoAccess

	req := pageRequest("en", `{"page":"archive"}`, "batch.find", access)
	req.Values = map[string]string{"batch": "b1"}
	result, err := service.Action(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(viewText(result.View), "Inserted 1") {
		t.Fatalf("lookup result: %s", viewText(result.View))
	}
	requireValidView(t, result.View)

	req.Values = map[string]string{"batch": "not valid"}
	_, err = service.Action(context.Background(), req)
	var wireErr *ext.Error
	if !errors.As(err, &wireErr) || wireErr.Code != "invalid_params" {
		t.Fatalf("invalid batch id: %v", err)
	}
}

func TestOverviewTypeListIsBounded(t *testing.T) {
	service, store, _ := newTestArchive(t)
	const typeCount = 320
	for i := 0; i < typeCount; i++ {
		batch := testBatch(fmt.Sprintf("type-batch-%d", i), i, 1)
		batch.Of = SampleType(fmt.Sprintf("type_%03d", i))
		commitTestBatch(t, store, batch, testNow)
	}

	accessModes := []struct {
		name   string
		access healthapi.Access
	}{
		{"read-only", healthapi.NoAccess},
		{"writable", healthtest.Allow(healthapi.CapabilityArchiveWrite)},
	}
	for _, mode := range accessModes {
		for _, lang := range []string{"en", "ja", "zh-Hans"} {
			t.Run(mode.name+"/"+lang, func(t *testing.T) {
				view, err := service.Render(context.Background(), pageRequest(
					lang, healthapi.StateForArea(healthapi.AreaArchive), "", mode.access))
				if err != nil {
					t.Fatal(err)
				}
				requireValidView(t, view)
				raw, err := json.Marshal(view)
				if err != nil {
					t.Fatal(err)
				}
				if err := exttest.CheckView(raw, false); err != nil {
					t.Fatalf("exttest view contract: %v", err)
				}
				typeRows := 0
				for _, id := range actionIDs(view) {
					if id == "samples.open" {
						typeRows++
					}
				}
				if typeRows != maxOverviewTypes {
					t.Fatalf("type rows = %d, want %d", typeRows, maxOverviewTypes)
				}
				if !strings.Contains(viewText(view), "220") {
					t.Fatalf("overview does not summarize the remaining types: %s", viewText(view))
				}
			})
		}
	}
}

var placeholderPattern = regexp.MustCompile(`\{([a-z]+)\}`)

func TestLocalesHaveMatchingKeysAndPlaceholders(t *testing.T) {
	base := translations["en"]
	for _, lang := range []string{"ja", "zh-Hans"} {
		other := translations[lang]
		if len(base) != len(other) {
			t.Fatalf("%s has %d keys, en has %d", lang, len(other), len(base))
		}
		for key, value := range base {
			if other[key] == "" {
				t.Fatalf("%s missing %q", lang, key)
			}
			want := placeholderPattern.FindAllString(value, -1)
			got := placeholderPattern.FindAllString(other[key], -1)
			slices.Sort(want)
			slices.Sort(got)
			if !reflect.DeepEqual(want, got) {
				t.Fatalf("%s %q placeholders %v != %v", lang, key, got, want)
			}
		}
	}
}
