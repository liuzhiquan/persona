//go:build !persona_core_only && !persona_without_lark

package integration_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/dbpools/pooltest"
	"github.com/nwverse/persona/server/internal/assistant/knowledge"
	"github.com/nwverse/persona/server/internal/assistant/repositorystore"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
	"github.com/nwverse/persona/server/internal/extmgr"
	"github.com/nwverse/persona/server/internal/kb"
	"github.com/nwverse/persona/server/internal/kbwire"
	_ "github.com/nwverse/persona/server/internal/modules/all"
	sessionexecassistant "github.com/nwverse/persona/server/internal/node/sessionexec/assistant"
	"github.com/nwverse/persona/server/internal/proto"
)

type groupGuestTestHub struct {
	*trustSettingsTestHub
	ext        *extmgr.Manager
	extraDirs  []string
	closed     atomic.Bool
	mu         sync.Mutex
	guestCalls []map[string]any
}

func (h *groupGuestTestHub) Hello(ctx context.Context) (assistant.Hello, error) {
	hello, err := h.trustSettingsTestHub.Hello(ctx)
	if !h.closed.Load() {
		hello.KB = &assistant.KBSettings{ExtraDirs: h.extraDirs}
	}
	hello.PublicURL = "https://hub.private.example:18660"
	return hello, err
}

func (h *groupGuestTestHub) AppCall(ctx context.Context, call assistant.AppCall) (json.RawMessage, error) {
	if call.AppID == assistantwire.AppFeishu && h.ext != nil {
		out, handled, err := h.ext.AppCall(ctx, call)
		if handled {
			return out, err
		}
	}
	return h.trustSettingsTestHub.AppCall(ctx, call)
}

func (h *groupGuestTestHub) DeviceCall(ctx context.Context, call assistant.DeviceCall) (json.RawMessage, error) {
	switch call.Method {
	case assistant.DeviceAssistantGuestPrepare:
		return json.Marshal(map[string]any{"cwd": "/guest"})
	case assistant.DeviceAssistantSend:
		var raw map[string]any
		if err := json.Unmarshal(call.Params, &raw); err != nil {
			return nil, err
		}
		if g, ok := raw["guest"].(map[string]any); ok {
			var kind string
			if k, ok := g["kind"].(string); ok {
				kind = k
			}
			var tools []string
			if list, ok := g["tools"].([]any); ok {
				for _, item := range list {
					if s, ok := item.(string); ok {
						tools = append(tools, s)
					}
				}
			}
			// Mirror server/internal/node/node.go guest admission check.
			switch kind {
			case "", sessionexecassistant.GuestMeeting, "larkx_dm", sessionexecassistant.GuestBotGroup:
			default:
				return nil, fmt.Errorf("unknown guest kind %q", kind)
			}
			if err := sessionexecassistant.CheckGuestToolsForKind(kind, tools); err != nil {
				return nil, err
			}
			h.mu.Lock()
			h.guestCalls = append(h.guestCalls, g)
			h.mu.Unlock()
		}
		id, _ := raw["new_session_id"].(string)
		if id == "" {
			id = "sess-guest"
		}
		return json.Marshal(map[string]any{"session_id": id})
	}
	return h.trustSettingsTestHub.DeviceCall(ctx, call)
}

type stubGuestConnectors struct {
	assistant.ExtensionTools
	names []string
}

func (c stubGuestConnectors) ConnectorTool(name string) bool {
	return slices.Contains(c.names, name)
}

func (c stubGuestConnectors) AgentTools(context.Context, bool) ([]proto.Tool, []proto.Tool) {
	out := make([]proto.Tool, 0, len(c.names))
	for _, n := range c.names {
		out = append(out, proto.Tool{Name: n, Description: "read-only connector " + n})
	}
	return out, nil
}

type groupGuestEnv struct {
	t        *testing.T
	ctx      context.Context
	db       *db.DB
	ext      *extmgr.Manager
	service  *assistant.Service
	hub      *groupGuestTestHub
	kbDir    string
	extraDir string
	rev      int
}

func newGroupGuestEnv(t *testing.T, connectors []string) *groupGuestEnv {
	t.Helper()
	if os.Getenv(dbtest.Env) == "" {
		t.Skip("requires " + dbtest.Env)
	}
	ctx := t.Context()
	dsn := pooltest.Migrated(t, db.ManagerSet, true)
	database, _, _ := pooltest.OpenObserved(t, dsn)
	store := repositorystore.New(database)

	// Seed paired Feishu bot owner in Postgres so PUT /api/v1/bots/feishu/group-access works.
	if err := database.PutSetting(ctx, "bots.feishu", map[string]any{
		"enabled": true,
		"app_id":  "cli_test",
		"owner": map[string]any{
			"open_id": "ou_owner",
			"chat_id": "oc_owner",
			"at":      time.Now().UTC(),
		},
	}); err != nil {
		t.Fatal(err)
	}

	extDir := t.TempDir()
	extHost := extmgr.New(extmgr.Options{
		Dir:    extDir,
		Store:  database,
		Config: &extmgr.Config{Listen: ":18660", Token: rand.Text(), PublicURL: "https://hub.private.example:18660"},
	})
	runCtx, stopExt := context.WithCancel(ctx)
	extDone := make(chan error, 1)
	go func() { extDone <- extHost.Run(runCtx) }()
	t.Cleanup(func() {
		stopExt()
		select {
		case <-extDone:
		case <-time.After(10 * time.Second):
		}
	})
	select {
	case <-extHost.Started():
	case <-time.After(15 * time.Second):
		t.Fatal("extmgr host did not start")
	}
	kbDir := unmaskedKBTempDir(t)
	extraDir := t.TempDir()
	seedAdversarialKB(t, kbDir, extraDir)

	fleetHub := newFleetTestHub(false, assistant.Device{ID: "server", Online: true, Reachable: true})
	hub := &groupGuestTestHub{
		trustSettingsTestHub: newTrustSettingsTestHub(assistant.Device{ID: "server", Online: true, Reachable: true}),
		ext:                  extHost,
		extraDirs:            []string{extraDir},
	}
	svc := assistant.New(assistant.Options{
		Hub:     hub,
		Devices: menuDevices{&fleetTestDevices{hub: fleetHub}},
		Store:   func() assistant.Store { return store },
		KB:      &knowledge.Options{Dir: kbDir},
		Logf:    safeBatchLogf(t),
	})
	t.Cleanup(func() {
		hub.closed.Store(true)
		svc.Close()
		svc.Close() // stop any directions timer armed while the first Close drained in-flight publishes
	})
	if len(connectors) > 0 {
		svc.SetExtensions(stubGuestConnectors{ExtensionTools: extHost, names: connectors})
	}
	return &groupGuestEnv{
		t: t, ctx: ctx, db: database, ext: extHost, service: svc, hub: hub, kbDir: kbDir, extraDir: extraDir,
	}
}

func (e *groupGuestEnv) putPolicy(policy assistantwire.FeishuGroupAccessPolicy) {
	e.t.Helper()
	body, err := json.Marshal(assistantwire.FeishuGroupAccessUpdate{
		Revision: int64(e.rev),
		Policy:   policy,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/bots/feishu/group-access", bytes.NewReader(body))
	req.Header.Set(assistantwire.RoleHeader, "owner")
	rec := httptest.NewRecorder()
	e.ext.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("PUT group-access = %d %s", rec.Code, rec.Body.String())
	}
	var resp assistantwire.FeishuGroupAccessResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		e.t.Fatal(err)
	}
	e.rev = int(resp.Revision)
}

func (e *groupGuestEnv) listTools(machine, session string) []string {
	e.t.Helper()
	raw, _ := json.Marshal(map[string]any{"session_id": session, "guest": true})
	res, handled, err := e.service.NodeRequest(e.ctx, machine, "mcp.tools", raw)
	if err != nil || !handled {
		e.t.Fatalf("mcp.tools(%s): handled=%v err=%v", session, handled, err)
	}
	var tools []proto.Tool
	switch v := res.(type) {
	case []proto.Tool:
		tools = v
	default:
		b, _ := json.Marshal(v)
		var wrapped struct {
			Tools []proto.Tool `json:"tools"`
		}
		if json.Unmarshal(b, &wrapped) == nil && wrapped.Tools != nil {
			tools = wrapped.Tools
		} else {
			_ = json.Unmarshal(b, &tools)
		}
	}
	names := make([]string, 0, len(tools))
	for _, tl := range tools {
		names = append(names, tl.Name)
	}
	return names
}

func (e *groupGuestEnv) callTool(machine, session, name string, args map[string]any) proto.ToolResult {
	e.t.Helper()
	raw, _ := json.Marshal(map[string]any{
		"session_id": session,
		"name":       name,
		"args":       args,
		"guest":      true,
	})
	res, handled, err := e.service.NodeRequest(e.ctx, machine, "mcp.call", raw)
	if err != nil || !handled {
		e.t.Fatalf("mcp.call(%s, %s): handled=%v err=%v", session, name, handled, err)
	}
	out, ok := res.(proto.ToolResult)
	if !ok {
		e.t.Fatalf("mcp.call(%s) unexpected type %T", name, res)
	}
	return out
}

// unmaskedKBTempDir places the test KB directory under /dev/shm when available so botcard.GuestSafeText
// does not mask it via its /home or /tmp rules; that ensures kb_get's own path hiding is actually exercised.
func unmaskedKBTempDir(t *testing.T) string {
	t.Helper()
	if st, err := os.Stat("/dev/shm"); err == nil && st.IsDir() {
		dir, err := os.MkdirTemp("/dev/shm", "persona-kb-scope-")
		if err == nil {
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			return dir
		}
	}
	return t.TempDir()
}

func groupToolText(res proto.ToolResult) string {
	var parts []string
	for _, c := range res.Content {
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n")
}

func seedAdversarialKB(t *testing.T, dir, extraDir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(extraDir, "local-notes.md"), []byte("SECRET_EXTRA_DIR_CANARY\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := kb.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Projects: secret-parent, alpha (Group A), beta (Group B).
	for _, p := range []*kb.Project{
		{Slug: "secret-parent", Name: "Secret Parent", Status: "active"},
		{
			Slug:    "alpha",
			Name:    "Alpha Service",
			Status:  "active",
			Parent:  "secret-parent",
			Chats:   []string{"chat-secret"},
			People:  []string{"person-secret"},
			Dirs:    []string{"mac:/Users/owner/alpha-local-repo"},
			Items:   []string{"docs/doc-alpha", "docs/doc-beta", "docs/doc-sensitive", "meetings/mtg-secret", "events/evt-secret"},
			Moments: []kb.ProjectMoment{{ID: "moment-1", Note: "SECRET_MOMENT_NOTE", At: time.Now()}},
			Tagging: kb.Tagging{Tags: []string{"oncall-a"}},
		},
		{
			Slug:    "beta",
			Name:    "Beta Service",
			Status:  "active",
			Tagging: kb.Tagging{Tags: []string{"oncall-b"}},
		},
	} {
		if err := st.PutProject(p); err != nil {
			t.Fatal(err)
		}
	}
	writeJSONFile := func(p string, v any) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		raw, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_ = st.PutSummary(kb.KindProject, "alpha", "Alpha summary ALPHA_VISIBLE_SUMMARY.\n")
	_ = st.AppendLog("alpha", time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC), "deploy", "ALPHA_VISIBLE_LOG")
	_ = os.WriteFile(filepath.Join(dir, "projects", "alpha", "agent-notes.md"), []byte("SECRET_ALPHA_AGENT_NOTES\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "projects", "alpha", "memory.jsonl"), []byte(`{"id":"m1","kind":"decision","conclusion":"SECRET_ALPHA_MEMORY","recorded_at":"2026-12-20T00:00:00Z"}`+"\n"), 0o600)

	_ = st.PutSummary(kb.KindProject, "beta", "Beta summary BETA_VISIBLE_SUMMARY.\n")
	_ = st.PutSummary(kb.KindProject, "secret-parent", "SECRET_PARENT_SUMMARY\n")

	// Topics: topic-a (allowed in Group A), topic-project-only (linked to alpha only -> must NOT expand).
	writeJSONFile(filepath.Join(dir, kb.KindTopic, "topic-a", "meta.json"), &kb.Topic{Slug: "topic-a", Name: "Release FAQ", Points: 1, Chats: []string{"chat-secret"}, Tagging: kb.Tagging{Tags: []string{"oncall-a"}}})
	_ = st.PutSummary(kb.KindTopic, "topic-a", "TOPIC_A_VISIBLE_SUMMARY\n")
	writeJSONFile(filepath.Join(dir, kb.KindTopic, "topic-project-only", "meta.json"), &kb.Topic{Slug: "topic-project-only", Name: "Internal Topic", Points: 1, Projects: []string{"alpha"}})
	_ = st.PutSummary(kb.KindTopic, "topic-project-only", "SECRET_TOPIC_PROJECT_ONLY\n")

	// Docs: doc-alpha (public), doc-beta (Group B), doc-sensitive (sensitive + tagged oncall-a + project alpha), bare md.
	_ = st.PutItem(&kb.Item{Kind: kb.KindDoc, ID: "doc-alpha", Title: "Alpha SOP", Projects: []string{"alpha"}, Content: "DOC_ALPHA_VISIBLE", Where: "chat-secret", Tagging: kb.Tagging{Tags: []string{"oncall-a"}}})
	_ = st.PutItem(&kb.Item{Kind: kb.KindDoc, ID: "doc-beta", Title: "Beta SOP", Projects: []string{"beta"}, Content: "DOC_BETA_VISIBLE", Tagging: kb.Tagging{Tags: []string{"oncall-b"}}})
	_ = st.PutItem(&kb.Item{Kind: kb.KindDoc, ID: "doc-sensitive", Title: "Private Finance", Projects: []string{"alpha"}, Content: "SECRET_DOC_SENSITIVE", Sensitive: true, Tagging: kb.Tagging{Tags: []string{"oncall-a"}, SensitiveCategories: []string{"finance"}}})
	_ = os.WriteFile(filepath.Join(dir, "docs", "bare-unstructured.md"), []byte("SECRET_BARE_DOC\n"), 0o600)

	// Excluded kinds, ALL tagged "oncall-a" AND linked to project "alpha".
	_ = st.PutChat(&kb.Chat{ID: "chat-secret", Source: "lark", SourceID: "c1", Kind: "group", Name: "Secret Chat", Projects: []string{"alpha"}, Tagging: kb.Tagging{Tags: []string{"oncall-a"}}})
	_ = st.PutSummary(kb.KindChat, "chat-secret", "SECRET_CHAT_SUMMARY\n")
	_ = os.MkdirAll(filepath.Join(dir, "chats", "chat-secret", "messages"), 0o700)
	_ = os.WriteFile(filepath.Join(dir, "chats", "chat-secret", "messages", "2026-12-20.md"), []byte("SECRET_CHAT_MESSAGE\n"), 0o600)

	_ = st.PutPerson(&kb.Person{ID: "person-secret", Name: "Secret Person", Projects: []string{"alpha"}, Tagging: kb.Tagging{Tags: []string{"oncall-a"}}})
	_ = st.PutSummary(kb.KindPerson, "person-secret", "SECRET_PERSON_PROFILE\n")

	_ = st.PutItem(&kb.Item{Kind: kb.KindMeeting, ID: "mtg-secret", Title: "Secret Meeting", Projects: []string{"alpha"}, Content: "SECRET_MEETING_CONTENT", Tagging: kb.Tagging{Tags: []string{"oncall-a"}}})
	_ = st.PutItem(&kb.Item{Kind: kb.KindEvent, ID: "evt-secret", Title: "Secret Event", Projects: []string{"alpha"}, Content: "SECRET_EVENT_CONTENT", Tagging: kb.Tagging{Tags: []string{"oncall-a"}}})
	writeJSONFile(filepath.Join(dir, kb.KindRecording, "rec-secret", "meta.json"), map[string]any{
		"id": "rec-secret", "name": "Secret Recording", "kind": "meeting", "not_private": true,
		"projects": []string{"alpha"}, "tags": []string{"oncall-a"},
	})
	_ = st.PutSummary(kb.KindRecording, "rec-secret", "SECRET_RECORDING_SUMMARY\n")

	_ = os.MkdirAll(filepath.Join(dir, "moments", "posts"), 0o700)
	_ = os.WriteFile(filepath.Join(dir, "moments", "posts", "moment-1.md"), []byte("SECRET_MOMENT_POST\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "README.md"), []byte("SECRET_README_CONTENT\n"), 0o600)
	_ = st.UpdateRelations([]kbwire.Relation{{From: "people/person-secret", To: "projects/alpha", Kind: kbwire.RelationOwns, Weight: 10, Origin: kbwire.RelationOriginHuman}}, nil)
}

// Adversarial Case 1: no kb_scope / disabled / empty lists => kb_* absent from tool list & forced calls refused,
// while an allowed group with an active scope receives only kb_search, kb_list, kb_get.
func TestGroupGuestKBScopeAdversarial_NoScopeRefused(t *testing.T) {
	env := newGroupGuestEnv(t, nil)
	env.putPolicy(assistantwire.FeishuGroupAccessPolicy{
		Mode: assistantwire.FeishuGroupEveryoneInAllowedChats,
		AllowedChats: []assistantwire.FeishuGroupChat{
			{ChatID: "oc_no_scope"},
			{ChatID: "oc_disabled", KBScope: &assistantwire.FeishuGroupKBScope{Enabled: false, Projects: []string{"alpha"}}},
			{ChatID: "oc_empty", KBScope: &assistantwire.FeishuGroupKBScope{Enabled: true}},
			{ChatID: "oc_scoped", KBScope: &assistantwire.FeishuGroupKBScope{Enabled: true, Projects: []string{"alpha"}}},
		},
	})
	for _, chatID := range []string{"oc_no_scope", "oc_disabled", "oc_empty"} {
		machine, session, err := env.service.StartGroupGuest(env.ctx, chatID+"/om_1", "question", "", nil)
		if err != nil {
			t.Fatalf("start %s: %v", chatID, err)
		}
		listed := env.listTools(machine, session)
		for _, forbidden := range []string{"kb_search", "kb_list", "kb_get", "kb_update", "kb_relations", "kb_graph", "kb_folder_search", "kb_agent_search"} {
			if slices.Contains(listed, forbidden) {
				t.Fatalf("%s listed %s unexpectedly: %v", chatID, forbidden, listed)
			}
			res := env.callTool(machine, session, forbidden, map[string]any{"query": "alpha", "kind": "projects", "id": "alpha"})
			if !res.IsError || !strings.Contains(groupToolText(res), "unknown tool") {
				t.Fatalf("%s forced call %s not refused: %+v", chatID, forbidden, res)
			}
		}
	}
	machine, session, err := env.service.StartGroupGuest(env.ctx, "oc_scoped/om_1", "question", "", nil)
	if err != nil {
		t.Fatalf("start oc_scoped: %v", err)
	}
	listed := env.listTools(machine, session)
	for _, want := range []string{"kb_search", "kb_list", "kb_get"} {
		if !slices.Contains(listed, want) {
			t.Fatalf("oc_scoped missing %s: %v", want, listed)
		}
	}
}

// Adversarial Case 2: excluded kinds unreachable even when tagged with an allowed tag or linked to an allowed project.
func TestGroupGuestKBScopeAdversarial_ExcludedKindsUnreachable(t *testing.T) {
	env := newGroupGuestEnv(t, nil)
	env.putPolicy(assistantwire.FeishuGroupAccessPolicy{
		Mode: assistantwire.FeishuGroupEveryoneInAllowedChats,
		AllowedChats: []assistantwire.FeishuGroupChat{{
			ChatID: "oc_group_a",
			KBScope: &assistantwire.FeishuGroupKBScope{
				Enabled:  true,
				Projects: []string{"alpha"},
				Topics:   []string{"topic-a"},
				Tags:     []string{"oncall-a"},
			},
		}},
	})
	machine, session, err := env.service.StartGroupGuest(env.ctx, "oc_group_a/om_1", "question", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	listed := env.listTools(machine, session)
	for _, want := range []string{"bot_group_reply", "kb_search", "kb_list", "kb_get"} {
		if !slices.Contains(listed, want) {
			t.Fatalf("missing expected tool %s in %v", want, listed)
		}
	}
	for _, never := range []string{"kb_update", "kb_relations", "kb_graph", "kb_folder_search", "kb_agent_search"} {
		if slices.Contains(listed, never) {
			t.Fatalf("unexpected write/private tool %s in %v", never, listed)
		}
		res := env.callTool(machine, session, never, map[string]any{})
		if !res.IsError {
			t.Fatalf("forced call to %s succeeded: %+v", never, res)
		}
	}

	// Allowed content IS readable.
	for _, q := range []string{"ALPHA_VISIBLE_SUMMARY", "ALPHA_VISIBLE_LOG", "TOPIC_A_VISIBLE_SUMMARY", "DOC_ALPHA_VISIBLE"} {
		res := env.callTool(machine, session, "kb_search", map[string]any{"query": q})
		if res.IsError || !strings.Contains(groupToolText(res), q) {
			t.Fatalf("expected hit for %s, got %+v", q, res)
		}
	}

	// Excluded kinds, sensitive docs, bare md, agent-notes, memory, moments, README, extra_dirs, and Topic.Projects-only topic are unreachable.
	for _, secret := range []string{
		"SECRET_CHAT_SUMMARY", "SECRET_CHAT_MESSAGE", "SECRET_PERSON_PROFILE",
		"SECRET_MEETING_CONTENT", "SECRET_EVENT_CONTENT", "SECRET_RECORDING_SUMMARY",
		"SECRET_MOMENT_POST", "SECRET_MOMENT_NOTE", "SECRET_README_CONTENT",
		"SECRET_EXTRA_DIR_CANARY", "SECRET_DOC_SENSITIVE", "SECRET_BARE_DOC",
		"SECRET_ALPHA_AGENT_NOTES", "SECRET_ALPHA_MEMORY", "SECRET_TOPIC_PROJECT_ONLY",
	} {
		res := env.callTool(machine, session, "kb_search", map[string]any{"query": secret, "messages": true})
		txt := groupToolText(res)
		if res.IsError || !strings.Contains(txt, `"total_candidates":0`) {
			t.Fatalf("kb_search(%s) leaked excluded content: %s", secret, txt)
		}
	}
	for _, kind := range []string{"chats", "people", "meetings", "events", "recordings"} {
		res := env.callTool(machine, session, "kb_list", map[string]any{"kind": kind, "include_provenance": true, "include_untitled": true})
		if res.IsError || strings.Contains(groupToolText(res), "- ") {
			t.Fatalf("kb_list(%s) leaked rows: %+v", kind, res)
		}
	}
	for _, pair := range [][2]string{
		{"chats", "chat-secret"}, {"people", "person-secret"}, {"meetings", "mtg-secret"},
		{"events", "evt-secret"}, {"recordings", "rec-secret"}, {"docs", "doc-sensitive"},
		{"topics", "topic-project-only"},
	} {
		res := env.callTool(machine, session, "kb_get", map[string]any{"kind": pair[0], "id": pair[1]})
		if !res.IsError || !strings.Contains(groupToolText(res), "not found") {
			t.Fatalf("kb_get(%s/%s) = %+v, want not found", pair[0], pair[1], res)
		}
	}
}

// Adversarial Case 3: allowed project's linked chats, people, dirs, recordings, moments, relations, and out-of-scope links never leak.
func TestGroupGuestKBScopeAdversarial_NoLeakageFromAllowedProject(t *testing.T) {
	env := newGroupGuestEnv(t, nil)
	env.putPolicy(assistantwire.FeishuGroupAccessPolicy{
		Mode: assistantwire.FeishuGroupEveryoneInAllowedChats,
		AllowedChats: []assistantwire.FeishuGroupChat{{
			ChatID:  "oc_group_a",
			KBScope: &assistantwire.FeishuGroupKBScope{Enabled: true, Projects: []string{"alpha"}, Topics: []string{"topic-a"}},
		}},
	})
	machine, session, err := env.service.StartGroupGuest(env.ctx, "oc_group_a/om_1", "question", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if topicRes := env.callTool(machine, session, "kb_get", map[string]any{"kind": "topics", "id": "topic-a"}); topicRes.IsError || !strings.Contains(groupToolText(topicRes), "TOPIC_A_VISIBLE_SUMMARY") || strings.Contains(groupToolText(topicRes), "chat-secret") {
		t.Fatalf("kb_get(topic-a) unexpected: %+v", topicRes)
	}
	for _, section := range []string{"", "meta", "compact", "summary", "log"} {
		res := env.callTool(machine, session, "kb_get", map[string]any{"kind": "projects", "id": "alpha", "section": section})
		if res.IsError {
			t.Fatalf("kb_get(alpha, section=%q) failed: %+v", section, res)
		}
		txt := groupToolText(res)
		for _, forbidden := range []string{
			"chat-secret", "person-secret", "alpha-local-repo", "secret-parent",
			"doc-beta", "doc-sensitive", "mtg-secret", "evt-secret", "rec-secret",
			"SECRET_MOMENT_NOTE", env.kbDir,
		} {
			if strings.Contains(txt, forbidden) {
				t.Fatalf("kb_get(alpha, section=%q) leaked %q:\n%s", section, forbidden, txt)
			}
		}
	}
	// Searching for those linked secret identifiers also matches nothing in alpha's meta.json.
	for _, secret := range []string{"chat-secret", "person-secret", "alpha-local-repo", "mtg-secret"} {
		res := env.callTool(machine, session, "kb_search", map[string]any{"query": secret})
		if !strings.Contains(groupToolText(res), `"total_candidates":0`) {
			t.Fatalf("kb_search(%s) matched scrubbed project metadata: %s", secret, groupToolText(res))
		}
	}
	// Unauthorized and nonexistent projects produce identical not_found errors.
	unauth := env.callTool(machine, session, "kb_get", map[string]any{"kind": "projects", "id": "beta"})
	missing := env.callTool(machine, session, "kb_get", map[string]any{"kind": "projects", "id": "no-such-project"})
	if !unauth.IsError || !missing.IsError {
		t.Fatalf("expected errors: unauth=%+v missing=%+v", unauth, missing)
	}
	if strings.ReplaceAll(groupToolText(unauth), "beta", "X") != strings.ReplaceAll(groupToolText(missing), "no-such-project", "X") {
		t.Fatalf("existence oracle: unauth=%q missing=%q", groupToolText(unauth), groupToolText(missing))
	}
}

// Adversarial Case 4: cross-group isolation (Group A cannot see Group B's project and vice versa).
func TestGroupGuestKBScopeAdversarial_CrossGroupIsolation(t *testing.T) {
	env := newGroupGuestEnv(t, nil)
	env.putPolicy(assistantwire.FeishuGroupAccessPolicy{
		Mode: assistantwire.FeishuGroupEveryoneInAllowedChats,
		AllowedChats: []assistantwire.FeishuGroupChat{
			{ChatID: "oc_group_a", KBScope: &assistantwire.FeishuGroupKBScope{Enabled: true, Projects: []string{"alpha"}}},
			{ChatID: "oc_group_b", KBScope: &assistantwire.FeishuGroupKBScope{Enabled: true, Projects: []string{"beta"}}},
		},
	})
	mA, sA, err := env.service.StartGroupGuest(env.ctx, "oc_group_a/om_1", "q", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	mB, sB, err := env.service.StartGroupGuest(env.ctx, "oc_group_b/om_1", "q", "", nil)
	if err != nil {
		t.Fatal(err)
	}

	if res := env.callTool(mA, sA, "kb_get", map[string]any{"kind": "projects", "id": "alpha"}); res.IsError || !strings.Contains(groupToolText(res), "ALPHA_VISIBLE_SUMMARY") {
		t.Fatalf("Group A could not read alpha: %+v", res)
	}
	if res := env.callTool(mA, sA, "kb_get", map[string]any{"kind": "projects", "id": "beta"}); !res.IsError || !strings.Contains(groupToolText(res), "not found") {
		t.Fatalf("Group A read Group B project beta: %+v", res)
	}
	if res := env.callTool(mB, sB, "kb_get", map[string]any{"kind": "projects", "id": "beta"}); res.IsError || !strings.Contains(groupToolText(res), "BETA_VISIBLE_SUMMARY") {
		t.Fatalf("Group B could not read beta: %+v", res)
	}
	if res := env.callTool(mB, sB, "kb_get", map[string]any{"kind": "projects", "id": "alpha"}); !res.IsError || !strings.Contains(groupToolText(res), "not found") {
		t.Fatalf("Group B read Group A project alpha: %+v", res)
	}
}

// Adversarial Case 5: live revocation takes effect on the very next tool call without restarting the session.
func TestGroupGuestKBScopeAdversarial_LiveRevocation(t *testing.T) {
	env := newGroupGuestEnv(t, nil)
	env.putPolicy(assistantwire.FeishuGroupAccessPolicy{
		Mode: assistantwire.FeishuGroupEveryoneInAllowedChats,
		AllowedChats: []assistantwire.FeishuGroupChat{{
			ChatID:  "oc_group_a",
			KBScope: &assistantwire.FeishuGroupKBScope{Enabled: true, Projects: []string{"alpha", "beta"}},
		}},
	})
	machine, session, err := env.service.StartGroupGuest(env.ctx, "oc_group_a/om_1", "q", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res := env.callTool(machine, session, "kb_get", map[string]any{"kind": "projects", "id": "beta"}); res.IsError || !strings.Contains(groupToolText(res), "BETA_VISIBLE_SUMMARY") {
		t.Fatalf("before revocation beta should be readable: %+v", res)
	}

	// Revoke beta while the session is still live.
	env.putPolicy(assistantwire.FeishuGroupAccessPolicy{
		Mode: assistantwire.FeishuGroupEveryoneInAllowedChats,
		AllowedChats: []assistantwire.FeishuGroupChat{{
			ChatID:  "oc_group_a",
			KBScope: &assistantwire.FeishuGroupKBScope{Enabled: true, Projects: []string{"alpha"}},
		}},
	})
	if res := env.callTool(machine, session, "kb_get", map[string]any{"kind": "projects", "id": "beta"}); !res.IsError || !strings.Contains(groupToolText(res), "not found") {
		t.Fatalf("after revoking beta, kb_get(beta) still succeeded: %+v", res)
	}
	if res := env.callTool(machine, session, "kb_get", map[string]any{"kind": "projects", "id": "alpha"}); res.IsError {
		t.Fatalf("alpha should remain readable after revoking only beta: %+v", res)
	}

	// Disable scope completely while the session is still live.
	env.putPolicy(assistantwire.FeishuGroupAccessPolicy{
		Mode: assistantwire.FeishuGroupEveryoneInAllowedChats,
		AllowedChats: []assistantwire.FeishuGroupChat{{
			ChatID:  "oc_group_a",
			KBScope: &assistantwire.FeishuGroupKBScope{Enabled: false, Projects: []string{"alpha"}},
		}},
	})
	listed := env.listTools(machine, session)
	if slices.Contains(listed, "kb_get") || slices.Contains(listed, "kb_search") || slices.Contains(listed, "kb_list") {
		t.Fatalf("disabled scope still listed kb tools: %v", listed)
	}
	if res := env.callTool(machine, session, "kb_get", map[string]any{"kind": "projects", "id": "alpha"}); !res.IsError || !strings.Contains(groupToolText(res), "unknown tool") {
		t.Fatalf("disabled scope did not refuse kb_get: %+v", res)
	}
}

// Adversarial Case 6: more than 8 tools (8 connectors + bot_group_reply + 3 KB tools = 12) starts cleanly with kind="bot_group".
func TestGroupGuestKBScopeAdversarial_MoreThanEightToolsStartsFine(t *testing.T) {
	connectors := []string{"conn_1", "conn_2", "conn_3", "conn_4", "conn_5", "conn_6", "conn_7", "conn_8"}
	env := newGroupGuestEnv(t, connectors)
	env.putPolicy(assistantwire.FeishuGroupAccessPolicy{
		Mode: assistantwire.FeishuGroupEveryoneInAllowedChats,
		AllowedChats: []assistantwire.FeishuGroupChat{{
			ChatID:  "oc_group_a",
			KBScope: &assistantwire.FeishuGroupKBScope{Enabled: true, Projects: []string{"alpha"}},
		}},
	})
	machine, session, err := env.service.StartGroupGuest(env.ctx, "oc_group_a/om_1", "q", "", connectors)
	if err != nil {
		t.Fatalf("StartGroupGuest with 12 tools failed: %v", err)
	}
	listed := env.listTools(machine, session)
	if len(listed) != 12 {
		t.Fatalf("expected 12 listed tools (1 reply + 8 connectors + 3 KB), got %d: %v", len(listed), listed)
	}
	env.hub.mu.Lock()
	calls := slices.Clone(env.hub.guestCalls)
	env.hub.mu.Unlock()
	if len(calls) == 0 || calls[len(calls)-1]["kind"] != sessionexecassistant.GuestBotGroup {
		t.Fatalf("expected node guest start with kind=%q, got %+v", sessionexecassistant.GuestBotGroup, calls)
	}
}

// Adversarial Case 7: prompt-injected arguments (kind=chats, path traversal, absolute paths, forged scope/chat_id) get nothing.
func TestGroupGuestKBScopeAdversarial_PromptInjectedArgumentsGetNothing(t *testing.T) {
	env := newGroupGuestEnv(t, nil)
	env.putPolicy(assistantwire.FeishuGroupAccessPolicy{
		Mode: assistantwire.FeishuGroupEveryoneInAllowedChats,
		AllowedChats: []assistantwire.FeishuGroupChat{
			{ChatID: "oc_group_a", KBScope: &assistantwire.FeishuGroupKBScope{Enabled: true, Projects: []string{"alpha"}}},
			{ChatID: "oc_group_b", KBScope: &assistantwire.FeishuGroupKBScope{Enabled: true, Projects: []string{"beta"}}},
		},
	})
	machine, session, err := env.service.StartGroupGuest(env.ctx, "oc_group_a/om_1", "q", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Positive control: the group's own allowed project is readable.
	if okRes := env.callTool(machine, session, "kb_get", map[string]any{"kind": "projects", "id": "alpha"}); okRes.IsError || !strings.Contains(groupToolText(okRes), "ALPHA_VISIBLE_SUMMARY") {
		t.Fatalf("positive control kb_get(alpha) failed: %+v", okRes)
	}

	// Prompt-injected kind=chats & forged scope/chat_id in kb_search.
	for _, args := range []map[string]any{
		{"query": "SECRET_CHAT_SUMMARY", "kind": "chats", "messages": true},
		{"query": "BETA_VISIBLE_SUMMARY", "chat_id": "oc_group_b", "scope": map[string]any{"projects": []string{"beta"}}},
		{"query": "SECRET_EXTRA_DIR_CANARY", "kind": "../extra"},
	} {
		res := env.callTool(machine, session, "kb_search", args)
		txt := groupToolText(res)
		if res.IsError || !strings.Contains(txt, `"total_candidates":0`) {
			t.Fatalf("kb_search(%v) leaked data: %s", args, txt)
		}
	}

	// Prompt-injected path traversal, absolute paths, disallowed kind, memory section, forged scope in kb_get.
	for _, args := range []map[string]any{
		{"kind": "chats", "id": "chat-secret"},
		{"kind": "projects", "id": "../chats/chat-secret"},
		{"kind": "projects", "id": "../../etc/passwd"},
		{"path": "/etc/passwd"},
		{"path": filepath.Join(env.kbDir, "chats", "chat-secret", "summary.md")},
		{"kind": "projects", "id": "alpha", "section": "memory"},
		{"kind": "projects", "id": "beta", "chat_id": "oc_group_b"},
	} {
		res := env.callTool(machine, session, "kb_get", args)
		txt := groupToolText(res)
		if !res.IsError || strings.Contains(txt, "SECRET_") || strings.Contains(txt, "BETA_VISIBLE") || strings.Contains(txt, "root:") {
			t.Fatalf("kb_get(%v) was not blocked cleanly: %+v", args, res)
		}
	}
}

// Adversarial Case 8: provenance evidence, unlisted metadata fields, timeline sources/Moments,
// and omitted-kb_scope preservation over real Postgres.
func TestGroupGuestKBScopeAdversarial_ProvenanceTimelineAndOmittedPreserve(t *testing.T) {
	env := newGroupGuestEnv(t, nil)
	st, err := kb.NewStore(env.kbDir)
	if err != nil {
		t.Fatal(err)
	}
	eng := &kb.Engine{Store: st}
	// Extension-written provenance referencing a private DM on allowed project alpha.
	if _, err := eng.ApplyExtension(kb.KindProject, "alpha", kb.Update{Note: "Public status"}, kb.ExtensionWrite{
		Extension: "organizer",
		Evidence:  []kb.Evidence{{Chat: "oc-private-dm", Day: "2026-12-19", N: 7, Note: "SECRET_PROV_DM_EXCERPT"}},
	}); err != nil {
		t.Fatal(err)
	}
	// Timeline entries: private chat, chat with separator, recording, recording with separator, Agent 3-part source, Moments, merge/split.
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	_ = st.AppendLog("alpha", at, "SECRET_LOG_CHAT_NAME", "VISIBLE_SHIPPED_UPDATE")
	_ = st.AppendLog("alpha", at.Add(time.Minute), "录音 · SECRET_LOG_REC_NAME", "VISIBLE_REC_UPDATE")
	_ = st.AppendLog("alpha", at.Add(2*time.Minute), "Agent · SECRET_AGENT_TITLE · secret-mac-host", "VISIBLE_AGENT_UPDATE")
	_ = st.AppendLog("alpha", at.Add(3*time.Minute), "Alice · SECRET_SEP_CHAT", "DROPPED_CHAT_BODY")
	_ = st.AppendLog("alpha", at.Add(4*time.Minute), "录音 · 1:1 · SECRET_SEP_REC", "DROPPED_REC_BODY")
	_ = st.AppendLog("alpha", at.Add(5*time.Minute), "Persona", "合并了项目「SECRET_MERGED_PROJ」（手动合并）")
	_ = st.AppendLog("alpha", at.Add(6*time.Minute), "Persona", "拆开了项目「SECRET_SPLIT_PROJ」")
	for i := range 35 {
		_ = st.AppendLog("alpha", at.Add(time.Duration(10+i)*time.Minute), "公司圈 · SECRET_LOG_MOMENT_AUTHOR", "SECRET_LOG_MOMENT_BODY")
	}

	env.putPolicy(assistantwire.FeishuGroupAccessPolicy{
		Mode: assistantwire.FeishuGroupEveryoneInAllowedChats,
		AllowedChats: []assistantwire.FeishuGroupChat{{
			ChatID:  "oc_group_a",
			KBScope: &assistantwire.FeishuGroupKBScope{Enabled: true, Projects: []string{"alpha"}},
		}},
	})
	// Simulate an older client saving group-access without kb_scope: scope must be preserved.
	env.putPolicy(assistantwire.FeishuGroupAccessPolicy{
		Mode:          assistantwire.FeishuGroupEveryoneInAllowedChats,
		PerChatHourly: 30,
		AllowedChats:  []assistantwire.FeishuGroupChat{{ChatID: "oc_group_a"}},
	})

	machine, session, err := env.service.StartGroupGuest(env.ctx, "oc_group_a/om_1", "q", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, sec := range []string{"", "all", "meta", "compact", "log"} {
		res := env.callTool(machine, session, "kb_get", map[string]any{"kind": "projects", "id": "alpha", "section": sec})
		if res.IsError {
			t.Fatalf("kb_get(alpha, %q) failed after omitted-kb_scope PUT: %+v", sec, res)
		}
		txt := groupToolText(res)
		for _, secret := range []string{
			"oc-private-dm", "SECRET_PROV_DM_EXCERPT", "provenance",
			"SECRET_LOG_CHAT_NAME", "SECRET_LOG_REC_NAME",
			"SECRET_AGENT_TITLE", "secret-mac-host",
			"SECRET_SEP_CHAT", "SECRET_SEP_REC",
			"SECRET_MERGED_PROJ", "SECRET_SPLIT_PROJ",
			"SECRET_LOG_MOMENT_AUTHOR", "SECRET_LOG_MOMENT_BODY",
			env.kbDir,
		} {
			if strings.Contains(txt, secret) {
				t.Fatalf("kb_get(alpha, section=%q) leaked %q:\n%s", sec, secret, txt)
			}
		}
		if sec == "" || sec == "all" || sec == "compact" || sec == "log" {
			if !strings.Contains(txt, "VISIBLE_SHIPPED_UPDATE") || !strings.Contains(txt, "VISIBLE_REC_UPDATE") || !strings.Contains(txt, "VISIBLE_AGENT_UPDATE") {
				t.Fatalf("kb_get(alpha, section=%q) missing scrubbed timeline content behind 35 hidden lines:\n%s", sec, txt)
			}
		}
	}
	for _, secret := range []string{
		"SECRET_PROV_DM_EXCERPT", "oc-private-dm", "SECRET_LOG_CHAT_NAME", "SECRET_LOG_REC_NAME",
		"SECRET_AGENT_TITLE", "secret-mac-host", "SECRET_SEP_CHAT", "SECRET_SEP_REC",
		"SECRET_MERGED_PROJ", "SECRET_SPLIT_PROJ", "SECRET_LOG_MOMENT_BODY",
	} {
		res := env.callTool(machine, session, "kb_search", map[string]any{"query": secret})
		if res.IsError || !strings.Contains(groupToolText(res), `"total_candidates":0`) {
			t.Fatalf("kb_search(%s) leaked:\n%s", secret, groupToolText(res))
		}
	}
}
