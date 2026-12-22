//go:build !windows

package cursoracptest_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/cursor"
	"github.com/nwverse/persona/server/internal/nodeclient"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestCursorHookSocketPaneLessPreCompactEndToEnd(t *testing.T) {
	home := shortTempDir(t, "ca-ctx-")
	cursorHome := filepath.Join(home, ".cursor")
	workDir := filepath.Join(home, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	uuid := "d347d7ba-2fc0-455e-b4b4-cc1af2b96f96"
	traceFile := filepath.Join(home, "trace.jsonl")
	useFakeCursorACP(t, cursorHome, "normal", uuid, traceFile)
	h := startStandaloneCursorNode(t, standaloneOpts{home: home})

	// Start a live Cursor ACP session.
	var startRes struct {
		Session proto.Session `json:"session"`
	}
	h.mustCall("session.start", map[string]any{
		"cwd":             workDir,
		"launcher":        "cursor",
		"prompt":          "hello context",
		"permission_mode": proto.ModeBypass,
	}, &startRes)
	sid := startRes.Session.SessionID
	waitUntil(t, 5*time.Second, "turn done", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusDone
	})

	// Deliver pane-less PreCompact over the real node.sock using nodeclient.RunCursorHook.
	raw := `{"conversation_id":"` + uuid + `","trigger":"auto","context_usage_percent":90.2,"context_tokens":180400,"context_window_size":200000,"message_count":40,"messages_to_compact":28,"is_first_compaction":true}`
	var out strings.Builder
	nodeclient.RunCursorHook(h.ctx, []string{"PreCompact"}, strings.NewReader(raw), &out, func(k string) string {
		if k == "PERSONA_HOME" {
			return h.dir
		}
		return ""
	})

	// Verify session.info surfaces compactions and last_compaction.
	var info map[string]any
	h.mustCall("session.info", map[string]any{"session_id": sid}, &info)
	if comp, _ := info["compactions"].(float64); int(comp) != 1 {
		t.Fatalf("session.info compactions = %v, want 1 (info=%+v)", info["compactions"], info)
	}
	last, _ := info["last_compaction"].(map[string]any)
	if last == nil || last["trigger"] != "auto" {
		t.Fatalf("session.info last_compaction = %+v", last)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "run", cursor.PreCompactSnapshotsFile)); err != nil {
		t.Fatalf("persisted precompact snapshots missing: %v", err)
	}

	// Non-preCompact pane-less hook must still be rejected cleanly (not persisted as pane report).
	out.Reset()
	nodeclient.RunCursorHook(h.ctx, []string{"stop"}, strings.NewReader(`{"conversation_id":"`+uuid+`"}`), &out, func(k string) string {
		if k == "PERSONA_HOME" {
			return h.dir
		}
		return ""
	})
	var info2 map[string]any
	h.mustCall("session.info", map[string]any{"session_id": sid}, &info2)
	if comp, _ := info2["compactions"].(float64); int(comp) != 1 {
		t.Fatalf("pane-less stop modified compactions: %+v", info2)
	}

	// Verify compaction notice item appears in session.items.
	items := h.sessionItems(sid)
	var sawCompact bool
	for _, it := range items {
		if it.Kind == proto.KindNotice && it.Compact != nil && it.Compact.PreTokens == 180400 {
			sawCompact = true
		}
	}
	if !sawCompact {
		b, _ := json.Marshal(items)
		t.Fatalf("expected compaction notice in session.items, got %s", strings.TrimSpace(string(b)))
	}
}
