package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistantskills"
	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/node/mcpcatalog"
	"github.com/nwverse/persona/server/internal/node/nodekit"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

const codexAssistantClient = "persona"

var errCodexAssistantThreadUnresolved = errors.New("cannot resolve the Codex assistant's raw thread ID")

type codexThreadOptions struct {
	mode          string
	compactLimit  int
	compactPrompt string
	routine       string
}

func (e modelExecution) codexRoutineScope(mode string) string {
	return nodekit.CodexRoutineScope(codexModeIsReadOnly(mode), e.Strict, e.Source.Role, e.Source.Routine)
}

func (n *Node) codexAssistantConfig(key string, servers []string, opts codexThreadOptions) map[string]any {
	return nodekit.CodexAssistantConfig(nodekit.CodexThreadConfig(opts.compactLimit, opts.compactPrompt),
		servers, n.bin, nodekit.AssistantMCPEnv(key, n.dir), codexToolTimeout, opts.routine)
}

// start does the handshake and opens the thread: thread/start for a new conversation (Codex picks the id),
// thread/resume for an existing one.
func (c *codexConn) start(ctx context.Context, id, cwd string, resume bool, startup ...codexThreadOptions) error {
	n := c.p.ownerOr(c.n)
	var init struct {
		CodexHome string `json:"codexHome"`
	}
	clientName := codexAssistantClient
	if err := c.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": clientName, "title": "Persona", "version": "1"},
		"capabilities": map[string]any{"experimentalApi": true, "requestAttestation": false},
	}, &init); err != nil {
		return err
	}
	home := canonicalCodexHome(init.CodexHome, n.home)
	if c.resumeSource.home != "" && home != c.resumeSource.home {
		return errors.New("Codex did not attest the expected home")
	}
	if c.p.agent == "codex" && !resume && n.codices != nil &&
		(home == "" || n.sessionScope != nil && !sameScopePath(home, n.sessionScope.codex)) {
		return errors.New("Codex did not attest an eligible home")
	}
	if err := c.send(map[string]any{"jsonrpc": "2.0", "method": "initialized"}); err != nil {
		return err
	}
	if c.p.agent == "codex" && c.p.model.Model == "" && (c.p.launcher == "" || c.p.launcher == "codex") {
		if err := validateCodexConfigModel(firstNonEmpty(init.CodexHome, n.codexHome())); err != nil {
			return err
		}
	}
	// The extensions' skills are installed for Claude under .claude/skills (assistantLarkEnv); Codex reads the same format.
	if err := c.call(ctx, "skills/extraRoots/set", map[string]any{"extraRoots": []string{filepath.Join(cwd, ".claude", "skills")}}, nil); err != nil {
		n.logger.Printf("assistant codex: skills root: %v", err)
	}
	var opts codexThreadOptions
	if len(startup) > 0 {
		opts = startup[0]
	}
	mode := firstNonEmpty(opts.mode, n.codexPermissionMode(id))
	params := map[string]any{"cwd": cwd}
	if mode != "" {
		approval, sandbox := codexPolicy(mode)
		params["approvalPolicy"], params["sandbox"] = approval, sandbox
	}
	mainCodex := c.p.agent == "codex" && c.p.model.IsMain && c.p.origin != originInbox
	writeBoundary := mainCodex && n.codexBoundaryApplies(ctx, c.p.writeLaunchPolicy)
	if c.p.agent == "codex" {
		opts.routine = c.p.codexRoutine
		config := n.codexAssistantConfig(c.key, nodekit.CodexAssistantServers(c.p.personaMCPOnly), opts)
		if writeBoundary {
			if err := c.trustBoundaryHook(ctx, cwd, config); err != nil {
				return err
			}
		}
		if mainCodex {
			nodekit.DefaultMainToolOutput(ctx, cwd, config, c.call)
		}
		params["config"] = config
		c.startup.Arm(mcpcatalog.RequiresSpaceTools(identity.InSpace(c.p.cwd), c.p.origin == originInbox, c.p.guest, c.p.codexRoutine+c.p.model.Source.Routine, c.p.toolSet), n.logf)
	}
	if writeBoundary && !codexModeIsReadOnly(mode) {
		params["approvalPolicy"], params["approvalsReviewer"] = "on-request", "user"
		roots, err := n.codexBoundaryRoots(ctx, true, cwd, c.p.writeLaunchPolicy)
		if err != nil {
			return err
		}
		if len(roots) > 0 && !codexModeIsReadOnly(mode) {
			params["approvalPolicy"], params["sandbox"] = "on-request", "workspace-write"
		}
	}
	if c.p.model.Model != "" {
		params["model"] = c.p.model.Model
	}
	// AGENTS.md supplies the bounded entry. Codex has no native .agents/rules loader, so the exact remainder
	// travels on both start and resume through its authoritative developer-instruction channel.
	remainder, err := assistantInstructionRemainder(cwd, true)
	if err != nil {
		return err
	}
	memoryPrompt := ""
	if c.p.origin != originInbox && n.assistantOrigin(id) != originInbox && !(oneMemory(cwd) && n.assistantLark(ctx).AutoMemoryOff) {
		memoryPrompt = codexMemoryPrompt(c.memDir)
	}
	system := c.p.model.systemLayer()
	if c.p.agent == "codex" && c.p.origin != originInbox {
		system = n.localSystemLayer(cwd, c.p.model)
	}
	if dev := prompts.RenderCodexInstructions(memoryPrompt, joinInstructionRemainderAndPolicy(remainder, system)); dev != "" {
		params["developerInstructions"] = dev
	}
	var res struct {
		Model       string          `json:"model"`
		ServiceTier json.RawMessage `json:"serviceTier"`
		codexPolicyReply
		ReasoningEffort string `json:"reasoningEffort"`
		Thread          struct {
			ID   string `json:"id"`
			Path string `json:"path"`
		} `json:"thread"`
	}
	method := "thread/start"
	rawID := id
	if resume {
		method = "thread/resume"
		if c.resumeSource.thread != "" {
			if err := n.checkAssistantDir(c.p.cwd, n.assistantManagerID.Load()); err != nil {
				return err
			}
			rawID = c.resumeSource.thread
		} else if c.p.agent == "codex" && strings.HasPrefix(id, "c0de-") {
			return errCodexAssistantThreadUnresolved
		}
		params["threadId"] = rawID
		params["excludeTurns"] = true
	}
	if err := c.openAssistantThread(ctx, method, params, &res); err != nil {
		if resume && nodekit.IsCodexArchivedError(err) {
			n.logger.Printf("assistant codex %s: thread is archived, unarchiving once and retrying resume", short(id))
			if unarchiveErr := c.call(ctx, "thread/unarchive", map[string]any{"threadId": rawID}, nil); unarchiveErr != nil {
				return fmt.Errorf("codex thread %s is archived and could not be unarchived: %w", short(id), unarchiveErr)
			}
			if retryErr := c.openAssistantThread(ctx, method, params, &res); retryErr != nil {
				return retryErr
			}
		} else {
			return err
		}
	}
	var sandbox struct{ Type string }
	_ = json.Unmarshal(res.Sandbox, &sandbox)
	if writeBoundary {
		if res.Thread.ID == "" {
			return errors.New("Codex did not return a thread id for the main conversation write hook")
		}
		if err := c.attestBoundaryHook(ctx, res.Thread.ID); err != nil {
			return err
		}
	}
	if writeBoundary && !codexModeIsReadOnly(mode) {
		var approval string
		if err := json.Unmarshal(res.ApprovalPolicy, &approval); err != nil || approval != "on-request" {
			return errors.New("Codex did not attest the main conversation's approval policy")
		}
		if params["sandbox"] == "workspace-write" && sandbox.Type != "workspaceWrite" {
			return errors.New("Codex did not attest the main conversation's workspace sandbox")
		}
	}
	if res.Thread.ID == "" {
		return errors.New("no thread id")
	}
	threadPath := stripWinExtendedPath(res.Thread.Path)
	sessionID := res.Thread.ID
	if c.p.agent == "codex" && !resume && n.codices != nil {
		sessionID = n.registerCodexAssistant(home, res.Thread.ID, threadPath)
		if sessionID == "" {
			return errCodexAssistantThreadUnresolved
		}
	} else if rawID != id {
		sessionID = id
	}
	if resume && res.Thread.ID != rawID {
		if st, ok := n.state.get(id); ok && st.SegmentOperation != "" && st.AwaitingFirstMessage {
			return missingSegmentGeneration(ctx)
		}
		if c.resumeSource.home != "" {
			return errors.New("Codex returned a different thread on resume")
		}
	}
	if c.p.runner != nil && sessionID != id {
		if err := runnerSlots.bindSession(c.p.runner, appServerRunnerSlot(n.dir, sessionID)); err != nil {
			return err
		}
	}
	control := (!resume || rawID == res.Thread.ID) && c.p.agent == "codex" && !c.p.guest && c.p.origin != originInbox && !writeBoundary && res.native(res.Sandbox).mode() != "" && c.unmanagedPermissions(ctx) && c.supportsThreadSettings(ctx, res.Thread.ID)
	c.mu.Lock()
	c.permissions = codexThreadPermissions{}
	c.permissions.observe(res.codexPolicyReply, res.Sandbox)
	c.permissionControl = control
	c.configuredEffort = res.ReasoningEffort
	c.threadID = res.Thread.ID
	if !resume && c.p.agent == "codex" {
		c.title = nodekit.NewCodexThreadTitle(c.threadID, c.call)
	}
	// A new mode needs thread/start or thread/resume to confirm it. Turn replies do not echo policy.
	c.policy = nodekit.CodexPolicy{}
	if !resume || rawID == res.Thread.ID {
		spec := codexPolicySpec(mode)
		c.policy = nodekit.ConfirmThread(sessionID, c.threadID, mode, spec.approval, spec.turnType, res.ApprovalPolicy, sandbox.Type)
	}
	c.speedModel = res.Model
	c.serviceTier = codexServiceTier(res.ServiceTier)
	c.mu.Unlock()
	n.mu.Lock()
	c.p.mu.Lock()
	c.p.id = sessionID
	c.p.mu.Unlock()
	if threadPath != "" {
		n.paths[sessionID] = threadPath // Codex said so (CODEX_HOME may not be ~/.codex)
		if n.pathsAt == nil {
			n.pathsAt = map[string]time.Time{}
		}
		n.pathsAt[sessionID] = time.Now()
	}
	n.mu.Unlock()
	if c.p.agent == "codex" {
		c.loadSpeedModels(ctx)
	}
	if c.nameGates != nil { // larkCheck records what it confirmed under this id (p.id): the addresses stand for it from now on
		c.nameGates(sessionID)
	}
	return nil
}

// openAssistantThread gives a writer outside this node's runner table a brief chance to exit.
// A retry here only opens the thread. The assistant has not sent any user input.
func (c *codexConn) openAssistantThread(ctx context.Context, method string, params map[string]any, out any) error {
	err := c.call(ctx, method, params, out)
	if method != "thread/resume" || c.p.agent != "codex" {
		return err
	}
	return nodekit.RetryCodexResume(ctx, err, codexWriterConflict, func(retry context.Context) error {
		return c.call(retry, method, params, out)
	})
}

// codexPermissionMode returns only a mode selected for this conversation, including a manager default.
// The transcript describes Codex's effective policy, which must not become an explicit Persona override:
// projecting a configured workspace policy onto "auto", for example, would disable its network access.
func (n *Node) codexPermissionMode(id string) string {
	n.mu.Lock()
	mode := n.modes[id].Mode
	n.mu.Unlock()
	if mode != "" {
		return mode
	}
	if n.state != nil {
		if st, ok := n.state.get(id); ok {
			return st.AppMode
		}
	}
	return ""
}

// codexPolicy maps the explicitly selected permission mode or capability level to native thread and turn settings.
// Full access disables command approvals; connector confirmations remain in their proxies and CLI wrappers.
func codexPolicy(mode string) (approval, sandbox string) {
	spec := codexPolicySpec(mode)
	return spec.approval, spec.threadSandbox
}

// codexSandboxPolicy is the turn's sandbox. Read-only uses readOnly with networkAccess enabled (for loopback reporting
// and HTTPS reads while kernel-denying disk writes); workspace-write keeps network open under untrusted approvals and
// closed under on-request/auto so network egress escalates; full access uses dangerFullAccess.
func codexSandboxPolicy(mode, memDir string) map[string]any {
	return codexPolicySpec(mode).sandboxPolicy(memDir)
}

// Validate the live Codex model, not the launcher's name or the model of
// the previous rollout. A stopped conversation is checked again at delivery.
func (n *Node) checkCodexAssistantPick(ctx context.Context, id, mode, effort string) error {
	n.mu.Lock()
	p := n.processes.Session(id)
	n.mu.Unlock()
	st, _ := n.state.get(id)
	if mode != "" && (st.DispatchReadonly || st.IsSubagent || st.Guest != nil || st.Origin == originInbox || mode == proto.ModeBypass && codexModeIsReadOnly(st.AppMode)) {
		return codexPermissionUnavailable(ctx)
	}
	if p == nil || p.agent != "codex" || p.cx == nil || !p.alive() {
		if mode == proto.ModeBypass || mode == proto.ModeDefault {
			return codexPermissionUnavailable(ctx)
		}
		return nil
	}
	p.mu.Lock()
	execution := p.model
	p.mu.Unlock()
	if mode != "" && (p.guest || p.origin == originInbox || (execution.IsMain || st.IsMain) && n.codexBoundaryApplies(ctx, p.writeLaunchPolicy)) {
		return codexPermissionUnavailable(ctx)
	}
	if err := p.cx.checkModelEffort(execution.Model, effort); err != nil {
		return err
	}
	if mode == proto.ModeBypass || mode == proto.ModeDefault || mode == "" && effort != "" {
		return p.cx.setAssistantPermission(ctx, mode, effort, execution.Model)
	}
	return nil
}

// A native queue can start the next turn without a Persona turn/start.
// Set its policy before recording a pick, never by steering or answering a card.
func (c *codexConn) setAssistantPermission(ctx context.Context, mode, effort, model string) error {
	c.mu.Lock()
	thread, control, prior := c.threadID, c.permissionControl, c.permissions
	active := c.turnID != "" || len(c.asks) > 0
	closed := c.closed
	c.mu.Unlock()
	if closed || prior.uncertain && mode != proto.ModeDefault {
		return codexPermissionUnavailable(ctx)
	}
	if !control {
		// An idle process before its first handshake can still receive its
		// launch settings. An incomplete native reply is not a launch.
		if mode != "" && (prior.revision != 0 || active) {
			return codexPermissionUnavailable(ctx)
		}
		return nil
	}
	if thread == "" || prior.current.mode() == "" || effort == effortAuto {
		return codexPermissionUnavailable(ctx)
	}
	if mode != "" && !c.unmanagedPermissions(ctx) {
		c.mu.Lock()
		c.permissionControl = false
		c.mu.Unlock()
		return codexPermissionUnavailable(ctx)
	}
	target := prior.current
	if mode != "" {
		target = prior.target(mode)
	}
	c.mu.Lock()
	if c.closed || c.threadID != thread || c.permissions.revision != prior.revision || c.permissions.changed != nil {
		c.mu.Unlock()
		return codexPermissionUnavailable(ctx)
	}
	if !prior.uncertain && prior.current.matches(target) && (effort == "" || effort == c.configuredEffort && (model == "" || model == c.speedModel)) {
		if mode != "" {
			c.permissions.picked = mode
		}
		c.mu.Unlock()
		return nil
	}
	changed := make(chan struct{})
	c.permissions.changed = changed
	c.mu.Unlock()
	params := map[string]any{"threadId": thread}
	if mode != "" {
		params["approvalPolicy"], params["sandboxPolicy"] = target.approval, target.sandbox
	}
	if effort != "" {
		params["effort"] = effort
		if model != "" {
			params["model"] = model
		}
	}
	call, cancel := context.WithTimeout(ctx, codexEffortTimeout)
	defer cancel()
	err := c.updateAndWait(call, params, changed, c.p.exited)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.permissions.changed = nil
	var rejected *codexError
	if errors.As(err, &rejected) {
		if !c.permissions.current.matches(prior.current) {
			c.permissions.uncertain = true
			return codexSettingsUnknown(ctx)
		}
		if rejected.Code == -32601 {
			c.permissionControl = false
		}
		return refusal("codex_refused", rejected.Error(), nil)
	}
	c.permissions.uncertain = err != nil || c.threadID != thread || c.closed || !c.permissions.current.matches(target) || (effort != "" && (c.configuredEffort != effort || model != "" && model != c.speedModel))
	if c.permissions.uncertain {
		return codexSettingsUnknown(ctx)
	}
	if mode != "" {
		c.permissions.picked = mode
	}
	return nil
}

func (c *codexConn) checkModelEffort(model, effort string) error {
	if effort == "" || effort == effortAuto {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	model = firstNonEmpty(model, c.speedModel)
	if c.models[model].levels == nil {
		return codexEffortRefusal(codexEffortLevels, effort)
	}
	return checkCodexStartEffort(c.models, model, effort)
}

// deliver starts an idle thread or sends a follow-up to the active thread.
// live is the optional <persona-context> block (assistant_context.go).
func (c *codexConn) deliver(ctx context.Context, live, text string, images []proto.Image, skills ...assistantskills.Entry) error {
	n := c.p.ownerOr(c.n)
	input := []map[string]any{}
	for _, skill := range skills {
		input = append(input, map[string]any{"type": "skill", "name": skill.Name, "path": skill.Path})
	}
	if live != "" {
		input = append(input, map[string]any{"type": "text", "text": live, "text_elements": []any{}})
	}
	if strings.TrimSpace(text) != "" || len(images) == 0 {
		input = append(input, map[string]any{"type": "text", "text": text, "text_elements": []any{}})
	}
	// Local files: the rollout records their paths, which the app shows as thumbnails (transcript/codex.go).
	paths, err := n.saveImages(images)
	if err != nil {
		return err
	}
	for _, p := range paths {
		input = append(input, map[string]any{"type": "localImage", "path": p})
	}
	if c.p.agent == "codex" {
		c.p.settingsMu.Lock()
		defer c.p.settingsMu.Unlock()
	}
	c.p.mu.Lock()
	sessionID := c.p.id
	execution := c.p.model
	model := c.p.model.Model
	isMain := c.p.model.IsMain
	useEffort, modelEffort := c.p.model.UseEffort, c.p.model.Effort
	c.p.mu.Unlock()
	c.mu.Lock()
	thread, turn := c.threadID, c.turnID
	waiting := len(c.asks) != 0
	permissions := c.permissions
	c.mu.Unlock()
	if permissions.uncertain {
		return codexSettingsUnknown(ctx)
	}
	mode := n.codexPermissionMode(sessionID)
	if permissions.picked != "" && mode == permissions.picked && permissions.current.mode() != mode {
		return codexSettingsUnknown(ctx)
	}
	if c.p.agent == "codex" && n.isDispatchReadonly(sessionID) && !codexModeIsReadOnly(mode) {
		return codexPermissionUnavailable(ctx)
	}
	if c.p.agent == "codex" && c.p.codexRoutine != execution.codexRoutineScope(mode) {
		return errAssistantOriginBusy
	}
	_, main := n.writeBoundaryMain(sessionID)
	writeBoundary := c.p.agent == "codex" && (main || isMain) && c.p.origin != originInbox && n.codexBoundaryApplies(ctx, c.p.writeLaunchPolicy)
	if writeBoundary {
		if err := c.attestBoundaryHook(ctx, thread); err != nil {
			return err
		}
	}
	if turn != "" {
		// Older Assistant sends omit the choice and merge into the live turn.
		if explicitQueue(ctx) || waiting || c.p.compactionInProgress() || n.steerBlocked(sessionID) {
			return c.queueInput(ctx, thread, input)
		}
		err := c.call(ctx, "turn/steer", map[string]any{"threadId": thread, "input": input, "expectedTurnId": turn}, nil)
		if err == nil {
			if c.p != nil {
				c.p.printed()
			}
			return nil
		}
		if !codexNoActiveTurn(err) {
			return codexSendError(err)
		}
	}
	_, effort := n.modesOf(sessionID)
	if useEffort {
		effort = modelEffort
	}
	params := map[string]any{"threadId": thread, "input": input}
	if mode != "" {
		approval, _ := codexPolicy(mode)
		params["approvalPolicy"], params["sandboxPolicy"] = approval, codexSandboxPolicy(mode, c.memDir)
		// Do not widen a restored workspace on the first Persona-started turn.
		if mode == permissions.picked {
			params["approvalPolicy"], params["sandboxPolicy"] = permissions.current.approval, permissions.current.sandbox
		}
	}
	if writeBoundary && !codexModeIsReadOnly(mode) { // a read-only turn writes nothing: no roots to look up
		params["approvalPolicy"], params["approvalsReviewer"] = "on-request", "user"
		roots, err := n.codexBoundaryRoots(ctx, true, c.p.cwd, c.p.writeLaunchPolicy)
		if err != nil {
			return err
		}
		if len(roots) > 0 {
			params["approvalPolicy"], params["sandboxPolicy"] = "on-request", codexBoundaryPolicy(roots)
		}
	}
	if model != "" {
		params["model"] = model
	}
	if c.p.agent == "codex" {
		if err := c.checkModelEffort(model, effort); err != nil {
			return err
		}
	}
	if effort != "" && effort != effortAuto { // auto: the model's own default, which is no effort at all for Codex
		params["effort"] = effort
	}
	var res struct {
		Turn struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"turn"`
	}
	// No evidence from an earlier turn survives a failed or ambiguous start.
	c.mu.Lock()
	c.policy.EndTurn()
	c.mu.Unlock()
	sentAt, err := c.startup.StartTurn(ctx, thread, c.call, params, &res)
	if err != nil {
		return err
	}
	if c.p != nil {
		c.p.printed()
	}
	n.ttft.arm(sessionID, sentAt, res.Turn.ID)
	c.mu.Lock()
	if res.Turn.ID != "" && c.endedTurnID != res.Turn.ID {
		c.turnID = res.Turn.ID
		c.policy.StartTurn(thread, res.Turn.ID, res.Turn.Status, mode, params)
	}
	c.mu.Unlock()
	return nil
}

// interrupt stops the running turn; the process and its thread stay for the next message. The turn's commands go
// too: turn/interrupt leaves a running command behind as a background terminal (a `sleep 120` kept running), so
// they are cleaned up like Claude's are when its process is killed.
func (c *codexConn) interrupt(ctx context.Context) error {
	c.mu.Lock()
	thread, turn := c.threadID, c.turnID
	c.mu.Unlock()
	if thread == "" {
		return nil
	}
	if turn != "" {
		if err := c.call(ctx, "turn/interrupt", map[string]any{"threadId": thread, "turnId": turn}, nil); err != nil {
			return err
		}
	}
	return c.cleanBackgroundTerminals(ctx)
}

// cleanBackgroundTerminals asks Codex to stop PTY-hosted background terminals. The response acknowledges that
// Codex queued the operation. Discard lists from before or during the RPC and keep the previous inventory until
// a subsequent list observes what is running.
func (c *codexConn) cleanBackgroundTerminals(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c.mu.Lock()
	thread := c.threadID
	c.mu.Unlock()
	if thread == "" {
		return nil
	}
	p := c.p
	p.mu.Lock()
	p.tasksCleaning++
	p.invalidateUpdateTasksLocked()
	p.mu.Unlock()
	err := c.call(ctx, "thread/backgroundTerminals/clean", map[string]any{"threadId": thread}, nil)
	p.mu.Lock()
	p.tasksCleaning--
	p.invalidateUpdateTasksLocked()
	p.mu.Unlock()
	if err != nil {
		p.ownerOr(c.n).logger.Printf("assistant codex %s: clean background terminals: %v", short(thread), err)
	}
	return err
}

// compact asks Codex to compact the thread (the user's compaction, assistant_compact.go); it reports the end with
// thread/compacted or a contextCompaction item, or a turn that ends without one.
func (c *codexConn) compact(ctx context.Context) error {
	c.mu.Lock()
	thread := c.threadID
	c.mu.Unlock()
	return c.call(ctx, "thread/compact/start", map[string]any{"threadId": thread}, nil)
}

// compacted: Codex compacted the thread; the user's compaction, if one was running, is done.
func (c *codexConn) compacted() {
	c.p.ownerOr(c.n).contextCompacted(c.p.id) // the snapshots it had seen were summarized away (assistant_context.go)
	c.p.mu.Lock()
	manual := c.p.manual
	c.p.manual, c.p.compacting = false, false
	c.p.mu.Unlock()
	c.compactedInTurn(manual) // whether it made room, the next request says (assistant_codex_compaction_loop.go)
	if manual {
		c.p.ownerOr(c.n).compactionEnded(c.p.id, "")
	}
}

// readBackgroundTasks requires the app-server to return an explicit terminal inventory.
func (c *codexConn) readBackgroundTasks(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c.mu.Lock()
	thread := c.threadID
	c.mu.Unlock()
	if thread == "" {
		return nil, errors.New("no Codex thread for background inventory")
	}
	var res struct {
		Data *[]*struct {
			Command string `json:"command"`
		} `json:"data"`
	}
	if err := c.call(ctx, "thread/backgroundTerminals/list", map[string]any{"threadId": thread}, &res); err != nil {
		return nil, err
	}
	if res.Data == nil {
		return nil, errors.New("Codex background inventory is missing")
	}
	tasks := make([]string, 0, len(*res.Data))
	for _, t := range *res.Data {
		if t == nil {
			return nil, errors.New("Codex background terminal entry is null")
		}
		tasks = append(tasks, "后台命令："+unwrapShell(t.Command))
	}
	return tasks, nil
}

// refreshIdleCodexTasks refreshes a live, idle Codex process's cached background terminals.
// Codex app-server emits no push notification when a background terminal exits, so callers
// refresh before letting stale tasks block a restart.
func (p *assistantProc) refreshIdleCodexTasks(ctx context.Context, requireObservation bool) {
	p.mu.Lock()
	done := p.tasksSyncDone
	refresh := p.cx != nil && !p.busy && !p.compacting && (done != nil || len(p.tasks) > 0 || requireObservation && !p.tasksObserved)
	p.mu.Unlock()
	if refresh && p.alive() {
		if done != nil {
			p.cx.waitTaskSync(ctx, done)
		} else {
			p.cx.syncTasks(ctx)
		}
	}
}

// Only the creating connection of an adopted Codex thread owns its raw ID and last acknowledged name.
func (n *Node) codexAssistantTitle(id string) *nodekit.CodexThreadTitle {
	n.mu.Lock()
	p := n.processes.Session(id)
	n.mu.Unlock()
	if p == nil || p.cx == nil || p.stopped.Load() {
		return nil
	}
	p.cx.mu.Lock()
	defer p.cx.mu.Unlock()
	return p.cx.title
}
