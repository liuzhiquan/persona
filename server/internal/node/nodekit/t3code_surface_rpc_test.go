package nodekit_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/sessionhistory/historywire"
	"github.com/nwverse/persona/server/internal/transcript"
)

func startNodeForSurfaceTest(t *testing.T, home string) *rpc.Peer {
	t.Helper()
	t.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("PERSONA_NODE_E2E_ALLOW_TEMP_CODEX_HOMES", "1")

	n, err := node.New("test")
	if err != nil {
		t.Fatalf("node.New: %v", err)
	}

	hubIn, nodeOut := io.Pipe()
	nodeIn, hubOut := io.Pipe()
	clientPeer := rpc.New("test-client", hubOut)
	clientPeer.OnRequest = func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return map[string]any{}, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	nodeDone := make(chan struct{})
	clientDone := make(chan struct{})
	go func() {
		defer close(nodeDone)
		_ = n.Serve(ctx, nodeIn, nodeOut, nil)
	}()
	go func() {
		defer close(clientDone)
		_ = clientPeer.Serve(ctx, hubIn)
	}()
	t.Cleanup(func() {
		cancel()
		_ = hubOut.Close()
		_ = nodeOut.Close()
		<-nodeDone
		<-clientDone
	})
	return clientPeer
}

// End-to-end sessions.list verification: offline Claude transcripts with T3 Code host attachments and Codex rollouts
// originated by "T3 Code" report AgentSurface="t3code" without altering status/source_kind/host, while ordinary CLI
// sessions discussing T3 Code markers and unrecognized Codex originators never misclassify.
func TestSessionsListMarksT3CodeClaudeAndCodexRowsSafely(t *testing.T) {
	at := time.Now().UTC().Add(-2 * time.Minute)
	home := t.TempDir()
	proj := filepath.Join(home, "proj")
	claudeDir := filepath.Join(home, ".claude", "projects", "-proj")
	codexDir := filepath.Join(home, ".codex", "sessions", at.Format("2006"), at.Format("01"), at.Format("02"))
	for _, d := range []string{proj, claudeDir, codexDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	now := at.Format(time.RFC3339)
	const (
		t3ClaudeID  = "44444444-0000-4000-8000-000000000001"
		cliClaudeID = "44444444-0000-4000-8000-000000000002"
		t3CodexID   = "0f000000-0000-4000-8000-0000000000c1"
		unkCodexID  = "0f000000-0000-4000-8000-0000000000c2"
	)

	t3ClaudeBody := `{"type":"user","uuid":"u1","timestamp":"` + now + `","cwd":` + mustJSONString(t, proj) + `,"entrypoint":"sdk-ts","message":{"role":"user","content":"fix build"}}` + "\n" +
		`{"type":"attachment","uuid":"e1","attachment":{"type":"environment","snapshot":{"additionalWorkingDirectories":[` + mustJSONString(t, filepath.Join(home, ".t3", "userdata", "attachments")) + `]}}}` + "\n" +
		`{"type":"assistant","uuid":"a1","timestamp":"` + now + `","entrypoint":"sdk-ts","message":{"role":"assistant","content":[{"type":"text","text":"fixed"}]}}` + "\n" +
		strings.Repeat(" ", 4096) + "\n"
	if err := os.WriteFile(filepath.Join(claudeDir, t3ClaudeID+".jsonl"), []byte(t3ClaudeBody), 0o600); err != nil {
		t.Fatal(err)
	}

	cliClaudeBody := `{"type":"user","uuid":"u1","timestamp":"` + now + `","cwd":` + mustJSONString(t, proj) + `,"entrypoint":"cli","message":{"role":"user","content":"why does ~/.t3/userdata/attachments use mcp__t3-code__?"}}` + "\n" +
		`{"type":"assistant","uuid":"a1","timestamp":"` + now + `","entrypoint":"cli","message":{"role":"assistant","content":[{"type":"text","text":"explained"}]}}` + "\n" +
		strings.Repeat(" ", 4096) + "\n"
	if err := os.WriteFile(filepath.Join(claudeDir, cliClaudeID+".jsonl"), []byte(cliClaudeBody), 0o600); err != nil {
		t.Fatal(err)
	}

	writeRollout := func(id, originator string) {
		p := filepath.Join(codexDir, "rollout-"+at.Format("2006-01-02T15-04-05")+"-"+id+".jsonl")
		body := `{"timestamp":"` + now + `","type":"session_meta","payload":{"id":"` + id + `","originator":"` + originator + `","source":"vscode","cwd":` + mustJSONString(t, proj) + `,"cli_version":"0.170.0"}}` + "\n" +
			`{"timestamp":"` + now + `","type":"event_msg","payload":{"type":"user_message","message":"hello"}}` + "\n"
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeRollout(t3CodexID, "T3 Code")
	writeRollout(unkCodexID, "some-other-client")

	peer := startNodeForSurfaceTest(t, home)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	codexHome := filepath.Join(home, ".codex")
	var cfgOut map[string]any
	if err := peer.Call(ctx, "node.configure", map[string]any{
		"codex":           map[string]any{"homes": []string{codexHome}, "legacy_home": codexHome, "discovery": false},
		"herdr_autostart": false,
		"botmux":          false,
	}, &cfgOut); err != nil {
		t.Fatalf("node.configure: %v", err)
	}
	if err := peer.Call(ctx, "engine.use", map[string]any{"hosts": []string{}}, &cfgOut); err != nil {
		t.Fatalf("engine.use: %v", err)
	}

	// Wait briefly for the node's Codex home index to register the rollout fixtures without fixed sleeps.
	byID := map[string]proto.Session{}
	byThread := map[string]proto.Session{}
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		var resp struct {
			Sessions []proto.Session `json:"sessions"`
		}
		if err := peer.Call(ctx, "sessions.list", map[string]any{}, &resp); err != nil {
			t.Fatalf("sessions.list: %v", err)
		}
		clear(byID)
		clear(byThread)
		for _, s := range resp.Sessions {
			byID[s.SessionID] = s
			if s.SourceThreadID != "" {
				byThread[s.SourceThreadID] = s
			}
		}
		if _, ok1 := byThread[t3CodexID]; ok1 {
			if _, ok2 := byThread[unkCodexID]; ok2 {
				break
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for Codex rollouts in sessions.list (got %d sessions)", len(resp.Sessions))
		case <-tick.C:
		}
	}

	t3Claude, ok := byID[t3ClaudeID]
	if !ok {
		t.Fatalf("missing T3 Code Claude offline row %s (got %d sessions)", t3ClaudeID, len(byID))
	}
	if t3Claude.AgentSurface != transcript.SurfaceT3Code || t3Claude.Status != proto.StatusOffline || t3Claude.SourceKind != "" || t3Claude.Host != "" {
		t.Errorf("t3 claude row = {surface:%q status:%q source_kind:%q host:%q}, want surface=t3code offline empty source/host",
			t3Claude.AgentSurface, t3Claude.Status, t3Claude.SourceKind, t3Claude.Host)
	}

	cliClaude, ok := byID[cliClaudeID]
	if !ok {
		t.Fatalf("missing CLI Claude offline row %s", cliClaudeID)
	}
	if cliClaude.AgentSurface != transcript.SurfaceCLI {
		t.Errorf("cli claude discussing T3 Code got surface %q, want %q", cliClaude.AgentSurface, transcript.SurfaceCLI)
	}

	t3Codex, ok := byThread[t3CodexID]
	if !ok {
		t.Fatalf("missing T3 Code Codex row %s", t3CodexID)
	}
	if t3Codex.AgentSurface != transcript.SurfaceT3Code || t3Codex.AgentName != "T3 Code" || t3Codex.SourceKind != "codex_history" || t3Codex.Status != proto.StatusOffline || t3Codex.Host != "" {
		t.Errorf("t3 codex row = {surface:%q agent_name:%q source_kind:%q status:%q host:%q}",
			t3Codex.AgentSurface, t3Codex.AgentName, t3Codex.SourceKind, t3Codex.Status, t3Codex.Host)
	}

	unkCodex, ok := byThread[unkCodexID]
	if !ok {
		t.Fatalf("missing unknown-originator Codex row %s", unkCodexID)
	}
	if unkCodex.AgentSurface != "" {
		t.Errorf("unknown originator codex surface = %q, want empty", unkCodex.AgentSurface)
	}

	var hist historywire.Answer
	if err := peer.Call(ctx, "sessions.history", map[string]any{
		"since":  time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339Nano),
		"source": "codex",
	}, &hist); err != nil {
		t.Fatalf("sessions.history: %v", err)
	}
	histByThread := map[string]proto.Session{}
	for _, r := range hist.Rows {
		if r.Session.SourceThreadID != "" {
			histByThread[r.Session.SourceThreadID] = r.Session
		}
	}
	if h, ok := histByThread[t3CodexID]; !ok {
		t.Fatalf("missing T3 Code Codex history row %s", t3CodexID)
	} else if h.AgentSurface != transcript.SurfaceT3Code || h.AgentName != "T3 Code" {
		t.Errorf("t3 codex history = {surface:%q agent_name:%q}, want t3code / T3 Code", h.AgentSurface, h.AgentName)
	}
	if h, ok := histByThread[unkCodexID]; !ok {
		t.Fatalf("missing unknown Codex history row %s", unkCodexID)
	} else if h.AgentSurface != "" {
		t.Errorf("unknown codex history surface = %q, want empty", h.AgentSurface)
	}
}

func mustJSONString(t *testing.T, v string) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
