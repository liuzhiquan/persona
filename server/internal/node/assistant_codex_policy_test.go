//go:build !node_shard || node_assistant

package node

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestCodexPermissionModesReachThreadAndTurn(t *testing.T) {
	for _, tc := range []struct {
		mode, approval, sandbox, turnSandbox string
		network                              bool
	}{
		{"default", "untrusted", "workspace-write", "workspaceWrite", true},
		{"acceptEdits", "untrusted", "workspace-write", "workspaceWrite", true},
		{"auto", "on-request", "workspace-write", "workspaceWrite", false},
		{"plan", "never", "read-only", "readOnly", true},
		{proto.ModeBypass, "never", "danger-full-access", "dangerFullAccess", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			for _, method := range []string{"thread/start", "thread/resume"} {
				n := codexTestNode(t)
				withFakeHub(t, n)
				cwd := t.TempDir()
				n.noteModes(testThread, tc.mode, "")
				p, c, f := newFakeCodex(t, n, cwd)
				p.model.IsMain = true
				f.results["config/read"] = map[string]any{"config": map[string]any{}}
				c.memDir = filepath.Join(cwd, "memory")
				f.results[method] = map[string]any{"thread": map[string]any{"id": testThread}, "approvalPolicy": tc.approval, "sandbox": map[string]any{"type": tc.turnSandbox}}
				f.results["turn/start"] = map[string]any{"turn": map[string]any{"id": "active", "status": "inProgress"}}
				p.cmd = &exec.Cmd{Process: &os.Process{Pid: os.Getpid()}}
				p.pidStart = assistantPIDStart(p.cmd)
				if err := c.start(context.Background(), testThread, cwd, method == "thread/resume"); err != nil {
					t.Fatal(err)
				}
				var start struct {
					ApprovalPolicy, Sandbox, ThreadID string
					Config                            map[string]any
				}
				if err := json.Unmarshal(f.sent(method)[0].Params, &start); err != nil {
					t.Fatal(err)
				}
				if start.Config["tool_output_token_limit"] != float64(4096) || start.ApprovalPolicy != tc.approval || start.Sandbox != tc.sandbox || (method == "thread/resume" && start.ThreadID != testThread) {
					t.Fatalf("%s: %+v", method, start)
				}
				if err := c.deliver(context.Background(), "", "policy check", nil); err != nil {
					t.Fatal(err)
				}
				if p.pidStart != "" {
					n.mu.Lock()
					n.processes.Register(p.id, "", p)
					n.mu.Unlock()
					read := func() proto.SourcePermission {
						return n.sourcePermissionIn([]int{os.Getpid()}, p.id, "task_spawn", json.RawMessage(`{}`))
					}
					proof := read()
					if proof.Class != permissionClass(tc.mode) {
						t.Fatalf("thread and turn proof: %+v", proof)
					}
					n.noteModes(p.id, proto.ModePlan, "")
					if read().Valid() {
						t.Fatal("stale turn proof survived a mode change")
					}
					n.noteModes(p.id, tc.mode, "")
					c.mu.Lock()
					confirmed := c.policy
					c.mu.Unlock()
					for name, settings := range map[string]string{
						"approval":        `{"approvalPolicy":"unknown"}`,
						"sandboxAlias":    `{"sandbox":{"type":"readOnly"}}`,
						"sandboxConflict": `{"sandboxPolicy":{"type":"dangerFullAccess"},"sandbox":{"type":"readOnly"}}`,
					} {
						t.Run(name, func(t *testing.T) {
							c.mu.Lock()
							c.policy = confirmed
							c.mu.Unlock()
							c.notification("thread/settings/updated", json.RawMessage(`{"threadId":"`+testThread+`","threadSettings":`+settings+`}`))
							if read().Valid() {
								t.Fatalf("policy change was attested: %s", settings)
							}
						})
					}
				}
				var turn struct {
					ApprovalPolicy string
					SandboxPolicy  struct {
						Type          string
						NetworkAccess bool
						WritableRoots []string
					}
				}
				if err := json.Unmarshal(f.sent("turn/start")[0].Params, &turn); err != nil {
					t.Fatal(err)
				}
				if turn.ApprovalPolicy != tc.approval || turn.SandboxPolicy.Type != tc.turnSandbox || turn.SandboxPolicy.NetworkAccess != tc.network {
					t.Fatalf("turn/start: %+v", turn)
				}
				if tc.turnSandbox == "workspaceWrite" && !reflect.DeepEqual(turn.SandboxPolicy.WritableRoots, []string{c.memDir}) {
					t.Fatalf("memory root lost: %+v", turn.SandboxPolicy)
				}
			}
		})
	}
}

func TestCodexUnsetPermissionsDeferToLauncher(t *testing.T) {
	for _, method := range []string{"thread/start", "thread/resume"} {
		n := codexTestNode(t)
		withFakeHub(t, n)
		cwd := t.TempDir()
		p, c, f := newFakeCodex(t, n, cwd)
		f.results[method] = map[string]any{"thread": map[string]any{"id": testThread}}
		if err := c.start(context.Background(), testThread, cwd, method == "thread/resume"); err != nil {
			t.Fatal(err)
		}
		if len(f.sent("config/read")) != 0 {
			t.Fatal("non-main thread read the main configuration")
		}
		assertNoPolicy := func(method string) {
			t.Helper()
			for _, call := range f.sent(method) {
				var params map[string]json.RawMessage
				if err := json.Unmarshal(call.Params, &params); err != nil {
					t.Fatal(err)
				}
				for _, key := range []string{"approvalPolicy", "sandbox", "sandboxPolicy", "permissions"} {
					if _, ok := params[key]; ok {
						t.Fatalf("%s overrides the launcher's %s: %s", method, key, call.Params)
					}
				}
			}
		}
		assertNoPolicy(method)
		// Effective policy is display metadata, not a user's selection. In particular, an inherited
		// workspace-write/on-request policy must keep its configured network access on later turns.
		rollout := filepath.Join(cwd, "history.jsonl")
		history := []byte(`{"type":"session_meta","payload":{"id":"` + testThread + `","cwd":"` + filepath.ToSlash(cwd) + `"}}` + "\n" +
			`{"type":"turn_context","payload":{"approval_policy":"on-request","sandbox_policy":{"type":"workspace-write","network_access":true}}}` + "\n")
		if err := os.WriteFile(rollout, history, 0o600); err != nil {
			t.Fatal(err)
		}
		n.paths[testThread] = rollout
		n.state.put(testThread, sessionState{Launcher: "cx_test", Cwd: cwd})
		n.processes.Register(testThread, "", p)
		if mode, _ := n.modesOf(testThread); mode != "auto" {
			t.Fatalf("effective configured policy was not read: %q", mode)
		}
		for range 2 {
			if err := c.deliver(context.Background(), "", "next turn", nil); err != nil {
				t.Fatal(err)
			}
		}
		assertNoPolicy("turn/start")
		if len(f.sent("turn/start")) != 2 {
			t.Fatal("later turns did not start")
		}
		if st, _ := n.state.get(testThread); st.AppMode != "" {
			t.Fatalf("effective policy became an explicit mode: %q", st.AppMode)
		}
		if got, err := os.ReadFile(rollout); err != nil || string(got) != string(history) {
			t.Fatal("history changed")
		}
	}
}

func TestCodexPersistedModeSurvivesRestartAndAppliesNextTurn(t *testing.T) {
	n := codexTestNode(t)
	withFakeHub(t, n)
	cwd := t.TempDir()
	rollout := filepath.Join(cwd, "history.jsonl")
	history := []byte("existing conversation history\n")
	if err := os.WriteFile(rollout, history, 0o600); err != nil {
		t.Fatal(err)
	}
	n.paths[testThread] = rollout
	const other = "11111111-2222-3333-4444-555555555555"
	initial := sessionState{Launcher: "cx_test", Cwd: cwd, AppMode: "default", IsMain: true, StartedAt: time.Now().UTC()}
	n.state.put(testThread, initial)
	n.state.put(other, sessionState{Launcher: "cx_test", Cwd: cwd, AppMode: "plan"})
	untouched, _ := n.state.get(other)
	p, c, f := newFakeCodex(t, n, cwd)
	assistantPermissionUpdates(t, f)
	f.results["thread/start"] = map[string]any{"thread": map[string]any{"id": testThread}, "approvalPolicy": "untrusted", "approvalsReviewer": "user", "sandbox": codexSandboxPolicy(proto.ModeDefault, "")}
	if err := c.start(t.Context(), "", cwd, false); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.turnID = "active-turn"
	c.mu.Unlock()
	n.processes.Register(testThread, "", p)
	var saved []byte
	n.state.persist = func(id string, st sessionState) {
		if id != testThread {
			t.Errorf("persisted another session: %s", id)
		}
		var err error
		saved, err = json.Marshal(st)
		if err != nil {
			t.Error(err)
		}
	}
	if err := n.setModes(context.Background(), testThread, proto.ModeBypass, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.deliver(context.Background(), "", "while active", nil); err != nil {
		t.Fatal(err)
	}
	if len(f.sent("turn/start")) != 0 || len(f.sent("turn/steer")) != 1 {
		t.Fatal("changing a mode restarted an active turn")
	}
	var restored sessionState
	if err := json.Unmarshal(saved, &restored); err != nil {
		t.Fatal(err)
	}
	want := initial
	want.AppMode = proto.ModeBypass
	want.AppModeExplicit = true
	if !reflect.DeepEqual(restored, want) {
		t.Fatalf("session identity changed: %+v", restored)
	}
	n.state = newState()
	n.state.merge(map[string]sessionState{testThread: restored, other: untouched})
	n.modes = map[string]sessionModes{}
	if mode, _ := n.currentModes(testThread, quickMeta{mode: "untrusted", sandbox: "workspace-write", modeAt: time.Now().Add(time.Hour)}); mode != proto.ModeBypass {
		t.Fatalf("old rollout overrode persisted mode: %s", mode)
	}
	c.mu.Lock()
	c.turnID = ""
	c.mu.Unlock()
	f.mu.Lock()
	f.results["thread/resume"] = map[string]any{"thread": map[string]any{"id": testThread, "path": rollout}, "approvalPolicy": "never", "approvalsReviewer": "user", "sandbox": codexSandboxPolicy(proto.ModeBypass, "")}
	f.mu.Unlock()
	if err := c.start(context.Background(), testThread, cwd, true); err != nil {
		t.Fatal(err)
	}
	var resumed struct{ ApprovalPolicy, ThreadID string }
	if err := json.Unmarshal(f.sent("thread/resume")[0].Params, &resumed); err != nil {
		t.Fatal(err)
	}
	if resumed.ApprovalPolicy != "never" || resumed.ThreadID != testThread || n.transcriptPath(testThread) != rollout {
		t.Fatalf("persisted resume changed identity or policy: %+v", resumed)
	}
	for _, mode := range []string{proto.ModeBypass, "default", "auto", "plan", "acceptEdits"} {
		if err := n.setModes(context.Background(), testThread, mode, ""); err != nil {
			t.Fatal(err)
		}
		if err := c.deliver(context.Background(), "", "next turn", nil); err != nil {
			t.Fatal(err)
		}
		sent := f.sent("turn/start")
		var turn struct{ ApprovalPolicy string }
		if err := json.Unmarshal(sent[len(sent)-1].Params, &turn); err != nil {
			t.Fatal(err)
		}
		approval, _ := codexPolicy(mode)
		if mode == proto.ModeDefault {
			approval = "on-request"
		} // Resume in full access has no workspace snapshot.
		if turn.ApprovalPolicy != approval {
			t.Fatalf("%s next turn used %s", mode, turn.ApprovalPolicy)
		}
	}
	if got, _ := n.state.get(other); !reflect.DeepEqual(got, untouched) {
		t.Fatalf("other session changed: %+v", got)
	}
	if got, err := os.ReadFile(rollout); err != nil || string(got) != string(history) {
		t.Fatalf("history changed: %q, %v", got, err)
	}
}

func TestCodexInheritedPolicyRefusalHasNoFallback(t *testing.T) {
	for _, method := range []string{"thread/start", "thread/resume", "turn/start"} {
		n := codexTestNode(t)
		withFakeHub(t, n)
		_, c, f := newFakeCodex(t, n, t.TempDir())
		c.p.id, c.threadID = testThread, testThread
		const refusal = "configured permissions are not allowed by managed requirements"
		f.mu.Lock()
		f.errors = map[string]string{method: refusal}
		f.mu.Unlock()
		var err error
		if method == "turn/start" {
			err = c.deliver(context.Background(), "", "policy check", nil)
		} else {
			err = c.start(context.Background(), testThread, c.p.cwd, method == "thread/resume")
		}
		if err == nil || !strings.Contains(err.Error(), refusal) || len(f.sent(method)) != 1 {
			t.Fatalf("%s did not propagate the inherited-policy refusal: %v", method, err)
		}
	}
}

func TestCodexFullAccessKeepsConnectorProxyRules(t *testing.T) {
	api := newFakeAPI(t)
	n, _ := gateNode(t, api.URL, proto.LarkRule{Method: "DELETE", Path: "/messages/*", Action: "deny"})
	n.modes = map[string]sessionModes{}
	n.noteModes(testThread, proto.ModeBypass, "")
	base, release, err := n.gates().open("ex", testThread)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if approval, _ := codexPolicy(proto.ModeBypass); approval != "never" {
		t.Fatal("full access is not native never")
	}
	// These requests go directly to the proxy, without a command approval callback.
	if code, _ := send(t, "GET", base+"/api/v1/me", ""); code != http.StatusOK {
		t.Fatalf("connector read: %d", code)
	}
	for _, request := range []struct{ method, path string }{
		{"POST", "/api/v1/conversations/F1/messages"},
		{"DELETE", "/api/v1/messages/M1"},
	} {
		if code, _ := send(t, request.method, base+request.path, `{"text":"hi"}`); code != http.StatusForbidden {
			t.Fatalf("unconfirmed connector write: %d", code)
		}
	}
	if seen := api.requests(); len(seen) != 1 || seen[0].Method != "GET" {
		t.Fatalf("connector received an unconfirmed write: %+v", seen)
	}
}

func TestCodexFullAccessManagedRefusalIsReturned(t *testing.T) {
	n := codexTestNode(t)
	withFakeHub(t, n)
	n.noteModes(testThread, proto.ModeBypass, "")
	_, c, f := newFakeCodex(t, n, t.TempDir())
	c.p.id, c.threadID = testThread, testThread
	const refusal = "approval policy never is not allowed by managed requirements"
	f.errors = map[string]string{}
	for _, method := range []string{"thread/start", "thread/resume", "turn/start"} {
		f.mu.Lock()
		f.errors[method] = refusal
		f.mu.Unlock()
		var err error
		if method == "turn/start" {
			err = c.deliver(context.Background(), "", "policy check", nil)
		} else {
			err = c.start(context.Background(), testThread, filepath.Clean(c.p.cwd), method == "thread/resume")
		}
		if err == nil || !strings.Contains(err.Error(), refusal) {
			t.Fatalf("%s did not return managed refusal: %v", method, err)
		}
		if len(f.sent(method)) != 1 {
			t.Fatalf("%s retried a refused policy", method)
		}
	}
}

func TestCodexAssistantValidateEffectiveTurn(t *testing.T) {
	n := codexTestNode(t)
	withFakeHub(t, n)
	p, c, f := newFakeCodex(t, n, t.TempDir())
	p.id, c.threadID = testThread, testThread
	p.model = modelExecution{Model: "selected", UseEffort: true, Effort: "low"}
	c.speedModel = "prior"
	c.models = map[string]codexModelEfforts{"selected": {levels: []string{"low", "high"}}, "prior": {levels: []string{"minimal"}}}
	n.state.put(testThread, sessionState{Launcher: "codex", Cwd: p.cwd, OriginKnown: true, AppMode: proto.ModeDefault})
	n.processes.Register(testThread, "", p)
	if err := n.setModes(t.Context(), testThread, proto.ModeBypass, "minimal"); err == nil {
		t.Fatal("accepted another model's effort")
	}
	if got := n.codexPermissionMode(testThread); got != proto.ModeDefault {
		t.Fatalf("invalid combination changed permissions: %s", got)
	}
	for i, mode := range []string{proto.ModeBypass, proto.ModeDefault} {
		if err := n.setModes(t.Context(), testThread, mode, "high"); err != nil {
			t.Fatal(err)
		}
		if err := c.deliver(t.Context(), "", "next", nil); err != nil {
			t.Fatal(err)
		}
		turns := f.sent("turn/start")
		if len(turns) != i+1 {
			t.Fatalf("turns: %d", len(turns))
		}
		var turn struct {
			ThreadID, ApprovalPolicy, Model, Effort string
			SandboxPolicy                           struct{ Type string }
		}
		if err := json.Unmarshal(turns[i].Params, &turn); err != nil {
			t.Fatal(err)
		}
		policy := codexPolicySpec(mode)
		if turn.ThreadID != testThread || turn.Model != "selected" || turn.Effort != "high" || turn.ApprovalPolicy != policy.approval || turn.SandboxPolicy.Type != policy.turnType {
			t.Fatalf("wrong effective turn: %+v", turn)
		}
	}
	p.mu.Lock()
	p.model.Model = "prior"
	p.mu.Unlock()
	if err := c.deliver(t.Context(), "", "invalid", nil); err == nil || len(f.sent("turn/start")) != 2 {
		t.Fatal("stale effort applied after model change")
	}
	n.state.update(testThread, func(st *sessionState) bool { st.DispatchReadonly = true; return true })
	if err := n.setModes(t.Context(), testThread, proto.ModeBypass, ""); err == nil {
		t.Fatal("read-only dispatch was elevated")
	}
}

func assistantPermissionUpdates(t *testing.T, f *fakeAppServer) {
	t.Helper()
	f.results["configRequirements/read"] = map[string]any{"requirements": nil}
	f.onCall = func(method string, raw json.RawMessage) (any, *codexError, bool) {
		if method != "thread/settings/update" {
			return nil, nil, false
		}
		var params map[string]any
		if err := json.Unmarshal(raw, &params); err != nil {
			t.Error(err)
		}
		if len(params) == 1 {
			return map[string]any{}, nil, true
		}
		params["approvalsReviewer"] = "user"
		if params["model"] == nil {
			params["model"] = "example"
		}
		if err := f.push(map[string]any{"method": "thread/settings/updated", "params": map[string]any{"threadId": testThread, "threadSettings": params}}); err != nil {
			t.Error(err)
		}
		return nil, nil, true
	}
}

func TestCodexAssistantPermissionWhileAwaitingApproval(t *testing.T) {
	n := codexTestNode(t)
	withFakeHub(t, n)
	p, c, f := newFakeCodex(t, n, t.TempDir())
	workspace := codexSandboxPolicy("auto", t.TempDir())
	workspace["excludeSlashTmp"], workspace["excludeTmpdirEnvVar"] = true, true
	f.results["thread/start"] = map[string]any{"thread": map[string]any{"id": testThread}, "model": "example", "approvalPolicy": "on-request", "approvalsReviewer": "user", "sandbox": workspace}
	f.results["thread/queue/add"] = map[string]any{"queuedSubmission": map[string]any{"id": "queued"}}
	assistantPermissionUpdates(t, f)
	if err := c.start(t.Context(), "", p.cwd, false); err != nil {
		t.Fatal(err)
	}
	n.state.put(testThread, sessionState{Launcher: "codex", Cwd: p.cwd, OriginKnown: true, AppMode: proto.ModeDefault})
	n.processes.Register(testThread, "", p)
	c.mu.Lock()
	c.turnID = "existing"
	c.asks["waiting"] = func() {}
	c.mu.Unlock()
	for _, mode := range []string{proto.ModeBypass, proto.ModeDefault} {
		if err := n.setModes(t.Context(), testThread, mode, "high"); err != nil {
			t.Fatal(err)
		}
		rows := n.assistantSessions()
		if len(rows) != 1 || rows[0].Capabilities == nil || !rows[0].Capabilities.PermissionModes.Has(mode) || rows[0].PermissionMode != mode {
			t.Fatalf("missing native assistant mode: %+v", rows)
		}
	}
	if err := c.deliver(t.Context(), "", "queued follow-up", nil); err != nil {
		t.Fatal(err)
	}
	queued := f.sent("thread/queue/add")
	var submission map[string]any
	if len(queued) != 1 || json.Unmarshal(queued[0].Params, &submission) != nil || submission["threadId"] != testThread || submission["approvalPolicy"] != nil || submission["sandboxPolicy"] != nil {
		t.Fatal("follow-up must use the same thread queue without overriding its settings")
	}
	if len(f.sent("thread/settings/update")) != 3 || len(f.sent("turn/start"))+len(f.sent("turn/steer"))+len(f.sent("turn/interrupt")) != 0 {
		t.Fatal("changes did not stay on the thread settings channel")
	}
	c.mu.Lock()
	if c.turnID != "existing" || len(c.asks) != 1 || c.permissions.current.mode() != proto.ModeDefault {
		t.Error("approval, turn, or restored policy lost")
	}
	delete(c.asks, "waiting")
	c.turnID = ""
	c.mu.Unlock()
	if err := c.deliver(t.Context(), "", "next", nil); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"thread/settings/update", "turn/start"} {
		calls := f.sent(method)
		var params struct {
			ApprovalPolicy, Effort string
			SandboxPolicy          json.RawMessage
		}
		if len(calls) == 0 || json.Unmarshal(calls[len(calls)-1].Params, &params) != nil {
			t.Fatal(method)
		}
		want, _ := json.Marshal(workspace)
		if params.ApprovalPolicy != "on-request" || params.Effort != "high" || string(params.SandboxPolicy) != string(want) {
			t.Fatalf("%s did not preserve workspace: %+v", method, params)
		}
	}
}

func TestCodexAssistantPermissionUnproven(t *testing.T) {
	for _, kind := range []string{"missing", "incomplete", "reviewer", "profile", "managed", "readOnly", "unsupported"} {
		t.Run(kind, func(t *testing.T) {
			n := codexTestNode(t)
			withFakeHub(t, n)
			p, c, f := newFakeCodex(t, n, t.TempDir())
			reply := map[string]any{"thread": map[string]any{"id": testThread}, "approvalPolicy": "on-request", "approvalsReviewer": "user", "sandbox": codexSandboxPolicy("auto", "")}
			f.results["configRequirements/read"] = map[string]any{"requirements": nil}
			switch kind {
			case "unsupported":
				f.errors = map[string]string{"thread/settings/update": "unsupported"}
			case "missing":
				delete(reply, "sandbox")
			case "incomplete":
				reply["sandbox"] = map[string]any{"type": "workspaceWrite"}
			case "reviewer":
				delete(reply, "approvalsReviewer")
			case "profile":
				reply["activePermissionProfile"] = map[string]any{"id": "custom"}
			case "managed":
				f.results["configRequirements/read"] = map[string]any{"requirements": map[string]any{}}
			case "readOnly":
				reply["sandbox"] = codexSandboxPolicy(proto.ModePlan, "")
			}
			f.results["thread/start"] = reply
			if err := c.start(t.Context(), "", p.cwd, false); err != nil {
				t.Fatal(err)
			}
			n.state.put(testThread, sessionState{Launcher: "codex", Cwd: p.cwd, OriginKnown: true})
			n.processes.Register(testThread, "", p)
			if err := n.setModes(t.Context(), testThread, proto.ModeBypass, ""); refusalCode(err) != proto.CodeModesUnsupported || n.codexPermissionMode(testThread) != "" {
				t.Fatalf("unproven permission: %v", err)
			}
			for _, call := range f.sent("thread/settings/update") {
				var params map[string]any
				if json.Unmarshal(call.Params, &params) != nil || len(params) != 1 || params["threadId"] != testThread {
					t.Fatal("modified an unsupported thread")
				}
			}
		})
	}
}
