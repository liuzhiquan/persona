package integration_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistant/settings"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/proto"
)

func readHiddenLauncherSetting(t *testing.T, ctx context.Context, store *durableBatchMemStore) []string {
	t.Helper()
	var hidden []string
	if _, err := store.Setting(ctx, models.LaunchersHiddenKey, &hidden); err != nil {
		t.Fatal(err)
	}
	return hidden
}

func TestPersonaSettingsLaunchersHiddenApprovalLifecycle(t *testing.T) {
	ctx := t.Context()
	store := newDurableBatchMemStore()
	if err := store.PutSetting(ctx, models.LaunchersHiddenKey, []string{"restore-me"}); err != nil {
		t.Fatal(err)
	}
	if err := store.PutSetting(ctx, "assistant", map[string]any{
		"main": "main-sess", "machine_id": "server", "orchestration_policy": settings.OrchestrationAutonomous,
	}); err != nil {
		t.Fatal(err)
	}
	hub := newBatchTestHub("en", true, assistant.Device{ID: "server", Name: "Dev Host", Online: true, Reachable: true})
	hub.sessions["server"] = []proto.Session{{MachineID: "server", SessionID: "main-sess", Assistant: true}}
	s := newBatchService(t, hub, store)
	key := settings.LaunchersHiddenKey

	listRes := callSettingsTool(ctx, s, "main-sess", map[string]any{"action": "list", "query": key})
	if listRes.IsError || !strings.Contains(toolResultText(listRes), key) || !strings.Contains(toolResultText(listRes), "get, add, remove") {
		t.Fatalf("list does not expose %s: %s", key, toolResultText(listRes))
	}
	getRes := callSettingsTool(ctx, s, "main-sess", map[string]any{"action": "get", "key": key})
	var got []string
	if getRes.IsError || json.Unmarshal([]byte(toolResultText(getRes)), &got) != nil || !slices.Equal(got, []string{"restore-me"}) {
		t.Fatalf("get launchers.hidden = %s, %v", toolResultText(getRes), got)
	}
	select {
	case card := <-hub.cards:
		t.Fatalf("read-only calls emitted a card: %+v", card)
	default:
	}

	for _, tc := range []struct{ action, name string }{{"add", ""}, {"add", "bad name"}, {"remove", "1bad"}, {"remove", "bad/slash"}} {
		res := callSettingsTool(ctx, s, "main-sess", map[string]any{"action": tc.action, "key": key, "value": tc.name})
		if !res.IsError {
			t.Errorf("%s %q succeeded: %s", tc.action, tc.name, toolResultText(res))
		}
	}
	if hidden := readHiddenLauncherSetting(t, ctx, store); !slices.Equal(hidden, []string{"restore-me"}) {
		t.Fatalf("invalid names changed storage: %v", hidden)
	}
	select {
	case card := <-hub.cards:
		t.Fatalf("invalid names emitted a card: %+v", card)
	default:
	}

	denyDone := make(chan proto.ToolResult, 1)
	go func() {
		denyDone <- callSettingsTool(ctx, s, "main-sess", map[string]any{"action": "add", "key": key, "value": "denied-me"})
	}()
	denyCard := awaitBatchCard(t, hub)
	if denyCard.Kind != proto.IxPermission || denyCard.ToolName != settings.ToolName || denyCard.DecisionClass != proto.DecisionMoney || !strings.Contains(denyCard.Summary, "denied-me") {
		t.Fatalf("unexpected hide approval card: %+v", denyCard)
	}
	if hidden := readHiddenLauncherSetting(t, ctx, store); slices.Contains(hidden, "denied-me") {
		t.Fatalf("pending card already hid the launcher: %v", hidden)
	}
	answerCard(t, ctx, s, denyCard.ID, false)
	if res := <-denyDone; res.IsError || !strings.Contains(toolResultText(res), "declined") {
		t.Fatalf("declined hide result: %+v", res)
	}
	if hidden := readHiddenLauncherSetting(t, ctx, store); slices.Contains(hidden, "denied-me") {
		t.Fatalf("declined card hid the launcher: %v", hidden)
	}

	addDone := make(chan proto.ToolResult, 1)
	go func() {
		addDone <- callSettingsTool(ctx, s, "main-sess", map[string]any{"action": "add", "key": key, "value": " new-hide "})
	}()
	addCard := awaitBatchCard(t, hub)
	if !strings.Contains(addCard.Summary, "Hide") || !strings.Contains(addCard.Summary, "new-hide") {
		t.Fatalf("hide card summary: %s", addCard.Summary)
	}
	if hidden := readHiddenLauncherSetting(t, ctx, store); slices.Contains(hidden, "new-hide") {
		t.Fatalf("unconfirmed add changed storage: %v", hidden)
	}
	answerCard(t, ctx, s, addCard.ID, true)
	if res := <-addDone; res.IsError || !strings.Contains(toolResultText(res), "Hidden") {
		t.Fatalf("approved hide result: %+v", res)
	}
	if hidden := readHiddenLauncherSetting(t, ctx, store); !slices.Equal(hidden, []string{"restore-me", "new-hide"}) {
		t.Fatalf("approved hide storage: %v", hidden)
	}

	repeat := callSettingsTool(ctx, s, "main-sess", map[string]any{"action": "add", "key": key, "value": "new-hide"})
	if repeat.IsError || !strings.Contains(toolResultText(repeat), "already hidden") {
		t.Fatalf("idempotent add: %+v", repeat)
	}
	select {
	case card := <-hub.cards:
		t.Fatalf("idempotent add emitted a card: %+v", card)
	default:
	}
	if hidden := readHiddenLauncherSetting(t, ctx, store); !slices.Equal(hidden, []string{"restore-me", "new-hide"}) {
		t.Fatalf("idempotent add duplicated or lost a name: %v", hidden)
	}

	removeDone := make(chan proto.ToolResult, 1)
	go func() {
		removeDone <- callSettingsTool(ctx, s, "main-sess", map[string]any{"action": "remove", "key": key, "value": "restore-me"})
	}()
	removeCard := awaitBatchCard(t, hub)
	if !strings.Contains(removeCard.Summary, "Restore") || !strings.Contains(removeCard.Summary, "restore-me") {
		t.Fatalf("restore card summary: %s", removeCard.Summary)
	}
	if hidden := readHiddenLauncherSetting(t, ctx, store); !slices.Contains(hidden, "restore-me") {
		t.Fatalf("unconfirmed remove changed storage: %v", hidden)
	}
	answerCard(t, ctx, s, removeCard.ID, true)
	if res := <-removeDone; res.IsError || !strings.Contains(toolResultText(res), "Restored") {
		t.Fatalf("approved restore result: %+v", res)
	}
	if hidden := readHiddenLauncherSetting(t, ctx, store); !slices.Equal(hidden, []string{"new-hide"}) {
		t.Fatalf("approved restore storage: %v", hidden)
	}

	missing := callSettingsTool(ctx, s, "main-sess", map[string]any{"action": "remove", "key": key, "value": "restore-me"})
	if missing.IsError || !strings.Contains(toolResultText(missing), "already visible") {
		t.Fatalf("absent remove: %+v", missing)
	}
	select {
	case card := <-hub.cards:
		t.Fatalf("absent remove emitted a card: %+v", card)
	default:
	}
}

type launchersHiddenCacheHub struct {
	*batchTestHub
	launcherMu    sync.Mutex
	launcherNames []string
}

func (h *launchersHiddenCacheHub) DeviceCall(ctx context.Context, call assistant.DeviceCall) (json.RawMessage, error) {
	if call.Method != assistant.DeviceLaunchersList {
		return h.batchTestHub.DeviceCall(ctx, call)
	}
	h.launcherMu.Lock()
	defer h.launcherMu.Unlock()
	launchers := make([]map[string]string, 0, len(h.launcherNames))
	for _, name := range h.launcherNames {
		launchers = append(launchers, map[string]string{"name": name, "source": "zshrc"})
	}
	return json.Marshal(map[string]any{"launchers": launchers})
}

func (h *launchersHiddenCacheHub) setLauncherNames(names ...string) {
	h.launcherMu.Lock()
	h.launcherNames = names
	h.launcherMu.Unlock()
}

func hiddenLauncherPickerText(t *testing.T, s *assistant.Service) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/machines/server/launchers", nil)
	req.Header.Set(assistant.RoleHeader, "full")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("launcher picker: %d %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func approveHiddenLauncherChange(t *testing.T, ctx context.Context, s *assistant.Service, hub *batchTestHub, action, name string) {
	t.Helper()
	done := make(chan proto.ToolResult, 1)
	go func() {
		done <- callSettingsTool(ctx, s, "main-sess", map[string]any{"action": action, "key": settings.LaunchersHiddenKey, "value": name})
	}()
	card := awaitBatchCard(t, hub)
	answerCard(t, ctx, s, card.ID, true)
	if res := <-done; res.IsError {
		t.Fatalf("approved %s %s: %s", action, name, toolResultText(res))
	}
}

func TestPersonaSettingsLaunchersHiddenRefreshesLauncherCache(t *testing.T) {
	ctx := t.Context()
	store := newDurableBatchMemStore()
	hub := &launchersHiddenCacheHub{
		batchTestHub:  newBatchTestHub("en", true, assistant.Device{ID: "server", Name: "Dev Host", Online: true, Reachable: true}),
		launcherNames: []string{"claude"},
	}
	hub.sessions["server"] = []proto.Session{{MachineID: "server", SessionID: "main-sess", Assistant: true}}
	s := assistant.New(assistant.Options{Hub: hub, Store: func() assistant.Store { return store }, Modules: []modapi.Module{}, Logf: safeBatchLogf(t)})
	if text := hiddenLauncherPickerText(t, s); !strings.Contains(text, `"name":"claude"`) {
		t.Fatalf("initial picker: %s", text)
	}
	hub.setLauncherNames("claude", "codex")
	if text := hiddenLauncherPickerText(t, s); strings.Contains(text, `"name":"codex"`) {
		t.Fatalf("test did not establish a warm launcher cache: %s", text)
	}

	approveHiddenLauncherChange(t, ctx, s, hub.batchTestHub, "add", "claude")
	if text := hiddenLauncherPickerText(t, s); strings.Contains(text, `"name":"claude"`) || !strings.Contains(text, `"name":"codex"`) {
		t.Fatalf("approved hide did not refresh the picker: %s", text)
	}
	hub.setLauncherNames("claude", "codex", "cursor")
	approveHiddenLauncherChange(t, ctx, s, hub.batchTestHub, "remove", "claude")
	text := hiddenLauncherPickerText(t, s)
	for _, name := range []string{"claude", "codex", "cursor"} {
		if !strings.Contains(text, `"name":"`+name+`"`) {
			t.Errorf("approved restore picker missing %s: %s", name, text)
		}
	}
}
