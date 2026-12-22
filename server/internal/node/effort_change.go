package node

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/screen"
)

// effortChange keeps a busy Claude Code's requested effort separate from its confirmed effort.
// Clients that can retain a refused send can wait for the confirmed choice.
type effortChange struct {
	target string
	pane   string
	failed bool
	pid    int
	start  string
}

func (c effortChange) sameProcess(n *Node, id string) bool {
	return n.sameTerminalProcess(id, c.pid, c.start)
}

type terminalEffort struct {
	pane  string
	value string
	at    time.Time
}

func (s *switchShare) effortChange(id string) effortChange {
	change, _ := s.terminalEfforts(id)
	return change
}

func (s *switchShare) terminalEfforts(id string) (effortChange, terminalEffort) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.efforts[id], s.confirmed[id]
}

func (s *switchShare) setEffortChange(id string, change effortChange) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if change.target == "" {
		delete(s.efforts, id)
		return
	}
	if s.efforts == nil {
		s.efforts = make(map[string]effortChange)
	}
	s.efforts[id] = change
}

// The confirming picker can finish on a disconnected Node. Store its result and lift the barrier together so
// every subsequent connection can list the confirmed value, even if no Node was serving when the picker finished.
func (s *switchShare) confirmTerminalEffort(id, pane, effort string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.confirmed == nil {
		s.confirmed = make(map[string]terminalEffort)
	}
	s.confirmed[id] = terminalEffort{pane: pane, value: effort, at: time.Now()}
	delete(s.efforts, id)
}

func (c effortChange) refusal() error {
	return refusal(proto.CodeEffortChangePending, i18n.T(i18n.Default, "rpc-errors.effort_change_pending"),
		map[string]any{"effort": c.target})
}

// setTerminalEffort runs under the input locks also used by the queued worker.
func (n *Node) setTerminalEffort(ctx context.Context, id, pane, effort string, pending *bool, queuedModel bool) error {
	a, live := n.agent(id)
	if live && a.Agent == "claude" && pending != nil {
		h, _, err := n.paneHost(pane)
		if err != nil {
			return err
		}
		if err := n.refreshHosts(ctx, h); err != nil {
			return err
		}
		a, live = n.agent(id)
		if !live || a.Agent != "claude" || a.PaneID != pane {
			return n.noPaneForModes(id)
		}
		share := n.switches()
		if q := n.queuedModelOf(id); q != nil && q.activeOn(n, id, pane) {
			if err := n.validateTerminalEffort(ctx, id, q.Model, effort); err != nil {
				return err
			}
			next := *q
			next.Effort, next.At = effort, time.Now().UTC()
			n.putQueuedModel(id, &next)
			share.setEffortChange(id, effortChange{})
			*pending = true
			return nil
		}
		if change := share.effortChange(id); change.target != "" {
			if _, current := n.modesOf(id); current == effort {
				share.setEffortChange(id, effortChange{})
				return nil
			}
		}
		if err := n.validateTerminalEffort(ctx, id, "", effort); err != nil {
			return err
		}
		wait := !modelAtRest(a.AgentStatus) || n.restarting(id)
		if !wait {
			wait, err = n.terminalDialog(ctx, id, pane)
			if err != nil {
				return err
			}
		}
		if wait {
			pid, start := n.agentProcess(id)
			share.setEffortChange(id, effortChange{target: effort, pane: pane, pid: pid, start: start})
			*pending = true
			return nil
		}
		share.setEffortChange(id, effortChange{})
	} else if live && a.AgentStatus == proto.StatusBlocked {
		if queuedModel {
			return errQueuedModelBusy() // a queued pick waits for the dialog to go (queued_model.go)
		}
		// Blocked is a dialog on the screen, not a turn: say so (a picker left open is closed, and the change goes on),
		// rather than call the agent working while sends to it are refused for the dialog.
		if closed, err := n.strayEffortPicker(ctx, pane); err != nil {
			return err
		} else if !closed {
			return n.paneDialogRefusal(ctx, pane)
		}
	} else if live && a.AgentStatus == proto.StatusWorking {
		if queuedModel {
			return errQueuedModelBusy()
		}
		return fmt.Errorf("Agent 正在工作，这一轮结束后再改思考强度")
	}

	if n.terminalAwaitingInput(id) {
		return errQueuedModelBusy()
	}
	if err := n.driveTerminalEffort(ctx, id, pane, effort); err != nil {
		return err
	}
	share := n.switches()
	if live && a.Agent == "claude" && a.PaneID == pane {
		share.confirmTerminalEffort(id, pane, effort)
		if n.state != nil {
			n.state.update(id, func(st *sessionState) bool {
				if st.ModelEffort == effort && (st.AppEffort == "" || st.AppEffort == effort) {
					return false
				}
				st.ModelEffort = effort
				if st.AppEffort != "" {
					st.AppEffort = effort
				}
				return true
			})
		}
		if serving := share.serving(); serving != nil && serving != n {
			serving.notifySessionsSoon()
		}
	} else {
		n.noteModes(id, "", effort)
		share.setEffortChange(id, effortChange{})
	}
	return nil
}

// Read pending and confirmed terminal effort from the same snapshot.
func (n *Node) terminalModesRow(s *proto.Session, m quickMeta) {
	change, confirmed := n.switches().terminalEfforts(s.SessionID)
	if change.target != "" {
		s.PendingEffort = &change.target
		s.EffortChangeFailed = change.failed
	}
	if s.Agent != "claude" || s.PaneID != confirmed.pane {
		confirmed = terminalEffort{}
	}
	s.PermissionMode, s.Effort = n.currentModesWithEffort(s.SessionID, m, confirmed.value, confirmed.at)
}

// Held sends use the cached pane when present, and verify a disappearance before lifting the barrier.
func (n *Node) effortPaneStillLive(ctx context.Context, id, pane string) bool {
	if a, ok := n.agent(id); ok && a.Agent == "claude" && a.PaneID == pane {
		return true
	}
	h, _, err := n.paneHost(pane)
	if err != nil {
		return false
	}
	if err := n.refreshHosts(ctx, h); err != nil {
		return true // the host could not confirm that the pane went away
	}
	a, live := n.agent(id)
	return live && a.Agent == "claude" && a.PaneID == pane
}

func (n *Node) wakeEffortChange(s *proto.Session) {
	if s.PendingEffort != nil && !s.Starting && (s.PaneID == "" ||
		!s.EffortChangeFailed && modelAtRest(s.Status)) {
		go n.tryEffortChange(s.SessionID)
	}
}

func (n *Node) tryEffortChange(id string) {
	unlock, ok := n.execution().Writes().TryTake(id)
	if !ok {
		return
	}
	defer unlock()
	share := n.switches()
	unlockEffort, ok := share.modesInput.TryTake(id)
	if !ok {
		return
	}
	defer unlockEffort()
	ctx, cancel := context.WithTimeout(context.Background(), switchProbeWait)
	defer cancel()
	n.applyTerminalEffort(ctx, id)
}

func (n *Node) applyTerminalEffort(ctx context.Context, id string) {
	share := n.switches()
	change := share.effortChange(id)
	if change.target == "" || share.inFlight(id) {
		return
	}
	h, _, err := n.paneHost(change.pane)
	if err != nil {
		share.setEffortChange(id, effortChange{})
		n.notifyEffortChange()
		return
	}
	if err := n.refreshHosts(ctx, h); err != nil {
		return // a failed refresh is not evidence that the turn ended
	}
	a, live := n.agent(id)
	switch {
	case !live || a.PaneID != change.pane || a.Agent != "claude" || !change.sameProcess(n, id):
		share.setEffortChange(id, effortChange{})
		n.notifyEffortChange()
		return
	case change.failed || !modelAtRest(a.AgentStatus) || n.terminalAwaitingInput(id) || n.agentsListRefusal(id) != nil:
		return
	default:
		err = n.checkPaneFor(ctx, change.pane, "claude", sendOpts{readBox: true, boxByCaller: true})
		if err == nil {
			err = n.validateTerminalEffort(ctx, id, "", change.target)
		}
		if err == nil {
			err = n.setTerminalEffort(ctx, id, change.pane, change.target, nil, true)
		}
		if rpcCode(err) == screen.DialogOpen || rpcCode(err) == "agent_busy" {
			return
		}
	}
	if err != nil {
		n.logf("session %s: queued effort change failed: %v", id, err)
		change.failed = true
		share.setEffortChange(id, change)
	}
	n.notifyEffortChange()
}

func (n *Node) notifyEffortChange() {
	if serving := n.switches().serving(); serving != nil {
		serving.notifySessionsSoon()
	} else {
		n.notifySessionsSoon()
	}
}

// The terminal's mode controls can look blocked to herdr while the node drives them.
func (n *Node) driveModes(id string) func() {
	n.mu.Lock()
	n.driving[id] = true
	n.mu.Unlock()
	return func() {
		n.mu.Lock()
		delete(n.driving, id)
		n.mu.Unlock()
	}
}

func (n *Node) driveTerminalEffort(ctx context.Context, id, pane, effort string) error {
	defer n.driveModes(id)()
	return n.tuiSetEffort(ctx, pane, effort)
}

// paneDialogRefusal is the dialog_open refusal for a change pane's agent is blocked from: the dialog's first line when
// the screen shows one, the bare refusal when it cannot be read. Nothing was pressed.
func (n *Node) paneDialogRefusal(ctx context.Context, pane string) error {
	if s, err := n.readPane(ctx, pane, "visible", 60); err == nil && screen.DialogHead(screen.Plain(s)) != "" {
		return dialogRefusal(screen.Plain(s))
	}
	return refusal(screen.DialogOpen, dialogMessage, map[string]any{"delivered": "none"})
}

// The target model (not the one still running) determines the permitted levels.
// A CLI without a catalog is checked against the picker it actually opens.
func (n *Node) validateTerminalEffort(ctx context.Context, id, model, effort string) error {
	if effort == "" {
		return nil
	}
	unsupported := func(runtime string, levels []string) error {
		return refusal("bad_request", i18n.T(i18n.From(ctx), "assistant-execution.refusal_effort_unsupported", i18n.Args{
			"runtime": runtime, "effort": effort, "supported": strings.Join(levels, ", "),
		}), nil)
	}
	if pid, _ := n.agentProcess(id); pid > 0 {
		const key = "CLAUDE_CODE_EFFORT_LEVEL"
		if forced := managedLauncherProcessEnv(pid)[key]; forced != "" && forced != effort {
			if !slices.Contains(proto.EffortLevels, forced) {
				return unsupported(key, nil)
			}
			return unsupported(key, []string{forced})
		}
	}
	st, _ := n.state.get(id)
	if model == "" {
		model = cmp.Or(n.shownModel(id, n.transcriptModel(id)), st.Model)
	}
	launcher := cmp.Or(st.Launcher, "claude")
	trim := func(id string) string { return strings.TrimSuffix(id, "[1m]") }
	model = trim(n.claudeModelArg(launcher, model))
	missing := func(levels []string) bool {
		return effort != effortAuto && len(levels) != 0 && !slices.Contains(levels, effort)
	}
	if l, ok := n.managedLauncher(launcher); ok {
		model = cmp.Or(model, trim(l.Model))
		for _, m := range l.Models {
			if trim(m.ID) == model && (m.NoEffort || missing(m.Efforts)) {
				return unsupported(model, m.Efforts)
			}
		}
	}
	// Claude Code 2.1.347 lists and acknowledges xhigh on Sonnet 4.6 but
	// actually sends high. Neither an empty catalog nor that acknowledgement
	// establishes support. Check the resolved id as well as literal picks.
	checkCLI := func(id string) error {
		if effort == effortAuto {
			return nil
		}
		switch trim(id) {
		case "claude-sonnet-4-6", "claude-opus-4-6":
			if effort == "xhigh" {
				return unsupported(model, []string{"low", "medium", "high", "max"})
			}
		case "claude-opus-4-5":
			if effort == "xhigh" || effort == "max" {
				return unsupported(model, []string{"low", "medium", "high"})
			}
		case "claude-haiku-4-5":
			return unsupported(model, nil)
		}
		return nil
	}
	if err := checkCLI(model); err != nil {
		return err
	}
	// Never launch a catalog probe while holding the terminal input lock.
	if catalog, ok := n.cachedLauncherModels(launcher, "claude"); ok && model != "" {
		for _, m := range catalog.Models {
			if trim(m.ID) != model && trim(m.Resolved) != model {
				continue
			}
			if err := checkCLI(m.Resolved); err != nil {
				return err
			}
			if missing(m.Efforts) {
				return unsupported(model, m.Efforts)
			}
		}
	}
	return nil
}
