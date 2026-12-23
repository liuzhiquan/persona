//go:build !persona_without_web_publishing && !persona_core_only

package integration_test

import (
	"context"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/exttools"
	"github.com/nwverse/persona/server/internal/assistant/hometerm"
	"github.com/nwverse/persona/server/internal/assistant/settings"
	"github.com/nwverse/persona/server/internal/assistant/views"
	"github.com/nwverse/persona/server/internal/assistant/webpublishadapt"
	publishingtest "github.com/nwverse/persona/server/internal/assistant/webpublishadapt/integration"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/extmgr"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/node/localext"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/wireids"
)

const launchCatalogExtensionTool = "example_extension_read"

type launchCatalogExtension struct {
	*extmgr.Manager
	installed atomic.Bool
}

func (e *launchCatalogExtension) AgentTools(ctx context.Context, assistant bool) ([]proto.Tool, []proto.Tool) {
	agents, own := e.Manager.AgentTools(ctx, assistant)
	if e.installed.Load() {
		own = append(own, proto.Tool{Name: launchCatalogExtensionTool, InputSchema: json.RawMessage(`{"type":"object"}`)})
	}
	return agents, own
}

type launchCatalogHub struct {
	*kbVisitorHub
	webpublishadapt.HubClient
}

func (h launchCatalogHub) Hello(ctx context.Context) (assistant.Hello, error) {
	hello, err := h.kbVisitorHub.Hello(ctx)
	hello.Agents.A2A.Machines = []string{"server"}
	return hello, err
}

func (launchCatalogHub) ArtifactsConfig(context.Context) (assistantwire.ArtifactBusConfig, error) {
	return assistantwire.ArtifactBusConfig{Enabled: true, PublicOrigin: "https://pages.example.com"}, nil
}

func (h launchCatalogHub) DeviceCall(ctx context.Context, call assistant.DeviceCall) (json.RawMessage, error) {
	if call.Method == assistant.DeviceAssistantPrepare {
		var params struct{ Dir string }
		if err := json.Unmarshal(call.Params, &params); err != nil {
			return nil, err
		}
		cwd := path.Join("/home/user", params.Dir)
		if sub, ok := compat.StateSubpath(params.Dir); ok {
			cwd = path.Join("/home/user/.persona", sub)
		}
		return json.Marshal(map[string]string{"cwd": cwd})
	}
	return h.kbVisitorHub.DeviceCall(ctx, call)
}

type launchCatalogDevices struct {
	*fleetTestDevices
	hub launchCatalogHub
}

func (d launchCatalogDevices) CallNode(ctx context.Context, machine, method string, params json.RawMessage) (json.RawMessage, error) {
	return d.hub.DeviceCall(ctx, assistant.DeviceCall{Device: machine, Method: method, Params: params})
}

func (launchCatalogDevices) NodeAnnounced(_, capability string) bool {
	return capability == nodeproto.TrackSpaces || capability == nodeproto.StartSessionID
}

func TestStartCatalogMatchesRecordedOrigin(t *testing.T) {
	const machine, space = "server", "catalog-work"
	ctx := t.Context()
	store := publishingtest.Database(t)
	must(t, store.PutSetting(ctx, settings.ProfileKey, map[string]any{"machine_id": machine, "dashboards": true}))
	must(t, store.InsertTrackKind(ctx, db.TrackKind{Slug: space, Title: "Work", Config: json.RawMessage(`{"schema":1,"template":"space","context":"track","supervision":"none","assembly":"track","attention":{"push_cap":"P1","deep_default":"quick","enter_mode":"none"}}`)}))
	must(t, store.InsertTrack(ctx, db.Track{Slug: space, Kind: space, Title: "Work", Template: "space", DirName: "tracks/" + space}))
	manager, _ := publishingtest.Start(t, store, publishingtest.ShortTempDir(t), "")
	publishingtest.Ready(t, manager)

	for _, tc := range []struct {
		name, origin, requestedID, session, space string
		ownerTools                                bool
	}{
		{name: "owner with a runtime-chosen ID", session: "spawned-0", ownerTools: true},
		{name: "routine", origin: assistant.OriginTask, requestedID: "00000000-0000-4000-8000-000000000002"},
		{name: "owner in a space", requestedID: "00000000-0000-4000-8000-000000000003", space: space, ownerTools: true},
		{name: "Inbox", origin: assistant.OriginInbox, requestedID: "00000000-0000-4000-8000-000000000004"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, cwd := tc.session, "/home/user/.persona/assistant"
			if tc.requestedID != "" {
				session = tc.requestedID
			}
			if tc.space != "" {
				cwd = "/home/user/.persona/tracks/" + tc.space
			}
			fleet := newFleetTestHub(false, assistant.Device{ID: machine, Home: "/home/user", Online: true, Reachable: true})
			hub := launchCatalogHub{kbVisitorHub: &kbVisitorHub{trustSettingsTestHub: fleet.trustSettingsTestHub, during: make(map[string]func())}}
			devices := launchCatalogDevices{&fleetTestDevices{hub: fleet}, hub}
			s := assistant.New(assistant.Options{Hub: hub, Devices: devices, Store: func() assistant.Store { return store }, Modules: []modapi.Module{}})
			t.Cleanup(s.Close)
			ext := &launchCatalogExtension{Manager: manager}
			s.SetExtensions(ext)

			recorded := false
			discover := func(ctx context.Context, q assistantwire.MCPToolsQuery) (assistantwire.MCPToolsReply, error) {
				var reply assistantwire.MCPToolsReply
				if recorded && tc.origin == assistant.OriginTask {
					q.ModelSourceKnown, q.ModelSourceRoutine = true, tc.origin
				}
				raw, err := json.Marshal(q)
				if err != nil {
					return reply, err
				}
				out, handled, err := s.NodeRequest(ctx, machine, assistantwire.NodeMCPTools, raw)
				if err != nil {
					return reply, err
				}
				if !handled {
					t.Fatal("mcp.tools was not handled")
				}
				raw, err = json.Marshal(out)
				if err != nil {
					return reply, err
				}
				err = json.Unmarshal(raw, &reply)
				return reply, err
			}
			snapshot := func() ([]string, string) {
				t.Helper()
				reply, err := discover(ctx, assistantwire.MCPToolsQuery{
					SessionID: wireids.SessionID(session), Assistant: true, CallerCwd: cwd, WithVisibility: true,
				})
				digest := localext.Probe(ctx, discover, session, cwd, "", false)
				if err != nil || reply.Error != "" || len(reply.Tools) == 0 || digest == "" || digest != reply.CatalogDigest {
					t.Fatalf("discovery: %v, reply error %q, %d tools, list digest %q, probe digest %q",
						err, reply.Error, len(reply.Tools), reply.CatalogDigest, digest)
				}
				names := make([]string, 0, len(reply.Tools))
				for _, tool := range reply.Tools {
					names = append(names, tool.Name)
				}
				slices.Sort(names)
				return names, digest
			}

			var launchNames []string
			var launchDigest string
			hub.during[tc.requestedID] = func() {
				launchNames, launchDigest = snapshot()
				if tc.space != "" {
					legacy, err := discover(ctx, assistantwire.MCPToolsQuery{SessionID: wireids.SessionID(session), Assistant: true})
					must(t, err)
					if legacy.Error != "" || len(legacy.Tools) == 0 || slices.ContainsFunc(legacy.Tools, func(tool proto.Tool) bool {
						return tool.Name == exttools.DiscoverTool || tool.Name == "space_state_update"
					}) {
						t.Errorf("unexpected startup catalog without caller_cwd: error %q, tools %v", legacy.Error, legacy.Tools)
					}
				}
				if tc.ownerTools {
					result := s.Tool(ctx, assistant.ToolCall{MachineID: machine, SessionID: session, Name: views.PageToolName,
						Arguments: json.RawMessage(`{"action":"list"}`)})
					if !result.IsError || len(result.Content) != 1 || !strings.Contains(result.Content[0].Text, "writes to other people") {
						t.Errorf("page call during start must still fail the outward-reader check: %+v", result)
					}
				}
			}
			started, err := s.Start(ctx, assistant.StartParams{Text: "hello", Origin: tc.origin, OriginRef: tc.origin, Human: tc.ownerTools,
				MachineID: machine, Cwd: cwd, Space: tc.space, NewSessionID: tc.requestedID, Untitled: true})
			must(t, err)
			if started.SessionID != session || started.Cwd != cwd {
				t.Fatalf("unexpected start: id %q, cwd %q", started.SessionID, started.Cwd)
			}
			fleet.mu.Lock()
			fleet.trustSettingsTestHub.mu.Lock()
			fleet.sessions[machine] = []proto.Session{started}
			fleet.trustSettingsTestHub.mu.Unlock()
			fleet.mu.Unlock()
			recorded = true
			names, digest := snapshot()
			if !slices.Equal(launchNames, names) {
				t.Errorf("tool names during start: %v\nafter start: %v", launchNames, names)
			}
			if launchDigest != digest {
				t.Errorf("catalog digest during start %q, after %q", launchDigest, digest)
			}
			want := map[string]bool{
				hometerm.ToolName:              tc.ownerTools,
				exttools.DiscoverTool:          tc.ownerTools && tc.space == "",
				views.PageToolName:             tc.ownerTools,
				assistantwire.ArtifactToolName: tc.origin != assistant.OriginInbox,
				"inbox_reconcile":              tc.origin != assistant.OriginInbox,
				"space_state_update":           tc.space != "",
			}
			for _, name := range assistantwire.A2AToolNames {
				want[name] = true
			}
			for name, listed := range want {
				if atLaunch, after := slices.Contains(launchNames, name), slices.Contains(names, name); atLaunch != listed || after != listed {
					t.Errorf("%s listed at launch=%t, after=%t, want %t at both", name, atLaunch, after, listed)
				}
			}

			ext.installed.Store(true)
			installed, changed := snapshot()
			if !slices.Contains(installed, launchCatalogExtensionTool) || changed == digest {
				t.Fatalf("extension tool install did not change the catalog digest %q", digest)
			}
		})
	}
}
