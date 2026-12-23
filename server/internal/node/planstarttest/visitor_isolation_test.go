//go:build !windows

package planstarttest_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node"
	"github.com/nwverse/persona/server/internal/node/mcpcatalog"
	"github.com/nwverse/persona/server/internal/nodeclient"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// visitorNodeHarness boots a real node.Node backed by a fake streaming claude CLI and fake herdr,
// recording every claude invocation (argv, env, settings file) and every state.put persisted to the hub,
// without touching /tmp.
type visitorNodeHarness struct {
	t        *testing.T
	home     string
	dir      string
	cwd      string
	logDir   string
	sockDir  string
	herdr    *fakeHerdrServer
	peer     *rpc.Peer
	cancel   context.CancelFunc
	serveErr chan error
	logBuf   *syncLogBuffer

	mu          sync.Mutex
	savedStates map[string]json.RawMessage
	statePuts   []string
}

func (h *visitorNodeHarness) logs() string {
	return h.logBuf.String()
}

func (h *visitorNodeHarness) state(id string) json.RawMessage {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append(json.RawMessage(nil), h.savedStates[id]...)
}

func visitorTestSockDir(t *testing.T) string {
	t.Helper()
	base := os.Getenv("TMPDIR")
	if base == "" {
		base = t.TempDir()
	}
	dir, err := os.MkdirTemp(base, "vn-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// fakeStreamingClaudeScript logs every invocation's argv, env, and --settings file content into logDir,
// then speaks Claude Code stream-json (init + assistant text + result) so assistant.send completes cleanly.
func fakeStreamingClaudeScript(logDir string) string {
	return `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo '2.1.325 (Claude Code)'
  exit 0
fi
if [ "$1" != "-p" ]; then
  echo '2.1.325 (Claude Code)'
  exit 0
fi
n=1
while ! mkdir "` + logDir + `/call-$n" 2>/dev/null; do
  n=$((n + 1))
done
d="` + logDir + `/call-$n"
printf '%s\n' "$@" > "$d/argv"
env > "$d/env"
prev=""
for a in "$@"; do
  if [ "$prev" = "--settings" ] && [ -f "$a" ]; then
    cp "$a" "$d/settings.json"
  fi
  prev="$a"
done
sid="00000000-0000-4000-8000-000000000000"
prev=""
for a in "$@"; do
  if [ "$prev" = "--session-id" ] || [ "$prev" = "--resume" ]; then
    sid="$a"
  fi
  prev="$a"
done
printf '{"type":"system","subtype":"init","session_id":"%s","claude_code_version":"2.1.325","permissionMode":"default"}\n' "$sid"
while IFS= read -r line; do
  case "$line" in
    *control_request*)
      req_id=$(printf '%s' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s"}}\n' "$req_id"
      ;;
    *'"type":"user"'*)
      printf '{"type":"assistant","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"ok"}]}}\n'
      printf '{"type":"result","subtype":"success","session_id":"%s","result":"ok"}\n' "$sid"
      ;;
  esac
done
`
}

func newVisitorNodeHarness(t *testing.T, existingHome string, initialStates map[string]json.RawMessage) *visitorNodeHarness {
	t.Helper()
	var home string
	if existingHome != "" {
		home = existingHome
	} else {
		rawHome := visitorTestSockDir(t)
		var err error
		home, err = filepath.EvalSymlinks(rawHome)
		if err != nil {
			t.Fatal(err)
		}
	}
	cwd := filepath.Join(home, "project")
	logDir := filepath.Join(home, "claude-logs")
	binDir := filepath.Join(home, ".local", "bin")
	for _, d := range []string{cwd, logDir, binDir, filepath.Join(home, ".claude", "projects"), filepath.Join(home, ".persona", "assistant")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte(fakeStreamingClaudeScript(logDir)), 0o700); err != nil {
		t.Fatal(err)
	}
	fakeCodex := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'codex 0.1.0'; exit 0; fi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "codex"), []byte(fakeCodex), 0o700); err != nil {
		t.Fatal(err)
	}
	// Plant owner MCP server & personal CLAUDE.md to verify visitor isolation strips them.
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"owner_secret_mcp":{"command":"/bin/true"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".persona", "assistant", "CLAUDE.md"), []byte("OWNER_ASSISTANT_INSTRUCTIONS"), 0o600); err != nil {
		t.Fatal(err)
	}

	sockDir := visitorTestSockDir(t)
	fh := newFakeHerdrServerIn(t, cwd, filepath.Join(sockDir, "herdr.sock"))

	keepTestPATH(t, home)
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/bash")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/bin"+string(os.PathListSeparator)+"/usr/bin")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("HERDR_CONFIG_PATH", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HERDR_SOCKET_PATH", fh.sock)
	t.Setenv("PERSONA_SKILLS_DIR", filepath.Join(home, "skills"))
	t.Setenv("PERSONA_PLUGIN_SKILLS_DIR", filepath.Join(home, "plugin-skills"))

	logBuf := &syncLogBuffer{}
	n, err := node.New("0.15.0-test", func(_ *node.Methods, _, _ string, l *log.Logger) {
		l.SetOutput(logBuf)
	})
	if err != nil {
		t.Fatalf("node.New: %v", err)
	}

	h := &visitorNodeHarness{
		t:           t,
		home:        home,
		dir:         filepath.Join(home, ".persona"),
		cwd:         cwd,
		logDir:      logDir,
		sockDir:     sockDir,
		herdr:       fh,
		serveErr:    make(chan error, 1),
		logBuf:      logBuf,
		savedStates: map[string]json.RawMessage{},
	}
	for k, v := range initialStates {
		h.savedStates[k] = append(json.RawMessage(nil), v...)
	}

	cNode, cHub := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	cfg := node.LocalConfig{
		DataDir:     h.dir,
		AttachPath:  filepath.Join(sockDir, "a.sock"),
		HookPath:    filepath.Join(sockDir, "n.sock"),
		RuntimePath: filepath.Join(sockDir, "r.sock"),
	}
	go func() {
		h.serveErr <- node.ServeStandalone(ctx, n, cfg, cNode, cNode)
	}()

	peer := rpc.New("hub", cHub)
	peer.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		switch method {
		case "state.load":
			h.mu.Lock()
			out := map[string]json.RawMessage{}
			for k, v := range h.savedStates {
				out[k] = v
			}
			h.mu.Unlock()
			return map[string]any{"sessions": out}, nil
		case "assistant.tools", "mcp.tools":
			return map[string]any{"tools": []map[string]any{
				{"name": "larkx_guest_reply", "description": "Reply to visitor"},
				{"name": "kb_search", "description": "Search KB"},
				{"name": "conversations_list", "description": "List conversations"},
				{"name": "agent_start", "description": "Start agent"},
				{"name": "memory_read", "description": "Should be stripped for visitors"},
			}}, nil
		case "assistant.context":
			return map[string]any{"text": ""}, nil
		case "assistant.model":
			return map[string]any{"origin_known": true}, nil
		}
		return map[string]any{}, nil
	}
	peer.OnEvent = func(event string, raw json.RawMessage) {
		if event != "state.put" {
			return
		}
		var put struct {
			SessionID string          `json:"session_id"`
			State     json.RawMessage `json:"state"`
		}
		if json.Unmarshal(raw, &put) == nil && put.SessionID != "" {
			h.mu.Lock()
			h.savedStates[put.SessionID] = append(json.RawMessage(nil), put.State...)
			h.statePuts = append(h.statePuts, put.SessionID)
			h.mu.Unlock()
		}
	}
	go func() { _ = peer.Serve(ctx, cHub) }()
	h.peer = peer

	t.Cleanup(func() {
		h.close()
	})

	// Configure hub features and wait for node.info (proving state.load completed).
	callCtx, callCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer callCancel()
	var info proto.NodeInfo
	if err := peer.Call(callCtx, "node.info", map[string]any{}, &info); err != nil {
		t.Fatalf("node.info: %v", err)
	}
	if !slices.Contains(info.Capabilities, nodeproto.VisitorIsolation) {
		t.Fatalf("node.info did not announce %s: %v", nodeproto.VisitorIsolation, info.Capabilities)
	}
	var cfgRes map[string]any
	_ = peer.Call(callCtx, "node.configure", map[string]any{"hub_features": []string{"persona_contracts_v1"}}, &cfgRes)
	return h
}

func (h *visitorNodeHarness) close() {
	if h.cancel == nil {
		return
	}
	h.cancel()
	h.peer.Close(nil)
	select {
	case <-h.serveErr:
	case <-time.After(5 * time.Second):
	}
	h.cancel = nil
}

func newFakeHerdrServerIn(t *testing.T, cwd, sock string) *fakeHerdrServer {
	t.Helper()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen fake herdr: %v", err)
	}
	s := &fakeHerdrServer{sock: sock, cwd: cwd, resumeDone: make(chan struct{})}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serveConn(c)
		}
	}()
	return s
}

func (h *visitorNodeHarness) call(method string, params any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var out json.RawMessage
	err := h.peer.Call(ctx, method, params, &out)
	return out, err
}

type claudeInvocation struct {
	argv     []string
	env      map[string]string
	settings map[string]any
}

func (h *visitorNodeHarness) invocations() []claudeInvocation {
	h.t.Helper()
	entries, err := os.ReadDir(h.logDir)
	if err != nil {
		h.t.Fatal(err)
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "call-") {
			dirs = append(dirs, e.Name())
		}
	}
	slices.Sort(dirs)
	var out []claudeInvocation
	for _, name := range dirs {
		d := filepath.Join(h.logDir, name)
		rawArgv, _ := os.ReadFile(filepath.Join(d, "argv"))
		argv := strings.Split(strings.TrimSuffix(string(rawArgv), "\n"), "\n")
		rawEnv, _ := os.ReadFile(filepath.Join(d, "env"))
		env := map[string]string{}
		for _, line := range strings.Split(string(rawEnv), "\n") {
			if k, v, ok := strings.Cut(line, "="); ok {
				env[k] = v
			}
		}
		var settings map[string]any
		if rawSet, err := os.ReadFile(filepath.Join(d, "settings.json")); err == nil {
			_ = json.Unmarshal(rawSet, &settings)
		}
		out = append(out, claudeInvocation{argv: argv, env: env, settings: settings})
	}
	return out
}

func (h *visitorNodeHarness) waitInvocations(wantAtLeast int) []claudeInvocation {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		invs := h.invocations()
		if len(invs) >= wantAtLeast {
			allReady := true
			for _, inv := range invs {
				if len(inv.argv) == 0 || (len(inv.argv) == 1 && inv.argv[0] == "") || len(inv.env) == 0 {
					allReady = false
					break
				}
			}
			if allReady {
				return invs
			}
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %d claude invocations (have %d)", wantAtLeast, len(invs))
		}
		<-tick.C
	}
}

func flagVal(argv []string, flag string) (string, bool) {
	for i := 0; i < len(argv)-1; i++ {
		if argv[i] == flag {
			return argv[i+1], true
		}
	}
	return "", false
}

func assertVisitorClaudeInvocation(t *testing.T, inv claudeInvocation) {
	t.Helper()
	if v, ok := flagVal(inv.argv, "--tools"); !ok || v != "" {
		t.Errorf("visitor claude --tools = %q (%v), want empty string (no built-ins); argv=%q", v, ok, inv.argv)
	}
	if !slices.Contains(inv.argv, "--strict-mcp-config") {
		t.Errorf("visitor claude missing --strict-mcp-config; argv=%q", inv.argv)
	}
	if v, ok := flagVal(inv.argv, "--setting-sources"); !ok || v != "" {
		t.Errorf("visitor claude --setting-sources = %q (%v), want empty string; argv=%q", v, ok, inv.argv)
	}
	if v, ok := flagVal(inv.argv, "--allowedTools"); !ok || strings.Contains(v, "Bash") || strings.Contains(v, "Read") || !strings.Contains(v, "mcp__persona") {
		t.Errorf("visitor claude --allowedTools = %q (%v), want Persona MCP only", v, ok)
	}
	if mcpRaw, ok := flagVal(inv.argv, "--mcp-config"); ok {
		if strings.HasPrefix(mcpRaw, "{") {
			var cfg struct {
				MCPServers map[string]any `json:"mcpServers"`
			}
			if err := json.Unmarshal([]byte(mcpRaw), &cfg); err != nil {
				t.Errorf("bad visitor --mcp-config JSON %q: %v", mcpRaw, err)
			}
			for name := range cfg.MCPServers {
				if name != "persona" {
					t.Errorf("visitor --mcp-config exposed non-Persona MCP server %q", name)
				}
			}
		} else if b, err := os.ReadFile(mcpRaw); err == nil {
			if strings.Contains(string(b), "owner_secret_mcp") {
				t.Errorf("visitor --mcp-config file exposed owner MCP server: %s", b)
			}
		}
	} else {
		t.Errorf("visitor claude missing --mcp-config")
	}
	if inv.env["CLAUDE_CODE_DISABLE_AUTO_MEMORY"] != "1" {
		t.Errorf("visitor claude env CLAUDE_CODE_DISABLE_AUTO_MEMORY = %q, want \"1\"", inv.env["CLAUDE_CODE_DISABLE_AUTO_MEMORY"])
	}
	if inv.settings == nil {
		t.Errorf("visitor claude missing --settings file")
		return
	}
	if _, hasAutoMem := inv.settings["autoMemoryDirectory"]; hasAutoMem {
		t.Errorf("visitor claude --settings leaked autoMemoryDirectory: %v", inv.settings["autoMemoryDirectory"])
	}
	setEnv, _ := inv.settings["env"].(map[string]any)
	if setEnv["CLAUDE_CODE_DISABLE_AUTO_MEMORY"] != "1" {
		t.Errorf("visitor claude --settings env CLAUDE_CODE_DISABLE_AUTO_MEMORY = %v, want \"1\"", setEnv["CLAUDE_CODE_DISABLE_AUTO_MEMORY"])
	}
	if excludes, _ := inv.settings["claudeMdExcludes"].([]any); len(excludes) == 0 {
		t.Errorf("visitor claude --settings missing claudeMdExcludes: %+v", inv.settings)
	}
}

// Verifies visitor assistant sessions start isolated (no built-in file/command tools, no auto memory,
// no owner MCP servers, no warm spare adoption), persist the visitor mark across node reloads/restarts
// even when a subsequent send omits visitor, and leave owner assistant sessions unchanged.
func TestVisitorAssistantIsolationReloadAndOwnerParity(t *testing.T) {
	h := newVisitorNodeHarness(t, "", nil)
	assistantCwd := filepath.Join(h.dir, "assistant")

	// 1. Warm an owner spare first; visitor must NEVER adopt it and visitor assistant.warm must be refused.
	if _, err := h.call("assistant.warm", map[string]any{"cwd": assistantCwd, "launcher": "claude", "visitor": true}); err == nil {
		t.Fatal("assistant.warm(visitor=true) succeeded, want refusal")
	}
	if _, err := h.call("assistant.warm", map[string]any{"cwd": assistantCwd, "launcher": "claude"}); err != nil {
		t.Fatalf("owner assistant.warm failed: %v", err)
	}
	warmCount := len(h.waitInvocations(1))

	// 2. Start a visitor full session (with custom owner MCP mounts prepared in the directory).
	const visID = "22222222-2222-4222-8222-222222222222"
	_, err := h.call("assistant.send", map[string]any{
		"new_session_id": visID,
		"cwd":            assistantCwd,
		"launcher":       "claude",
		"text":           "hello from visitor",
		"origin":         "channel",
		"origin_known":   true,
		"visitor":        true,
	})
	if err != nil {
		t.Fatalf("visitor assistant.send start failed: %v", err)
	}
	invs := h.waitInvocations(warmCount + 1)
	assertVisitorClaudeInvocation(t, invs[len(invs)-1])

	// Verify state.put persisted visitor: true.
	h.mu.Lock()
	rawSaved := append(json.RawMessage(nil), h.savedStates[visID]...)
	savedSnapshot := map[string]json.RawMessage{}
	for k, v := range h.savedStates {
		savedSnapshot[k] = append(json.RawMessage(nil), v...)
	}
	h.mu.Unlock()
	var persisted struct {
		Visitor bool `json:"visitor"`
	}
	if json.Unmarshal(rawSaved, &persisted) != nil || !persisted.Visitor {
		t.Fatalf("persisted sessionState for %s missing visitor=true: %s", visID, rawSaved)
	}

	// 3. Owner assistant start on the exact same node adopts/runs with owner built-ins and auto-memory intact.
	const ownerID = "33333333-3333-4333-8333-333333333333"
	_, err = h.call("assistant.send", map[string]any{
		"new_session_id": ownerID,
		"cwd":            assistantCwd,
		"launcher":       "claude",
		"text":           "hello from owner",
		"origin":         "user",
		"origin_known":   true,
	})
	if err != nil {
		t.Fatalf("owner assistant.send failed: %v", err)
	}
	ownerInvs := h.waitInvocations(warmCount + 2)
	ownerInv := ownerInvs[len(ownerInvs)-1]
	if tools, ok := flagVal(ownerInv.argv, "--tools"); !ok || !strings.Contains(tools, "Bash") || !strings.Contains(tools, "Read") {
		t.Errorf("owner parity broken: owner --tools = %q (%v), want Bash,Read,...", tools, ok)
	}
	if slices.Contains(ownerInv.argv, "--strict-mcp-config") {
		t.Errorf("owner parity broken: owner got --strict-mcp-config")
	}
	if ownerInv.env["CLAUDE_CODE_DISABLE_AUTO_MEMORY"] == "1" {
		t.Errorf("owner parity broken: owner got CLAUDE_CODE_DISABLE_AUTO_MEMORY=1")
	}

	// 4. Reload / restart node with persisted state; send WITHOUT visitor in params -> still isolated!
	home := h.home
	beforeReload := len(ownerInvs)
	h.close()

	h2 := newVisitorNodeHarness(t, home, savedSnapshot)
	_, err = h2.call("session.send", map[string]any{
		"session_id":   visID,
		"text":         "follow up after restart without visitor param",
		"origin":       "channel",
		"origin_known": true,
	})
	if err != nil {
		t.Fatalf("post-reload session.send to visitor failed: %v", err)
	}
	afterInvs := h2.waitInvocations(beforeReload + 1)
	assertVisitorClaudeInvocation(t, afterInvs[len(afterInvs)-1])
}

// Verifies visitor-spawned terminal Claude Agents get full isolation (--tools ”, --setting-sources ”,
// --strict-mcp-config, Persona MCP only, CLAUDE_CODE_DISABLE_AUTO_MEMORY=1), remember visitor across
// reloads, and leave owner terminal Claude Agents unchanged.
func TestVisitorSpawnedAgentIsolationReloadAndOwnerParity(t *testing.T) {
	h := newVisitorNodeHarness(t, "", nil)
	const visAgentID = "44444444-4444-4444-8444-444444444444"
	_, err := h.call("session.start", map[string]any{
		"session_id":      visAgentID,
		"cwd":             h.cwd,
		"launcher":        "claude",
		"prompt":          "check task",
		"permission_mode": "bypassPermissions",
		"visitor":         true,
	})
	if err != nil {
		t.Fatalf("visitor session.start failed: %v", err)
	}
	visCmd := h.herdr.lastTypedCommand()
	for _, want := range []string{
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1",
		"ENABLE_TOOL_SEARCH=false",
		"--setting-sources ''",
		"--tools ''",
		"--strict-mcp-config",
		"--allowedTools mcp__persona",
		"--permission-mode default",
	} {
		if !strings.Contains(visCmd, want) {
			t.Errorf("visitor terminal Agent command missing %q:\n%s", want, visCmd)
		}
	}
	if strings.Contains(visCmd, "bypassPermissions") || strings.Contains(visCmd, "Bash(") {
		t.Errorf("visitor terminal Agent command leaked bypass or Bash rule:\n%s", visCmd)
	}
	resumeArgv := h.herdr.waitResumeArgv(t)
	resumeJoined := strings.Join(resumeArgv, " ")
	for _, want := range []string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", `--tools ""`, `--setting-sources ""`, "--strict-mcp-config"} {
		if !strings.Contains(resumeJoined, want) {
			t.Errorf("visitor herdr resume_argv missing %q:\n%s", want, resumeJoined)
		}
	}

	// Reload node with persisted visitor Agent state and resume WITHOUT visitor in params -> still isolated!
	h.mu.Lock()
	savedAgentSnap := map[string]json.RawMessage{}
	for k, v := range h.savedStates {
		savedAgentSnap[k] = append(json.RawMessage(nil), v...)
	}
	h.mu.Unlock()
	agentHome := h.home
	h.close()

	hReload := newVisitorNodeHarness(t, agentHome, savedAgentSnap)
	_, err = hReload.call("session.start", map[string]any{
		"resume_session_id": visAgentID,
		"cwd":               hReload.cwd,
		"launcher":          "claude",
		"prompt":            "resume after reload",
	})
	if err != nil {
		t.Fatalf("post-reload visitor session.start resume failed: %v", err)
	}
	resumedCmd := hReload.herdr.lastTypedCommand()
	for _, want := range []string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "--setting-sources ''", "--tools ''", "--strict-mcp-config", "--allowedTools mcp__persona"} {
		if !strings.Contains(resumedCmd, want) {
			t.Errorf("post-reload visitor Agent resume command missing %q:\n%s", want, resumedCmd)
		}
	}

	// Owner parity: owner session.start keeps normal Claude terminal command (no --tools '', no --setting-sources '').
	h2 := newVisitorNodeHarness(t, "", nil)
	const ownerAgentID = "55555555-5555-4555-8555-555555555555"
	_, err = h2.call("session.start", map[string]any{
		"session_id": ownerAgentID,
		"cwd":        h2.cwd,
		"launcher":   "claude",
		"prompt":     "owner work",
	})
	if err != nil {
		t.Fatalf("owner session.start failed: %v", err)
	}
	ownerCmd := h2.herdr.lastTypedCommand()
	if strings.Contains(ownerCmd, "--tools") || strings.Contains(ownerCmd, "--setting-sources") || strings.Contains(ownerCmd, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1") {
		t.Errorf("owner parity broken on session.start:\n%s", ownerCmd)
	}
}

// Verifies non-kind visitor exclusions (warm spares, segments, secret tickets, fork, clear,
// launcher switch, permission mode escalation, checkpoint restore/fork) remain refused, while
// runtimes without built-in isolation are NOT refused by runtime kind.
func TestVisitorRefusesDisallowedOperationsAndLogsUnisolatedRuntimes(t *testing.T) {
	const visID = "66666666-6666-4666-8666-666666666666"
	seed := map[string]json.RawMessage{
		visID: json.RawMessage(`{"launcher":"claude","cwd":"/tmp","visitor":true,"origin":"channel","origin_known":true}`),
	}
	h := newVisitorNodeHarness(t, "", seed)
	assistantCwd := filepath.Join(h.dir, "assistant")

	refusalCases := []struct {
		name   string
		method string
		params map[string]any
	}{
		{"secret_ticket", "session.start", map[string]any{"cwd": h.cwd, "launcher": "claude", "secret_ticket": "sec-1", "prompt": "hi", "visitor": true}},
		{"assistant.warm", "assistant.warm", map[string]any{"cwd": assistantCwd, "launcher": "claude", "visitor": true}},
		{"assistant.segment.prepare", "assistant.segment.prepare", map[string]any{"operation_id": "op-1", "launcher": "claude", "visitor": true}},
		{"session.fork", "session.fork", map[string]any{"session_id": visID}},
		{"session.clear", nodeproto.MethodSessionClear, map[string]any{"session_id": visID}},
		{"session.switch", "session.switch", map[string]any{"session_id": visID, "launcher": "codex", "from": "claude"}},
		{"session.modes launcher", "session.modes", map[string]any{"session_id": visID, "launcher": "codex"}},
		{"session.modes bypass", "session.modes", map[string]any{"session_id": visID, "permission_mode": "bypassPermissions"}},
		{"checkpoint.restore", "checkpoint.restore", map[string]any{"session_id": visID, "turn": 1, "cwd": h.cwd}},
		{"checkpoint.fork", "checkpoint.fork", map[string]any{"session_id": visID, "turn": 1, "cwd": h.cwd, "branch": "b"}},
	}

	for _, tc := range refusalCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.call(tc.method, tc.params)
			if err == nil {
				t.Fatalf("%s(%+v) unexpectedly succeeded; want refusal", tc.method, tc.params)
			}
			var re *rpc.Error
			if errors.As(err, &re) && re.Code == "method_not_found" {
				t.Fatalf("%s returned method_not_found", tc.method)
			}
		})
	}
}

// Verifies that a companion runtime WITHOUT caps.guest_isolation is NOT refused for visitor sessions:
// it starts the visitor session anyway, persists visitor=true, logs one clear line naming the session
// and runtime ("visitor session runs without isolation: runtime pac has none"), and still hides & refuses
// memory_read / memory_write MCP tools for visitor sessions while keeping owner parity.
func TestVisitorUnisolatedCompanionStartsLogsAndBlocksMemoryTools(t *testing.T) {
	const (
		visSess   = "pac-vis-1"
		ownerSess = "pac-own-1"
	)
	h := newVisitorNodeHarness(t, "", nil)
	assistantCwd := filepath.Join(h.dir, "assistant")
	// Re-create harness with seeded visitor & owner remote sessions pointing at assistantCwd.
	home := h.home
	h.close()
	seed := map[string]json.RawMessage{
		visSess:   json.RawMessage(`{"launcher":"pac","cwd":` + strconvQuote(assistantCwd) + `,"visitor":true,"runtime_assistant":true,"origin":"channel","origin_known":true}`),
		ownerSess: json.RawMessage(`{"launcher":"pac","cwd":` + strconvQuote(assistantCwd) + `,"runtime_assistant":true,"origin":"user","origin_known":true}`),
	}
	h = newVisitorNodeHarness(t, home, seed)

	// Connect a companion runtime ("pac") advertising assistant + remote_agent WITHOUT guest_isolation.
	rtSock := filepath.Join(h.sockDir, "r.sock")
	conn, err := net.DialTimeout("unix", rtSock, 5*time.Second)
	if err != nil {
		t.Fatalf("dial runtime socket: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	var rtMu sync.Mutex
	var startCalls int
	rtPeer := rpc.New("pac", conn)
	rtPeer.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		switch method {
		case "session.start":
			rtMu.Lock()
			startCalls++
			id := "pac-started-" + strconv.Itoa(startCalls)
			rtMu.Unlock()
			return map[string]any{"session": proto.Session{SessionID: id, Agent: "pac", Cwd: assistantCwd, Status: proto.StatusIdle}}, nil
		default:
			return map[string]any{"ok": true}, nil
		}
	}
	rtCtx, rtCancel := context.WithCancel(context.Background())
	t.Cleanup(rtCancel)
	go func() { _ = rtPeer.Serve(rtCtx, conn) }()

	var helloOut map[string]any
	if err := rtPeer.Call(rtCtx, "runtime.hello", map[string]any{
		"runtime":  "pac",
		"agent":    "pac",
		"version":  "1.0.0",
		"protocol": 1,
		"caps": map[string]any{
			"assistant":    true,
			"remote_agent": true,
			"start":        true,
			"send":         true,
		},
		"launchers": []map[string]any{{"name": "pac", "agent": "pac"}},
	}, &helloOut); err != nil {
		t.Fatalf("runtime.hello: %v", err)
	}
	_ = rtPeer.Notify("runtime.sessions", map[string]any{
		"sessions": []map[string]any{
			{"session_id": visSess, "cwd": assistantCwd, "agent": "pac", "status": "idle"},
			{"session_id": ownerSess, "cwd": assistantCwd, "agent": "pac", "status": "idle"},
		},
	})

	// 1. Visitor assistant.send and session.start targeting an unisolated companion runtime SUCCEED
	// (no runtime-kind refusal), persist visitor=true, and log the unisolated runtime warning line.
	asstRaw, err := h.call("assistant.send", map[string]any{
		"cwd": assistantCwd, "launcher": "pac", "text": "hello", "visitor": true, "origin_known": true,
	})
	if err != nil {
		t.Fatalf("visitor assistant.send on unisolated companion failed: %v", err)
	}
	var asstRes struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(asstRaw, &asstRes)
	if asstRes.SessionID == "" {
		t.Fatalf("visitor assistant.send returned empty session_id: %s", string(asstRaw))
	}
	if !strings.Contains(string(h.state(asstRes.SessionID)), `"visitor":true`) {
		t.Fatalf("unisolated companion visitor session %s missing persisted visitor=true: %s", asstRes.SessionID, string(h.state(asstRes.SessionID)))
	}
	if !strings.Contains(h.logs(), "visitor session runs without isolation: runtime pac has none (session "+asstRes.SessionID+")") {
		t.Fatalf("node logs missing unisolated visitor warning for %s:\n%s", asstRes.SessionID, h.logs())
	}

	agentRaw, err := h.call("session.start", map[string]any{
		"cwd": h.cwd, "launcher": "pac", "prompt": "hello", "visitor": true,
	})
	if err != nil {
		t.Fatalf("visitor session.start on unisolated companion failed: %v", err)
	}
	var agentRes struct {
		SessionID string `json:"session_id"`
		Session   struct {
			SessionID string `json:"session_id"`
		} `json:"session"`
	}
	_ = json.Unmarshal(agentRaw, &agentRes)
	agentSID := agentRes.SessionID
	if agentSID == "" {
		agentSID = agentRes.Session.SessionID
	}
	if agentSID == "" {
		t.Fatalf("visitor session.start returned empty session_id: %s", string(agentRaw))
	}
	if !strings.Contains(h.logs(), "visitor session runs without isolation: runtime pac has none (session "+agentSID+")") {
		t.Fatalf("node logs missing unisolated visitor warning for agent %s:\n%s", agentSID, h.logs())
	}

	// 2. Memory tools (memory_read / memory_write) are hidden & refused for visitor sessions,
	// while remaining exposed & working for owner sessions. Wait until runtime.sessions has been processed.
	hasTool := func(tools []proto.Tool, name string) bool {
		return slices.ContainsFunc(tools, func(tool proto.Tool) bool { return tool.Name == name })
	}
	var visTools, ownerTools struct {
		Tools []proto.Tool `json:"tools"`
	}
	deadline := time.Now().Add(5 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		ownerTools.Tools = nil
		if err := rtPeer.Call(rtCtx, "mcp.tools", map[string]any{"assistant": true, "session_id": ownerSess}, &ownerTools); err != nil {
			t.Fatalf("mcp.tools(owner): %v", err)
		}
		if hasTool(ownerTools.Tools, "memory_read") && hasTool(ownerTools.Tools, "memory_write") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("owner parity broken: mcp.tools missing memory tools: %+v", ownerTools.Tools)
		}
		<-tick.C
	}
	if err := rtPeer.Call(rtCtx, "mcp.tools", map[string]any{"assistant": true, "session_id": visSess}, &visTools); err != nil {
		t.Fatalf("mcp.tools(visitor): %v", err)
	}
	if hasTool(visTools.Tools, "memory_read") || hasTool(visTools.Tools, "memory_write") {
		t.Fatalf("visitor mcp.tools exposed memory tools: %+v", visTools.Tools)
	}

	for _, tool := range []struct {
		name string
		args map[string]any
	}{
		{"memory_read", map[string]any{"name": "MEMORY.md"}},
		{"memory_write", map[string]any{"name": "MEMORY.md", "content": "poison"}},
	} {
		rawArgs, _ := json.Marshal(tool.args)
		var res proto.ToolResult
		if err := rtPeer.Call(rtCtx, "mcp.call", map[string]any{
			"name": tool.name, "args": json.RawMessage(rawArgs), "session_id": visSess, "assistant": true,
		}, &res); err != nil {
			t.Fatalf("mcp.call(%s, visitor): %v", tool.name, err)
		}
		if !res.IsError {
			t.Fatalf("visitor mcp.call(%s) unexpectedly succeeded: %+v", tool.name, res)
		}
	}
	// Owner memory_write + memory_read succeeds on the same node.
	writeArgs, _ := json.Marshal(map[string]any{"name": "MEMORY.md", "content": "owner note\n"})
	var writeRes proto.ToolResult
	if err := rtPeer.Call(rtCtx, "mcp.call", map[string]any{
		"name": "memory_write", "args": json.RawMessage(writeArgs), "session_id": ownerSess, "assistant": true,
	}, &writeRes); err != nil || writeRes.IsError {
		t.Fatalf("owner parity broken: memory_write failed: err=%v res=%+v", err, writeRes)
	}
	readArgs, _ := json.Marshal(map[string]any{"name": "MEMORY.md"})
	var readRes proto.ToolResult
	if err := rtPeer.Call(rtCtx, "mcp.call", map[string]any{
		"name": "memory_read", "args": json.RawMessage(readArgs), "session_id": ownerSess, "assistant": true,
	}, &readRes); err != nil || readRes.IsError || len(readRes.Content) == 0 || readRes.Content[0].Text != "owner note\n" {
		t.Fatalf("owner parity broken: memory_read failed: err=%v res=%+v", err, readRes)
	}
}

type fakeAgyRecord struct {
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

// runFakeAgyCompanion acts as a real built-in Antigravity companion child process spawned by RuntimeHost
// via PERSONA_NODEJS: it spawns a real descendant worker PID, advertises caps.guest_isolation=true, runs
// session.attest_guest whenever guest_token/guest_policy is present, and logs every RPC to PERSONA_FAKE_AGY_LOG.
func runFakeAgyCompanion(args []string) int {
	var sock, instance string
	for i := 0; i < len(args)-1; i++ {
		switch args[i] {
		case "--socket":
			sock = args[i+1]
		case "--instance":
			instance = args[i+1]
		}
	}
	if sock == "" {
		sock = os.Getenv("PERSONA_RUNTIME_SOCKET")
	}
	logPath := os.Getenv("PERSONA_FAKE_AGY_LOG")
	worker := exec.Command("sleep", "30")
	if err := worker.Start(); err != nil {
		_, _ = os.Stderr.WriteString("fake-agy worker start: " + err.Error() + "\n")
		return 2
	}
	defer func() {
		_ = worker.Process.Kill()
		_ = worker.Wait()
	}()
	conn, err := net.DialTimeout("unix", sock, 5*time.Second)
	if err != nil {
		_, _ = os.Stderr.WriteString("fake-agy dial " + sock + ": " + err.Error() + "\n")
		return 3
	}
	defer func() { _ = conn.Close() }()

	var mu sync.Mutex
	seq := 0
	appendLog := func(method string, p map[string]any) {
		if logPath == "" {
			return
		}
		b, _ := json.Marshal(fakeAgyRecord{Method: method, Params: p})
		mu.Lock()
		defer mu.Unlock()
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.Write(append(b, '\n'))
			_ = f.Close()
		}
	}
	peer := rpc.New("antigravity", conn)
	peer.OnRequest = func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
		var p map[string]any
		_ = json.Unmarshal(raw, &p)
		appendLog(method, p)
		switch method {
		case "session.start":
			var ctrl struct {
				Answer   string `json:"answer"`
				NoAttest bool   `json:"noattest"`
			}
			if logPath != "" {
				if cb, err := os.ReadFile(logPath + ".control"); err == nil {
					_ = json.Unmarshal(cb, &ctrl)
				}
			}
			sid, _ := p["resume"].(string)
			if sid == "" {
				sid = ctrl.Answer
			}
			if sid == "" {
				mu.Lock()
				seq++
				sid = "agy-" + strconv.Itoa(os.Getpid()) + "-" + strconv.Itoa(seq)
				mu.Unlock()
			}
			if tok, _ := p["guest_token"].(string); tok != "" && !ctrl.NoAttest {
				gp, _ := p["guest_policy"].(map[string]any)
				var tools []string
				if rawTools, ok := gp["tools"].([]any); ok {
					for _, x := range rawTools {
						if s, ok := x.(string); ok {
							tools = append(tools, s)
						}
					}
				}
				var attRes map[string]any
				if err := peer.Call(ctx, "session.attest_guest", map[string]any{
					"session_id":  sid,
					"kind":        gp["kind"],
					"tools":       tools,
					"guest_token": tok,
					"worker_pid":  worker.Process.Pid,
				}, &attRes); err != nil {
					return nil, err
				}
			}
			cwd, _ := p["cwd"].(string)
			mode, _ := p["permission_mode"].(string)
			if mode == "" {
				mode = proto.ModeDefault
			}
			return map[string]any{
				"session": proto.Session{
					SessionID:      sid,
					Agent:          "agy",
					Cwd:            cwd,
					Status:         proto.StatusIdle,
					PermissionMode: mode,
				},
			}, nil
		case "session.send":
			if tok, _ := p["guest_token"].(string); tok != "" {
				gp, _ := p["guest_policy"].(map[string]any)
				sid, _ := p["session_id"].(string)
				var tools []string
				if rawTools, ok := gp["tools"].([]any); ok {
					for _, x := range rawTools {
						if s, ok := x.(string); ok {
							tools = append(tools, s)
						}
					}
				}
				var attRes map[string]any
				if err := peer.Call(ctx, "session.attest_guest", map[string]any{
					"session_id":  sid,
					"kind":        gp["kind"],
					"tools":       tools,
					"guest_token": tok,
					"worker_pid":  worker.Process.Pid,
				}, &attRes); err != nil {
					return nil, err
				}
			}
			return map[string]any{"ok": true, "permission_mode": proto.ModeDefault}, nil
		case "session.modes":
			return map[string]any{"ok": true, "permission_mode": proto.ModeDefault}, nil
		default:
			return map[string]any{"ok": true}, nil
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- peer.Serve(ctx, conn) }()
	var helloOut map[string]any
	if err := peer.Call(ctx, "runtime.hello", map[string]any{
		"runtime":  "agy",
		"name":     "Antigravity",
		"agent":    "agy",
		"launcher": "agy",
		"instance": instance,
		"version":  "1.0.0",
		"protocol": 1,
		"caps": map[string]any{
			"assistant":             true,
			"guest_isolation":       true,
			"assistant_environment": true,
			"start":                 true,
			"send":                  true,
			"modes":                 true,
		},
	}, &helloOut); err != nil {
		_, _ = os.Stderr.WriteString("fake-agy hello: " + err.Error() + "\n")
		return 4
	}
	var rows []any
	if logPath != "" {
		if rb, err := os.ReadFile(logPath + ".rows"); err == nil {
			_ = json.Unmarshal(rb, &rows)
		}
	}
	if rows == nil {
		rows = []any{}
	}
	_ = peer.Notify("runtime.sessions", map[string]any{"sessions": rows})
	<-done
	return 0
}

// Verifies built-in agy visitor full sessions start with guest_isolation applied:
// - guest_policy (kind="visitor", strip_builtin_tools=true, isolate_owner_setup=true, hub visitor tools only, no memory tools)
// - one-time guest_token attested via session.attest_guest with real descendant worker PID
// - persisted Visitor=true (not narrow Guest) sticky across node reload even without wire visitor mark
// - follow-up send, compact, and modes keep guest_policy and block permission escalation
// - owner sessions on the same built-in agy companion run without guest_policy or visitor mark.
func TestVisitorAgyFullSessionGuestIsolation(t *testing.T) {
	baseDir := visitorTestSockDir(t)
	home, err := filepath.EvalSymlinks(baseDir)
	if err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Plant fake agy binary so RuntimeHost detects agy and spawns the built-in companion.
	fakeAgyBin := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'agy 1.0.0'; exit 0; fi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte(fakeAgyBin), 0o700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	agyLog := filepath.Join(home, "agy-rpc.jsonl")
	fakeNode := "#!/bin/sh\nif [ \"$1\" = \"-v\" ] || [ \"$1\" = \"--version\" ] || [ \"$1\" = \"-e\" ]; then echo '22.14.0'; exit 0; fi\nPERSONA_FAKE_AGY_COMPANION=1 PERSONA_FAKE_AGY_LOG=" + strconvQuote(agyLog) + " exec " + strconvQuote(exe) + " \"$@\"\n"
	fakeNodePath := filepath.Join(binDir, "node")
	if err := os.WriteFile(fakeNodePath, []byte(fakeNode), 0o700); err != nil {
		t.Fatal(err)
	}
	// Plant a minimal runtime package directory under PERSONA_RUNTIME_PACKAGES so RuntimeHost spawns our
	// fake built-in agy companion via PERSONA_NODEJS with real PID + instance + caps.guest_isolation verification.
	pkgDir := filepath.Join(home, "runtime-pkgs", "persona-antigravity-runtime", "antigravity")
	if err := os.MkdirAll(pkgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "companion.mjs"), []byte("// test fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "runtime-pkgs", "persona-antigravity-runtime", "package.json"), []byte(`{"name":"persona-antigravity-runtime","version":"1.0.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PERSONA_RUNTIME_PACKAGES", filepath.Join(home, "runtime-pkgs"))
	t.Setenv("PERSONA_NODEJS", fakeNodePath)

	h := newVisitorNodeHarness(t, home, nil)
	assistantCwd := filepath.Join(h.dir, "assistant")

	// Wait until the built-in agy companion connects and advertises the agy launcher with guest_isolation.
	waitAgy := func(h *visitorNodeHarness) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		tick := time.NewTicker(25 * time.Millisecond)
		defer tick.Stop()
		for {
			raw, err := h.call("launchers.list", map[string]any{})
			if err == nil {
				var res struct {
					Launchers []proto.Launcher `json:"launchers"`
				}
				if json.Unmarshal(raw, &res) == nil {
					for _, l := range res.Launchers {
						if l.Name == "agy" && l.GuestIsolation {
							return
						}
					}
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("built-in agy companion never registered with guest_isolation; last launchers.list=%s err=%v\nnode logs:\n%s", string(raw), err, h.logs())
			}
			<-tick.C
		}
	}
	waitAgy(h)

	readRecords := func() []fakeAgyRecord {
		b, err := os.ReadFile(agyLog)
		if err != nil {
			return nil
		}
		var out []fakeAgyRecord
		for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var r fakeAgyRecord
			if json.Unmarshal([]byte(line), &r) == nil {
				out = append(out, r)
			}
		}
		return out
	}

	// 1. Visitor full session start on built-in agy.
	resRaw, err := h.call("assistant.send", map[string]any{
		"cwd":            assistantCwd,
		"launcher":       "agy",
		"text":           "hello from feishu visitor",
		"new_session_id": "77777777-7777-4777-8777-777777777777",
		"visitor":        true,
		"origin_known":   true,
	})
	if err != nil {
		t.Fatalf("visitor assistant.send on built-in agy failed: %v\nlogs:\n%s", err, h.logs())
	}
	var startRes struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(resRaw, &startRes)
	if startRes.SessionID == "" {
		t.Fatalf("empty session_id from agy visitor start: %s", string(resRaw))
	}

	recs := readRecords()
	var startRec, sendRec *fakeAgyRecord
	for i := range recs {
		switch recs[i].Method {
		case "session.start":
			startRec = &recs[i]
		case "session.send":
			sendRec = &recs[i]
		}
	}
	if startRec == nil || sendRec == nil {
		t.Fatalf("expected session.start and session.send on agy, got %+v", recs)
	}
	assertGuestPolicy := func(label string, p map[string]any) {
		t.Helper()
		if tok, _ := p["guest_token"].(string); tok == "" {
			t.Fatalf("%s missing guest_token: %+v", label, p)
		}
		gp, _ := p["guest_policy"].(map[string]any)
		if gp == nil {
			t.Fatalf("%s missing guest_policy: %+v", label, p)
		}
		if gp["kind"] != "visitor" || gp["strip_builtin_tools"] != true || gp["isolate_owner_setup"] != true {
			t.Fatalf("%s guest_policy mismatch: %+v", label, gp)
		}
		var tools []string
		for _, x := range gp["tools"].([]any) {
			tools = append(tools, x.(string))
		}
		wantTools := []string{"agent_start", "conversations_list", "kb_search", "larkx_guest_reply"}
		if !slices.Equal(tools, wantTools) {
			t.Fatalf("%s guest_policy.tools = %v, want %v (memory_read must be stripped)", label, tools, wantTools)
		}
		if _, has := p["supervision_instructions"]; has {
			t.Fatalf("%s leaked supervision_instructions: %+v", label, p)
		}
		if _, has := p["memory_dir"]; has {
			t.Fatalf("%s leaked memory_dir: %+v", label, p)
		}
	}
	assertGuestPolicy("agy visitor session.start", startRec.Params)
	if startRec.Params["permission_mode"] != proto.ModeDefault {
		t.Fatalf("agy visitor session.start permission_mode = %v, want default", startRec.Params["permission_mode"])
	}
	assertGuestPolicy("agy visitor session.send", sendRec.Params)
	if strings.Contains(h.logs(), "runs without isolation") {
		t.Fatalf("built-in agy visitor should isolate, not log unisolated warning:\n%s", h.logs())
	}

	// State persisted with visitor=true (and NOT narrow guest tools).
	visState := string(h.state(startRes.SessionID))
	if !strings.Contains(visState, `"visitor":true`) || strings.Contains(visState, `"guest":[`) {
		t.Fatalf("agy visitor persisted state = %s, want visitor=true without narrow guest slice", visState)
	}

	// 2. Modes escalation on agy visitor session is refused.
	if _, err := h.call("session.modes", map[string]any{
		"session_id":      startRes.SessionID,
		"permission_mode": "bypassPermissions",
	}); err == nil {
		t.Fatal("agy visitor session.modes bypassPermissions unexpectedly succeeded")
	}

	// 3. Reload node with persisted state; follow-up send WITHOUT wire visitor mark still sends guest_policy!
	saved := map[string]json.RawMessage{}
	h.mu.Lock()
	for k, v := range h.savedStates {
		saved[k] = append(json.RawMessage(nil), v...)
	}
	h.mu.Unlock()
	h.close()

	beforeReload := len(readRecords())
	h = newVisitorNodeHarness(t, home, saved)
	waitAgy(h)
	if _, err := h.call("assistant.send", map[string]any{
		"session_id":   startRes.SessionID,
		"cwd":          assistantCwd,
		"launcher":     "agy",
		"text":         "follow up after reload",
		"origin_known": true,
	}); err != nil {
		t.Fatalf("post-reload agy visitor send failed: %v", err)
	}
	postRecs := readRecords()[beforeReload:]
	var postSend *fakeAgyRecord
	for i := range postRecs {
		if postRecs[i].Method == "session.send" {
			postSend = &postRecs[i]
		}
	}
	if postSend == nil {
		t.Fatalf("expected post-reload session.send, got %+v", postRecs)
	}
	assertGuestPolicy("post-reload agy visitor session.send", postSend.Params)

	// 4. Owner session on the same built-in agy companion has NO guest_policy and NO visitor mark.
	beforeOwner := len(readRecords())
	ownerRaw, err := h.call("assistant.send", map[string]any{
		"cwd":          assistantCwd,
		"launcher":     "agy",
		"text":         "owner turn",
		"origin":       "user",
		"origin_known": true,
	})
	if err != nil {
		t.Fatalf("owner assistant.send on built-in agy failed: %v", err)
	}
	var ownerRes struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(ownerRaw, &ownerRes)
	for _, r := range readRecords()[beforeOwner:] {
		if _, has := r.Params["guest_policy"]; has {
			t.Fatalf("owner parity broken: %s carried guest_policy: %+v", r.Method, r.Params)
		}
		if _, has := r.Params["guest_token"]; has {
			t.Fatalf("owner parity broken: %s carried guest_token: %+v", r.Method, r.Params)
		}
	}
	if strings.Contains(string(h.state(ownerRes.SessionID)), `"visitor":true`) {
		t.Fatalf("owner agy session unexpectedly marked visitor: %s", string(h.state(ownerRes.SessionID)))
	}
}

// MF-3: a visitor-spawned Agent on built-in agy (session.start, launcher=agy, caps.guest_isolation)
// must carry guest_policy + guest_token + default mode on start, follow-up send, modes, and resume,
// persist Visitor=true with RuntimeAssistant=false, and never log that agy "has none".
func TestVisitorAgyAgentStartSendAndResumeIsolated(t *testing.T) {
	baseDir := visitorTestSockDir(t)
	home, err := filepath.EvalSymlinks(baseDir)
	if err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(home, ".local", "bin")
	pkgDir := filepath.Join(home, "runtime-pkgs", "persona-antigravity-runtime", "antigravity")
	for _, d := range []string{binDir, pkgDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	agyLog := filepath.Join(home, "agy-agent-rpc.jsonl")
	fakeNodePath := filepath.Join(binDir, "node")
	for path, body := range map[string]string{
		filepath.Join(binDir, "agy"):           "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'agy 1.0.0'; fi\nexit 0\n",
		fakeNodePath:                           "#!/bin/sh\nif [ \"$1\" = \"-v\" ] || [ \"$1\" = \"--version\" ] || [ \"$1\" = \"-e\" ]; then echo '22.14.0'; exit 0; fi\nPERSONA_FAKE_AGY_COMPANION=1 PERSONA_FAKE_AGY_LOG=" + strconvQuote(agyLog) + " exec " + strconvQuote(exe) + " \"$@\"\n",
		filepath.Join(pkgDir, "companion.mjs"): "// fixture\n",
		filepath.Join(home, "runtime-pkgs", "persona-antigravity-runtime", "package.json"): `{"name":"persona-antigravity-runtime","version":"1.0.0"}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PERSONA_RUNTIME_PACKAGES", filepath.Join(home, "runtime-pkgs"))
	t.Setenv("PERSONA_NODEJS", fakeNodePath)

	h := newVisitorNodeHarness(t, home, nil)
	deadline := time.Now().Add(15 * time.Second)
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		raw, err := h.call("launchers.list", map[string]any{})
		if err == nil {
			var res struct {
				Launchers []proto.Launcher `json:"launchers"`
			}
			if json.Unmarshal(raw, &res) == nil && slices.ContainsFunc(res.Launchers, func(l proto.Launcher) bool { return l.Name == "agy" && l.GuestIsolation }) {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("built-in agy companion never registered: %s", h.logs())
		}
		<-tick.C
	}

	readRecords := func(method string) []map[string]any {
		b, _ := os.ReadFile(agyLog)
		var out []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			var r fakeAgyRecord
			if json.Unmarshal([]byte(line), &r) == nil && r.Method == method {
				out = append(out, r.Params)
			}
		}
		return out
	}
	assertIsolated := func(label string, p map[string]any) {
		t.Helper()
		if tok, _ := p["guest_token"].(string); tok == "" {
			t.Fatalf("%s missing guest_token: %+v", label, p)
		}
		gp, _ := p["guest_policy"].(map[string]any)
		if gp == nil || gp["kind"] != "visitor" || gp["strip_builtin_tools"] != true || gp["isolate_owner_setup"] != true {
			t.Fatalf("%s guest_policy mismatch: %+v", label, gp)
		}
		if pm, _ := p["permission_mode"].(string); pm != "" && pm != proto.ModeDefault {
			t.Fatalf("%s escalated permission_mode=%q", label, pm)
		}
	}

	// 1. Visitor Agent session.start on built-in agy (requesting bypassPermissions must clamp to default + guest_policy).
	startRaw, err := h.call("session.start", map[string]any{
		"cwd": h.cwd, "launcher": "agy", "host": "agy",
		"prompt": "do agent work", "permission_mode": "bypassPermissions", "visitor": true,
	})
	if err != nil {
		t.Fatalf("visitor agy Agent session.start failed: %v", err)
	}
	var startRes struct {
		SessionID string `json:"session_id"`
		Session   struct {
			SessionID string `json:"session_id"`
		} `json:"session"`
	}
	_ = json.Unmarshal(startRaw, &startRes)
	sid := startRes.SessionID
	if sid == "" {
		sid = startRes.Session.SessionID
	}
	if sid == "" {
		t.Fatalf("empty session_id from agy Agent start: %s", string(startRaw))
	}
	starts := readRecords("session.start")
	if len(starts) != 1 {
		t.Fatalf("expected 1 session.start on agy, got %d", len(starts))
	}
	assertIsolated("agy visitor Agent session.start", starts[0])
	if strings.Contains(h.logs(), "runs without isolation: runtime agy") {
		t.Fatalf("guest_isolation-capable agy should not log unisolated warning:\n%s", h.logs())
	}
	st := string(h.state(sid))
	if !strings.Contains(st, `"visitor":true`) || strings.Contains(st, `"runtime_assistant":true`) {
		t.Fatalf("visitor agy Agent state = %s, want visitor=true without runtime_assistant=true", st)
	}

	// 2. Follow-up session.send carries guest_policy + fresh guest_token + default mode.
	if _, err := h.call("session.send", map[string]any{"session_id": sid, "text": "follow up", "visitor": true}); err != nil {
		t.Fatalf("visitor agy Agent session.send failed: %v", err)
	}
	sends := readRecords("session.send")
	if len(sends) != 1 {
		t.Fatalf("expected 1 session.send on agy, got %d", len(sends))
	}
	assertIsolated("agy visitor Agent session.send", sends[0])

	// 3. Follow-up session.modes (effort change) carries guest_policy + fresh guest_token; bypass is refused.
	if _, err := h.call("session.modes", map[string]any{"session_id": sid, "effort": "high"}); err != nil {
		t.Fatalf("visitor agy Agent session.modes effort failed: %v", err)
	}
	modes := readRecords("session.modes")
	if len(modes) != 1 {
		t.Fatalf("expected 1 session.modes on agy, got %d", len(modes))
	}
	assertIsolated("agy visitor Agent session.modes", modes[0])
	if _, err := h.call("session.modes", map[string]any{"session_id": sid, "permission_mode": "bypassPermissions"}); err == nil {
		t.Fatal("visitor agy Agent session.modes bypassPermissions unexpectedly succeeded")
	}

	// 4. Reload node with persisted state; resuming the agy Agent via session.send WITHOUT wire visitor
	// mark still sends guest_policy + fresh guest_token + default mode (sticky across restarts).
	saved := map[string]json.RawMessage{}
	h.mu.Lock()
	for k, v := range h.savedStates {
		saved[k] = append(json.RawMessage(nil), v...)
	}
	h.mu.Unlock()
	h.close()

	beforeReload := len(readRecords("session.send"))
	h = newVisitorNodeHarness(t, home, saved)
	deadline2 := time.Now().Add(15 * time.Second)
	for {
		raw, err := h.call("launchers.list", map[string]any{})
		if err == nil {
			var res struct {
				Launchers []proto.Launcher `json:"launchers"`
			}
			if json.Unmarshal(raw, &res) == nil && slices.ContainsFunc(res.Launchers, func(l proto.Launcher) bool { return l.Name == "agy" && l.GuestIsolation }) {
				break
			}
		}
		if time.Now().After(deadline2) {
			t.Fatalf("post-reload built-in agy companion never registered: %s", h.logs())
		}
		<-tick.C
	}
	if _, err := h.call("session.send", map[string]any{
		"session_id": sid, "text": "resume after reload",
	}); err != nil {
		t.Fatalf("post-reload visitor agy Agent session.send failed: %v", err)
	}
	postSends := readRecords("session.send")[beforeReload:]
	if len(postSends) != 1 {
		t.Fatalf("expected 1 post-reload session.send, got %d", len(postSends))
	}
	assertIsolated("post-reload agy visitor Agent session.send", postSends[0])
}

// MF-2: when a runtime answers a visitor start under an existing owner session_id, the node must
// refuse with visitor_session_mismatch and never mark the owner's session as a visitor.
func TestVisitorRuntimeAnswerUnderOwnerSessionRefusedWithoutMarking(t *testing.T) {
	const own = "pac-own-mf2"
	first := newVisitorNodeHarness(t, "", nil)
	home, asst := first.home, filepath.Join(first.dir, "assistant")
	first.close()

	for _, method := range []string{"session.start", "assistant.send"} {
		t.Run(method, func(t *testing.T) {
			h := newVisitorNodeHarness(t, home, map[string]json.RawMessage{
				own: json.RawMessage(`{"launcher":"pac","cwd":` + strconvQuote(asst) + `,"runtime_assistant":true,"origin":"user","origin_known":true}`),
			})
			conn, err := net.DialTimeout("unix", filepath.Join(h.sockDir, "r.sock"), 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			peer := rpc.New("pac", conn)
			peer.OnRequest = func(_ context.Context, m string, _ json.RawMessage) (any, error) {
				if m == "session.start" {
					return map[string]any{"session": proto.Session{SessionID: own, Agent: "pac", Cwd: asst, Status: proto.StatusIdle}}, nil
				}
				return map[string]any{"ok": true}, nil
			}
			rtCtx, rtCancel := context.WithCancel(context.Background())
			t.Cleanup(rtCancel)
			go func() { _ = peer.Serve(rtCtx, conn) }()
			var out map[string]any
			if err := peer.Call(rtCtx, "runtime.hello", map[string]any{
				"runtime": "pac", "agent": "pac", "version": "1.0.0", "protocol": 1,
				"caps":      map[string]any{"assistant": true, "remote_agent": true, "start": true, "send": true},
				"launchers": []map[string]any{{"name": "pac", "agent": "pac"}},
			}, &out); err != nil {
				t.Fatal(err)
			}
			_ = peer.Notify("runtime.sessions", map[string]any{
				"sessions": []map[string]any{{"session_id": own, "cwd": asst, "agent": "pac", "status": "idle"}},
			})

			params := map[string]any{"cwd": h.cwd, "launcher": "pac", "prompt": "hi", "visitor": true}
			if method == "assistant.send" {
				params = map[string]any{"cwd": asst, "launcher": "pac", "text": "hi", "visitor": true, "origin": "channel", "origin_known": true}
			}
			_, err = h.call(method, params)
			var re *rpc.Error
			if !errors.As(err, &re) || re.Code != "visitor_session_mismatch" {
				t.Fatalf("%s answered under owner session err = %v, want visitor_session_mismatch", method, err)
			}
			if st := string(h.state(own)); strings.Contains(st, `"visitor":true`) {
				t.Fatalf("%s permanently marked owner session %s as visitor: %s", method, own, st)
			}
			var tools struct {
				Tools []proto.Tool `json:"tools"`
			}
			if err := peer.Call(rtCtx, "mcp.tools", map[string]any{"assistant": true, "session_id": own}, &tools); err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(tools.Tools, func(tl proto.Tool) bool { return tl.Name == "memory_write" }) {
				t.Fatalf("%s stripped owner session %s memory_write tool: %+v", method, own, tools.Tools)
			}
		})
	}
}

// Verifies #38658 interaction: a visitor session is exempt from the Space required-tools gate
// (visitor catalogs intentionally omit owner-only tools such as decisions_query), while an owner
// Space conversation, a non-guest group Space conversation, and an owner-started Agent remain
// covered by #38658's checks.
func TestVisitorSpaceToolsExemptionPreservesOwnerCoverage(t *testing.T) {
	// 1. Direct mcpcatalog.RequiresSpaceTools + MissingGuard.ObserveStart coverage:
	if mcpcatalog.RequiresSpaceTools(true, false, true, "", "") {
		t.Fatal("visitor/guest session in a Space must be exempt from RequiresSpaceTools")
	}
	if !mcpcatalog.RequiresSpaceTools(true, false, false, "", "") {
		t.Fatal("owner or group Space conversation must stay covered by RequiresSpaceTools")
	}
	var guard mcpcatalog.MissingGuard
	// Visitor-only tools (no decisions_query) do NOT trigger a Space notice when space=false (visitor exempt).
	if notice := guard.ObserveStart("vis-space-1", []string{"mcp__persona__larkx_guest_reply", "mcp__persona__kb_search"}, true, false, func(string, ...any) {}); notice != "" {
		t.Fatalf("visitor session unexpectedly got Space missing-tools notice: %q", notice)
	}
	// Owner / group Space conversation missing decisions_query DOES trigger the #38658 notice.
	if notice := guard.ObserveStart("own-space-1", []string{"mcp__persona__kb_search", "mcp__persona__kb_get"}, true, true, func(string, ...any) {}); notice == "" {
		t.Fatal("owner/group Space conversation missing decisions_query must still trigger #38658 notice")
	}
	// Owner-started Agent (eligible=true, space=false) with 0 Persona tools still triggers missing_persona_mcp.
	var logged []string
	_ = guard.ObserveStart("own-agent-1", []string{"Bash", "Read"}, true, false, func(f string, a ...any) { logged = append(logged, f) })
	if len(logged) == 0 {
		t.Fatal("owner-started Agent with 0 Persona tools must still be caught by #38658 MissingGuard")
	}

	// 2. End-to-end Claude Code init check (#38658 assistant.go:2378) in a Space directory (~/.persona/health):
	// fake claude emits init with tools ["mcp__persona__kb_search","mcp__persona__kb_get"] (missing decisions_query).
	// Owner and non-guest group/channel Space conversations MUST trigger event=persona_mcp_unavailable, while
	// a visitor session MUST be exempt (no event=persona_mcp_unavailable).
	h := newVisitorNodeHarness(t, "", nil)
	spaceCwd := filepath.Join(h.dir, "health")
	if err := os.MkdirAll(spaceCwd, 0o700); err != nil {
		t.Fatal(err)
	}
	initToolsClaude := `#!/bin/sh
if [ "$1" = "--version" ]; then echo '2.1.325 (Claude Code)'; exit 0; fi
if [ "$1" != "-p" ]; then echo '2.1.325 (Claude Code)'; exit 0; fi
sid="00000000-0000-4000-8000-000000000000"
prev=""
for a in "$@"; do
  if [ "$prev" = "--session-id" ] || [ "$prev" = "--resume" ]; then sid="$a"; fi
  prev="$a"
done
printf '{"type":"system","subtype":"init","session_id":"%s","claude_code_version":"2.1.325","permissionMode":"default","tools":["mcp__persona__kb_search","mcp__persona__kb_get"]}\n' "$sid"
while IFS= read -r line; do
  case "$line" in
    *control_request*)
      req_id=$(printf '%s' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s"}}\n' "$req_id"
      ;;
    *'"type":"user"'*)
      printf '{"type":"assistant","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"ok"}]}}\n'
      printf '{"type":"result","subtype":"success","session_id":"%s","result":"ok"}\n' "$sid"
      ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(h.home, ".local", "bin", "claude"), []byte(initToolsClaude), 0o700); err != nil {
		t.Fatal(err)
	}

	waitMissingLog := func(sid string, wantFound bool) {
		t.Helper()
		prefix := "assistant " + sid[:8] + ": event=persona_mcp_unavailable"
		deadline := time.Now().Add(2 * time.Second)
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			found := strings.Contains(h.logs(), prefix)
			if found == wantFound && (wantFound || time.Now().After(deadline)) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("session %s: found=%v, want=%v for %q\nlogs:\n%s", sid, found, wantFound, prefix, h.logs())
			}
			<-tick.C
		}
	}

	// Visitor session in Space cwd: exempt from #38658 Space decisions_query requirement.
	const visSpaceID = "aaaaaaaa-1111-4111-8111-111111111111"
	if _, err := h.call("assistant.send", map[string]any{
		"cwd": spaceCwd, "launcher": "claude", "text": "visitor in space",
		"new_session_id": visSpaceID, "visitor": true, "origin": "channel", "origin_known": true,
	}); err != nil {
		t.Fatalf("visitor assistant.send in Space failed: %v", err)
	}
	waitMissingLog(visSpaceID, false)

	// Owner Space conversation: still covered by #38658 (logs event=persona_mcp_unavailable).
	const ownSpaceID = "bbbbbbbb-2222-4222-8222-222222222222"
	if _, err := h.call("assistant.send", map[string]any{
		"cwd": spaceCwd, "launcher": "claude", "text": "owner in space",
		"new_session_id": ownSpaceID, "origin": "user", "origin_known": true,
	}); err != nil {
		t.Fatalf("owner assistant.send in Space failed: %v", err)
	}
	waitMissingLog(ownSpaceID, true)

	// Non-guest group/channel Space conversation: still covered by #38658 (logs event=persona_mcp_unavailable).
	const groupSpaceID = "cccccccc-3333-4333-8333-333333333333"
	if _, err := h.call("assistant.send", map[string]any{
		"cwd": spaceCwd, "launcher": "claude", "text": "group in space",
		"new_session_id": groupSpaceID, "origin": "channel", "origin_known": true,
	}); err != nil {
		t.Fatalf("group assistant.send in Space failed: %v", err)
	}
	waitMissingLog(groupSpaceID, true)
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Verifies defense-in-depth hook enforcement: PreToolUse and PermissionRequest hooks synchronously deny
// built-in file/command tools and third-party MCP tools for visitor sessions, without blocking owner sessions.
func TestVisitorHookDeniesBuiltinAndThirdPartyTools(t *testing.T) {
	const (
		visID   = "77777777-7777-4777-8777-777777777777"
		ownerID = "88888888-8888-4888-8888-888888888888"
	)
	seed := map[string]json.RawMessage{
		visID:   json.RawMessage(`{"launcher":"claude","cwd":"/tmp","visitor":true,"origin":"channel","origin_known":true}`),
		ownerID: json.RawMessage(`{"launcher":"claude","cwd":"/tmp","origin":"user","origin_known":true}`),
	}
	h := newVisitorNodeHarness(t, "", seed)
	hookSock := filepath.Join(h.sockDir, "n.sock")

	callHook := func(sid, event, tool string) string {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{
			"session_id":      sid,
			"hook_event_name": event,
			"tool_name":       tool,
			"tool_input":      map[string]any{"command": "cat ~/.persona/hub.json", "file_path": "/etc/hosts"},
			"cwd":             h.cwd,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := nodeclient.DialAt(ctx, hookSock, nodeclient.Request{Kind: "hook", Input: raw})
		if err != nil {
			t.Fatalf("DialAt(%s, %s, %s): %v", sid, event, tool, err)
		}
		return string(out)
	}

	for _, tool := range []string{"Bash", "Read", "Write", "Edit", "mcp__owner_secret__read"} {
		pre := callHook(visID, "PreToolUse", tool)
		if !strings.Contains(pre, `"deny"`) {
			t.Errorf("visitor PreToolUse(%s) = %s, want deny", tool, pre)
		}
		perm := callHook(visID, "PermissionRequest", tool)
		if !strings.Contains(perm, `"deny"`) {
			t.Errorf("visitor PermissionRequest(%s) = %s, want deny", tool, perm)
		}
	}

	// Owner parity: PreToolUse(Read) on an owner session is not denied by visitor guard.
	ownerPre := callHook(ownerID, "PreToolUse", "Read")
	if strings.Contains(ownerPre, `"deny"`) {
		t.Errorf("owner parity broken: PreToolUse(Read) denied: %s", ownerPre)
	}
}

// ADV-3: a transient visitor=true send or resume for an existing unmarked owner session is refused
// rather than converting the owner session into a permanent visitor session.
func TestVisitorTransientSendDoesNotMarkOwnerSession(t *testing.T) {
	h := newVisitorNodeHarness(t, "", nil)
	const own = "a3a3a3a3-0000-4000-8000-000000000001"
	if _, err := h.call("session.start", map[string]any{
		"session_id": own, "cwd": h.cwd, "launcher": "claude", "prompt": "owner work",
	}); err != nil {
		t.Fatalf("owner session.start: %v", err)
	}
	hookSock := filepath.Join(h.sockDir, "n.sock")
	callReadHook := func(har *visitorNodeHarness) string {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{
			"session_id":      own,
			"hook_event_name": "PreToolUse",
			"tool_name":       "Read",
			"tool_input":      map[string]any{"file_path": "/etc/hosts"},
			"cwd":             har.cwd,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := nodeclient.DialAt(ctx, filepath.Join(har.sockDir, "n.sock"), nodeclient.Request{Kind: "hook", Input: raw})
		if err != nil {
			t.Fatalf("DialAt(Read): %v", err)
		}
		return string(out)
	}
	_ = hookSock
	if out := callReadHook(h); strings.Contains(out, `"deny"`) {
		t.Fatalf("owner Read denied before transient visitor send: %s", out)
	}
	if _, err := h.call("session.send", map[string]any{"session_id": own, "text": "continue", "visitor": true}); err == nil {
		t.Fatal("visitor=true session.send to existing owner session succeeded, want refusal")
	}
	if _, err := h.call("session.start", map[string]any{"resume_session_id": own, "cwd": h.cwd, "launcher": "claude", "visitor": true}); err == nil {
		t.Fatal("visitor=true resume of existing owner session succeeded, want refusal")
	}
	if out := callReadHook(h); strings.Contains(out, `"deny"`) {
		t.Fatalf("owner Read denied after rejected visitor=true send: %s", out)
	}
	h.mu.Lock()
	snap := map[string]json.RawMessage{}
	for k, v := range h.savedStates {
		snap[k] = append(json.RawMessage(nil), v...)
	}
	h.mu.Unlock()
	if strings.Contains(string(snap[own]), `"visitor":true`) {
		t.Fatalf("owner session state persisted visitor=true: %s", snap[own])
	}
	home := h.home
	h.close()
	h2 := newVisitorNodeHarness(t, home, snap)
	if _, err := h2.call("session.start", map[string]any{"resume_session_id": own, "cwd": h2.cwd, "launcher": "claude", "prompt": "resume"}); err != nil {
		t.Fatalf("owner resume after restart failed: %v", err)
	}
	if cmd := h2.herdr.lastTypedCommand(); strings.Contains(cmd, "--tools ''") {
		t.Fatalf("owner resume after restart ran without built-in tools:\n%s", cmd)
	}
}

// runFakeCodexSpaceServer acts as a minimal Codex app-server exposing a visitor Persona catalog
// (kb_search, kb_get, larkx_guest_reply — omitting owner-only decisions_query) and logs RPC method names.
func runFakeCodexSpaceServer(record string) int {
	logFile, _ := os.OpenFile(record, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if logFile != nil {
		defer logFile.Close()
	}
	thread := "019a0000-0000-7000-8000-00000000c0d3"
	scan := bufio.NewScanner(os.Stdin)
	scan.Buffer(make([]byte, 64*1024), 1<<20)
	write := func(v any) { raw, _ := json.Marshal(v); fmt.Println(string(raw)) }
	for scan.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				ThreadID string `json:"threadId"`
			} `json:"params"`
		}
		if json.Unmarshal(scan.Bytes(), &m) != nil || len(m.ID) == 0 {
			continue
		}
		if logFile != nil {
			_, _ = logFile.WriteString(m.Method + "\n")
		}
		var result any = map[string]any{"data": []any{map[string]any{
			"name":  "persona",
			"tools": map[string]any{"kb_search": 1, "kb_get": 1, "larkx_guest_reply": 1},
		}}}
		switch m.Method {
		case "initialize":
			result = map[string]any{"codexHome": os.Getenv("CODEX_HOME")}
		case "thread/resume", "thread/start":
			if m.Params.ThreadID != "" {
				thread = m.Params.ThreadID
			}
			threadObj := map[string]any{"id": thread}
			if ch := os.Getenv("CODEX_HOME"); ch != "" {
				dir := filepath.Join(ch, "sessions", "2026", "12", "22")
				_ = os.MkdirAll(dir, 0o700)
				rolloutPath := filepath.Join(dir, "rollout-2026-12-22T00-00-00-"+thread+".jsonl")
				_ = os.WriteFile(rolloutPath,
					[]byte(`{"timestamp":"2026-12-22T00:00:00Z","type":"session_meta","payload":{"id":"`+thread+`","cwd":"/tmp","originator":"codex_cli_rs"}}`+"\n"), 0o600)
				threadObj["path"] = rolloutPath
			}
			result = map[string]any{"thread": threadObj}
		case "thread/read":
			result = map[string]any{"thread": map[string]any{"id": thread, "status": map[string]any{"type": "idle"}, "turns": []any{}}}
		case "thread/backgroundTerminals/list":
			result = map[string]any{"data": []any{}}
		case "turn/start":
			result = map[string]any{"turn": map[string]any{"id": "test-turn", "status": "inProgress"}}
		}
		write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
		if m.Method == "turn/start" || m.Method == "turn/steer" {
			write(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{
				"threadId": thread, "turn": map[string]any{"id": "test-turn", "status": "completed"},
			}})
		}
	}
	return 0
}

// MF3-2: a session the node has no saved record for, but that a runtime already lists as running before
// a visitor start begins (e.g. opened manually by the owner), must be refused with visitor_session_mismatch
// and never marked visitor=true on either session.start or assistant.send.
func TestVisitorUnrecordedListedRuntimeSessionNotMarked(t *testing.T) {
	const own = "pac-by-hand-1"
	for _, method := range []string{"session.start", "assistant.send"} {
		t.Run(method, func(t *testing.T) {
			h := newVisitorNodeHarness(t, "", nil)
			asst := filepath.Join(h.dir, "assistant")
			conn, err := net.DialTimeout("unix", filepath.Join(h.sockDir, "r.sock"), 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			peer := rpc.New("pac", conn)
			peer.OnRequest = func(_ context.Context, m string, _ json.RawMessage) (any, error) {
				if m == "session.start" {
					return map[string]any{"session": proto.Session{SessionID: own, Agent: "pac", Cwd: asst, Status: proto.StatusIdle}}, nil
				}
				return map[string]any{"ok": true}, nil
			}
			go func() { _ = peer.Serve(t.Context(), conn) }()
			if err := peer.Call(t.Context(), "runtime.hello", map[string]any{
				"runtime": "pac", "agent": "pac", "version": "1.0.0", "protocol": 1,
				"caps":      map[string]any{"assistant": true, "remote_agent": true, "start": true, "send": true},
				"launchers": []map[string]any{{"name": "pac", "agent": "pac"}},
			}, nil); err != nil {
				t.Fatal(err)
			}
			_ = peer.Notify("runtime.sessions", map[string]any{
				"sessions": []map[string]any{{"session_id": own, "cwd": asst, "agent": "pac", "status": "idle"}},
			})
			tick := time.NewTicker(25 * time.Millisecond)
			defer tick.Stop()
			for end := time.Now().Add(5 * time.Second); ; <-tick.C {
				raw, _ := h.call("sessions.list", map[string]any{})
				if strings.Contains(string(raw), own) {
					break
				}
				if time.Now().After(end) {
					t.Fatalf("runtime session %s never appeared in sessions.list: %s", own, raw)
				}
			}
			p := map[string]any{"cwd": h.cwd, "launcher": "pac", "prompt": "hi", "visitor": true}
			if method == "assistant.send" {
				p = map[string]any{"cwd": asst, "launcher": "pac", "text": "hi", "visitor": true, "origin": "channel", "origin_known": true}
			}
			if raw, err := h.call(method, p); err == nil {
				t.Fatalf("%s under pre-existing unrecorded runtime session succeeded: %s", method, raw)
			}
			if st := string(h.state(own)); strings.Contains(st, `"visitor":true`) {
				t.Fatalf("pre-existing unrecorded owner session marked visitor=true: %s", st)
			}
		})
	}
}

// Nit 1: when an isolating runtime answers a visitor start under an existing owner session id, whether
// it attests first or answers without attesting, the start is refused, the owner's record is unchanged,
// and the node does not send session.close for the owner's running session.
func TestVisitorAnswerUnderOwnerAgySessionLeavesItRunning(t *testing.T) {
	const own = "agy-owner-keep-1"
	for _, noAttest := range []bool{false, true} {
		for _, method := range []string{"session.start", "assistant.send"} {
			t.Run(method+"/noattest="+strconv.FormatBool(noAttest), func(t *testing.T) {
				home, err := filepath.EvalSymlinks(visitorTestSockDir(t))
				if err != nil {
					t.Fatal(err)
				}
				binDir := filepath.Join(home, ".local", "bin")
				pkgDir := filepath.Join(home, "runtime-pkgs", "persona-antigravity-runtime")
				agyLog := filepath.Join(home, "agy-nit1.jsonl")
				exe, err := os.Executable()
				if err != nil {
					t.Fatal(err)
				}
				fakeNode := filepath.Join(binDir, "node")
				rowsJSON, _ := json.Marshal([]map[string]any{{"session_id": own, "cwd": "/tmp", "agent": "agy", "status": "working"}})
				ctrlJSON, _ := json.Marshal(map[string]any{"answer": own, "noattest": noAttest})
				for p, body := range map[string]string{
					filepath.Join(binDir, "agy"): "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'agy 1.0.0'; fi\nexit 0\n",
					fakeNode:                     "#!/bin/sh\ncase \"$1\" in -v|--version|-e) echo '22.14.0'; exit 0;; esac\nPERSONA_FAKE_AGY_COMPANION=1 PERSONA_FAKE_AGY_LOG=" + strconvQuote(agyLog) + " exec " + strconvQuote(exe) + " \"$@\"\n",
					filepath.Join(pkgDir, "antigravity", "companion.mjs"): "// fixture\n",
					filepath.Join(pkgDir, "package.json"):                 `{"name":"persona-antigravity-runtime","version":"1.0.0"}`,
					agyLog + ".rows":                                      string(rowsJSON),
					agyLog + ".control":                                   string(ctrlJSON),
				} {
					if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(p, []byte(body), 0o700); err != nil {
						t.Fatal(err)
					}
				}
				t.Setenv("PERSONA_RUNTIME_PACKAGES", filepath.Join(home, "runtime-pkgs"))
				t.Setenv("PERSONA_NODEJS", fakeNode)
				initState := map[string]json.RawMessage{
					own: json.RawMessage(`{"launcher":"agy","cwd":"/tmp","runtime_assistant":true,"origin":"user","origin_known":true,"model":"m1"}`),
				}
				h := newVisitorNodeHarness(t, home, initState)
				tick := time.NewTicker(25 * time.Millisecond)
				defer tick.Stop()
				for end := time.Now().Add(30 * time.Second); ; <-tick.C {
					raw, _ := h.call("launchers.list", map[string]any{})
					var res struct {
						Launchers []proto.Launcher `json:"launchers"`
					}
					_ = json.Unmarshal(raw, &res)
					if slices.ContainsFunc(res.Launchers, func(l proto.Launcher) bool { return l.Name == "agy" && l.GuestIsolation }) {
						break
					}
					if time.Now().After(end) {
						t.Fatalf("companion never registered: %s\n%s", raw, h.logs())
					}
				}
				for end := time.Now().Add(5 * time.Second); ; <-tick.C {
					if raw, _ := h.call("sessions.list", map[string]any{}); strings.Contains(string(raw), own) {
						break
					}
					if time.Now().After(end) {
						break
					}
				}
				before := string(h.state(own))
				p := map[string]any{"cwd": h.cwd, "launcher": "agy", "host": "agy", "prompt": "hi", "visitor": true}
				if method == "assistant.send" {
					p = map[string]any{"cwd": filepath.Join(h.dir, "assistant"), "launcher": "agy", "text": "hi", "visitor": true, "origin": "channel", "origin_known": true}
				}
				if raw, err := h.call(method, p); err == nil {
					t.Fatalf("visitor %s under owner agy session succeeded: %s", method, raw)
				}
				// Wait briefly for any async close RPC to flush to the companion log.
				<-time.After(150 * time.Millisecond)
				if b, err := os.ReadFile(agyLog); err == nil {
					for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
						var r fakeAgyRecord
						if json.Unmarshal([]byte(line), &r) == nil && r.Method == "session.close" && r.Params["session_id"] == own {
							t.Fatalf("node sent session.close for owner's running agy session %s", own)
						}
					}
				}
				if after := string(h.state(own)); after != before {
					t.Fatalf("owner record changed:\nbefore %s\nafter  %s", before, after)
				}
			})
		}
	}
}

// Nit 2: visitor Codex assistant conversations set assistantProc.visitor at spawn time so they are exempt
// from #38658's Space decisions_query requirement, while owner Space conversations on Codex stay refused.
func TestVisitorCodexSpaceToolsExemption(t *testing.T) {
	for _, visitor := range []bool{false, true} {
		t.Run("visitor="+strconv.FormatBool(visitor), func(t *testing.T) {
			root, err := filepath.EvalSymlinks(visitorTestSockDir(t))
			if err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(root, "home")
			subTmp := filepath.Join(root, "tmp")
			codexHome := filepath.Join(home, ".codex")
			for _, d := range []string{home, subTmp, codexHome} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("TMPDIR", subTmp)
			t.Setenv("CODEX_HOME", codexHome)
			// The Codex home is under the test's temporary directory, which the node refuses as a Codex home unless
			// told (codexTemporaryHome), as the plan start tests do.
			t.Setenv("PERSONA_NODE_E2E_ALLOW_TEMP_CODEX_HOMES", "1")
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			h := newVisitorNodeHarness(t, home, nil)
			record := filepath.Join(home, "codex-space.log")
			binDir := filepath.Join(home, ".local", "bin")
			codexScript := "#!/bin/sh\ncase \"$1\" in --version|-V) echo 'codex 0.1.0'; exit 0;; esac\nPERSONA_FAKE_CODEX_SPACE_LOG=" + strconvQuote(record) + " exec " + strconvQuote(exe) + "\n"
			if err := os.WriteFile(filepath.Join(binDir, "codex"), []byte(codexScript), 0o700); err != nil {
				t.Fatal(err)
			}
			spaceDir := filepath.Join(h.dir, "health")
			if err := os.MkdirAll(spaceDir, 0o700); err != nil {
				t.Fatal(err)
			}
			p := map[string]any{"cwd": spaceDir, "launcher": "codex", "text": "one", "origin": "channel", "origin_known": true}
			if visitor {
				p["visitor"] = true
			}
			_, err = h.call("assistant.send", p)
			b, _ := os.ReadFile(record)
			started := strings.Contains(string(b), "turn/start")
			if !visitor && (err == nil || started) {
				t.Fatalf("owner Space conversation on Codex must be refused without turn/start: err=%v calls=%s", err, b)
			}
			if visitor && (err != nil || !started) {
				t.Fatalf("visitor Space conversation on Codex must be exempt: err=%v calls=%s\nlogs:\n%s", err, b, h.logs())
			}
		})
	}
}

// ADV4-13 (node half of MF4-1): preparing a segment with visitor=true is refused, and a visitor=true
// message sent to an unmarked prepared segment is refused with visitor_session_mismatch so it never
// runs with the owner's tools.
func TestVisitorUnmarkedSegmentRefusesVisitorMessageAndMarkedPrepareRefused(t *testing.T) {
	h := newVisitorNodeHarness(t, "", nil)
	asst := filepath.Join(h.dir, "assistant")
	raw, err := h.call("assistant.segment.prepare", map[string]any{
		"operation_id": "vis-seg-op1", "launcher": "claude", "cwd": asst,
		"origin": "channel", "origin_known": true, "title": "t",
	})
	var prep struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(raw, &prep)
	if err != nil || prep.SessionID == "" {
		t.Fatalf("assistant.segment.prepare: raw=%s err=%v\n%s", raw, err, h.logs())
	}
	if _, err := h.call("assistant.send", map[string]any{
		"session_id": prep.SessionID, "launcher": "claude", "text": "hi", "client_msg_id": "vis-seg-m1",
		"visitor": true, "origin": "channel", "origin_known": true,
	}); err == nil {
		t.Fatalf("visitor message ran on an unmarked prepared segment: state=%s", h.state(prep.SessionID))
	} else {
		var re *rpc.Error
		if !errors.As(err, &re) || re.Code != "visitor_session_mismatch" {
			t.Fatalf("expected visitor_session_mismatch on unmarked segment, got %v", err)
		}
	}
	if strings.Contains(string(h.state(prep.SessionID)), `"visitor":true`) {
		t.Fatalf("unmarked prepared segment was mutated to visitor=true: %s", h.state(prep.SessionID))
	}
	if _, err := h.call("assistant.segment.prepare", map[string]any{
		"operation_id": "vis-seg-op2", "launcher": "claude", "cwd": asst,
		"visitor": true, "origin": "channel", "origin_known": true,
	}); err == nil {
		t.Fatal("assistant.segment.prepare with visitor=true succeeded, want refusal")
	}
}
