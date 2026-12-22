package models

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/dispatchcap"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/kb"
	"github.com/nwverse/persona/server/internal/proto"
)

type cursorAssistantTestHost struct {
	*cursorPermModeHost
	launchers []proto.Launcher
}

func (h *cursorAssistantTestHost) Call(ctx context.Context, device, method string, params, out any) error {
	if device == h.device.ID && method == assistantwire.DeviceLaunchersList {
		if rawOut, ok := out.(*json.RawMessage); ok {
			b, err := json.Marshal(map[string]any{"launchers": h.launchers})
			if err != nil {
				return err
			}
			*rawOut = b
			return nil
		}
	}
	return h.cursorPermModeHost.Call(ctx, device, method, params, out)
}

func TestCursorAssistantToggleRemovedAndLegacyIgnored(t *testing.T) {
	cursorEntry := proto.Launcher{Name: "cursor", Agent: "cursor", Source: "zshrc", DisplayName: "Cursor"}
	h := &cursorAssistantTestHost{
		cursorPermModeHost: &cursorPermModeHost{
			launcherDefaultsHost: &launcherDefaultsHost{launcherInventoryHost: newLauncherInventoryHost()},
		},
		launchers: []proto.Launcher{cursorEntry},
	}
	h.device.ExternalInventory = false
	if err := h.Store().PutSetting(t.Context(), discoveredOptInKey, defaultDiscoveredOptInStore()); err != nil {
		t.Fatal(err)
	}
	// Pre-populate legacy persisted launchers.cursor_assistant=false; hub must ignore it completely.
	if err := h.Store().PutSetting(t.Context(), "launchers.cursor_assistant", false); err != nil {
		t.Fatal(err)
	}
	c := New(h)
	c.models.Zshrc = map[string][]proto.Launcher{
		"server": {cursorEntry},
	}
	c.LauncherRoutes()
	c.MachineLauncherRoutes()

	readRawCursorLauncher := func() map[string]any {
		t.Helper()
		listReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/launchers", nil)
		listW := httptest.NewRecorder()
		h.mux.ServeHTTP(listW, listReq)
		if listW.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/launchers = %d %s, want 200", listW.Code, listW.Body.String())
		}
		var listResp struct {
			Launchers []map[string]any `json:"launchers"`
		}
		if err := json.Unmarshal(listW.Body.Bytes(), &listResp); err != nil {
			t.Fatalf("decode GET /api/v1/launchers: %v", err)
		}
		for _, v := range listResp.Launchers {
			if v["name"] == "cursor" {
				return v
			}
		}
		t.Fatalf("cursor launcher missing from GET /api/v1/launchers: %+v", listResp.Launchers)
		return nil
	}

	rawCursor := readRawCursorLauncher()
	if _, has := rawCursor["assistant_enabled"]; has {
		t.Fatalf("GET /api/v1/launchers cursor unexpectedly exposed assistant_enabled: %v", rawCursor)
	}
	if got := rawCursor["default_permission_mode"]; got != proto.ModeBypass {
		t.Fatalf("GET /api/v1/launchers cursor default_permission_mode = %v, want %q", got, proto.ModeBypass)
	}

	// NodeConnectCalls must never push cursor_assistant, while keeping cursor_default_permission_mode.
	var sawMode string
	for _, call := range c.NodeConnectCalls(t.Context(), "server") {
		if call.Method != "node.configure" {
			continue
		}
		var payload map[string]any
		if json.Unmarshal(call.Params, &payload) == nil {
			if _, has := payload["cursor_assistant"]; has {
				t.Fatalf("NodeConnectCalls unexpectedly pushed cursor_assistant: %s", string(call.Params))
			}
			if m, ok := payload[cursorDefaultPermissionModeField].(string); ok {
				sawMode = m
			}
		}
	}
	if sawMode != proto.ModeBypass {
		t.Fatalf("NodeConnectCalls cursor_default_permission_mode = %q, want %q", sawMode, proto.ModeBypass)
	}

	// Legacy PUT /api/v1/launchers/cursor {"assistant_enabled": false} is ignored without error.
	legacyReq := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/launchers/cursor", strings.NewReader(`{"assistant_enabled":false}`))
	legacyW := httptest.NewRecorder()
	h.mux.ServeHTTP(legacyW, legacyReq)
	if legacyW.Code != http.StatusOK {
		t.Fatalf("legacy PUT /api/v1/launchers/cursor assistant_enabled=false = %d %s, want 200", legacyW.Code, legacyW.Body.String())
	}
	var legacyResp struct {
		Launcher map[string]any `json:"launcher"`
	}
	if err := json.Unmarshal(legacyW.Body.Bytes(), &legacyResp); err != nil {
		t.Fatalf("decode legacy PUT response: %v", err)
	}
	if _, has := legacyResp.Launcher["assistant_enabled"]; has {
		t.Fatalf("legacy PUT response unexpectedly exposed assistant_enabled: %v", legacyResp.Launcher)
	}
	if got := legacyResp.Launcher["default_permission_mode"]; got != proto.ModeBypass {
		t.Fatalf("legacy PUT response default_permission_mode = %v, want %q", got, proto.ModeBypass)
	}

	// Combined PUT updates default_permission_mode while ignoring assistant_enabled.
	comboReq := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/launchers/cursor", strings.NewReader(`{"default_permission_mode":"acceptEdits","assistant_enabled":false}`))
	comboW := httptest.NewRecorder()
	h.mux.ServeHTTP(comboW, comboReq)
	if comboW.Code != http.StatusOK {
		t.Fatalf("combined PUT /api/v1/launchers/cursor = %d %s, want 200", comboW.Code, comboW.Body.String())
	}
	var comboResp struct {
		Launcher map[string]any `json:"launcher"`
	}
	if err := json.Unmarshal(comboW.Body.Bytes(), &comboResp); err != nil {
		t.Fatalf("decode combined PUT response: %v", err)
	}
	if _, has := comboResp.Launcher["assistant_enabled"]; has {
		t.Fatalf("combined PUT response unexpectedly exposed assistant_enabled: %v", comboResp.Launcher)
	}
	if got := comboResp.Launcher["default_permission_mode"]; got != "acceptEdits" {
		t.Fatalf("combined PUT response default_permission_mode = %v, want acceptEdits", got)
	}
	if got := c.CursorDefaultPermissionMode(t.Context()); got != "acceptEdits" {
		t.Fatalf("CursorDefaultPermissionMode after combined PUT = %q, want acceptEdits", got)
	}

	// Managed-provider edits against an unmanaged Cursor launcher still return 404.
	managedReq := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/launchers/cursor", strings.NewReader(`{"base_url":"https://example.com","model":"claude-sonnet-4-6"}`))
	managedW := httptest.NewRecorder()
	h.mux.ServeHTTP(managedW, managedReq)
	if managedW.Code != http.StatusNotFound {
		t.Fatalf("managed PUT against unmanaged cursor = %d %s, want 404", managedW.Code, managedW.Body.String())
	}
}

func TestCursorAssistantCapabilityGatedCompatibility(t *testing.T) {
	h := &cursorPermModeHost{
		launcherDefaultsHost: &launcherDefaultsHost{launcherInventoryHost: newLauncherInventoryHost()},
	}
	c := New(h)

	// Cursor is never unconditionally headless.
	if dispatchcap.HeadlessAgent("cursor") {
		t.Fatal("dispatchcap.HeadlessAgent(\"cursor\") = true, want false (must be capability-gated)")
	}

	capableProvider := ModelProvider{
		ID:                "launcher.cursor",
		Kind:              "launcher",
		Source:            "zshrc",
		Agent:             "cursor",
		Machines:          []string{"box-a", "box-b"},
		assistantMachines: []string{"box-a"},
	}
	unadvertisedProvider := ModelProvider{
		ID:       "launcher.cursor",
		Kind:     "launcher",
		Source:   "zshrc",
		Agent:    "cursor",
		Machines: []string{"box-b"},
	}

	cases := []struct {
		name     string
		purpose  ModelPurpose
		provider ModelProvider
		want     bool
	}{
		{"assistant on advertising node", ModelPurpose{ID: "assistant", Kind: "launcher", CategoryID: "assistant", MachineID: "box-a"}, capableProvider, true},
		{"assistant.main on advertising node", ModelPurpose{ID: dispatchcap.PurposeMain, Kind: "launcher", Parent: "assistant", CategoryID: "assistant", MachineID: "box-a"}, capableProvider, true},
		{"assistant with empty machine when any node advertises", ModelPurpose{ID: "assistant", Kind: "launcher", CategoryID: "assistant"}, capableProvider, true},
		{"assistant on non-advertising node", ModelPurpose{ID: "assistant", Kind: "launcher", CategoryID: "assistant", MachineID: "box-b"}, capableProvider, false},
		{"assistant.main on non-advertising node", ModelPurpose{ID: dispatchcap.PurposeMain, Kind: "launcher", Parent: "assistant", CategoryID: "assistant", MachineID: "box-b"}, capableProvider, false},
		{"assistant when no node advertises", ModelPurpose{ID: "assistant", Kind: "launcher", CategoryID: "assistant"}, unadvertisedProvider, false},
		{"inbox.agent rejected even on advertising node", ModelPurpose{ID: PurposeAgent, Kind: "launcher", Parent: "assistant", CategoryID: "assistant", MachineID: "box-a"}, capableProvider, false},
		{"lark.agent rejected even on advertising node", ModelPurpose{ID: PurposeLarkAgent, Kind: "launcher", Parent: "assistant", CategoryID: "assistant", MachineID: "box-a"}, capableProvider, false},
		{"meeting.room rejected even on advertising node", ModelPurpose{ID: kb.PurposeMeetingRoom, Kind: "launcher", Parent: "assistant", CategoryID: "assistant", MachineID: "box-a"}, capableProvider, false},
		{"assistant.supervise rejected even on advertising node", ModelPurpose{ID: dispatchcap.PurposeSupervise, Kind: "launcher", Parent: "assistant", CategoryID: "assistant", MachineID: "box-a"}, capableProvider, false},
		{"schedule rejected even on advertising node", ModelPurpose{ID: "schedule", Kind: "launcher", Parent: "assistant", CategoryID: "assistant", MachineID: "box-a"}, capableProvider, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := c.ModelProviderCompatible(tc.purpose, tc.provider, nil); got != tc.want {
				t.Fatalf("ModelProviderCompatible(%s, machine=%q) = %v, want %v", tc.purpose.ID, tc.purpose.MachineID, got, tc.want)
			}
		})
	}

	// ModelLauncherCompatible and AssistantLaunchersOf mirror the exact node capability flag.
	capableLauncher := assistantwire.ConfiguredLauncher{
		Launcher:  proto.Launcher{Name: "cursor", Agent: "cursor", Source: "zshrc", Assistant: true},
		AgentType: "cursor",
	}
	plainLauncher := assistantwire.ConfiguredLauncher{
		Launcher:  proto.Launcher{Name: "cursor", Agent: "cursor", Source: "zshrc", Assistant: false},
		AgentType: "cursor",
	}
	asstPurpose := ModelPurpose{ID: "assistant", Kind: "launcher", Launch: "headless", MachineID: "box-a"}
	if !c.ModelLauncherCompatible(asstPurpose, capableLauncher, nil) {
		t.Fatal("ModelLauncherCompatible(assistant, cursor Assistant=true) = false, want true")
	}
	if c.ModelLauncherCompatible(asstPurpose, plainLauncher, nil) {
		t.Fatal("ModelLauncherCompatible(assistant, cursor Assistant=false) = true, want false")
	}
	if c.ModelLauncherCompatible(ModelPurpose{ID: PurposeAgent, Kind: "launcher", Launch: "headless", MachineID: "box-a"}, capableLauncher, nil) {
		t.Fatal("ModelLauncherCompatible(inbox.agent, cursor Assistant=true) = true, want false")
	}

	ctx := context.Background()
	allowedCapable, err := c.AssistantLaunchersOf(ctx, "box-a", []assistantwire.ConfiguredLauncher{capableLauncher})
	if err != nil {
		t.Fatalf("AssistantLaunchersOf(capable): %v", err)
	}
	if !slices.ContainsFunc(allowedCapable, func(l assistantwire.ConfiguredLauncher) bool { return l.Name == "cursor" }) {
		t.Fatalf("AssistantLaunchersOf(capable) = %+v, want cursor included", allowedCapable)
	}

	allowedPlain, err := c.AssistantLaunchersOf(ctx, "box-b", []assistantwire.ConfiguredLauncher{plainLauncher})
	if err != nil {
		t.Fatalf("AssistantLaunchersOf(plain): %v", err)
	}
	if slices.ContainsFunc(allowedPlain, func(l assistantwire.ConfiguredLauncher) bool { return l.Name == "cursor" }) {
		t.Fatalf("AssistantLaunchersOf(plain) = %+v, want cursor excluded", allowedPlain)
	}
}

func TestAssistantLauncherCursorCapabilityGated(t *testing.T) {
	newComponent := func(cursorAssistant bool) (*Component, *cursorAssistantTestHost) {
		t.Helper()
		launchers := []proto.Launcher{
			{Name: "claude", Source: "zshrc"},
			{Name: "cursor", Source: "zshrc", Agent: "cursor", Assistant: cursorAssistant},
		}
		h := &cursorAssistantTestHost{
			cursorPermModeHost: &cursorPermModeHost{
				launcherDefaultsHost: &launcherDefaultsHost{launcherInventoryHost: newLauncherInventoryHost()},
			},
			launchers: launchers,
		}
		h.device.ExternalInventory = false
		if err := h.Store().PutSetting(t.Context(), discoveredOptInKey, defaultDiscoveredOptInStore()); err != nil {
			t.Fatal(err)
		}
		c := New(h)
		c.models.Zshrc = map[string][]proto.Launcher{"server": launchers}
		c.LauncherRoutes()
		c.MachineLauncherRoutes()
		return c, h
	}
	purposeOf := func(c *Component, id string) ModelPurpose {
		t.Helper()
		p, err := c.ModelPurpose(t.Context(), id, c.ModelProviders(t.Context()))
		if err != nil {
			t.Fatalf("ModelPurpose(%q): %v", id, err)
		}
		return p
	}
	pickerHasCursor := func(h *cursorAssistantTestHost) bool {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/machines/server/launchers?purpose=assistant", nil)
		w := httptest.NewRecorder()
		h.mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET assistant picker: %d %s", w.Code, w.Body.String())
		}
		var out struct {
			Launchers []assistantwire.ConfiguredLauncher `json:"launchers"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode assistant picker: %v", err)
		}
		return slices.ContainsFunc(out.Launchers, func(l assistantwire.ConfiguredLauncher) bool { return l.Name == "cursor" })
	}

	// 1. Node does NOT advertise Assistant=true on cursor -> rejected by purpose=assistant, assistant.main, picker, and setLauncher patch.
	cOff, hOff := newComponent(false)
	if p := purposeOf(cOff, "assistant"); slices.Contains(p.ProviderIDs, "launcher.cursor") {
		t.Fatalf("assistant purpose accepted unadvertised cursor: %v", p.ProviderIDs)
	}
	if p := purposeOf(cOff, dispatchcap.PurposeMain); slices.Contains(p.ProviderIDs, "launcher.cursor") {
		t.Fatalf("assistant.main purpose accepted unadvertised cursor: %v", p.ProviderIDs)
	}
	if pickerHasCursor(hOff) {
		t.Fatal("assistant picker included unadvertised cursor")
	}
	if prep, err := cOff.PrepareModelGroupPatch(t.Context(), "assistant", ModelPatch{Provider: json.RawMessage(`"launcher.cursor"`)}, false, false); err == nil {
		t.Fatalf("PrepareModelGroupPatch(assistant, launcher.cursor) accepted unadvertised cursor: %+v", prep)
	}

	// 2. Node advertises Assistant=true on cursor -> accepted by purpose=assistant, assistant.main, picker, and setLauncher patch,
	// while inbox.agent and lark.agent still reject cursor.
	cOn, hOn := newComponent(true)
	if p := purposeOf(cOn, "assistant"); !slices.Contains(p.ProviderIDs, "launcher.cursor") {
		t.Fatalf("assistant purpose omitted capability-advertising cursor: %v", p.ProviderIDs)
	}
	if p := purposeOf(cOn, dispatchcap.PurposeMain); !slices.Contains(p.ProviderIDs, "launcher.cursor") {
		t.Fatalf("assistant.main purpose omitted capability-advertising cursor: %v", p.ProviderIDs)
	}
	if p := purposeOf(cOn, PurposeAgent); slices.Contains(p.ProviderIDs, "launcher.cursor") {
		t.Fatalf("inbox.agent purpose accepted cursor: %v", p.ProviderIDs)
	}
	if p := purposeOf(cOn, PurposeLarkAgent); slices.Contains(p.ProviderIDs, "launcher.cursor") {
		t.Fatalf("lark.agent purpose accepted cursor: %v", p.ProviderIDs)
	}
	if !pickerHasCursor(hOn) {
		t.Fatal("assistant picker omitted capability-advertising cursor")
	}
	prep, err := cOn.PrepareModelGroupPatch(t.Context(), "assistant", ModelPatch{Provider: json.RawMessage(`"launcher.cursor"`)}, false, false)
	if err != nil {
		t.Fatalf("PrepareModelGroupPatch(assistant, launcher.cursor) failed on capable node: %v", err)
	}
	if err := cOn.CommitModelGroupPatch(t.Context(), prep); err != nil {
		t.Fatalf("CommitModelGroupPatch(assistant, launcher.cursor): %v", err)
	}
	if got := purposeOf(cOn, "assistant").Effective.Provider; got != "launcher.cursor" {
		t.Fatalf("effective assistant provider after apply = %q, want launcher.cursor", got)
	}
}
