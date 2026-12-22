//go:build !windows

package cursoracptest_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/cursor"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

func setupInterruptedNode(t *testing.T, scenario, uuid string, onAsk func(proto.Interaction) proto.Resolution) (*standaloneHarness, string, string) {
	t.Helper()
	home := shortTempDir(t, "ca-int-")
	cursorHome := filepath.Join(home, ".cursor")
	workDir := filepath.Join(home, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	traceFile := filepath.Join(home, "trace.jsonl")
	useFakeCursorACP(t, cursorHome, scenario, uuid, traceFile)
	h := startStandaloneCursorNode(t, standaloneOpts{home: home, onInteraction: onAsk})
	return h, workDir, traceFile
}

func rpcCodeOf(err error) string {
	var re *rpc.Error
	if errors.As(err, &re) {
		return re.Code
	}
	return ""
}

func TestCursorACPMultiTurnConsecutiveInterruptsAndReplayConsistency(t *testing.T) {
	t.Cleanup(cursor.SetACPIdleTimeoutForTest(150 * time.Millisecond))

	uuid := "aaaaaaaa-1111-4222-8333-444444444444"
	h, workDir, traceFile := setupInterruptedNode(t, "normal", uuid, nil)

	var startRes struct {
		Session proto.Session `json:"session"`
	}
	h.mustCall("session.start", map[string]any{
		"cwd": workDir, "launcher": "cursor", "prompt": "UNCHECKPOINTED_STREAM_CANCEL turn1 prompt",
		"permission_mode": proto.ModeBypass,
	}, &startRes)
	sid := startRes.Session.SessionID

	waitUntil(t, 5*time.Second, "turn 1 working", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusWorking
	})
	h.waitForSessionDelta(sid, "partial-1 breakpoint-end")

	var intrRes struct {
		Settled bool `json:"settled"`
	}
	h.mustCall("session.interrupt", map[string]any{"session_id": sid}, &intrRes)
	if !intrRes.Settled {
		t.Fatal("interrupt 1 settled=false, want true")
	}
	waitUntil(t, 5*time.Second, "turn 1 idle", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusIdle
	})

	// Turn 2: also interrupted.
	h.mustCall("session.send", map[string]any{"session_id": sid, "text": "UNCHECKPOINTED_STREAM_CANCEL turn2 prompt"}, nil)
	waitUntil(t, 5*time.Second, "turn 2 working", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusWorking
	})
	h.waitForSessionDelta(sid, "partial-2 breakpoint-end")
	h.mustCall("session.interrupt", map[string]any{"session_id": sid}, &intrRes)
	if !intrRes.Settled {
		t.Fatal("interrupt 2 settled=false, want true")
	}
	waitUntil(t, 5*time.Second, "turn 2 idle", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusIdle
	})

	// Turn 3: completes normally and carries continuation context for both interrupted turns.
	h.mustCall("session.send", map[string]any{"session_id": sid, "text": "continue turn3"}, nil)
	waitUntil(t, 5*time.Second, "turn 3 done", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusDone
	})

	var turn3Prompt string
	for _, ev := range findTrace(t, traceFile, "session/prompt") {
		txt, _ := ev["text"].(string)
		if strings.Contains(txt, "continue turn3") {
			turn3Prompt = txt
		}
	}
	if !strings.Contains(turn3Prompt, "<persona-acp-interrupted>") ||
		!strings.Contains(turn3Prompt, "partial-1 breakpoint-end") ||
		!strings.Contains(turn3Prompt, "partial-2 breakpoint-end") {
		t.Fatalf("turn 3 continuation prompt missing interrupted context:\n%s", turn3Prompt)
	}

	// Verify session.items shows both interrupted turns + completed turn 3 cleanly without duplication.
	items := h.sessionItems(sid)
	var sawP1, sawP2, sawTurn3 int
	for _, it := range items {
		if it.Role == "assistant" && it.Kind == proto.KindText {
			if strings.Contains(it.Text, "partial-1 breakpoint-end") {
				sawP1++
			}
			if strings.Contains(it.Text, "partial-2 breakpoint-end") {
				sawP2++
			}
			if strings.Contains(it.Text, "echo:continue turn3") {
				sawTurn3++
			}
		}
	}
	if sawP1 != 1 || sawP2 != 1 || sawTurn3 != 1 {
		t.Fatalf("expected exactly 1 each of partial-1, partial-2, turn3; got (%d, %d, %d)", sawP1, sawP2, sawTurn3)
	}
}

func TestCursorACPPureToolCallInterrupted(t *testing.T) {
	uuid := "bbbbbbbb-1111-4222-8333-444444444444"
	h, workDir, traceFile := setupInterruptedNode(t, "normal", uuid, nil)

	var startRes struct {
		Session proto.Session `json:"session"`
	}
	h.mustCall("session.start", map[string]any{
		"cwd": workDir, "launcher": "cursor", "prompt": "UNCHECKPOINTED_TOOL_CANCEL run sleep",
		"permission_mode": proto.ModeBypass,
	}, &startRes)
	sid := startRes.Session.SessionID

	waitUntil(t, 5*time.Second, "tool working", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusWorking
	})
	h.waitForSessionTool(sid)
	h.mustCall("session.interrupt", map[string]any{"session_id": sid}, nil)
	waitUntil(t, 5*time.Second, "tool idle", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusIdle
	})

	h.mustCall("session.send", map[string]any{"session_id": sid, "text": "after stuck tool"}, nil)
	waitUntil(t, 5*time.Second, "follow-up done", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusDone
	})

	var turn2Prompt string
	for _, ev := range findTrace(t, traceFile, "session/prompt") {
		if txt, _ := ev["text"].(string); strings.Contains(txt, "after stuck tool") {
			turn2Prompt = txt
		}
	}
	if !strings.Contains(turn2Prompt, "<persona-acp-interrupted>") || !strings.Contains(turn2Prompt, "<interrupted-tools>Bash</interrupted-tools>") {
		t.Fatalf("expected interrupted tool call summary in follow-up prompt:\n%s", turn2Prompt)
	}
}

func TestCursorACPImageMessageInterruptedReplayNoDuplicate(t *testing.T) {
	uuid := "cccccccc-1111-4222-8333-444444444444"
	h, workDir, _ := setupInterruptedNode(t, "normal", uuid, nil)

	img := proto.Image{
		Mime: "image/png",
		Data: base64.StdEncoding.EncodeToString([]byte("fake-png-bytes")),
	}
	var startRes struct {
		Session proto.Session `json:"session"`
	}
	h.mustCall("session.start", map[string]any{
		"cwd": workDir, "launcher": "cursor", "prompt": "UNCHECKPOINTED_STREAM_CANCEL describe image",
		"images": []proto.Image{img}, "permission_mode": proto.ModeBypass,
	}, &startRes)
	sid := startRes.Session.SessionID

	waitUntil(t, 5*time.Second, "image turn working", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusWorking
	})
	h.waitForSessionDelta(sid, "partial-1 breakpoint-end")
	h.mustCall("session.interrupt", map[string]any{"session_id": sid}, nil)
	waitUntil(t, 5*time.Second, "image turn idle", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusIdle
	})

	h.mustCall("session.send", map[string]any{"session_id": sid, "text": "next turn after image"}, nil)
	waitUntil(t, 5*time.Second, "next turn done", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusDone
	})

	items := h.sessionItems(sid)
	var imgUsers int
	for _, it := range items {
		if it.Role == "user" && strings.Contains(it.Text, "describe image") {
			imgUsers++
		}
	}
	if imgUsers != 1 {
		t.Fatalf("expected exactly 1 interrupted image user item (no duplicate), got %d", imgUsers)
	}
}

func TestCursorACPEmptyPartialAndEmptyThinkingInterrupted(t *testing.T) {
	uuid := "dddddddd-1111-4222-8333-444444444444"
	h, workDir, traceFile := setupInterruptedNode(t, "normal", uuid, nil)

	var startRes struct {
		Session proto.Session `json:"session"`
	}
	h.mustCall("session.start", map[string]any{
		"cwd": workDir, "launcher": "cursor", "prompt": "UNCHECKPOINTED_EMPTY_CANCEL hello",
		"permission_mode": proto.ModeBypass,
	}, &startRes)
	sid := startRes.Session.SessionID

	waitUntil(t, 5*time.Second, "empty turn working", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusWorking
	})
	h.waitForSessionDelta(sid, " \t\n ")
	h.mustCall("session.interrupt", map[string]any{"session_id": sid}, nil)
	waitUntil(t, 5*time.Second, "empty turn idle", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusIdle
	})

	h.mustCall("session.send", map[string]any{"session_id": sid, "text": "follow up after empty partial"}, nil)
	waitUntil(t, 5*time.Second, "follow up done", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusDone
	})

	for _, ev := range findTrace(t, traceFile, "session/prompt") {
		if txt, _ := ev["text"].(string); strings.Contains(txt, "follow up after empty partial") {
			if strings.Contains(txt, "<assistant") {
				t.Fatalf("empty partial should not emit <assistant> tag:\n%s", txt)
			}
		}
	}
}

func TestCursorACPCancelTimeoutReclaimsStuckWorkerAndPreservesQueue(t *testing.T) {
	t.Cleanup(cursor.SetACPCancelSettleTimeoutForTest(150 * time.Millisecond))

	uuid := "eeeeeeee-1111-4222-8333-444444444444"
	h, workDir, traceFile := setupInterruptedNode(t, "normal", uuid, nil)

	var startRes struct {
		Session proto.Session `json:"session"`
	}
	h.mustCall("session.start", map[string]any{
		"cwd": workDir, "launcher": "cursor", "prompt": "HOLD_IGNORE_CANCEL stuck turn",
		"permission_mode": proto.ModeBypass,
	}, &startRes)
	sid := startRes.Session.SessionID

	waitUntil(t, 5*time.Second, "stuck turn working", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusWorking
	})
	h.waitForSessionDelta(sid, "stuck-partial-output")

	var sendRes struct {
		Queued bool `json:"queued"`
	}
	h.mustCall("session.send", map[string]any{"session_id": sid, "text": "queued after stuck cancel"}, &sendRes)
	if !sendRes.Queued {
		t.Fatal("expected queued=true while worker busy")
	}

	var intrRes struct {
		Settled bool `json:"settled"`
	}
	h.mustCall("session.interrupt", map[string]any{"session_id": sid}, &intrRes)
	if !intrRes.Settled {
		t.Fatal("expected settled=true after stuck worker reclaim")
	}

	waitUntil(t, 8*time.Second, "queued turn processed", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusDone && len(row.Queued) == 0
	})

	var hasReply bool
	for _, it := range h.sessionItems(sid) {
		if it.IsError {
			t.Fatalf("stuck cancel must settle without error bubble, got: %+v", it)
		}
		if it.Role == "assistant" && it.Kind == proto.KindText && strings.Contains(it.Text, "queued after stuck cancel") {
			hasReply = true
		}
	}
	if !hasReply {
		t.Fatal("queued message was not processed after stuck worker reclaim")
	}

	pids := map[int]bool{}
	for _, ev := range findTrace(t, traceFile, "spawn") {
		if pid, ok := ev["pid"].(float64); ok && pid > 0 {
			pids[int(pid)] = true
		}
	}
	if len(pids) < 2 {
		t.Fatalf("expected >= 2 distinct worker PIDs after stuck reclaim, got %v", pids)
	}
}

func TestCursorACPInterruptCancelsPendingCard(t *testing.T) {
	uuid := "ffffffff-1111-4222-8333-444444444444"
	cardUnblock := make(chan struct{})
	t.Cleanup(func() { close(cardUnblock) })
	h, workDir, traceFile := setupInterruptedNode(t, "normal", uuid, func(_ proto.Interaction) proto.Resolution {
		<-cardUnblock
		return proto.Resolution{Dismiss: true}
	})

	var startRes struct {
		Session proto.Session `json:"session"`
	}
	h.mustCall("session.start", map[string]any{
		"cwd": workDir, "launcher": "cursor", "prompt": "HOLD_ASK_CARD_CANCEL ask something",
		"permission_mode": proto.ModeDefault,
	}, &startRes)
	sid := startRes.Session.SessionID

	waitUntil(t, 5*time.Second, "session blocked on ask card", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusBlocked
	})

	h.mustCall("session.interrupt", map[string]any{"session_id": sid}, nil)
	waitUntil(t, 5*time.Second, "session idle after interrupt", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusIdle
	})

	waitUntil(t, 5*time.Second, "ask card cancelled outcome", func() bool {
		for _, ev := range findTrace(t, traceFile, "ask_card_outcome") {
			if res, _ := ev["result"].(string); strings.Contains(res, `"cancelled"`) {
				return true
			}
		}
		return false
	})

	var foundCancelNotify bool
	for _, ev := range h.snapshotNotifies() {
		if ev.Method == "interaction.cancel" {
			foundCancelNotify = true
			break
		}
	}
	if !foundCancelNotify {
		t.Fatal("expected interaction.cancel notification to withdraw pending card")
	}
}

func TestCursorACPMissingStoreDBFirstTurnRecoveryAndIdleSuppression(t *testing.T) {
	t.Cleanup(cursor.SetACPIdleTimeoutForTest(120 * time.Millisecond))

	uuid := "12345678-1111-4222-8333-444444444444"
	home := shortTempDir(t, "ca-nostore-")
	cursorHome := filepath.Join(home, ".cursor")
	workDir := filepath.Join(home, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	traceFile := filepath.Join(home, "trace.jsonl")
	useFakeCursorACP(t, cursorHome, "no_store_db_until_complete", uuid, traceFile)
	h := startStandaloneCursorNode(t, standaloneOpts{home: home})

	var startRes struct {
		Session proto.Session `json:"session"`
	}
	h.mustCall("session.start", map[string]any{
		"cwd": workDir, "launcher": "cursor", "prompt": "UNCHECKPOINTED_STREAM_CANCEL first turn no store",
		"permission_mode": proto.ModeBypass,
	}, &startRes)
	sid := startRes.Session.SessionID

	waitUntil(t, 5*time.Second, "first turn working", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusWorking
	})
	h.waitForSessionDelta(sid, "partial-1 breakpoint-end")
	h.mustCall("session.interrupt", map[string]any{"session_id": sid}, nil)
	waitUntil(t, 5*time.Second, "first turn idle", func() bool {
		row := h.findSessionRow(sid)
		return row != nil && row.Status == proto.StatusIdle
	})

	storeDB := filepath.Join(cursor.ECursorACPSessionsRoot(home), uuid, "store.db")
	if _, err := os.Stat(storeDB); !os.IsNotExist(err) {
		t.Fatalf("expected store.db not to exist yet, stat err=%v", err)
	}

	// Wait > 2.5x idle timeout: worker must NOT be idle-reclaimed while uncheckpointed.
	time.Sleep(320 * time.Millisecond) // sleep-ok: negative timer assertion verifying 120ms idle reclaim stays suppressed for >2.5x timeout while store.db is uncheckpointed
	spawnsBefore := len(findTrace(t, traceFile, "spawn"))
	if spawnsBefore != 1 {
		t.Fatalf("spawns before cold restart = %d, want 1", spawnsBefore)
	}

	// Simulate real cold restart: stop first standalone node and start a fresh node on the same home/dir.
	h.stop()
	h2 := startStandaloneCursorNode(t, standaloneOpts{home: home})

	// View endpoint (session.items) restores sidecar bubbles gracefully without failing.
	items := h2.sessionItems(sid)
	var hasUser, hasAsst bool
	var firstID string
	for _, it := range items {
		if firstID == "" {
			firstID = it.ID
		}
		if it.Role == "user" && it.Kind == proto.KindText && strings.Contains(it.Text, "first turn no store") {
			hasUser = true
		}
		if it.Role == "assistant" && it.Kind == proto.KindText && strings.Contains(it.Text, "partial-1 breakpoint-end") {
			hasAsst = true
		}
	}
	if !hasUser || !hasAsst {
		b, _ := json.Marshal(items)
		t.Fatalf("missing store.db view did not restore sidecar bubbles: %s", string(b))
	}
	h2.mustCall("session.item", map[string]any{"session_id": sid, "item_id": firstID}, nil)

	// Send endpoint maps missing store.db to recoverable cursor_acp_store_missing.
	_, sendErr := h2.callRaw("session.send", map[string]any{"session_id": sid, "text": "try sending on missing store"})
	if rpcCodeOf(sendErr) != cursor.ECodeCursorACPStoreMissing {
		t.Fatalf("session.send on missing store.db err = %v (code=%q), want %q", sendErr, rpcCodeOf(sendErr), cursor.ECodeCursorACPStoreMissing)
	}
}
