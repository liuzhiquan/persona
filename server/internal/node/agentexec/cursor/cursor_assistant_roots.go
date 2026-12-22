package cursor

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/procinfo"
)

// Cursor ACP assistant root PID binding, post-restart rebind recovery, and read-only report
// caller verification. The Node passes a thin host interface supplying hub-backed authority
// state and runtime registry checks; this package owns all persistence, OS identity checks,
// and fail-closed state transitions without importing internal/node.

const (
	AssistantRootsVersion = 1
	AssistantRootsFile    = "cursor-assistant-roots.json"
	assistantRootsMaxSize = 256 << 10
	assistantReclaimWait  = 2 * time.Second
)

var ErrAssistantInvalid = errors.New("invalid cursor assistant root binding")

type assistantRoot struct {
	sessionID string
	cwd       string
	start     string
	alive     func() bool
	adopted   bool
}

type assistantRootRecord struct {
	SessionID          string `json:"session_id"`
	AssistantSessionID string `json:"assistant_session_id"`
	PID                int    `json:"pid"`
	StartMark          string `json:"start_mark"`
	NodePID            int    `json:"node_pid"`
	Cwd                string `json:"cwd"`
	UpdatedAt          string `json:"updated_at"`
}

type assistantRootsSnapshot struct {
	Version int                   `json:"version"`
	Roots   []assistantRootRecord `json:"roots"`
}

// AssistantRestoreHost supplies Node-owned authority facts needed to verify and restore
// persisted Cursor ACP assistant worker roots without coupling agentexec/cursor to node.
type AssistantRestoreHost interface {
	CursorACPEnabled() bool
	CursorAssistantRootsPath() string
	IsAuthoritativeCursorAssistantSession(sessionID string) bool
	CursorAssistantSessionCwd(sessionID string) string
}

// ReadonlyReportHost supplies Node-owned session and runtime ownership checks needed to
// authorize narrow read-only internal report auto-approval in plan mode.
type ReadonlyReportHost interface {
	CursorACPEnabled() bool
	IsSessionDispatchReadonly(sessionID string) bool
	VerifyMCPAssistantLineage(workerPID int, assistantSessionID string) bool
	IsAssistantOrRuntimeAssistant(sessionID string) bool
	VerifyRuntimeSessionPID(sessionID string, workerPID int) bool
}

// AssistantBridgeHost combines the callbacks needed by WireAssistantBridge so the node's
// cursoracp_bridge_wire.go keeps a single thin seam instead of per-callback glue.
type AssistantBridgeHost interface {
	AssistantRestoreHost
	ReadonlyReportHost
	NodeInfo() (bin, dir string)
	PreCompactPath() string
	PreCompactStore() *PreCompactStore
	AssistantRootStore() *AssistantRootStore
	ContextWindowLookup(model string, recorded, used int) int
}

// WireAssistantBridge binds a live ACPBridge to its Node-provided AssistantBridgeHost and
// triggers authority-gated root restoration if a host is already attached.
func WireAssistantBridge(b *ACPBridge, current func() AssistantBridgeHost) {
	b.SetNodeInfo(func() (bin, dir string) {
		if h := current(); h != nil {
			return h.NodeInfo()
		}
		return "", ""
	})
	b.SetAssistantEnabled(func() bool {
		if h := current(); h != nil {
			return h.CursorACPEnabled()
		}
		return false
	})
	b.SetBindAssistantRoot(func(pid int, assistantSessionID, cwd string, alive func() bool) error {
		h := current()
		if h == nil {
			return ErrAssistantDisabled
		}
		return h.AssistantRootStore().Register(h, pid, assistantSessionID, cwd, alive)
	})
	b.SetPromoteAssistantRoot(func(pid int, fromSessionID, toSessionID string) error {
		h := current()
		if h == nil {
			return ErrAssistantDisabled
		}
		return h.AssistantRootStore().Promote(h, pid, fromSessionID, toSessionID)
	})
	b.SetUnbindAssistantRoot(func(pid int) {
		if h := current(); h != nil {
			h.AssistantRootStore().Unregister(h, pid)
		}
	})
	b.SetVerifyReadonlyReportCaller(func(sessionID, assistantSessionID string, workerPID int, dispatchReadonly bool) bool {
		h := current()
		if h == nil {
			return false
		}
		return VerifyReadonlyReportBound(h, sessionID, assistantSessionID, workerPID, dispatchReadonly)
	})
	b.SetIsRuntimeAssistant(func(sessionID string) bool {
		if h := current(); h != nil {
			return h.IsAuthoritativeCursorAssistantSession(sessionID)
		}
		return false
	})
	b.SetReclaimAdoptedAssistantWorker(func(sessionID string, extPID int) (bool, string) {
		h := current()
		if h == nil {
			return false, "assistant_disabled"
		}
		return h.AssistantRootStore().ReclaimAdopted(h, sessionID, extPID)
	})
	b.SetCloseAdoptedAssistantWorker(func(sessionID string) {
		if h := current(); h != nil {
			h.AssistantRootStore().CloseAdopted(h, sessionID)
		}
	})
	b.SetAssistantRecoveryState(func(sessionID string) (AssistantRecoveryState, bool) {
		if h := current(); h != nil {
			return h.AssistantRootStore().RecoveryOf(sessionID)
		}
		return AssistantRecoveryState{}, false
	})
	b.SetMarkAssistantRecovery(func(sessionID string, st AssistantRecoveryState) {
		if h := current(); h != nil {
			h.AssistantRootStore().SetRecovery(sessionID, st)
		}
	})
	b.SetClearAssistantRecovery(func(sessionID string) {
		if h := current(); h != nil {
			h.AssistantRootStore().ClearRecovery(sessionID)
		}
	})
	b.SetPreCompactSnapshot(func(conv string) (PreCompactSnapshot, bool) {
		if h := current(); h != nil {
			if st := h.PreCompactStore(); st != nil {
				return st.Get(h.PreCompactPath(), conv)
			}
		}
		return PreCompactSnapshot{}, false
	})
	b.SetContextWindowLookup(func(model string, recorded, used int) int {
		if h := current(); h != nil {
			return h.ContextWindowLookup(model, recorded, used)
		}
		return 0
	})
	if h := current(); h != nil {
		h.AssistantRootStore().Restore(h)
	}
}

// AssistantRootStore owns live and adopted Cursor ACP assistant worker PID bindings,
// post-restart recovery state, and disk persistence under <node-dir>/run/cursor-assistant-roots.json.
type AssistantRootStore struct {
	mu             sync.Mutex
	roots          map[int]assistantRoot
	recovery       map[string]AssistantRecoveryState
	authorityReady atomic.Bool
	persistMu      sync.Mutex

	// Optional test overrides (nil uses OS helpers).
	selfPIDFn      func() int
	parentPIDFn    func(int) (int, error)
	startMarkFn    func(int) string
	terminatePIDFn func(int, string) error
}

// SetAuthorityReady marks whether hub-backed sessionState has been loaded.
func (s *AssistantRootStore) SetAuthorityReady(ready bool) {
	s.authorityReady.Store(ready)
}

// AuthorityReady reports whether hub-backed sessionState has been loaded.
func (s *AssistantRootStore) AuthorityReady() bool {
	return s.authorityReady.Load()
}

func (s *AssistantRootStore) selfPID() int {
	if s.selfPIDFn != nil {
		return s.selfPIDFn()
	}
	return os.Getpid()
}

func (s *AssistantRootStore) parentPIDFunc() func(int) (int, error) {
	if s.parentPIDFn != nil {
		return s.parentPIDFn
	}
	return procinfo.Parent
}

func (s *AssistantRootStore) startMarkOf(pid int) string {
	if s.startMarkFn != nil {
		return s.startMarkFn(pid)
	}
	return procinfo.StartMark(pid)
}

func (s *AssistantRootStore) terminatePID(pid int, canonicalStart string) error {
	if s.terminatePIDFn != nil {
		return s.terminatePIDFn(pid, canonicalStart)
	}
	return terminateAssistantWorkerPID(pid, canonicalStart)
}

// CollectLocalRoots invokes fn for every live bound Cursor assistant worker root.
func (s *AssistantRootStore) CollectLocalRoots(enabled bool, fn func(pid int, sessionID, start string)) {
	if s == nil || !enabled {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for pid, r := range s.roots {
		if pid <= 1 || r.sessionID == "" || r.alive == nil || !r.alive() {
			continue
		}
		fn(pid, r.sessionID, r.start)
	}
}

// CollectCallerRoots invokes fn for every live bound Cursor assistant worker root that has a cwd.
func (s *AssistantRootStore) CollectCallerRoots(enabled bool, fn func(pid int, sessionID, cwd, start string)) {
	if s == nil || !enabled {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for pid, r := range s.roots {
		if pid <= 1 || r.sessionID == "" || r.cwd == "" || r.alive == nil || !r.alive() {
			continue
		}
		fn(pid, r.sessionID, r.cwd, r.start)
	}
}

// Register binds a live cursor-agent acp worker root PID to an explicit assistant session ID.
func (s *AssistantRootStore) Register(host AssistantRestoreHost, pid int, sessionID, cwd string, alive func() bool) error {
	if s == nil || host == nil || !host.CursorACPEnabled() {
		return ErrAssistantDisabled
	}
	sessionID = strings.TrimSpace(sessionID)
	if pid <= 1 || sessionID == "" || alive == nil || !alive() {
		return ErrAssistantInvalid
	}
	start := s.startMarkOf(pid)
	s.mu.Lock()
	if !host.CursorACPEnabled() {
		s.mu.Unlock()
		return ErrAssistantDisabled
	}
	if !alive() {
		s.mu.Unlock()
		return ErrAssistantInvalid
	}
	if prev, exists := s.roots[pid]; exists && prev.sessionID != sessionID &&
		prev.alive != nil && prev.alive() && (prev.start == "" || start == "" || prev.start == start) {
		s.mu.Unlock()
		return fmt.Errorf("cursor assistant worker pid %d is already bound to session %s", pid, prev.sessionID)
	}
	if s.roots == nil {
		s.roots = make(map[int]assistantRoot)
	}
	s.roots[pid] = assistantRoot{
		sessionID: sessionID,
		cwd:       strings.TrimSpace(cwd),
		start:     start,
		alive:     alive,
	}
	delete(s.recovery, sessionID)
	recs := s.snapshotRecordsLocked()
	s.mu.Unlock()
	if !strings.HasPrefix(sessionID, AssistantPendingPrefix) {
		s.persist(host.CursorAssistantRootsPath(), recs)
	}
	return nil
}

// Promote atomically upgrades a pending startup root binding to the authoritative Cursor ACP session ID.
func (s *AssistantRootStore) Promote(host AssistantRestoreHost, pid int, fromSessionID, toSessionID string) error {
	if s == nil || host == nil || !host.CursorACPEnabled() {
		return ErrAssistantDisabled
	}
	fromSessionID = strings.TrimSpace(fromSessionID)
	toSessionID = strings.TrimSpace(toSessionID)
	if pid <= 1 || fromSessionID == "" || toSessionID == "" {
		return ErrAssistantInvalid
	}
	start := s.startMarkOf(pid)
	s.mu.Lock()
	if !host.CursorACPEnabled() {
		s.mu.Unlock()
		return ErrAssistantDisabled
	}
	prev, exists := s.roots[pid]
	if !exists || prev.sessionID != fromSessionID {
		s.mu.Unlock()
		return fmt.Errorf("cursor assistant worker pid %d is not bound to pending session %s", pid, fromSessionID)
	}
	if prev.alive == nil || !prev.alive() || (prev.start != "" && start != "" && prev.start != start) {
		delete(s.roots, pid)
		recs := s.snapshotRecordsLocked()
		s.mu.Unlock()
		s.persist(host.CursorAssistantRootsPath(), recs)
		return ErrAssistantInvalid
	}
	prev.sessionID = toSessionID
	s.roots[pid] = prev
	delete(s.recovery, toSessionID)
	recs := s.snapshotRecordsLocked()
	s.mu.Unlock()
	s.persist(host.CursorAssistantRootsPath(), recs)
	return nil
}

// Unregister removes pid from the live root binding table and persists the updated snapshot.
func (s *AssistantRootStore) Unregister(host AssistantRestoreHost, pid int) {
	if s == nil || pid <= 1 {
		return
	}
	s.mu.Lock()
	_, existed := s.roots[pid]
	delete(s.roots, pid)
	var recs []assistantRootRecord
	if existed {
		recs = s.snapshotRecordsLocked()
	}
	s.mu.Unlock()
	if existed && host != nil {
		s.persist(host.CursorAssistantRootsPath(), recs)
	}
}

func (s *AssistantRootStore) SetRecovery(sessionID string, st AssistantRecoveryState) {
	if s == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	if s.recovery == nil {
		s.recovery = make(map[string]AssistantRecoveryState)
	}
	s.recovery[sessionID] = st
	s.mu.Unlock()
}

func (s *AssistantRootStore) RecoveryOf(sessionID string) (AssistantRecoveryState, bool) {
	if s == nil {
		return AssistantRecoveryState{}, false
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return AssistantRecoveryState{}, false
	}
	s.mu.Lock()
	st, ok := s.recovery[sessionID]
	s.mu.Unlock()
	return st, ok && st.Active()
}

func (s *AssistantRootStore) ClearRecovery(sessionID string) {
	if s == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	delete(s.recovery, sessionID)
	s.mu.Unlock()
}

func (s *AssistantRootStore) snapshotRecordsLocked() []assistantRootRecord {
	if len(s.roots) == 0 {
		return nil
	}
	selfPID := s.selfPID()
	now := time.Now().UTC().Format(time.RFC3339)
	recs := make([]assistantRootRecord, 0, len(s.roots))
	for pid, r := range s.roots {
		sid := strings.TrimSpace(r.sessionID)
		if pid <= 1 || sid == "" || strings.HasPrefix(sid, AssistantPendingPrefix) {
			continue
		}
		if _, ok := cursorACPUUIDFromID(sid); !ok {
			continue
		}
		start, ok := procinfo.CanonicalStartMark(r.start)
		if !ok {
			continue
		}
		cwd := strings.TrimSpace(r.cwd)
		if cwd == "" || !filepath.IsAbs(cwd) {
			continue
		}
		recs = append(recs, assistantRootRecord{
			SessionID:          sid,
			AssistantSessionID: sid,
			PID:                pid,
			StartMark:          start,
			NodePID:            selfPID,
			Cwd:                filepath.Clean(cwd),
			UpdatedAt:          now,
		})
	}
	sort.Slice(recs, func(i, j int) bool {
		if recs[i].SessionID != recs[j].SessionID {
			return recs[i].SessionID < recs[j].SessionID
		}
		return recs[i].PID < recs[j].PID
	})
	return recs
}

func (s *AssistantRootStore) persist(path string, recs []assistantRootRecord) {
	if s == nil || !s.authorityReady.Load() || path == "" {
		return
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	if len(recs) == 0 {
		_ = os.Remove(path)
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	raw, err := json.Marshal(assistantRootsSnapshot{
		Version: AssistantRootsVersion,
		Roots:   recs,
	})
	if err != nil {
		return
	}
	tmp := fmt.Sprintf("%s.tmp.%d.%d", path, s.selfPID(), time.Now().UnixNano())
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
	}
}

func pidDescendsFrom(pid, ancestorPID int, parentFn func(int) (int, error)) bool {
	if pid <= 1 || ancestorPID <= 1 || pid == ancestorPID || parentFn == nil {
		return false
	}
	seen := make(map[int]struct{}, 8)
	cur := pid
	for step := 0; step < 64 && cur > 1; step++ {
		if _, dup := seen[cur]; dup {
			return false
		}
		seen[cur] = struct{}{}
		ppid, err := parentFn(cur)
		if err != nil || ppid <= 0 || ppid == cur {
			return false
		}
		if ppid == ancestorPID {
			return true
		}
		cur = ppid
	}
	return false
}

func (s *AssistantRootStore) verifyRecord(
	host AssistantRestoreHost,
	rec assistantRootRecord,
	parentFn func(int) (int, error),
	selfPID int,
) (canonicalStart string, reason string, ok bool) {
	if host == nil || !host.CursorACPEnabled() {
		return "", "assistant_disabled", false
	}
	sid := strings.TrimSpace(rec.SessionID)
	asstSID := strings.TrimSpace(rec.AssistantSessionID)
	if sid == "" || asstSID == "" || sid != asstSID || strings.HasPrefix(sid, AssistantPendingPrefix) {
		return "", "record_invalid", false
	}
	if _, validUUID := cursorACPUUIDFromID(sid); !validUUID {
		return "", "record_invalid", false
	}
	if rec.PID <= 1 || rec.PID == selfPID || selfPID <= 1 {
		return "", "record_invalid", false
	}
	cwd := strings.TrimSpace(rec.Cwd)
	if cwd == "" || !filepath.IsAbs(cwd) {
		return "", "record_invalid", false
	}
	wantStart, validMark := procinfo.CanonicalStartMark(rec.StartMark)
	if !validMark {
		return "", "record_invalid", false
	}
	if !host.IsAuthoritativeCursorAssistantSession(sid) {
		return "", "not_assistant_session", false
	}
	if stCwd := strings.TrimSpace(host.CursorAssistantSessionCwd(sid)); stCwd != "" {
		if filepath.Clean(stCwd) != filepath.Clean(cwd) {
			return "", "cwd_mismatch", false
		}
	}
	liveStart, liveOK := procinfo.CanonicalStartMark(s.startMarkOf(rec.PID))
	if !liveOK {
		return "", "worker_not_alive", false
	}
	if liveStart != wantStart {
		return "", "start_mark_mismatch", false
	}
	if rec.NodePID <= 1 || rec.NodePID != selfPID || !pidDescendsFrom(rec.PID, selfPID, parentFn) {
		return "", "lineage_mismatch", false
	}
	return wantStart, "", true
}

// Restore loads <node-dir>/run/cursor-assistant-roots.json after restart, re-verifies every
// record against live OS facts and authoritative hub state, restores only verified roots,
// prunes dead/invalid entries, and marks verification failures gracefully.
func (s *AssistantRootStore) Restore(host AssistantRestoreHost) {
	if s == nil || host == nil || !host.CursorACPEnabled() || !s.authorityReady.Load() {
		return
	}
	path := host.CursorAssistantRootsPath()
	if path == "" {
		return
	}
	s.persistMu.Lock()
	raw, err := os.ReadFile(path)
	s.persistMu.Unlock()
	if err != nil {
		s.mu.Lock()
		inMem := s.snapshotRecordsLocked()
		s.mu.Unlock()
		if len(inMem) > 0 {
			s.persist(path, inMem)
		}
		return
	}
	if len(raw) == 0 || len(raw) > assistantRootsMaxSize {
		s.persist(path, nil)
		return
	}
	var snap assistantRootsSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil || snap.Version != AssistantRootsVersion {
		s.persist(path, nil)
		return
	}

	selfPID := s.selfPID()
	parentFn := s.parentPIDFunc()
	changed := false

	for _, rec := range snap.Roots {
		canonicalStart, reason, ok := s.verifyRecord(host, rec, parentFn, selfPID)
		if !ok {
			changed = true
			sid := strings.TrimSpace(rec.SessionID)
			if reason != "worker_not_alive" && reason != "assistant_disabled" && host.IsAuthoritativeCursorAssistantSession(sid) {
				msg, canClose := AssistantRecoveryMessage(reason, rec.PID)
				s.SetRecovery(sid, AssistantRecoveryState{
					Reason:         reason,
					Message:        msg,
					StalePID:       rec.PID,
					CanCloseReload: canClose,
				})
			}
			continue
		}

		pid := rec.PID
		wantStart := canonicalStart
		sid := strings.TrimSpace(rec.SessionID)
		cwd := filepath.Clean(strings.TrimSpace(rec.Cwd))

		s.mu.Lock()
		if s.roots == nil {
			s.roots = make(map[int]assistantRoot)
		}
		if existing, exists := s.roots[pid]; !exists || existing.adopted {
			s.roots[pid] = assistantRoot{
				sessionID: sid,
				cwd:       cwd,
				start:     wantStart,
				alive: func() bool {
					live, ok := procinfo.CanonicalStartMark(s.startMarkOf(pid))
					return ok && live == wantStart
				},
				adopted: true,
			}
		}
		delete(s.recovery, sid)
		s.mu.Unlock()
	}

	s.mu.Lock()
	kept := s.snapshotRecordsLocked()
	s.mu.Unlock()
	if changed || len(kept) != len(snap.Roots) {
		s.persist(path, kept)
	}
}

// ReclaimAdopted safely terminates a verified post-exec cursor-agent assistant worker holding
// store.db so ACPBridge can cold-reload the same session via ACP session/load.
func (s *AssistantRootStore) ReclaimAdopted(host AssistantRestoreHost, sessionID string, extPID int) (bool, string) {
	if s == nil || host == nil || !host.CursorACPEnabled() {
		return false, "assistant_disabled"
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || extPID <= 1 {
		return false, "external_worker_unverified"
	}
	if !host.IsAuthoritativeCursorAssistantSession(sessionID) {
		return false, "not_assistant_session"
	}
	s.mu.Lock()
	root, exists := s.roots[extPID]
	s.mu.Unlock()
	if !exists || !root.adopted || root.sessionID != sessionID {
		return false, "external_worker_unverified"
	}

	selfPID := s.selfPID()
	rec := assistantRootRecord{
		SessionID:          sessionID,
		AssistantSessionID: sessionID,
		PID:                extPID,
		StartMark:          root.start,
		NodePID:            selfPID,
		Cwd:                root.cwd,
	}
	canonicalStart, reason, ok := s.verifyRecord(host, rec, s.parentPIDFunc(), selfPID)
	if !ok {
		if reason == "worker_not_alive" {
			s.Unregister(host, extPID)
			return true, ""
		}
		s.Unregister(host, extPID)
		return false, reason
	}

	if err := s.terminatePID(extPID, canonicalStart); err != nil {
		return false, "reclaim_failed"
	}
	s.Unregister(host, extPID)
	s.ClearRecovery(sessionID)
	return true, ""
}

// CloseAdopted terminates any verified adopted worker roots belonging to sessionID.
func (s *AssistantRootStore) CloseAdopted(host AssistantRestoreHost, sessionID string) {
	if s == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	var pids []int
	s.mu.Lock()
	for pid, r := range s.roots {
		if r.adopted && r.sessionID == sessionID {
			pids = append(pids, pid)
		}
	}
	s.mu.Unlock()
	for _, pid := range pids {
		_, _ = s.ReclaimAdopted(host, sessionID, pid)
	}
}

// VerifyReadonlyReportBound authoritatively verifies whether a live Cursor ACP worker is a
// Node-bound read-only Persona session eligible for narrow auto-approval of pure internal
// completion/handoff reports in plan mode. Every branch fails closed.
func VerifyReadonlyReportBound(host ReadonlyReportHost, sessionID, assistantSessionID string, workerPID int, dispatchReadonly bool) bool {
	if host == nil {
		return false
	}
	sessionID = strings.TrimSpace(sessionID)
	assistantSessionID = strings.TrimSpace(assistantSessionID)
	if sessionID == "" || workerPID <= 1 {
		return false
	}
	if !dispatchReadonly && !host.IsSessionDispatchReadonly(sessionID) {
		return false
	}
	if assistantSessionID != "" {
		if !host.CursorACPEnabled() {
			return false
		}
		return host.VerifyMCPAssistantLineage(workerPID, assistantSessionID)
	}
	if host.IsAssistantOrRuntimeAssistant(sessionID) {
		return false
	}
	return host.VerifyRuntimeSessionPID(sessionID, workerPID)
}

func terminateAssistantWorkerPID(pid int, canonicalStart string) error {
	if pid <= 1 {
		return nil
	}
	id := osproc.ProcIdentity{Start: canonicalStart}.Canonical()
	if id.Start == "" {
		return fmt.Errorf("missing canonical start mark for pid %d", pid)
	}
	if !id.StillIs(pid) {
		return nil
	}
	if err := id.KillIfStill(pid); err != nil {
		return err
	}
	deadline := time.Now().Add(assistantReclaimWait)
	for time.Now().Before(deadline) {
		if !id.StillIs(pid) {
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	if id.StillIs(pid) {
		return fmt.Errorf("cursor assistant worker pid %d did not exit within %s", pid, assistantReclaimWait)
	}
	return nil
}
