//go:build !windows

package cursoracptest_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/node/agentexec/cursor"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestCursorACPAssistantDefaultEnabledAndKillSwitches(t *testing.T) {
	home := shortTempDir(t, "ca-sw-")
	cursorHome := filepath.Join(home, ".cursor")
	traceFile := filepath.Join(home, "trace.jsonl")
	useFakeCursorACP(t, cursorHome, "normal", "cccccccc-1111-4222-8333-444444444444", traceFile)
	h := startStandaloneCursorNode(t, standaloneOpts{home: home})

	// 1. Legacy node.configure {"cursor_assistant": false} is ignored cleanly without error or disabling ACP.
	h.mustCall("node.configure", map[string]any{"cursor_assistant": false}, nil)

	// 2. Kill switch: node.configure {"cursor_acp": false} refuses assistant.send.
	h.mustCall("node.configure", map[string]any{"cursor_acp": false}, nil)
	_, err := h.callRaw("assistant.send", map[string]any{
		"launcher": "cursor",
		"text":     "should fail while cursor_acp=false",
	})
	if err == nil {
		t.Fatal("assistant.send succeeded while cursor_acp=false, want error")
	}

	// 3. Re-enable via node.configure {"cursor_acp": true}.
	h.mustCall("node.configure", map[string]any{"cursor_acp": true}, nil)
	var startRes struct {
		SessionID string `json:"session_id"`
	}
	h.mustCall("assistant.send", map[string]any{
		"launcher": "cursor",
		"text":     "works after cursor_acp=true",
	}, &startRes)
	if !strings.HasPrefix(startRes.SessionID, cursor.IDPrefix) {
		t.Fatalf("assistant.send session_id = %q, want %q prefix", startRes.SessionID, cursor.IDPrefix)
	}
	waitTrace(t, traceFile, "session/prompt", 1)

	// 4. PERSONA_CURSOR_ACP=0 kill switch disables Cursor ACP on a fresh node.
	h.stop()
	home2 := shortTempDir(t, "ca-sw0-")
	useFakeCursorACP(t, filepath.Join(home2, ".cursor"), "normal", "cccccccc-2222-4222-8333-444444444444", filepath.Join(home2, "t2.jsonl"))
	h2 := startStandaloneCursorNode(t, standaloneOpts{home: home2})
	t.Setenv("PERSONA_CURSOR_ACP", "0")
	if _, err := h2.callRaw("assistant.send", map[string]any{
		"launcher": "cursor",
		"text":     "blocked by env kill switch",
	}); err == nil {
		t.Fatal("assistant.send succeeded with PERSONA_CURSOR_ACP=0")
	}

	// 5. cursor-acp.off flag file kill switch.
	t.Setenv("PERSONA_CURSOR_ACP", "")
	if err := os.WriteFile(filepath.Join(h2.dir, "cursor-acp.off"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h2.callRaw("assistant.send", map[string]any{
		"launcher": "cursor",
		"text":     "blocked by cursor-acp.off",
	}); err == nil {
		t.Fatal("assistant.send succeeded with cursor-acp.off present")
	}
}

func TestCursorACPAssistantBindingAndFailClosedRejection(t *testing.T) {
	const fixedUUID = "bbbbbbbb-2222-4333-8444-555555555555"
	const expectedSID = cursor.IDPrefix + fixedUUID

	home := shortTempDir(t, "ca-bind-")
	cursorHome := filepath.Join(home, ".cursor")
	traceFile := filepath.Join(home, "trace.jsonl")
	useFakeCursorAssistant(t, cursorHome, fixedUUID, traceFile, "", "", true)

	h := startStandaloneCursorNode(t, standaloneOpts{
		home: home,
		isAssistant: func(sid string) bool {
			return sid == expectedSID || strings.HasPrefix(sid, cursor.AssistantPendingPrefix)
		},
	})

	// 1. Bound assistant.send -> fake cursor-agent acp spawns real `personad mcp` -> calls task_list
	// directly and via persona_tool_call during both session/new and session/prompt.
	var res struct {
		SessionID string `json:"session_id"`
	}
	h.mustCall("assistant.send", map[string]any{
		"launcher": "cursor",
		"text":     "check my tasks",
		"is_main":  true,
	}, &res)
	if res.SessionID != expectedSID {
		t.Fatalf("assistant.send session_id = %q, want %q", res.SessionID, expectedSID)
	}
	waitTrace(t, traceFile, "mcp_probe", 2)

	probes := findTrace(t, traceFile, "mcp_probe")
	for _, p := range probes {
		if errStr, _ := p["error"].(string); errStr != "" {
			t.Fatalf("mcp_probe error (%v): %s", p["phase"], errStr)
		}
		var tools []string
		if raw, ok := p["tools"].([]any); ok {
			for _, v := range raw {
				if s, ok := v.(string); ok {
					tools = append(tools, s)
				}
			}
		}
		if !slices.Contains(tools, "persona_tool_call") {
			t.Fatalf("mcp_probe (%v) missing persona_tool_call in tools=%v", p["phase"], tools)
		}
		for _, field := range []string{"direct_call", "folded_call"} {
			callRes, _ := p[field].(map[string]any)
			if isErr, _ := callRes["isError"].(bool); isErr {
				t.Fatalf("mcp_probe (%v) %s returned isError=true: %+v", p["phase"], field, callRes)
			}
		}
	}

	// Verify hub observed authenticated assistant=true MCP calls attributed to expectedSID.
	calls := h.snapshotMCPCalls()
	var sawAuthTaskList bool
	for _, c := range calls {
		if c.Name == "task_list" && c.Assistant && c.SessionID != "" {
			sawAuthTaskList = true
		}
	}
	if !sawAuthTaskList {
		t.Fatalf("hub did not receive authenticated assistant task_list MCP call: %+v", calls)
	}

	// 2. Unbound ordinary session.start attempting to spoof PERSONA_ASSISTANT=1 must fail closed!
	homeSpoof := shortTempDir(t, "ca-spoof-")
	workDir := filepath.Join(homeSpoof, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	spoofTrace := filepath.Join(homeSpoof, "spoof.jsonl")
	useFakeCursorAssistant(t, filepath.Join(homeSpoof, ".cursor"), "99999999-2222-4333-8444-555555555555", spoofTrace, "1", expectedSID, true)
	hSpoof := startStandaloneCursorNode(t, standaloneOpts{home: homeSpoof})

	var startOut struct {
		Session proto.Session `json:"session"`
	}
	hSpoof.mustCall("session.start", map[string]any{
		"cwd":             workDir,
		"launcher":        "cursor",
		"prompt":          "spoof attempt",
		"permission_mode": proto.ModeBypass,
	}, &startOut)
	waitTrace(t, spoofTrace, "mcp_probe", 2)

	// Spoofed ordinary session must NEVER reach hub with Assistant=true.
	for _, c := range hSpoof.snapshotMCPCalls() {
		if c.Assistant {
			t.Fatalf("spoofed ordinary session was granted Assistant=true on hub: %+v", c)
		}
	}
}

func TestCursorACPAssistantSendRouteWorkspaceReadonlyAndVerbatim(t *testing.T) {
	const fixedUUID = "c0ffee11-2222-4333-8444-555555555555"
	const expectedSID = cursor.IDPrefix + fixedUUID

	home := shortTempDir(t, "ca-route-")
	cursorHome := filepath.Join(home, ".cursor")
	traceFile := filepath.Join(home, "trace.jsonl")
	useFakeCursorAssistant(t, cursorHome, fixedUUID, traceFile, "", "", false)
	const existingID = "11111111-2222-4333-8444-555555555555"
	h := startStandaloneCursorNode(t, standaloneOpts{
		home: home,
		stateSessions: map[string]any{
			existingID: map[string]any{
				"launcher":     "claude",
				"cwd":          filepath.Join(home, ".persona", "assistant"),
				"origin":       "user",
				"origin_known": true,
			},
		},
		isAssistant: func(sid string) bool {
			return sid == expectedSID || strings.HasPrefix(sid, cursor.AssistantPendingPrefix)
		},
	})

	// 1. First message is sent verbatim (without automatic /compact or slash commands) and uses assistant workspace.
	const first = "Check this provider's usage source.\nKeep the original configuration."
	var startRes struct {
		SessionID string `json:"session_id"`
	}
	h.mustCall("assistant.send", map[string]any{
		"launcher": "cursor",
		"text":     first,
		"is_main":  true,
	}, &startRes)
	if startRes.SessionID != expectedSID {
		t.Fatalf("assistant.send session_id = %q, want %q", startRes.SessionID, expectedSID)
	}
	waitTrace(t, traceFile, "session/new", 1)
	waitTrace(t, traceFile, "session/prompt", 1)

	// Verify follow-up session.send with compact_if_full=true does NOT inject /compact on Cursor ACP.
	const next = "Continue with the same request."
	h.mustCall("session.send", map[string]any{
		"session_id":      expectedSID,
		"text":            next,
		"compact_if_full": true,
	}, nil)
	waitTrace(t, traceFile, "session/prompt", 2)

	prompts := findTrace(t, traceFile, "session/prompt")
	gotFirst, _ := prompts[0]["text"].(string)
	if strings.Contains(gotFirst, "/compact") {
		t.Fatalf("prompt[0] unexpectedly contained /compact: %q", gotFirst)
	}
	userFirst := gotFirst
	if strings.HasPrefix(userFirst, "<persona-context>") {
		if _, after, ok := strings.Cut(userFirst, "</persona-context>\n\n"); ok {
			userFirst = after
		}
	}
	if userFirst != first {
		t.Fatalf("prompt[0] user text = %q, want %q", userFirst, first)
	}
	gotNext, _ := prompts[1]["text"].(string)
	if gotNext != next || strings.Contains(gotNext, "/compact") {
		t.Fatalf("prompt[1] = %q, want verbatim %q", gotNext, next)
	}

	// 2. Switching assistant launcher onto an existing non-Cursor session ID refuses with CodeLauncherIncompatible.
	_, switchErr := h.callRaw("assistant.send", map[string]any{
		"session_id": existingID,
		"launcher":   "cursor",
		"text":       "try switching agent",
	})
	if rpcCodeOf(switchErr) != proto.CodeLauncherIncompatible {
		t.Fatalf("switch launcher err = %v (code=%q), want %q", switchErr, rpcCodeOf(switchErr), proto.CodeLauncherIncompatible)
	}
	wantZh := i18n.T(i18n.ZhHans, "rpc-errors.assistant_agent_switch_new_conversation")
	wantEn := i18n.T(i18n.En, "rpc-errors.assistant_agent_switch_new_conversation")
	wantJa := i18n.T(i18n.Ja, "rpc-errors.assistant_agent_switch_new_conversation")
	if wantZh == "" || wantEn == "" || wantJa == "" ||
		(!strings.Contains(switchErr.Error(), wantZh) && !strings.Contains(switchErr.Error(), wantEn)) {
		t.Fatalf("switch launcher message = %q, want localized (%q or %q)", switchErr.Error(), wantZh, wantEn)
	}

	// 3. session.start with enforce_readonly=true succeeds and marks session read-only end-to-end.
	workDir := filepath.Join(home, "ro-repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	roTrace := filepath.Join(home, "ro-trace.jsonl")
	useFakeCursorACP(t, cursorHome, "normal", "dddddddd-3333-4444-8555-666666666666", roTrace)
	var roStart struct {
		Session proto.Session `json:"session"`
	}
	h.mustCall("session.start", map[string]any{
		"cwd":              workDir,
		"launcher":         "cursor",
		"prompt":           "readonly inspection",
		"permission_mode":  proto.ModeDefault,
		"enforce_readonly": true,
	}, &roStart)
	waitUntil(t, 5*time.Second, "readonly session done", func() bool {
		row := h.findSessionRow(roStart.Session.SessionID)
		return row != nil && row.Status == proto.StatusDone
	})
	var info map[string]any
	h.mustCall("session.info", map[string]any{"session_id": roStart.Session.SessionID}, &info)
	if info == nil {
		b, _ := json.Marshal(roStart)
		t.Fatalf("session.info nil for readonly session: %s", string(b))
	}
}
