package node

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/screen"
)

// A delayed permission pick is not a grant. Like a bypass restart it belongs
// only to this live terminal, never to another process that resumes the id.
type terminalPermission struct {
	mode, pane string
	pid        int
	start      string
	at         time.Time
	failed     bool
}

func (s *switchShare) permission(id string) terminalPermission {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.permissions[id]
}

func (s *switchShare) setPermission(id string, pick terminalPermission) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pick.mode == "" {
		delete(s.permissions, id)
		return
	}
	if s.permissions == nil {
		s.permissions = make(map[string]terminalPermission)
	}
	s.permissions[id] = pick
}

func (n *Node) dropTerminalPermission(id, mode string) bool {
	pick := n.switches().permission(id)
	if pick.mode == "" {
		return false
	}
	n.switches().setPermission(id, terminalPermission{})
	if !pick.failed {
		reason := proto.ModeRestartReasonReplaced
		if current, _ := n.modesOf(id); current == mode {
			reason = proto.ModeRestartReasonCancelled
		}
		n.reportModeRestart(id, pick.mode, proto.ModeRestartDropped, reason)
	}
	n.notifySessionsSoon()
	return true
}

func (n *Node) terminalAwaitingInput(id string) bool {
	return n.waitsForInput(id) || n.hasPendingInteraction(id)
}

// A screen can already be asking a question before either the host status or
// a hook catches up. Inspect it before even probing a plain-text input box.
func (n *Node) terminalDialog(ctx context.Context, id, pane string) (bool, error) {
	if n.terminalAwaitingInput(id) {
		return true, nil
	}
	text, err := n.readPane(ctx, pane, "visible", 60)
	if err != nil {
		if (modesPaneDriver{n: n}).PaneGone(err) {
			return false, n.noPaneForModes(id)
		}
		return false, err
	}
	if trustKeys(text) != nil {
		return false, dialogRefusal(text) // startup, not an existing Agent awaiting approval
	}
	return n.terminalAwaitingInput(id) || screen.Choosing(text) || screen.ParseDialog(text) != nil, nil
}

// DeferTerminalMode runs after the original authorization, bypass and stopped
// session checks, under both input locks. Shift+Tab can change the footer even
// during a turn, but must never reach a question or a permission request.
func (d updateDeps) DeferTerminalMode(ctx context.Context, id, pane, mode string, cancelled bool) (string, error) {
	n := d.n
	a, live := n.agent(id)
	if !live || !n.modelQueuePane(id, pane, a.Agent) {
		return "", nil
	}
	if a.PaneID != pane {
		return "", n.noPaneForModes(id)
	}
	if err := n.agentsListRefusal(id); err != nil {
		return "", err
	}
	if n.dropTerminalPermission(id, mode) || cancelled {
		if current, _ := n.modesOf(id); current == mode {
			return "now", nil
		}
	}
	if a.AgentStatus != proto.StatusBlocked {
		if held, err := n.terminalDialog(ctx, id, pane); err != nil || !held {
			return "", err
		}
	}
	pid, start := n.agentProcess(id)
	if mode == proto.ModeBypass && pid <= 0 {
		return "", errRestartProcessUnknown
	}
	n.switches().setPermission(id, terminalPermission{mode: mode, pane: pane, pid: pid, start: start, at: time.Now()})
	return "queued", nil
}

// A message must not run with the previous permissions after a requested
// reduction failed or could not be confirmed. The caller retains its draft.
func (n *Node) terminalPermissionBarrier(ctx context.Context, id string) error {
	pick := n.switches().permission(id)
	if pick.mode == "" || pick.mode == proto.ModeBypass {
		return nil
	}
	if !pick.failed && n.terminalAwaitingInput(id) {
		return refusal(screen.DialogOpen, i18n.T(i18n.From(ctx), "rpc-errors.dialog_open"), map[string]any{"delivered": "none"})
	}
	return refusal(proto.CodeModesTUIFailed, i18n.T(i18n.From(ctx), "rpc-errors.modes_tui_failed"), map[string]any{"delivered": "none", "retryable": !pick.failed})
}

func (n *Node) terminalPermissionRow(s *proto.Session) {
	id := s.SessionID
	pick := n.switches().permission(id)
	if pick.mode == "" {
		return
	}
	s.SetPendingPermission(pick.mode, pick.failed)
	if s.Starting {
		return
	}
	if pick.failed {
		if s.PaneID == pick.pane && s.Status != proto.StatusOffline && n.sameTerminalProcess(id, pick.pid, pick.start) {
			return
		}
	} else if s.Status == proto.StatusBlocked && time.Since(pick.at) <= modeRestartMaxAge {
		return
	}
	unlock, ok := n.execution().Writes().TryTake(id)
	if !ok {
		return
	}
	go func() {
		defer unlock()
		ctx, cancel := context.WithTimeout(context.Background(), switchProbeWait)
		defer cancel()
		defer n.switches().modesInput.Take(id)()
		n.applyTerminalPermission(ctx, id)
	}()
}

// applyTerminalPermission is called under Writes and modesInput, including
// before the first message after approval. Always look up the latest pick.
func (n *Node) applyTerminalPermission(ctx context.Context, id string) {
	share := n.switches()
	pick := share.permission(id)
	if pick.mode == "" || n.restarting(id) {
		return
	}
	if pick.failed {
		if !n.sameTerminalProcess(id, pick.pid, pick.start) || !n.effortPaneStillLive(ctx, id, pick.pane) {
			share.setPermission(id, terminalPermission{})
			n.notifySessionsSoon()
		}
		return
	}
	settle := func(outcome, reason string) {
		if outcome == proto.ModeRestartFailed {
			pick.failed = true
			share.setPermission(id, pick)
		} else {
			share.setPermission(id, terminalPermission{})
		}
		n.reportModeRestart(id, pick.mode, outcome, reason)
		n.notifySessionsSoon()
	}
	if time.Since(pick.at) > modeRestartMaxAge {
		settle(proto.ModeRestartDropped, proto.ModeRestartReasonExpired)
		return
	}
	a, err := n.refreshQueuedModelAgent(ctx, id, pick.pane)
	if err == errQueuedModelGone || pick.pid > 0 && !processAlive(pick.pid, pick.start) {
		settle(proto.ModeRestartDropped, proto.ModeRestartReasonProcessExited)
		return
	}
	if err != nil || a.AgentStatus == proto.StatusBlocked || n.terminalAwaitingInput(id) || n.agentsListRefusal(id) != nil {
		return
	}
	if pid, start := n.agentProcess(id); pick.pid > 0 && (pick.pid != pid || pick.start != "" && start != "" && pick.start != start) {
		settle(proto.ModeRestartDropped, proto.ModeRestartReasonProcessReplaced)
		return
	}
	guest, _, _, _, _ := n.guestSessionInfo(id, "")
	if guest || n.isDispatchReadonly(id) || !n.modelQueuePane(id, a.PaneID, a.Agent) || pick.mode == proto.ModeBypass && n.needsModeRestart(id, pick.mode) {
		settle(proto.ModeRestartFailed, "")
		return
	}
	prev, _ := n.modesOf(id)
	defer n.driveModes(id)()
	changed, err := n.tuiSetMode(ctx, id, pick.pane, pick.mode)
	if err != nil {
		if !changed && rpcCode(err) == screen.DialogOpen {
			return
		}
		if changed {
			// The cycle may have stopped at an intermediate mode. Never
			// substitute the requested target for the observed footer.
			if text, readErr := n.readPane(ctx, pick.pane, "visible", 60); readErr == nil && !terminalInputHeld(text) {
				if actual := tuiMode(text); actual != "" {
					n.noteModes(id, actual, "")
				}
			}
		}
		n.logf("session %s: queued permission change failed: %v", id, err)
		settle(proto.ModeRestartFailed, "")
		return
	}
	n.preserveSessionPlanThen(id, prev, pick.mode)
	n.noteModes(id, pick.mode, "")
	n.followClaudeResumeMode(id, pick.mode, true)
	settle(proto.ModeRestartDone, "")
}

func (d modesPaneDriver) AwaitingInput(pane string) bool {
	d.n.mu.Lock()
	id := d.n.panes[pane]
	d.n.mu.Unlock()
	return id != "" && d.n.terminalAwaitingInput(id)
}
