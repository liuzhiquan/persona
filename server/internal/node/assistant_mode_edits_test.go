//go:build !node_shard || node_assistant

package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

func queueConversationEdit(t *testing.T, n *Node, id, mode, effort string) {
	t.Helper()
	_, changed, kind, err := n.setModelAndModes(t.Context(), id, "", mode, effort, false, nil)
	if err != nil || !changed || kind != "queued" {
		t.Fatalf("edit %s/%s: changed=%t applied=%q err=%v", mode, effort, changed, kind, err)
	}
}

func TestConversationModesRespectPendingApproval(t *testing.T) {
	f := cliTestBash(t)
	n := f.n
	id, err := n.assistantSend(t.Context(), "", t.TempDir(), "claude", "one", nil, proto.ModeDefault, "medium", cliExec())
	if err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	controlTranscript(t, f, id)
	p := f.proc(id)
	n.agyIdleMu.Lock()
	n.pendingIxSessions = map[string]bool{id: true}
	n.agyIdleMu.Unlock()
	before := f.file("stdin.jsonl")
	queueConversationEdit(t, n, id, proto.ModeBypass, "")
	queueConversationEdit(t, n, id, "", "high")
	queueConversationEdit(t, n, id, proto.ModePlan, "")
	row := f.session(t, id)
	target, failed := row.PendingPermission()
	if target != proto.ModePlan || failed || row.PendingEffort == nil || *row.PendingEffort != "high" || row.PermissionMode != proto.ModeDefault || row.Effort != "medium" || f.file("stdin.jsonl") != before {
		t.Fatalf("changed an active approval: %s %v %v %s %s", target, failed, row.PendingEffort, row.PermissionMode, row.Effort)
	}
	checkControlState(t, f, id, proto.ModeDefault, "medium")
	n.agyIdleMu.Lock()
	delete(n.pendingIxSessions, id)
	n.agyIdleMu.Unlock()
	if _, err := n.assistantSend(t.Context(), id, "", "claude", "two", nil, "", ""); err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	checkControlState(t, f, id, proto.ModePlan, "high")
	got := strings.TrimPrefix(f.file("stdin.jsonl"), before)
	if f.proc(id) != p || !strings.Contains(got, `"mode":"plan"`) || !strings.Contains(got, `"effortLevel":"high"`) || strings.Contains(got, proto.ModeBypass) {
		t.Fatalf("controls: %s", got)
	}
}

func TestConversationModesCodexActiveTurn(t *testing.T) {
	n := codexTestNode(t)
	withFakeHub(t, n)
	p, c, f := newFakeCodex(t, n, t.TempDir())
	p.id, c.threadID, c.turnID = testThread, testThread, "active"
	c.asks["waiting"] = func() { t.Error("answered approval") }
	p.model = modelExecution{Model: "selected", UseEffort: true, Effort: "low"}
	c.models = map[string]codexModelEfforts{"selected": {levels: []string{"low", "high"}}}
	n.state.put(testThread, sessionState{Launcher: "codex", Cwd: p.cwd, OriginKnown: true, AppMode: proto.ModeDefault})
	n.processes.Register(testThread, "", p)
	queueConversationEdit(t, n, testThread, proto.ModeBypass, "")
	queueConversationEdit(t, n, testThread, "", "high")
	if got := n.codexPermissionMode(testThread); got != proto.ModeDefault || len(f.sent("thread/settings/update")) != 0 {
		t.Fatalf("active policy changed: %s", got)
	}
	c.mu.Lock()
	if len(c.asks) != 1 || c.turnID != "active" {
		t.Error("lost active turn or approval")
	}
	delete(c.asks, "waiting")
	c.turnID = ""
	c.mu.Unlock()
	n.settleConversationEdit(p)
	if err := c.deliver(t.Context(), "", "next", nil); err != nil {
		t.Fatal(err)
	}
	turns := f.sent("turn/start")
	var turn struct {
		ThreadID, ApprovalPolicy, Model, Effort string
		SandboxPolicy                           struct{ Type string }
	}
	if len(turns) != 1 || json.Unmarshal(turns[0].Params, &turn) != nil || turn.ThreadID != testThread || turn.ApprovalPolicy != "never" || turn.SandboxPolicy.Type != "dangerFullAccess" || turn.Model != "selected" || turn.Effort != "high" {
		t.Fatalf("turn: %+v", turn)
	}
}

func TestConversationEffortProcessEnvironment(t *testing.T) {
	t.Setenv(assistantEffortEnv, "low")
	f := cliTestHome(t, func(t *testing.T, script string) {
		fakeClaudeHomeBash(t, strings.Replace(script, fakeCLIAuthStatus, fakeCLIAuthStatus+`printf '%s' "${CLAUDE_CODE_EFFORT_LEVEL-unset}" > "$CLI_FAKE_DIR/effort-env"
`, 1))
	})
	id, err := f.n.assistantSend(t.Context(), "", t.TempDir(), "claude", "first", nil, proto.ModeDefault, "high", cliExec())
	if err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	if f.file("effort-env") != "unset" || os.Getenv(assistantEffortEnv) != "low" || !strings.Contains(f.file("stdin.jsonl"), `"effortLevel":"high"`) {
		t.Fatalf("child effort env=%q controls=%s", f.file("effort-env"), f.file("stdin.jsonl"))
	}
	cwd := t.TempDir()
	if err := os.Mkdir(filepath.Join(cwd, ".claude"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".claude", "settings.json"), []byte(`{"env":{"CLAUDE_CODE_EFFORT_LEVEL":"medium"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.n.assistantSend(t.Context(), "", cwd, "claude", "invalid", nil, proto.ModeDefault, "high", cliExec()); err == nil {
		t.Fatal("ignored fixed project effort")
	}
}

func TestConversationModeResumeAndRestore(t *testing.T) {
	f, id, p := liveSwitchStart(t)
	n := f.n
	controlTranscript(t, f, id)
	p.mu.Lock()
	p.busy = true
	p.mu.Unlock()
	queueConversationEdit(t, n, id, proto.ModeBypass, "")
	if !p.alive() {
		t.Fatal("stopped an active process")
	}
	p.mu.Lock()
	p.busy = false
	p.mu.Unlock()
	if _, err := n.assistantSend(t.Context(), id, p.cwd, "claude", "next", nil, "", ""); err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	argv := f.file("cli-argv")
	if !strings.Contains(argv, "--resume "+id) || !strings.Contains(argv, "--permission-mode bypassPermissions") || f.proc(id) == p {
		t.Fatalf("missing resume flags: %s", argv)
	}
	_, _, applied, err := n.setModelAndModes(t.Context(), id, "", proto.ModeDefault, "", false, nil)
	if err != nil || applied != "now" || !strings.Contains(f.file("stdin.jsonl"), `"mode":"default"`) {
		t.Fatalf("restore: %s %v", applied, err)
	}
	st, _ := n.state.get(id)
	if !st.AppModeExplicit || st.AppMode != proto.ModeDefault {
		t.Fatalf("restore lost explicit source: %s", st.AppMode)
	}
}

func TestConversationModeRefusedAtSettle(t *testing.T) {
	f, id, p := liveSwitchStart(t)
	n := f.n
	controlFile(t, f, "control-mode-error.json", `"Permission mode is disabled by policy"`)
	p.mu.Lock()
	p.busy = true
	p.mu.Unlock()
	queueConversationEdit(t, n, id, proto.ModePlan, "")
	p.mu.Lock()
	p.busy = false
	p.mu.Unlock()
	cliWait(t, "deferred refusal", func() bool { _, _, failed := n.assistantExec().PendingModes(id); return failed })
	row := f.session(t, id)
	mode, failed := row.PendingPermission()
	if mode != proto.ModePlan || !failed || row.PermissionMode != proto.ModeDefault {
		t.Fatalf("refused edit: %q %t actual=%q", mode, failed, row.PermissionMode)
	}
}

func TestConversationFollowUpDoesNotChangeActiveExecution(t *testing.T) {
	f, id, p := liveSwitchStart(t)
	n := f.n
	n.agyIdleMu.Lock()
	n.pendingIxSessions = map[string]bool{id: true}
	n.agyIdleMu.Unlock()
	next := modelExecution{Model: "m2", Effort: "high", UseEffort: true, Fingerprint: "fp-m2", ProcFingerprint: "proc"}
	if _, err := n.assistantSend(t.Context(), id, p.cwd, "claude", "queued", nil, proto.ModeBypass, "high", next); err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	stdin := f.file("stdin.jsonl")
	st, _ := n.state.get(id)
	if f.proc(id) != p || strings.Contains(stdin, `"subtype":"set_model"`) || strings.Contains(stdin, `"effortLevel":"high"`) || st.AppMode == proto.ModeBypass || st.AppEffort == "high" || st.Model != "m1" {
		t.Fatalf("active state changed: %s %s %s %s", st.Model, st.AppMode, st.AppEffort, stdin)
	}
	n.agyIdleMu.Lock()
	delete(n.pendingIxSessions, id)
	n.agyIdleMu.Unlock()
	if _, err := n.assistantSend(t.Context(), id, p.cwd, "claude", "next", nil, "", "high", next); err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	stdin = f.file("stdin.jsonl")
	if f.proc(id) != p || !strings.Contains(stdin, `"model":"m2"`) || !strings.Contains(stdin, `"effortLevel":"high"`) {
		t.Fatalf("next turn: %s", stdin)
	}
}
