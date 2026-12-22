package cursor

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

type fakeAssistantRestoreHost struct {
	enabled       bool
	rootsPath     string
	authoritative map[string]bool
	cwds          map[string]string
}

func (h *fakeAssistantRestoreHost) CursorACPEnabled() bool           { return h.enabled }
func (h *fakeAssistantRestoreHost) CursorAssistantRootsPath() string { return h.rootsPath }
func (h *fakeAssistantRestoreHost) IsAuthoritativeCursorAssistantSession(sid string) bool {
	return h.enabled && h.authoritative[sid]
}
func (h *fakeAssistantRestoreHost) CursorAssistantSessionCwd(sid string) string { return h.cwds[sid] }

type fakeReadonlyHost struct {
	enabled           bool
	dispatchReadonly  map[string]bool
	assistantBound    map[int]string
	isAssistantSess   map[string]bool
	runtimePIDSession map[int]string
}

func (h *fakeReadonlyHost) CursorACPEnabled() bool { return h.enabled }
func (h *fakeReadonlyHost) IsSessionDispatchReadonly(sid string) bool {
	return h.dispatchReadonly[sid]
}
func (h *fakeReadonlyHost) VerifyMCPAssistantLineage(pid int, assistantSID string) bool {
	return h.assistantBound[pid] == assistantSID
}
func (h *fakeReadonlyHost) IsAssistantOrRuntimeAssistant(sid string) bool {
	return h.isAssistantSess[sid]
}
func (h *fakeReadonlyHost) VerifyRuntimeSessionPID(sid string, pid int) bool {
	return h.runtimePIDSession[pid] == sid
}

func TestWithAssistantCap(t *testing.T) {
	in := []proto.Launcher{
		{Name: "cursor", Agent: "cursor", Assistant: false},
		{Name: "ext-cursor", Agent: "cursor", Source: proto.SourceRuntime, Assistant: false},
		{Name: "claude", Agent: "claude", Assistant: true},
	}
	on := WithAssistantCap(in, true)
	if !on[0].Assistant || on[1].Assistant || !on[2].Assistant {
		t.Fatalf("WithAssistantCap(true) = %+v", on)
	}
	off := WithAssistantCap(on, false)
	if off[0].Assistant || off[1].Assistant || !off[2].Assistant {
		t.Fatalf("WithAssistantCap(false) = %+v", off)
	}
}

func TestAssistantRootStoreRegisterPromoteUnregisterAndConflict(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "run", AssistantRootsFile)
	sid := IDPrefix + "11111111-2222-4333-8444-555555555555"
	pending := AssistantPendingPrefix + "deadbeef"

	host := &fakeAssistantRestoreHost{
		enabled:       true,
		rootsPath:     path,
		authoritative: map[string]bool{sid: true},
		cwds:          map[string]string{sid: dir},
	}
	store := &AssistantRootStore{
		selfPIDFn:   func() int { return 5000 },
		startMarkFn: func(int) string { return "linux:123456" },
	}
	store.SetAuthorityReady(true)

	// Disabled host fails closed.
	host.enabled = false
	if err := store.Register(host, 6001, pending, dir, func() bool { return true }); !errors.Is(err, ErrAssistantDisabled) {
		t.Fatalf("Register disabled = %v, want ErrAssistantDisabled", err)
	}
	host.enabled = true

	// Dead/invalid PID fails closed.
	if err := store.Register(host, 6001, pending, dir, func() bool { return false }); !errors.Is(err, ErrAssistantInvalid) {
		t.Fatalf("Register dead = %v, want ErrAssistantInvalid", err)
	}

	// Register pending root does not persist yet.
	if err := store.Register(host, 6001, pending, dir, func() bool { return true }); err != nil {
		t.Fatalf("Register pending: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("pending root must not be persisted to %s", path)
	}

	// Conflicting live session on same PID fails closed.
	if err := store.Register(host, 6001, IDPrefix+"99999999-2222-4333-8444-555555555555", dir, func() bool { return true }); err == nil {
		t.Fatal("expected conflict error when re-binding live PID to another session")
	}

	// Promote pending -> real SID persists atomically.
	if err := store.Promote(host, 6001, pending, sid); err != nil {
		t.Fatalf("Promote: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("promoted root should persist to %s: %v", path, err)
	}

	// CollectLocalRoots and CollectCallerRoots expose the promoted root.
	var gotLocal, gotCaller string
	store.CollectLocalRoots(true, func(pid int, s, _ string) {
		if pid == 6001 {
			gotLocal = s
		}
	})
	store.CollectCallerRoots(true, func(pid int, s, cwd, _ string) {
		if pid == 6001 && cwd == dir {
			gotCaller = s
		}
	})
	if gotLocal != sid || gotCaller != sid {
		t.Fatalf("collected local=%q caller=%q, want %q", gotLocal, gotCaller, sid)
	}

	// Unregister removes binding and disk file.
	store.Unregister(host, 6001)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("Unregister should remove empty roots file %s", path)
	}
}

func TestAssistantRootStoreRebindVerificationMatrix(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "run", AssistantRootsFile)
	sid := IDPrefix + "aaaaaaaa-1111-4222-8333-444444444444"
	workDir := filepath.Join(dir, "work")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}

	writeRoots := func(raw []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	marshalRec := func(rec assistantRootRecord) []byte {
		b, _ := json.Marshal(assistantRootsSnapshot{Version: AssistantRootsVersion, Roots: []assistantRootRecord{rec}})
		return b
	}

	const (
		selfPID   = 5000
		workerPID = 6001
		goodMark  = "linux:998877"
	)

	// 1. Authority-ready gate: Restore before authorityReady=true must NOT prune valid persisted file.
	validRec := assistantRootRecord{
		SessionID:          sid,
		AssistantSessionID: sid,
		PID:                workerPID,
		StartMark:          goodMark,
		NodePID:            selfPID,
		Cwd:                workDir,
	}
	writeRoots(marshalRec(validRec))
	host := &fakeAssistantRestoreHost{
		enabled:       true,
		rootsPath:     path,
		authoritative: map[string]bool{sid: true},
		cwds:          map[string]string{sid: workDir},
	}
	var killedPID int
	store := &AssistantRootStore{
		selfPIDFn: func() int { return selfPID },
		parentPIDFn: func(pid int) (int, error) {
			if pid == workerPID {
				return selfPID, nil
			}
			return 1, nil
		},
		startMarkFn: func(pid int) string {
			if pid == workerPID {
				return goodMark
			}
			return ""
		},
		terminatePIDFn: func(pid int, _ string) error { killedPID = pid; return nil },
	}
	// Before authority ready, Restore is a no-op and preserves the file.
	store.Restore(host)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("Restore before authorityReady must preserve %s: %v", path, err)
	}

	// Once authority is ready, Restore adopts the verified root and ReclaimAdopted terminates it cleanly.
	store.SetAuthorityReady(true)
	store.Restore(host)
	if _, hasRec := store.RecoveryOf(sid); hasRec {
		t.Fatal("valid adopted root should have no recovery error")
	}
	ok, reason := store.ReclaimAdopted(host, sid, workerPID)
	if !ok || reason != "" || killedPID != workerPID {
		t.Fatalf("ReclaimAdopted = (%v, %q, killed=%d), want (true, '', %d)", ok, reason, killedPID, workerPID)
	}

	// 2. PID reuse (start-mark mismatch) fails closed and records start_mark_mismatch recovery state.
	writeRoots(marshalRec(validRec))
	storeMismatch := &AssistantRootStore{
		selfPIDFn:   func() int { return selfPID },
		parentPIDFn: func(pid int) (int, error) { return selfPID, nil },
		startMarkFn: func(int) string { return "linux:555555" },
	}
	storeMismatch.SetAuthorityReady(true)
	storeMismatch.Restore(host)
	st, has := storeMismatch.RecoveryOf(sid)
	if !has || st.Reason != "start_mark_mismatch" || st.CanCloseReload {
		t.Fatalf("PID reuse recovery = (%+v, %v), want start_mark_mismatch canClose=false", st, has)
	}

	// 3. Lineage mismatch (reparented to init/PID 1) fails closed with lineage_mismatch.
	writeRoots(marshalRec(validRec))
	storeLineage := &AssistantRootStore{
		selfPIDFn:   func() int { return selfPID },
		parentPIDFn: func(int) (int, error) { return 1, nil },
		startMarkFn: func(int) string { return goodMark },
	}
	storeLineage.SetAuthorityReady(true)
	storeLineage.Restore(host)
	st, has = storeLineage.RecoveryOf(sid)
	if !has || st.Reason != "lineage_mismatch" || st.CanCloseReload {
		t.Fatalf("lineage mismatch recovery = (%+v, %v), want lineage_mismatch canClose=false", st, has)
	}

	// 4. Ordinary non-assistant session never hot-upgraded.
	writeRoots(marshalRec(validRec))
	nonAsstHost := &fakeAssistantRestoreHost{enabled: true, rootsPath: path, authoritative: map[string]bool{}}
	storeNonAsst := &AssistantRootStore{
		selfPIDFn:   func() int { return selfPID },
		parentPIDFn: func(int) (int, error) { return selfPID, nil },
		startMarkFn: func(int) string { return goodMark },
	}
	storeNonAsst.SetAuthorityReady(true)
	storeNonAsst.Restore(nonAsstHost)
	var leaked bool
	storeNonAsst.CollectLocalRoots(true, func(int, string, string) { leaked = true })
	if leaked {
		t.Fatal("non-assistant session must never be adopted into local roots")
	}

	// 5. Tampered cwd fails closed with cwd_mismatch, malformed JSON pruned cleanly.
	badCwdRec := validRec
	badCwdRec.Cwd = "/tmp/other-dir"
	writeRoots(marshalRec(badCwdRec))
	storeCwd := &AssistantRootStore{
		selfPIDFn:   func() int { return selfPID },
		parentPIDFn: func(int) (int, error) { return selfPID, nil },
		startMarkFn: func(int) string { return goodMark },
	}
	storeCwd.SetAuthorityReady(true)
	storeCwd.Restore(host)
	st, has = storeCwd.RecoveryOf(sid)
	if !has || st.Reason != "cwd_mismatch" || !st.CanCloseReload {
		t.Fatalf("cwd mismatch recovery = (%+v, %v), want cwd_mismatch canClose=true", st, has)
	}

	writeRoots([]byte("{corrupt-json"))
	storeCwd.Restore(host)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("corrupt persistence file should be pruned")
	}
}

func TestVerifyReadonlyReportBoundMatrix(t *testing.T) {
	sid := IDPrefix + "22222222-3333-4444-8555-666666666666"
	asstSID := IDPrefix + "33333333-4444-4555-8666-777777777777"

	host := &fakeReadonlyHost{
		enabled:           true,
		dispatchReadonly:  map[string]bool{sid: true, asstSID: true},
		assistantBound:    map[int]string{7001: asstSID},
		isAssistantSess:   map[string]bool{asstSID: true},
		runtimePIDSession: map[int]string{7002: sid},
	}

	// Non-readonly fails closed.
	if VerifyReadonlyReportBound(&fakeReadonlyHost{enabled: true, runtimePIDSession: map[int]string{7002: sid}}, sid, "", 7002, false) {
		t.Fatal("non-readonly session must fail closed")
	}
	// Bound assistant exact match passes; spoofed SID or disabled cursor-acp fails closed.
	if !VerifyReadonlyReportBound(host, asstSID, asstSID, 7001, false) {
		t.Fatal("bound readonly assistant should verify")
	}
	if VerifyReadonlyReportBound(host, asstSID, "forged-sid", 7001, true) {
		t.Fatal("spoofed assistantSessionID must fail closed")
	}
	host.enabled = false
	if VerifyReadonlyReportBound(host, asstSID, asstSID, 7001, true) {
		t.Fatal("disabled cursor-acp assistant must fail closed")
	}
	host.enabled = true

	// Assistant session cannot bypass mcpAssistantOf via empty assistantSessionID.
	if VerifyReadonlyReportBound(host, asstSID, "", 7002, true) {
		t.Fatal("assistant session must not bypass assistant lineage check via empty assistantSessionID")
	}

	// Dispatched child session verified by runtime PID ownership; wrong PID fails closed.
	if !VerifyReadonlyReportBound(host, sid, "", 7002, false) {
		t.Fatal("bound readonly dispatched child should verify")
	}
	if VerifyReadonlyReportBound(host, sid, "", 9999, true) {
		t.Fatal("wrong worker PID must fail closed")
	}
}
