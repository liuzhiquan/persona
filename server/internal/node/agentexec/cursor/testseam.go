package cursor

import (
	"context"
	"encoding/json"
	"os/exec"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/agentjson"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// SetACPCommandForTest overrides the factory that spawns the cursor-agent ACP
// subprocess and returns a restore function. Node white-box integration tests
// inject the deterministic in-process fake ACP server through it, since the
// bridge reads the package-global factory at spawn time.
func SetACPCommandForTest(fn func(context.Context, string) (*exec.Cmd, error)) func() {
	orig := cursorACPCommand
	cursorACPCommand = fn
	return func() { cursorACPCommand = orig }
}

// The remaining setters let node white-box tests override package globals the
// extracted code reads. A node-side `var x = cursor.EX` alias is a value copy,
// so assigning that alias cannot reach this package; tests must go through the
// setter for the global the production code actually reads. Each returns a
// restore function.

func SetHookBuildForTest(fn func(context.Context, string) (string, error)) func() {
	orig := cursorHookBuild
	cursorHookBuild = fn
	return func() { cursorHookBuild = orig }
}

func SetACPIdleTimeoutForTest(d time.Duration) func() {
	orig := cursorACPIdleTimeout
	cursorACPIdleTimeout = d
	return func() { cursorACPIdleTimeout = orig }
}

func SetACPCancelSettleTimeoutForTest(d time.Duration) func() {
	orig := cursorACPCancelSettleTimeout
	cursorACPCancelSettleTimeout = d
	return func() { cursorACPCancelSettleTimeout = orig }
}

const (
	ECodeCursorACPStoreMissing = codeCursorACPStoreMissing
	ECursorACPInterruptedFile  = cursorACPInterruptedFile
)

func SetApprovalWaitForTest(d time.Duration) func() {
	orig := cursorApprovalWait
	cursorApprovalWait = d
	return func() { cursorApprovalWait = orig }
}

func SetWatchEveryForTest(d time.Duration) func() {
	orig := cursorWatchEvery
	cursorWatchEvery = d
	return func() { cursorWatchEvery = orig }
}

// Test seam exposing unexported Cursor internals to the node-package white-box
// integration tests. Production code never calls these.

// Session field accessors. The getters are lock-free so a white-box test can
// hold MuLockForTest across a consistent multi-field snapshot, matching the
// pre-extraction direct field reads under s.mu.
func (s *cursorACPSession) MuLockForTest()   { s.mu.Lock() }
func (s *cursorACPSession) MuUnlockForTest() { s.mu.Unlock() }
func (s *cursorACPSession) SetStatusForTest(v string) {
	s.status = v
}
func (s *cursorACPSession) IDForTest() string                               { return s.id }
func (s *cursorACPSession) CwdForTest() string                              { return s.cwd }
func (s *cursorACPSession) ModeForTest() string                             { return s.mode }
func (s *cursorACPSession) ProcForTest() *cursorACPProc                     { return s.proc }
func (s *cursorACPSession) ToolCallsForTest() map[string]*cursorACPToolCall { return s.toolCalls }

// Proc constructor.
func NewProcForTest(closed bool, closeErr error, done chan struct{}) *cursorACPProc {
	return &cursorACPProc{closed: closed, closeErr: closeErr, done: done}
}

// Bridge seam methods.
func (b *cursorACPBridge) HandleStartForTest(ctx context.Context, params json.RawMessage) (any, error) {
	return b.handleStart(ctx, params)
}
func (b *cursorACPBridge) GetOrDiscoverSessionForTest(id string) (*cursorACPSession, error) {
	return b.getOrDiscoverSession(id)
}
func (b *cursorACPBridge) RefreshForTest(force bool)                { b.refresh(force) }
func (b *cursorACPBridge) ReclaimIfIdleForTest(s *cursorACPSession) { b.reclaimIfIdle(s) }

func (b *cursorACPBridge) BridgeMuForTest() *sync.Mutex                  { return &b.mu }
func (b *cursorACPBridge) SessionsForTest() map[string]*cursorACPSession { return b.sessions }
func (b *cursorACPBridge) PeerForTest() any                              { return b.peer }
func (b *cursorACPBridge) HomeForTest() string                           { return b.home }

// Bridge constructor with the fields the white-box tests set directly.
func NewBridgeForTest(home string) *cursorACPBridge {
	b := newCursorACPBridge(home, nil, func(string, ...any) {})
	return b
}

// Additional accessors for the node white-box tests.
func (s *cursorACPSession) LoadedForTest() bool   { return s.loaded }
func (s *cursorACPSession) StoppingForTest() bool { return s.stopping }

var ErrProcUnavailableForTest = errCursorACPProcUnavailable

func (b *cursorACPBridge) SetPeerForTest(p any) { b.peer = p.(*rpc.Peer) }

func (s *cursorACPSession) ModelForTest() string            { return s.model }
func (s *cursorACPSession) EffortForTest() string           { return s.effort }
func (s *cursorACPSession) SetProcForTest(p *cursorACPProc) { s.proc = p }

func (s *cursorACPSession) ACPModeForTest() string { return s.acpMode }
func (s *cursorACPSession) UUIDForTest() string    { return s.uuid }
func (s *cursorACPSession) ItemsForTest() []proto.Item {
	return s.items
}

// Session constructor for white-box tests.
func NewSessionForTest(id, uuid, status string, stopping bool, proc *cursorACPProc) *cursorACPSession {
	return &cursorACPSession{
		id:        id,
		uuid:      uuid,
		status:    status,
		stopping:  stopping,
		proc:      proc,
		toolCalls: make(map[string]*cursorACPToolCall),
	}
}

func (b *cursorACPBridge) HandleACPPermissionForTest(ctx context.Context, s *cursorACPSession, params json.RawMessage) (any, *acpRPCError) {
	return b.handleACPPermission(ctx, s, params)
}

// Bridge with home and peer for white-box tests.
func NewBridgeForTest2(home string, peer *rpc.Peer) *cursorACPBridge {
	b := newCursorACPBridge(home, nil, func(string, ...any) {})
	b.peer = peer
	return b
}
func (s *cursorACPSession) SetLoadedForTest(v bool) { s.loaded = v }
func (s *cursorACPSession) SetCwdForTest(v string)  { s.cwd = v }
func (s *cursorACPSession) SetModeForTest(v string) { s.mode = v }

// Read-only report and recovery test setters.
func (s *cursorACPSession) SetDispatchReadonlyForTest(v bool) { s.dispatchReadonly = v }
func (s *cursorACPSession) SetAssistantBindingForTest(assistantSessionID string, rootPID int) {
	s.assistantSessionID, s.assistantRootPID = assistantSessionID, rootPID
}
func (s *cursorACPSession) SetAssistantRecoveryForTest(r AssistantRecoveryState) {
	s.assistantRecovery = r
}

// NewLiveProcForTest is a running worker with the given PID.
func NewLiveProcForTest(pid int) *cursorACPProc {
	return &cursorACPProc{pid: pid, done: make(chan struct{})}
}

// UpsertToolCallLockedForTest records a tool call update; the caller holds MuLockForTest.
func (s *cursorACPSession) UpsertToolCallLockedForTest(u acpSessionUpdate) { s.upsertToolCallLocked(u) }

// Context observation & early-warning test helpers.
func (s *cursorACPSession) SetModelForTest(m string) { s.model = m }
func (s *cursorACPSession) AppendItemLockedForTest(it proto.Item) proto.Item {
	return s.appendItemLocked(it)
}
func (s *cursorACPSession) MaybeEmitContextWarningLockedForTest(lookup func(model string, recorded, used int) int) (proto.Item, bool) {
	return s.maybeEmitContextWarningLocked(lookup)
}
func (s *cursorACPSession) ContextTokensForTest() int        { return s.contextTokens }
func (s *cursorACPSession) ContextWindowForTest() int        { return s.contextWindow }
func (s *cursorACPSession) ContextWarnedForTest() bool       { return s.contextWarned }
func (s *cursorACPSession) CompactionsForTest() int          { return s.compactions }
func (s *cursorACPSession) CalibrationRatioForTest() float64 { return s.calibrationRatio }

func (s *cursorACPSession) RowMapForTest() agentjson.Object { return s.rowMap() }
