package node

import (
	"cmp"
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// EditConversationModes shares the write reservation with assistantSend, so a
// send cannot observe a half-merged edit or overtake a control acknowledgement.
func (d updateDeps) EditConversationModes(ctx context.Context, id, mode, effort string) (string, error) {
	n := d.n
	release, err := n.execution().Writes().Enter(ctx, id)
	if err != nil {
		return "", err
	}
	defer release()
	st, _ := n.state.get(id)
	agent := n.assistantConversationAgent(ctx, id, st)
	if agent != "codex" && agent != "claude" {
		return "", nil
	}
	oldMode, oldEffort, failed := n.assistantExec().PendingModes(id)
	if !failed {
		mode, effort = cmp.Or(mode, oldMode), cmp.Or(effort, oldEffort)
	}
	kind, err := n.applyConversationEdit(ctx, id, mode, effort)
	if err != nil {
		return "", err
	}
	if oldMode != "" && !failed && oldMode != mode {
		n.reportModeRestart(id, oldMode, proto.ModeRestartDropped, proto.ModeRestartReasonReplaced)
	}
	if kind == "queued" {
		n.assistantExec().RememberModes(id, mode, effort, false)
	} else {
		n.assistantExec().RememberModes(id, "", "", false)
		if oldMode != "" && !failed && oldMode == mode {
			n.reportModeRestart(id, mode, proto.ModeRestartDone, "")
		}
	}
	n.notifySessions()
	return kind, nil
}

func (n *Node) conversationEditBlocked(id string, p *assistantProc) bool {
	if n.segmentHasInteraction(id) {
		return true
	}
	n.mu.Lock()
	blocked := n.hookFlights.active(id) || n.recoveryReg().Lookup(id) != nil
	n.mu.Unlock()
	if blocked || p == nil {
		return blocked
	}
	p.mu.Lock()
	blocked = p.workingLocked() || p.releaseCompaction || len(p.controls) > 0
	p.mu.Unlock()
	return blocked || p.agent == "claude" && n.hasRunningSubagent(id)
}

// Called with Writes held. Never put a future mode into AppMode: approval,
// source authority and write-boundary checks read it during the current turn.
func (n *Node) applyConversationEdit(ctx context.Context, id, mode, effort string) (string, error) {
	st, _ := n.state.get(id)
	if st.SegmentRetired || st.IsSubagent || st.Guest != nil || st.GuestKind != "" || st.RuntimeAssistant || st.Origin == originInbox || st.DispatchReadonly && mode != "" || n.assistantOrigin(id) == originInbox {
		return "", refusal(proto.CodeModesUnsupported, i18n.T(i18n.From(ctx), "rpc-errors.session_modes_unavailable"), map[string]any{"delivered": "none"})
	}
	if err := n.validAssistantSessionModes(ctx, id, mode, effort); err != nil {
		return "", err
	}
	n.mu.Lock()
	p := n.processes.Session(id)
	n.mu.Unlock()
	if p != nil {
		if err := checkFixedAssistantEffort(p.fixedEffort, effort); err != nil {
			return "", err
		}
		p.settingsMu.Lock()
		defer p.settingsMu.Unlock()
	}
	// checkCodexAssistantPick may write live thread settings. Only its pure
	// admission checks are safe before the current turn and asks have ended.
	codex := n.conversationAgent(id) == "codex"
	if codex && p != nil && p.cx != nil {
		p.mu.Lock()
		execution := p.model
		p.mu.Unlock()
		if err := p.cx.checkModelEffort(execution.Model, effort); err != nil {
			return "", err
		}
		if mode != "" && (p.guest || p.origin == originInbox || mode == proto.ModeBypass && codexModeIsReadOnly(st.AppMode) || (execution.IsMain || st.IsMain) && n.codexBoundaryApplies(ctx, p.writeLaunchPolicy)) {
			return "", codexPermissionUnavailable(ctx)
		}
	}
	unlock, ok := n.assistantExec().Life().TryTake(id)
	if ok {
		defer unlock()
	}
	n.mu.Lock()
	same := p == n.processes.Session(id)
	n.mu.Unlock()
	if !ok || !same || n.conversationEditBlocked(id, p) {
		if p != nil && p.alive() {
			n.settleSoon(p)
		}
		return "queued", nil
	}
	if codex {
		if err := n.checkCodexAssistantPick(ctx, id, mode, effort); err != nil {
			return "", err
		}
	}
	prev, _ := n.modesOf(id)
	if p != nil && p.alive() && p.agent == "claude" {
		p.mu.Lock()
		restart := p.needsRestartForLocked(mode) || p.effortNeedsRestartLocked(effort)
		p.mu.Unlock()
		if !restart {
			n.preserveSessionPlanThen(id, prev, mode)
			return "now", n.setAssistantModes(ctx, p, mode, effort, true)
		}
		if !n.stopIdleAssistant(id, p) {
			n.settleSoon(p)
			return "queued", nil
		}
		n.forgetCacheWarm(id)
	}
	n.preserveSessionPlanThen(id, prev, mode)
	n.noteModes(id, mode, effort)
	n.persistModesWithModelEffort(id, "", mode, effort, true)
	if mode != "" {
		n.setAutoDegraded(id, false)
	}
	if effort != "" && p != nil && p.alive() && p.agent == "codex" {
		n.setProcModelEffort(p, effort, false)
	}
	return "resume", nil
}

// flushConversationEdit runs on a settled round or just before resolving the
// next send. A refused edit is not retried on every subsequent message.
func (n *Node) flushConversationEdit(ctx context.Context, id string) error {
	mode, effort, failed := n.assistantExec().PendingModes(id)
	if failed || mode == "" && effort == "" {
		return nil
	}
	kind, err := n.applyConversationEdit(ctx, id, mode, effort)
	if kind == "queued" {
		return nil
	}
	if err != nil {
		n.assistantExec().RememberModes(id, mode, effort, true)
		if mode != "" {
			n.reportModeRestart(id, mode, proto.ModeRestartFailed, proto.ModeRestartReasonStartFailed)
		}
	} else {
		n.assistantExec().RememberModes(id, "", "", false)
		if mode != "" {
			n.reportModeRestart(id, mode, proto.ModeRestartDone, "")
		}
	}
	n.notifySessions()
	return err
}

func (n *Node) settleConversationEdit(p *assistantProc) {
	mode, effort, failed := n.assistantExec().PendingModes(p.id)
	if failed || mode == "" && effort == "" {
		return
	}
	release, ok := n.execution().Writes().TryTake(p.id)
	if !ok {
		n.settleSoon(p)
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := n.flushConversationEdit(ctx, p.id); err != nil {
		n.logf("assistant %s: deferred settings refused: %v", short(p.id), err)
	}
}

const assistantEffortEnv = "CLAUDE_CODE_EFFORT_LEVEL"

// The shell default is removed from our child. Do not change managed, project,
// profile or launcher settings; refuse a choice that cannot take effect there.
func (n *Node) fixedAssistantEffort(cwd, configPath, settings string, c assistantCompaction) string {
	var probe Probe
	if c.probe != nil {
		probe = *c.probe
	}
	layers, _ := claudeEnvLayers(probe, settings, configPath, cwd, n.home)
	for _, layer := range layers {
		if v, ok := layer[assistantEffortEnv]; ok {
			return v
		}
	}
	return ""
}

func checkFixedAssistantEffort(fixed, want string) error {
	if fixed != "" && want != "" && fixed != want {
		return i18n.Err("assistant-models.err_effort_unsupported")
	}
	return nil
}
