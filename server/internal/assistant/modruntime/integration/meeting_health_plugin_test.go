package integration_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistant/schedule"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/healthhost"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/moduleswitch"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/recordinghost"
)

type pluginTestHub struct {
	sessions map[string][]proto.Session
}

func (h *pluginTestHub) Hello(context.Context) (assistantwire.Hello, error) {
	return assistantwire.Hello{Assistant: assistantwire.Placement{MachineID: "server"}}, nil
}

func (h *pluginTestHub) DeviceCall(_ context.Context, p assistantwire.DeviceCall) (json.RawMessage, error) {
	switch p.Method {
	case "devices.list":
		return json.Marshal(map[string]any{
			"devices": []assistantwire.Device{{ID: "server", Online: true, Home: "/home/me", Engine: "claude"}},
		})
	case assistantwire.DeviceSessionsList:
		return json.Marshal(map[string]any{"sessions": h.sessions[p.Device]})
	case assistantwire.DeviceSessionGet:
		var a struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(p.Params, &a)
		for _, s := range h.sessions[p.Device] {
			if s.SessionID == a.SessionID {
				return json.Marshal(map[string]any{"session": s, "ok": true})
			}
		}
		return json.Marshal(map[string]any{"ok": false})
	}
	return json.RawMessage(`{}`), nil
}

func (*pluginTestHub) CredentialRevoked(context.Context, string) (bool, error) { return false, nil }
func (h *pluginTestHub) AppCall(_ context.Context, p assistantwire.AppCall) (json.RawMessage, error) {
	if p.AppID == assistantwire.AppDevices {
		return json.Marshal(map[string]any{
			"devices": []assistantwire.Device{{ID: "server", Online: true, Home: "/home/me", Engine: "claude"}},
		})
	}
	return json.RawMessage(`{}`), nil
}
func (*pluginTestHub) NotifyRequest(context.Context, assistantwire.NotifyRequest) (assistantwire.NotifyResult, error) {
	return assistantwire.NotifyResult{OK: true}, nil
}
func (*pluginTestHub) Broadcast(context.Context, assistantwire.Broadcast) {}
func (*pluginTestHub) Snapshot(context.Context, assistantwire.Snapshot) (assistantwire.SnapshotResult, error) {
	return assistantwire.SnapshotResult{}, nil
}
func (*pluginTestHub) InboxChanged(context.Context, assistantwire.InboxChanged) {}
func (*pluginTestHub) Tell(string, any) error                                   { return nil }

type pluginLifecycleStore struct {
	*platformtest.MemStore
	*platformtest.HealthTellReceipts
	*platformtest.HealthIntakeRows
}

func newPluginLifecycleStore() *pluginLifecycleStore {
	return &pluginLifecycleStore{
		MemStore:           &platformtest.MemStore{},
		HealthTellReceipts: &platformtest.HealthTellReceipts{},
		HealthIntakeRows:   &platformtest.HealthIntakeRows{},
	}
}

func TestMeetingAndHealthPluginsDefaultOffUpgradeAndLifecycle(t *testing.T) {
	if !recordinghost.InBuild(moduleswitch.Set{}) || !healthhost.InBuild(moduleswitch.Set{}) {
		t.Skip("recording and health modules must both be compiled in")
	}
	ctx := t.Context()
	now := time.Now().Truncate(time.Second)
	st := newPluginLifecycleStore()

	// Seed pre-upgrade state: pending health_tell, due health scheduled task, explicit unrelated disabled choice.
	if _, _, err := st.InsertHealthTell(ctx, db.HealthTell{
		ID: "tell_legacy_001", ClientID: "legacy-tell-client-1", Text: "drank 500ml water", Source: "shortcut",
	}); err != nil {
		t.Fatal(err)
	}
	legacyTask := schedule.Task{
		ID: "workout-legacy-1", WorkoutID: "11111111-1111-4111-8111-111111111111", Title: "Morning run",
		Prompt: "Summarize workout", Repeat: schedule.RepeatOnce, At: now.Add(-5 * time.Minute),
		Enabled: true, Space: assistant.SpaceHealth, CreatedBy: "device", CreatedAt: now.Add(-10 * time.Minute),
	}
	if err := st.PutSetting(ctx, "assistant.tasks", []schedule.Task{legacyTask}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSetting(ctx, "assistant", map[string]any{"machine_id": "server"}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSetting(ctx, db.ModulesSettingKey, assistant.ModuleSwitch{Disabled: []string{"lark"}}); err != nil {
		t.Fatal(err)
	}

	newMgr := func() *assistant.Service {
		f := &pluginTestHub{
			sessions: map[string][]proto.Session{
				"server": {
					{SessionID: "main-0000-0000", MachineID: "server", Assistant: true, Cwd: "/home/me/.persona/assistant"},
					{SessionID: "sleep-000-0000", MachineID: "server", Assistant: true, Space: assistant.SpaceHealth, Cwd: "/home/me/.persona/health"},
				},
			},
		}
		off := assistant.ReadModuleSwitch(ctx, st, t.Logf)
		return assistant.New(assistant.Options{
			ID: "assistant", Hub: f, Store: func() assistant.Store { return st }, Logf: t.Logf, ModulesOff: off,
		})
	}

	callHTTP := func(s *assistant.Service, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set(assistantwire.ManagerHeader, "assistant")
		r.Header.Set(assistantwire.RoleHeader, "full")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	modulesReq := func(s *assistant.Service, method, body string) assistantwire.ModuleSwitchView {
		t.Helper()
		w := callHTTP(s, method, assistantwire.ModulesPath, body)
		var v assistantwire.ModuleSwitchView
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatalf("%s %s = %d %s", method, assistantwire.ModulesPath, w.Code, w.Body)
		}
		return v
	}

	// 1. Fresh install & upgrade without explicit selection stay OFF even with legacy data.
	freshOff := assistant.ReadModuleSwitch(ctx, &platformtest.MemStore{}, t.Logf)
	if !slices.Contains(freshOff, recordinghost.ModuleID) || !slices.Contains(freshOff, healthhost.ModuleID) {
		t.Fatalf("fresh install ReadModuleSwitch = %v, want recording and health off", freshOff)
	}
	if !slices.Contains(modapi.OptInModules(), recordinghost.ModuleID) || !slices.Contains(modapi.OptInModules(), healthhost.ModuleID) {
		t.Fatalf("OptInModules = %v, want recording and health", modapi.OptInModules())
	}

	sOff := newMgr()
	view := modulesReq(sOff, http.MethodGet, "")
	if !slices.Contains(view.OptIn, "recording") || !slices.Contains(view.OptIn, "health") {
		t.Fatalf("opt_in = %v", view.OptIn)
	}
	if slices.Contains(view.Loaded, "recording") || slices.Contains(view.Loaded, "health") || view.RestartRequired {
		t.Fatalf("clean upgrade startup view = %+v", view)
	}
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/recordings", ""},
		{http.MethodPost, "/api/v1/assistant/health/tell", `{"client_id":"off-tell-1","text":"hi"}`},
		{http.MethodPost, "/api/v1/assistant/health/workouts", `{}`},
		{http.MethodGet, "/api/v1/assistant/health/intake", ""},
	} {
		if w := callHTTP(sOff, tc.method, tc.path, tc.body); w.Code != http.StatusNotFound {
			t.Errorf("%s %s while off = %d, want 404", tc.method, tc.path, w.Code)
		}
	}
	// New Health conversation & continuing existing Health conversation are refused while off; normal chat & read-only history work.
	if _, err := sOff.Start(ctx, assistant.StartParams{Space: assistant.SpaceHealth, Text: "sleep"}); err == nil {
		t.Fatal("Start(SpaceHealth) succeeded while health off")
	}
	if _, err := sOff.SendParams(ctx, assistant.SendParams{
		MachineID: "server", SessionID: "sleep-000-0000",
		Params: map[string]any{"session_id": "sleep-000-0000", "text": "continue health", "client_msg_id": "h-1"},
	}); err == nil || !strings.Contains(err.Error(), "health module is disabled") {
		t.Fatalf("SendParams on existing Health chat while off = %v", err)
	}
	if params, err := sOff.SendParams(ctx, assistant.SendParams{
		MachineID: "server", SessionID: "main-0000-0000",
		Params: map[string]any{"session_id": "main-0000-0000", "text": "ordinary chat", "client_msg_id": "m-1"},
	}); err != nil || params == nil {
		t.Fatalf("SendParams on normal chat while health off = %v %v", params, err)
	}
	if w := callHTTP(sOff, http.MethodPost, "/api/v1/assistant/tasks/"+legacyTask.ID+"/run", ""); w.Code != http.StatusForbidden {
		t.Fatalf("manual run of Health task while off = %d %s, want 403", w.Code, w.Body)
	}
	if w := callHTTP(sOff, http.MethodGet, "/api/v1/assistant?space=health", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"sleep-000-0000"`) {
		t.Fatalf("retained Health chats unreadable while off: %d %s", w.Code, w.Body)
	}

	// 2. Single-enable recording only -> saved with restart_required, active after restart while health stays off.
	vRec := modulesReq(sOff, http.MethodPut, `{"module":"recording","state":"enabled"}`)
	if !vRec.RestartRequired || !slices.Contains(vRec.Enabled, "recording") || slices.Contains(vRec.Loaded, "recording") {
		t.Fatalf("cold enable recording = %+v", vRec)
	}
	recOnly := newMgr()
	if !slices.Contains(modulesReq(recOnly, http.MethodGet, "").Loaded, "recording") || slices.Contains(modulesReq(recOnly, http.MethodGet, "").Loaded, "health") {
		t.Fatalf("recording-only loaded = %+v", modulesReq(recOnly, http.MethodGet, "").Loaded)
	}
	if w := callHTTP(recOnly, http.MethodPost, "/api/v1/assistant/health/tell", `{"client_id":"rec-only-1","text":"hi"}`); w.Code != http.StatusNotFound {
		t.Fatalf("health/tell while recording-only = %d, want 404", w.Code)
	}

	// 3. Switch to health-only -> health active after restart, recording off, existing Health chat SendParams & health/tell restored.
	_ = modulesReq(recOnly, http.MethodPut, `{"module":"recording","state":"disabled"}`)
	_ = modulesReq(recOnly, http.MethodPut, `{"module":"health","state":"enabled"}`)
	healthOnly := newMgr()
	if !slices.Contains(modulesReq(healthOnly, http.MethodGet, "").Loaded, "health") || slices.Contains(modulesReq(healthOnly, http.MethodGet, "").Loaded, "recording") {
		t.Fatalf("health-only loaded = %+v", modulesReq(healthOnly, http.MethodGet, "").Loaded)
	}
	if w := callHTTP(healthOnly, http.MethodPost, "/api/v1/assistant/health/tell", `{"client_id":"health-only-1","text":"note"}`); w.Code != http.StatusAccepted {
		t.Fatalf("health/tell while health-only = %d %s", w.Code, w.Body)
	}
	if _, err := healthOnly.SendParams(ctx, assistant.SendParams{
		MachineID: "server", SessionID: "sleep-000-0000",
		Params: map[string]any{"session_id": "sleep-000-0000", "text": "health enabled", "client_msg_id": "h-2"},
	}); err != nil {
		t.Fatalf("SendParams on Health chat when enabled = %v", err)
	}

	// 4. Dual-enable, then disable both -> restart_required while running, both off after restart, data & explicit choices kept.
	_ = modulesReq(healthOnly, http.MethodPut, `{"module":"recording","state":"enabled"}`)
	both := newMgr()
	if loaded := modulesReq(both, http.MethodGet, "").Loaded; !slices.Contains(loaded, "recording") || !slices.Contains(loaded, "health") {
		t.Fatalf("dual-enable loaded = %v", loaded)
	}
	if v := modulesReq(both, http.MethodPut, `{"module":"recording","state":"disabled"}`); !v.RestartRequired {
		t.Fatalf("disable recording did not set restart_required: %+v", v)
	}
	if v := modulesReq(both, http.MethodPut, `{"module":"health","state":"disabled"}`); !v.RestartRequired {
		t.Fatalf("disable health did not set restart_required: %+v", v)
	}
	afterOff := newMgr()
	afterView := modulesReq(afterOff, http.MethodGet, "")
	if slices.Contains(afterView.Loaded, "recording") || slices.Contains(afterView.Loaded, "health") || !slices.Contains(afterView.Disabled, "lark") {
		t.Fatalf("after disable+restart view = %+v", afterView)
	}
	if pending, err := st.HealthTellsPending(ctx, 10); err != nil || len(pending) < 2 {
		t.Fatalf("pending health tells lost: err=%v rows=%+v", err, pending)
	}
}
