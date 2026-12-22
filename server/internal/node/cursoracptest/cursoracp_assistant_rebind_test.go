//go:build !windows

package cursoracptest_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/cursor"
	"github.com/nwverse/persona/server/internal/procinfo"
	"github.com/nwverse/persona/server/internal/proto"
)

func startSleepWorker(t *testing.T) (*exec.Cmd, int, string) {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sleep helper: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	pid := cmd.Process.Pid
	mark := procinfo.StartMark(pid)
	if mark == "" {
		t.Skip("platform reports no process start mark")
	}
	return cmd, pid, mark
}

func writeFakeDiskSession(t *testing.T, cursorHome, uuid, cwd string) string {
	t.Helper()
	dir := filepath.Join(cursorHome, cursor.ECursorACPSessionsDir, uuid)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir acp session dir: %v", err)
	}
	meta, err := json.Marshal(cursor.ECursorACPMeta{
		SchemaVersion: 1,
		Cwd:           cwd,
		Title:         "Cursor Assistant Rebind Test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), meta, 0o600); err != nil {
		t.Fatal(err)
	}
	storeDB := filepath.Join(dir, "store.db")
	if err := os.WriteFile(storeDB, []byte("sqlite-placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	return storeDB
}

func writePersistedRootsFile(t *testing.T, nodeDir string, snap map[string]any) {
	t.Helper()
	path := filepath.Join(nodeDir, "run", cursor.AssistantRootsFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCursorAssistantRebindEndToEndAfterStandaloneRestart(t *testing.T) {
	const fixedUUID = "44444444-5555-4666-8777-888888888888"
	const sid = cursor.IDPrefix + fixedUUID

	home := shortTempDir(t, "ca-reb-")
	dir := filepath.Join(home, ".persona")
	cursorHome := filepath.Join(home, ".cursor")
	assistantDir := filepath.Join(home, ".persona", "assistant")
	if err := os.MkdirAll(assistantDir, 0o700); err != nil {
		t.Fatal(err)
	}
	storeDB := writeFakeDiskSession(t, cursorHome, fixedUUID, assistantDir)

	// Start a real surviving child process with PPID == os.Getpid() and real OS start mark.
	oldCmd, oldPID, oldStart := startSleepWorker(t)

	// Persist the promoted root binding as the pre-exec node would have written it.
	writePersistedRootsFile(t, dir, map[string]any{
		"version": cursor.AssistantRootsVersion,
		"roots": []map[string]any{{
			"session_id":           sid,
			"assistant_session_id": sid,
			"pid":                  oldPID,
			"start_mark":           oldStart,
			"node_pid":             os.Getpid(),
			"cwd":                  assistantDir,
			"updated_at":           time.Now().UTC().Format(time.RFC3339),
		}},
	})

	// Simulate store.db still held by oldPID until reclaimed during cold-reload.
	var oldAlive atomic.Bool
	oldAlive.Store(true)
	t.Cleanup(cursor.ESetCursorACPExternalOpen(func(db string, _ int) (int, bool) {
		if filepath.Clean(db) == filepath.Clean(storeDB) && oldAlive.Load() {
			return oldPID, true
		}
		return 0, false
	}))

	traceFile := filepath.Join(home, "rebind-trace.jsonl")
	useFakeCursorAssistant(t, cursorHome, fixedUUID, traceFile, "", "", true)

	// Start restarted standalone node with hub state.load returning RuntimeAssistant=true.
	h := startStandaloneCursorNode(t, standaloneOpts{
		home: home,
		dir:  dir,
		stateSessions: map[string]any{
			sid: map[string]any{
				"launcher":          "cursor",
				"cwd":               assistantDir,
				"runtime_assistant": true,
				"is_main":           true,
				"origin":            "user",
				"origin_known":      true,
			},
		},
		isAssistant: func(id string) bool {
			return id == sid || strings.HasPrefix(id, cursor.AssistantPendingPrefix)
		},
	})

	// Reap oldCmd as soon as the node reclaims it so external-open clears cleanly.
	go func() {
		_ = oldCmd.Wait()
		oldAlive.Store(false)
	}()

	// 1. Post-restart session.items read must reclaim & cold-load cleanly without 409.
	var itemsOut struct {
		Items []proto.Item `json:"items"`
	}
	h.mustCall("session.items", map[string]any{"session_id": sid}, &itemsOut)

	// 2. Follow-up assistant.send runs session/prompt on the rebound assistant session without 409.
	h.mustCall("assistant.send", map[string]any{
		"session_id": sid,
		"text":       "continue after exec restart",
		"is_main":    true,
	}, nil)

	waitTrace(t, traceFile, "session/load", 1)
	waitTrace(t, traceFile, "session/prompt", 1)

	loadEntry := findTrace(t, traceFile, "session/load")[0]
	newPID := int(loadEntry["pid"].(float64))
	if newPID <= 1 || newPID == oldPID {
		t.Fatalf("expected fresh worker PID after session/load, got %d (old=%d)", newPID, oldPID)
	}

	// Verify fresh worker's MCP child authenticated cleanly on the hub.
	waitUntil(t, 5*time.Second, "authenticated hub MCP call after rebind", func() bool {
		for _, c := range h.snapshotMCPCalls() {
			if c.Name == "task_list" && c.Assistant {
				return true
			}
		}
		return false
	})
}

func TestCursorAssistantOrdinarySessionNeverHotUpgradedAndCloseCleanup(t *testing.T) {
	const ordUUID = "55555555-6666-4777-8888-999999999999"
	const ordSID = cursor.IDPrefix + ordUUID

	home := shortTempDir(t, "ca-ord-")
	dir := filepath.Join(home, ".persona")
	cursorHome := filepath.Join(home, ".cursor")
	workDir := filepath.Join(home, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFakeDiskSession(t, cursorHome, ordUUID, workDir)

	// Persist a tampered root claiming ordSID, while hub state marks ordSID as ordinary (runtime_assistant=false).
	_, fakePID, fakeStart := startSleepWorker(t)
	writePersistedRootsFile(t, dir, map[string]any{
		"version": cursor.AssistantRootsVersion,
		"roots": []map[string]any{{
			"session_id":           ordSID,
			"assistant_session_id": ordSID,
			"pid":                  fakePID,
			"start_mark":           fakeStart,
			"node_pid":             os.Getpid(),
			"cwd":                  workDir,
			"updated_at":           time.Now().UTC().Format(time.RFC3339),
		}},
	})

	h := startStandaloneCursorNode(t, standaloneOpts{
		home: home,
		dir:  dir,
		stateSessions: map[string]any{
			ordSID: map[string]any{
				"launcher":          "cursor",
				"cwd":               workDir,
				"runtime_assistant": false,
			},
		},
	})

	// Ordinary session must NEVER be hot-upgraded into an assistant session via assistant.send.
	_, err := h.callRaw("assistant.send", map[string]any{
		"session_id": ordSID,
		"launcher":   "cursor",
		"text":       "attempt hot upgrade",
	})
	if err == nil {
		t.Fatal("assistant.send hot-upgraded an ordinary Cursor session, want refusal")
	}

	// session.close must complete cleanly and clean up any persisted state without hanging.
	h.mustCall("session.close", map[string]any{"session_id": ordSID}, nil)
}
