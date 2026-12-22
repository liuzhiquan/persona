package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/dispatchcap"
	"github.com/nwverse/persona/server/internal/assistant/launch/launchadapt"
	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistant/rolepipeline"
	"github.com/nwverse/persona/server/internal/assistant/task/permconfirm"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

// The multi-role stage pipeline (docs/assistant/collaboration-roles.md, Labs: collaboration_roles): one ordered Postgres document per to-do; receipts satisfy the stage contract and never infer completion from silence.

var (
	errRolePipelineOff      = rolepipeline.ErrOff
	errRolePipelineNotFound = rolepipeline.ErrNotFound
	errRolePipelineConflict = rolepipeline.ErrConflict
	errRolePipelineInvalid  = rolepipeline.ErrInvalid
)

const rolePipelineBodyMost = 64 << 10

type rolePipelineBook struct {
	mu       sync.Mutex
	byTodo   map[string]*assistantwire.RolePipeline
	starting map[string]bool
}

func (s *Service) collaborationRoles(ctx context.Context) []assistantwire.CollaborationRole {
	if !s.collaborationRolesEnabled(ctx) {
		return nil
	}
	profile, err := s.models().RoleSnapshot(ctx)
	if err != nil || profile == nil {
		return nil
	}
	return rolepipeline.Catalog(profile.Tiers, models.SuperviseRole)
}

func (s *Service) rolePipelineOn(ctx context.Context) bool {
	return s.settings(ctx).collaborationRolesOn()
}

func (s *Service) dispatchRolePipelineForTodo(ctx context.Context, todoID string) {
	if !s.rolePipelineOn(ctx) {
		return
	}
	p, err := s.loadRolePipeline(ctx, todoID)
	if err != nil || p == nil {
		return
	}
	if t, ok := s.todoNow(todoID); ok {
		s.dispatchRoleStage(ctx, t, p)
	}
}

func (s *Service) hydrateTodoRolePipelines(ctx context.Context, list []listedTodo) {
	if !s.rolePipelineOn(ctx) {
		for i := range list {
			list[i].RolePipeline = nil
		}
		return
	}
	ids := make([]string, 0, len(list))
	seen := make(map[string]bool, len(list))
	for i := range list {
		if id := list[i].ID; id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	loaded := map[string]*assistantwire.RolePipeline{}
	var missing []string
	s.rolePipelines.mu.Lock()
	for _, id := range ids {
		if p := s.rolePipelines.byTodo[id]; p != nil {
			loaded[id] = p
		} else {
			missing = append(missing, id)
		}
	}
	s.rolePipelines.mu.Unlock()
	for id, p := range s.loadMissingRolePipelines(ctx, missing) {
		loaded[id] = p
		rolepipeline.ScheduleSeatTimeout(ctx, personalHost{s, Todo{ID: id}}, p.Current, p)
	}
	s.projectRolePipelines(ctx, list, loaded)
}

// projectRolePipelines builds the server's single authoritative pipeline summary for each row: stored document,
// task phase/wait state and the bound stage session's live state fused into effective_state.
func (s *Service) projectRolePipelines(ctx context.Context, list []listedTodo, loaded map[string]*assistantwire.RolePipeline) {
	if len(loaded) == 0 {
		return
	}
	now, lists := time.Now().UTC(), machineSessions{}
	for i := range list {
		p := loaded[list[i].ID]
		if p == nil {
			continue
		}
		t, sum := list[i].Todo, rolepipeline.SummaryOf(p)
		var agents []proto.Session
		if rolepipeline.ObservesLive(p) || p.State == assistantwire.RolePipelineNeedsUser {
			agents = s.taskAgentsIn(ctx, t, lists)
		}
		decisionOpen := t.DoneAt == nil && (list[i].Ask != nil ||
			t.Supervision != nil && t.Supervision.state(t) == reviewNeedsUser)
		reworking := t.Supervision != nil && t.Supervision.state(t) == reviewRework
		facts := rolepipeline.TaskFacts{
			Done: t.DoneAt != nil, Cancelled: t.Cancelled(), StartFailed: t.StartError != "",
			Waiting: t.WaitingKind != "" && t.WaitingKind != db.WaitingKindOwnerDecision && t.WaitingKind != db.WaitingKindOwnerAction ||
				t.WaitState != nil && t.WaitState.WaitingOn != assistantwire.WaitUser || t.Supervision != nil && t.Supervision.state(t) == reviewParked,
			TakenOver:    externalRunActive(t.ExternalRun),
			DecisionOpen: decisionOpen, Reworking: reworking,
			SessionActive: rolepipeline.HasActiveSession(p, agents, now),
		}
		sum.EffectiveState = rolepipeline.EffectiveState(p, facts, rolepipeline.ObserveSessions(p, agents, now))
		rolepipeline.NormalizeSummarySeats(sum)
		list[i].RolePipeline = sum
	}
}

// loadMissingRolePipelines reads and caches the persisted rows for ids, at most one batch query.
func (s *Service) loadMissingRolePipelines(ctx context.Context, ids []string) map[string]*assistantwire.RolePipeline {
	return rolepipeline.LoadMissing(ctx, rolePipelineStoreHost{s}, ids)
}

// loadRolePipeline reads the cached document, or the store row once; a missing document is (nil, nil).
func (s *Service) loadRolePipeline(ctx context.Context, todoID string) (*assistantwire.RolePipeline, error) {
	return rolepipeline.Load(ctx, rolePipelineStoreHost{s}, todoID)
}

// rearmRolePipelineTimeouts restores persisted pending/running seat timers after a manager restart.
func (s *Service) rearmRolePipelineTimeouts(ctx context.Context) {
	if !s.rolePipelineOn(ctx) {
		return
	}
	s.todos.mu.RLock()
	ids := make([]string, 0, len(s.todos.todos))
	for id := range s.todos.todos {
		ids = append(ids, id)
	}
	s.todos.mu.RUnlock()
	for id, p := range s.loadMissingRolePipelines(ctx, ids) {
		rolepipeline.ScheduleSeatTimeout(ctx, personalHost{s, Todo{ID: id}}, p.Current, p)
	}
}

// saveRolePipeline writes with compare-and-set on expected revision and returns the new revision.
func (s *Service) saveRolePipeline(ctx context.Context, p *assistantwire.RolePipeline, expected int64, now time.Time) (*assistantwire.RolePipeline, error) {
	return rolepipeline.Save(ctx, rolePipelineStoreHost{s}, p, expected, now)
}

func (s *Service) deleteRolePipeline(ctx context.Context, todoID string) {
	rolepipeline.Delete(ctx, rolePipelineStoreHost{s}, todoID)
}

// rolePipelineStoreHost adapts Service's cache and store for the pipeline persistence component.
type rolePipelineStoreHost struct{ s *Service }

func (h rolePipelineStoreHost) On(ctx context.Context) bool { return h.s.rolePipelineOn(ctx) }
func (h rolePipelineStoreHost) Store() rolepipeline.PipelineStore {
	st, _ := h.s.store().(rolepipeline.PipelineStore)
	return st
}
func (h rolePipelineStoreHost) Cached(todoID string) *assistantwire.RolePipeline {
	h.s.rolePipelines.mu.Lock()
	defer h.s.rolePipelines.mu.Unlock()
	if p := h.s.rolePipelines.byTodo[todoID]; p != nil {
		return rolepipeline.Clone(p)
	}
	return nil
}
func (h rolePipelineStoreHost) SetCached(todoID string, p *assistantwire.RolePipeline) {
	h.s.rolePipelines.mu.Lock()
	if h.s.rolePipelines.byTodo == nil {
		h.s.rolePipelines.byTodo = map[string]*assistantwire.RolePipeline{}
	}
	h.s.rolePipelines.byTodo[todoID] = rolepipeline.Clone(p)
	h.s.rolePipelines.mu.Unlock()
}
func (h rolePipelineStoreHost) PutCachedIfAbsent(todoID string, p *assistantwire.RolePipeline) {
	h.s.rolePipelines.mu.Lock()
	if h.s.rolePipelines.byTodo == nil {
		h.s.rolePipelines.byTodo = map[string]*assistantwire.RolePipeline{}
	}
	if h.s.rolePipelines.byTodo[todoID] == nil {
		h.s.rolePipelines.byTodo[todoID] = rolepipeline.Clone(p)
	}
	h.s.rolePipelines.mu.Unlock()
}
func (h rolePipelineStoreHost) DropCached(todoID string) {
	h.s.rolePipelines.mu.Lock()
	delete(h.s.rolePipelines.byTodo, todoID)
	h.s.rolePipelines.mu.Unlock()
}
func (h rolePipelineStoreHost) SaveCached(ctx context.Context, p *assistantwire.RolePipeline, expected int64) (*assistantwire.RolePipeline, error) {
	h.s.rolePipelines.mu.Lock()
	if h.s.rolePipelines.byTodo == nil {
		h.s.rolePipelines.byTodo = map[string]*assistantwire.RolePipeline{}
	}
	cur := h.s.rolePipelines.byTodo[string(p.TodoID)]
	saved, err := rolepipeline.CleanupCached(cur, p, expected)
	if err == nil {
		h.s.rolePipelines.byTodo[string(p.TodoID)] = rolepipeline.Clone(p)
	}
	h.s.rolePipelines.mu.Unlock()
	return saved, err
}
func (h rolePipelineStoreHost) ScheduleTimeout(ctx context.Context, todoID string, p *assistantwire.RolePipeline) {
	rolepipeline.ScheduleSeatTimeout(ctx, personalHost{h.s, Todo{ID: todoID}}, p.Current, p)
}
func (h rolePipelineStoreHost) Changed(ctx context.Context) { h.s.todosChanged(ctx) }
func (h rolePipelineStoreHost) Logf(format string, args ...any) {
	h.s.logf(format, args...)
}

// createRolePipeline validates, stores and dispatches the first stage to the to-do's working agent.
func (s *Service) createRolePipeline(ctx context.Context, todo Todo, in assistantwire.RolePipelineStartRequest, now time.Time) (*assistantwire.RolePipeline, error) {
	return rolepipeline.CreateDocument(ctx, rolePipelineManagerHost{s}, todo.ID, todo.Title, in, now)
}

// createRolePipelineDocument writes the durable pipeline without sending its first prompt.
func (s *Service) createRolePipelineDocument(ctx context.Context, todo Todo, in assistantwire.RolePipelineStartRequest, now time.Time) (*assistantwire.RolePipeline, error) {
	return rolepipeline.CreateDocumentOnly(ctx, rolePipelineManagerHost{s}, todo.ID, todo.Title, in, now)
}

func (s *Service) applyRolePipelineReceipt(ctx context.Context, todoID string, in assistantwire.RolePipelineReceipt, expected int64, now time.Time) (*assistantwire.RolePipeline, assistantwire.RolePipelineDecision, error) {
	return rolepipeline.ApplyPipelineReceipt(ctx, rolePipelineManagerHost{s}, todoID, in, expected, now)
}

// rolePipelineBlocksReview is true while a running pipeline has not passed its final contract.
func (s *Service) rolePipelineBlocksReview(ctx context.Context, t Todo) (bool, string) {
	return rolepipeline.BlocksReviewOperation(ctx, rolePipelineManagerHost{s}, t.ID)
}

type rolePipelineReportOutcome = rolepipeline.ReportOutcome

type rolePipelineReviewCommit = rolepipeline.ReviewCommit

// planRolePipelineReview computes the pure pipeline transition for a review and, when it dispatches a rework, the
// handoff intent committed with that same document revision.
func (s *Service) planRolePipelineReview(ctx context.Context, t Todo, verdict, note string, checks []assistantwire.ReviewCheck, requestKey string, now time.Time, withDispatch bool) (*rolePipelineReviewCommit, error) {
	return rolepipeline.PlanReviewOperation(ctx, rolePipelineManagerHost{s}, t.ID, verdict, note, checks, requestKey, now, withDispatch)
}

// preflightRolePipelineRework validates a supervisor rework against an existing pipeline before any review ledger or
// feed write. It is strictly read-only: no cache write, seat settlement or timer is started.
func (s *Service) preflightRolePipelineRework(ctx context.Context, t Todo, note string, checks []assistantwire.ReviewCheck, now time.Time) error {
	return rolepipeline.CheckPreflightRework(ctx, rolePipelineManagerHost{s}, t.ID, note, checks, now)
}

// preflightUserCheckFeedbackPipeline validates owner feedback on a user_check task before any write.
func (s *Service) preflightUserCheckFeedbackPipeline(ctx context.Context, t Todo, note string, now time.Time) (bool, error) {
	return s.preflightUserCheckFeedbackPipelineRequest(ctx, t, note, "", now)
}

func (s *Service) preflightUserCheckFeedbackPipelineRequest(ctx context.Context, t Todo, note, requestKey string, now time.Time) (bool, error) {
	return rolepipeline.PreflightUserCheckFeedbackRequest(ctx, rolePipelineManagerHost{s}, t.ID, note, requestKey, now)
}

// syncRolePipelineTaskReview makes task_review (and task lifecycle closure) authoritative over the pipeline.
func (s *Service) syncRolePipelineTaskReview(ctx context.Context, t Todo, verdict, note string, now time.Time) rolepipeline.TaskReviewSync {
	res, err := s.syncRolePipelineTaskReviewChecks(ctx, t, verdict, note, nil, now)
	if err != nil {
		s.logf("task %s: task_review pipeline sync: %v", t.ID, err)
	}
	return res
}

// syncRolePipelineTaskReviewChecks applies task_review to the pipeline with evidence.
func (s *Service) syncRolePipelineTaskReviewChecks(ctx context.Context, t Todo, verdict, note string, checks []assistantwire.ReviewCheck, now time.Time) (rolepipeline.TaskReviewSync, error) {
	return s.syncRolePipelineTaskReviewRequest(ctx, t, verdict, note, checks, "", now)
}

// syncRolePipelineTaskReviewRequest applies task_review to the pipeline with evidence and an optional operation key.
func (s *Service) syncRolePipelineTaskReviewRequest(ctx context.Context, t Todo, verdict, note string, checks []assistantwire.ReviewCheck, requestKey string, now time.Time) (rolepipeline.TaskReviewSync, error) {
	return rolepipeline.SyncTaskReviewRequest(ctx, rolePipelineManagerHost{s}, t.ID, verdict, note, checks, requestKey, now)
}

// finishRolePipelineReviewCommit releases superseded seats, updates the cache after a transactional commit and runs
// the prepared handoff or send. A routing failure is returned so callers never report an unrouted rework as success.
func (s *Service) finishRolePipelineReviewCommit(ctx context.Context, t Todo, commit *rolePipelineReviewCommit, saved *assistantwire.RolePipeline) error {
	return rolepipeline.FinishReviewCommit(ctx, rolePipelineManagerHost{s}, t.ID, commit, saved)
}

// markRolePipelineReview moves the supervision ledger to pending_review and wakes the supervisor.
func (s *Service) markRolePipelineReview(ctx context.Context, t Todo, p *assistantwire.RolePipeline, now time.Time) {
	if p == nil || t.Supervision == nil || t.Supervision.Supervisor == "" {
		return
	}
	_, changed, err := s.updateSupervision(ctx, t.ID, func(v *Supervision) bool {
		if v == nil {
			return false
		}
		switch v.State {
		case reviewAccepted, reviewCancelled, reviewUserCheck:
			return false
		}
		if v.State == reviewPending && v.Waits == nil {
			return false
		}
		v.State, v.Waits = reviewPending, nil
		return true
	})
	if err != nil {
		s.logf("task %s: role pipeline review state: %v", t.ID, err)
		return
	}
	if !changed {
		return
	}
	s.todosChanged(ctx)
	s.signal(superviseSignal{Todo: t.ID, Kind: sigReview, Key: fmt.Sprintf("role-pipeline:%s:%d", t.ID, p.Revision),
		Detail: "Collaboration pipeline: the final stage passed; review the result with task_review.", At: now})
}

// recordRoleStageProgress keeps the task card working after an intermediate stage or rework dispatch.
func (s *Service) recordRoleStageProgress(ctx context.Context, t Todo, machine, session, note string, now time.Time) error {
	if err := s.recordTaskRuntimeReport(ctx, t, machine, session, upReportProgress, assistantwire.TaskPhaseWorking, nil, "", nil, now); err != nil {
		return err
	}
	s.noteProgress(ctx, t.ID, TaskProgress{Kind: upReportProgress, Text: clip(oneLine(note), 200), At: now.UTC(),
		machine: s.canonical(machine), session: session})
	return nil
}

func (s *Service) bindRoleStageSession(ctx context.Context, todoID string, session assistantwire.RolePipelineStageSession, now time.Time) {
	rolepipeline.BindSessionOperation(ctx, rolePipelineManagerHost{s}, todoID, session, now)
}

// Resolve once, before deciding whether the existing session can take this stage.
func (s *Service) resolveRoleWorker(ctx context.Context, t Todo, d assistantwire.LaunchDraftInput, confirmed *PlanTask) (assistantwire.ResolvedLaunchWire, *models.TierPick, error) {
	ceiling, source := s.callerCapabilityCeiling(ctx, s.conversationMachine(ctx, t.Origin, ""), t.Origin, true)
	var fit models.StartAgent
	resolved, pick, err := s.models().ResolveTaskPlacement(ctx, models.LaunchResolveReq{OutAgent: &fit, Draft: d, DraftFn: launchadapt.DraftFromTaskPlan, TaskDispatch: true, FailClosedReadonly: true, Caller: assistantwire.LaunchCallerInput{Ceiling: ceiling, CeilingSource: source, Outbound: "allowed"}})
	if err != nil {
		return resolved, nil, err
	}
	if !d.ReadonlyWork && d.LegacyPermissionMode != "" && (resolved.EffectiveLegacyMode() != d.LegacyPermissionMode || !fit.SupportsPermissionMode(d.LegacyPermissionMode) || resolved.Capability == "readonly") {
		return resolved, nil, permconfirm.ErrExecutionPermissionChanged
	}
	if confirmed != nil {
		m, ok := s.device(ctx, d.Machine)
		if !ok {
			return resolved, nil, permconfirm.ErrExecutionPermissionChanged
		}
		if err := s.checkReplacement(ctx, confirmed, m, resolved, fit, d.Workdir); err != nil {
			return resolved, nil, err
		}
	}
	if pick != nil && pick.QuotaBlocked {
		return resolved, nil, errors.New(pick.QuotaNote)
	}
	return resolved, pick, nil
}

func (s *Service) startRoleWorker(ctx context.Context, t Todo, resolved assistantwire.ResolvedLaunchWire, pick *models.TierPick, confirmed *PlanTask, prompt, title string, key proto.StartIdempotencyKey) (proto.Session, error) {
	params := map[string]any{"prompt": s.withRoleInstruction(ctx, resolved.Runtime, prompt, pick), "tab_name": localTabName(title), "cwd": resolved.Workdir}
	if key != "" {
		params["idempotency_key"] = key
	}
	if resolved.Capability == "readonly" {
		params["readonly"] = true
	}
	if pick != nil && pick.Tier.Orchestrator != (proto.OrchestratorConfig{}) {
		params["orchestrator"] = pick.Tier.Orchestrator
	}
	startCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentStartTimeout)
	defer cancel()
	c, err := s.startResolved(startCtx, resolved, params, launchCustodyMeta{ParentKind: db.CustodyParentConversation, ParentSession: supervisorOf(t), Origin: "role-stage", TodoID: t.ID, confirmed: confirmed})
	if err == nil && c.SessionID == "" && key == "" {
		err = errors.New("no session was started")
	}
	return c, err
}

// releaseRoleStageAgent unlinks the agent a finished stage ran on, leaving its terminal and worktree intact.
func (s *Service) releaseRoleStageAgent(ctx context.Context, todoID, machine, session string) {
	if machine == "" || session == "" {
		return
	}
	if st := s.todoDB(); st != nil {
		if err := st.UnlinkTodoAgent(ctx, todoID, machine, session); err != nil {
			s.logf("task %s: unlink finished stage agent: %v", todoID, err)
		}
	}
	now := time.Now().UTC()
	s.todos.mu.Lock()
	if target := s.todos.todos[todoID]; target != nil {
		for i := range target.Agents {
			if target.Agents[i].MachineID == machine && target.Agents[i].SessionID == session {
				target.Agents[i].ReleasedAt = &now
				target.Agents[i].DismissedAt = &now
				break
			}
		}
		target.UpdatedAt = now
	}
	if s.todos.activeBySession[[2]string{machine, session}] == todoID {
		delete(s.todos.activeBySession, [2]string{machine, session})
	}
	s.todos.unlockMutated()
	s.linksChanged(ctx)
	s.todosChanged(ctx)
}

// dispatchParallelVerify starts one read-only session per seat at the locked upstream commit, releasing the writer.
func (s *Service) dispatchParallelVerify(ctx context.Context, todoID string, stageIndex int) {
	s.rolePipelines.mu.Lock()
	if s.rolePipelines.starting == nil {
		s.rolePipelines.starting = map[string]bool{}
	}
	if s.rolePipelines.starting[todoID] {
		s.rolePipelines.mu.Unlock()
		return
	}
	s.rolePipelines.starting[todoID] = true
	s.rolePipelines.mu.Unlock()
	defer func() {
		s.rolePipelines.mu.Lock()
		delete(s.rolePipelines.starting, todoID)
		s.rolePipelines.mu.Unlock()
	}()
	if t, ok := s.todoNow(todoID); ok {
		rolepipeline.DispatchParallel(ctx, personalHost{s, t}, stageIndex)
	}
}

// Record the active producer before the seats release it, so rework follows this checkout.
func (h personalHost) Producer(ctx context.Context, p *assistantwire.RolePipeline) (assistantwire.RolePipelineStageSession, bool) {
	return rolepipeline.ProducerStage(ctx, rolePipelineManagerHost{h.s}, h.t.ID, p)
}

func (h personalHost) StartSeat(ctx context.Context, p *assistantwire.RolePipeline, stage assistantwire.RolePipelineStage, ref assistantwire.RolePipelineStageSession, head string) (proto.Session, error) {
	return rolepipeline.StartSeatWorker(ctx, rolePipelineManagerHost{h.s}, h.t.ID, p, stage, ref, head)
}

func (h personalHost) LinkSeat(ctx context.Context, ss assistantwire.RolePipelineStageSession) error {
	return h.s.linkTodoAgentMembership(ctx, h.t.ID, string(ss.MachineID), string(ss.SessionID), h.t.Title, ss.Cwd, ss.Agent, "", "role-seat", "", todoAgentLinkMode{})
}

// h.t is the snapshot taken before starting the seats. A session linked
// again during fan-out belongs to its new assignment.
func (h personalHost) ReleaseProducers(ctx context.Context) {
	current, ok := h.s.todoNow(h.t.ID)
	if !ok {
		return
	}
	for _, a := range h.t.Agents {
		if a.Source == "role-seat" || a.SessionID == "" || a.ReleasedAt != nil || a.DismissedAt != nil {
			continue
		}
		for _, cur := range current.Agents {
			if cur.MachineID == a.MachineID && cur.SessionID == a.SessionID && cur.LinkedAt.Equal(a.LinkedAt) && cur.ReleasedAt == nil && cur.DismissedAt == nil && cur.Source != "role-seat" {
				h.s.releaseRoleStageAgent(ctx, h.t.ID, a.MachineID, a.SessionID)
				break
			}
		}
	}
}

func (h personalHost) NextStage(ctx context.Context, p *assistantwire.RolePipeline, decision assistantwire.RolePipelineDecision, now time.Time) {
	rolepipeline.NextStage(ctx, rolePipelineManagerHost{h.s}, h.t.ID, p, decision, now)
}

// roleStageMessage is the compact handoff an advancing stage receives on an existing or newly started Agent.
func (s *Service) roleStageMessage(ctx context.Context, t Todo, p *assistantwire.RolePipeline, stageIndex int) string {
	return rolepipeline.StageMessage(p, stageIndex, string(s.lang(ctx)), t.Title, t.Notes)
}

// dispatchRoleStage sends the current stage's prompt to the to-do's working agent. No agent yet is not an error: the
// document is durable and the app shows the stage waiting. The agent reports back through report_to_supervisor.
func (s *Service) dispatchRoleStage(ctx context.Context, t Todo, p *assistantwire.RolePipeline) error {
	return rolepipeline.DispatchStage(ctx, rolePipelineManagerHost{s}, t.ID, p)
}

func rolePipelineAgent(t Todo) (TodoAgent, bool) {
	for i := len(t.Agents) - 1; i >= 0; i-- {
		a := t.Agents[i]
		if a.Source != "role-seat" && a.SessionID != "" && a.ReleasedAt == nil && a.DismissedAt == nil {
			return a, true
		}
	}
	return TodoAgent{}, false
}

// rolePipelineReport feeds a report_to_supervisor receipt into an active pipeline and reports its outcome.
func (s *Service) rolePipelineReport(ctx context.Context, t Todo, machine, session, kind, head, artifactRef, verdict, summary string, findings, evidence []string, now time.Time) rolePipelineReportOutcome {
	return rolepipeline.HandleReport(ctx, personalHost{s, t}, machine, session, kind, head, artifactRef, verdict, summary, findings, evidence, now)
}

func (s *Service) rolePipelineRoutes() {
	rolepipeline.RegisterRoutes(rolePipelineRouteHost{s}, sanitizeOriginDeviceID)
}

// rolePipelineRouteHost bridges the pipeline route component to the manager's service state.
type rolePipelineRouteHost struct{ s *Service }

func (h rolePipelineRouteHost) HandleTodoAndTask(todoRoute, taskRoute string, fn http.HandlerFunc) {
	h.s.handleTodoAndTask(todoRoute, taskRoute, fn)
}
func (h rolePipelineRouteHost) Handle(pattern string, fn http.HandlerFunc) { h.s.handle(pattern, fn) }
func (h rolePipelineRouteHost) FullRole(r *http.Request) bool              { return fullRole(r) }
func (h rolePipelineRouteHost) Enabled(ctx context.Context) bool           { return h.s.rolePipelineOn(ctx) }
func (h rolePipelineRouteHost) Load(ctx context.Context, todoID string) (*assistantwire.RolePipeline, error) {
	return h.s.loadRolePipeline(ctx, todoID)
}
func (h rolePipelineRouteHost) EnsureTodosLoaded(ctx context.Context) error {
	return h.s.ensureTodosLoaded(ctx)
}
func (h rolePipelineRouteHost) TodoOpen(_ context.Context, todoID string) bool {
	t, ok := h.s.todoNow(todoID)
	return ok && t.DoneAt == nil && !t.Cancelled()
}
func (h rolePipelineRouteHost) CreateDocument(ctx context.Context, todoID string, in assistantwire.RolePipelineStartRequest, now time.Time) (*assistantwire.RolePipeline, error) {
	t, ok := h.s.todoNow(todoID)
	if !ok {
		return nil, rolepipeline.ErrNotFound
	}
	return h.s.createRolePipelineDocument(ctx, t, in, now)
}
func (h rolePipelineRouteHost) BeginPersonal(ctx context.Context, todoID string, p *assistantwire.RolePipeline, device string) (*assistantwire.RolePipeline, error) {
	t, ok := h.s.todoNow(todoID)
	if !ok {
		return nil, rolepipeline.ErrNotFound
	}
	return h.s.beginPersonalStage(ctx, t, p, device)
}
func (h rolePipelineRouteHost) Dispatch(ctx context.Context, todoID string, p *assistantwire.RolePipeline) error {
	if t, ok := h.s.todoNow(todoID); ok {
		return h.s.dispatchRoleStage(ctx, t, p)
	}
	return nil
}
func (h rolePipelineRouteHost) MarkReview(ctx context.Context, todoID string, p *assistantwire.RolePipeline, now time.Time) {
	if t, ok := h.s.todoNow(todoID); ok {
		h.s.markRolePipelineReview(ctx, t, p, now)
	}
}
func (h rolePipelineRouteHost) Save(ctx context.Context, p *assistantwire.RolePipeline, expected int64, now time.Time) (*assistantwire.RolePipeline, error) {
	return h.s.saveRolePipeline(ctx, p, expected, now)
}
func (h rolePipelineRouteHost) ReleaseSeats(ctx context.Context, todoID string, seats []assistantwire.RolePipelineVerifySeat) {
	rolepipeline.ReleaseSeats(ctx, personalHost{h.s, Todo{ID: todoID}}, seats)
}
func (h rolePipelineRouteHost) ApplyReceipt(ctx context.Context, todoID string, in assistantwire.RolePipelineReceipt, expected int64, now time.Time) (*assistantwire.RolePipeline, assistantwire.RolePipelineDecision, error) {
	return h.s.applyRolePipelineReceipt(ctx, todoID, in, expected, now)
}
func (h rolePipelineRouteHost) HotSwap(ctx context.Context, todoID string, in assistantwire.RolePipelineHotSwapRequest, now time.Time) (*assistantwire.RolePipeline, error) {
	return h.s.hotSwapRole(ctx, todoID, in, now)
}
func (h rolePipelineRouteHost) CollaborationRoles(ctx context.Context) []assistantwire.CollaborationRole {
	return h.s.collaborationRoles(ctx)
}
func (h rolePipelineRouteHost) PersonalAgents(ctx context.Context) []assistantwire.RolePersonalAgent {
	return rolepipeline.PersonalAgents(ctx, h.s.ext, "")
}
func (h rolePipelineRouteHost) CurrentMachine(todoID string) string {
	if t, ok := h.s.todoNow(todoID); ok {
		if agent, working := rolePipelineAgent(t); working {
			return agent.MachineID
		}
	}
	return ""
}

type rolePipelineManagerHost struct{ s *Service }

func (h rolePipelineManagerHost) On(ctx context.Context) bool { return h.s.rolePipelineOn(ctx) }
func (h rolePipelineManagerHost) Load(ctx context.Context, todoID string) (*assistantwire.RolePipeline, error) {
	return h.s.loadRolePipeline(ctx, todoID)
}
func (h rolePipelineManagerHost) LoadReadOnly(ctx context.Context, todoID string) (*assistantwire.RolePipeline, error) {
	return rolepipeline.LoadReadOnly(ctx, rolePipelineStoreHost{h.s}, todoID)
}
func (h rolePipelineManagerHost) Save(ctx context.Context, p *assistantwire.RolePipeline, expected int64, now time.Time) (*assistantwire.RolePipeline, error) {
	return h.s.saveRolePipeline(ctx, p, expected, now)
}
func (h rolePipelineManagerHost) Logf(format string, args ...any) { h.s.logf(format, args...) }
func (h rolePipelineManagerHost) Title(todoID string) string {
	t, _ := h.s.todoNow(todoID)
	return t.Title
}
func (h rolePipelineManagerHost) Notes(todoID string) string {
	t, _ := h.s.todoNow(todoID)
	return t.Notes
}
func (h rolePipelineManagerHost) Lang(ctx context.Context) string { return string(h.s.lang(ctx)) }
func (h rolePipelineManagerHost) Agent(todoID string) (machine, session, agent, cwd string, ok bool) {
	t, present := h.s.todoNow(todoID)
	if !present {
		return "", "", "", "", false
	}
	a, linked := rolePipelineAgent(t)
	if !linked {
		return "", "", "", "", false
	}
	return a.MachineID, a.SessionID, a.Agent, a.Cwd, true
}
func (h rolePipelineManagerHost) Confirmed(ctx context.Context, todoID string, stage assistantwire.RolePipelineStage) (any, string, string, error) {
	if stage.ReadOnly {
		return nil, "", "", nil
	}
	t, ok := h.s.todoNow(todoID)
	if !ok {
		return nil, "", "", nil
	}
	confirmed, err := h.s.confirmedExecution(ctx, t)
	if err != nil {
		return nil, "", "", err
	}
	// A read-only investigation never grants the implementation stage write access.
	if confirmed != nil && dispatchcap.ReadonlyIntent(confirmed.Readonly, confirmed.Permission, confirmed.Capability) {
		confirmed = nil
	}
	mode, planCap := confirmed.replacementPermission()
	if confirmed == nil {
		return nil, mode, planCap, nil
	}
	return confirmed, mode, planCap, nil
}
func (h rolePipelineManagerHost) NonGit(ctx context.Context, todoID string, worker any) bool {
	if confirmed, ok := worker.(*PlanTask); ok && confirmed != nil {
		return confirmed.Repo == ""
	}
	t, ok := h.s.todoNow(todoID)
	if !ok || t.PlanID == "" {
		return false
	}
	plan, i, err := h.s.findPlanAssignment(ctx, t, nil)
	if err != nil || plan == nil || i < 0 {
		return false
	}
	return plan.Tasks[i].Repo == ""
}
func (h rolePipelineManagerHost) ResolveLaunch(ctx context.Context, todoID string, d assistantwire.LaunchDraftInput, worker any) (assistantwire.ResolvedLaunchWire, any, error) {
	t, ok := h.s.todoNow(todoID)
	if !ok {
		return assistantwire.ResolvedLaunchWire{}, nil, fmt.Errorf("task %s is not loaded", todoID)
	}
	confirmed, _ := worker.(*PlanTask)
	resolved, pick, err := h.s.resolveRoleWorker(ctx, t, d, confirmed)
	if err != nil {
		return resolved, nil, err
	}
	return resolved, pick, nil
}
func (h rolePipelineManagerHost) ResolvedLaunchFor(machine, session string) (assistantwire.ResolvedLaunchWire, bool) {
	return h.s.resolvedLaunchFor(context.Background(), machine, session)
}
func (h rolePipelineManagerHost) ObservedMode(machine, session string) string {
	live, _ := h.s.nodeSession(machine, session)
	return live.PermissionMode
}
func (h rolePipelineManagerHost) CheckWorkerMode(machine, session, mode, planCap string) error {
	if live, ok := h.s.nodeSession(machine, session); ok && !permconfirm.MatchesWorkerMode(mode, planCap, live.PermissionMode, true) {
		return permconfirm.ErrExecutionPermissionChanged
	}
	return nil
}
func (h rolePipelineManagerHost) ApplyReceipt(ctx context.Context, todoID string, in assistantwire.RolePipelineReceipt, expected int64, now time.Time) (*assistantwire.RolePipeline, assistantwire.RolePipelineDecision, error) {
	return rolepipeline.ApplyPipelineReceipt(ctx, h, todoID, in, expected, now)
}
func (h rolePipelineManagerHost) NewWorktree(ctx context.Context, todoID string, stageIndex int, machine, cwd string) (string, error) {
	wt, err := h.s.newWorktree(ctx, machine, cwd, fmt.Sprintf("role-%s-%d", short(todoID), stageIndex+1))
	return wt.Path, err
}
func (h rolePipelineManagerHost) StartWorker(ctx context.Context, todoID string, resolved assistantwire.ResolvedLaunchWire, pick, worker any, prompt, title string, key proto.StartIdempotencyKey) (proto.Session, error) {
	t, ok := h.s.todoNow(todoID)
	if !ok {
		t = Todo{ID: todoID, Title: title}
	}
	tierPick, _ := pick.(*models.TierPick)
	confirmed, _ := worker.(*PlanTask)
	return h.s.startRoleWorker(ctx, t, resolved, tierPick, confirmed, prompt, title, key)
}
func (h rolePipelineManagerHost) Delivery(todoID string) rolepipeline.DeliveryHost {
	t, ok := h.s.todoNow(todoID)
	if !ok {
		t = Todo{ID: todoID}
	}
	return personalHost{h.s, t}
}
func (h rolePipelineManagerHost) Dispatch(ctx context.Context, todoID string, p *assistantwire.RolePipeline) error {
	return rolepipeline.DispatchStage(ctx, h, todoID, p)
}
func (h rolePipelineManagerHost) Unknown(err error) bool { return sendUnknown(err) }
func (h rolePipelineManagerHost) CollaborationRoles(ctx context.Context) []assistantwire.CollaborationRole {
	return h.s.collaborationRoles(ctx)
}
func (h rolePipelineManagerHost) MaxReworkRounds(ctx context.Context) int {
	return maxReworkRoundsOf(h.s.settings(ctx))
}
func (h rolePipelineManagerHost) Connector() rolepipeline.Connector { return h.s.ext }
func (h rolePipelineManagerHost) BeginPersonal(ctx context.Context, todoID string, p *assistantwire.RolePipeline) (*assistantwire.RolePipeline, error) {
	t, ok := h.s.todoNow(todoID)
	if !ok {
		return nil, fmt.Errorf("task %s is not loaded", todoID)
	}
	return h.s.beginPersonalStage(ctx, t, p, "")
}
func (h rolePipelineManagerHost) ParallelDispatch(ctx context.Context, todoID string, stageIndex int) {
	go h.s.dispatchParallelVerify(context.WithoutCancel(ctx), todoID, stageIndex)
}
func (h rolePipelineManagerHost) ResumePlan(ctx context.Context, todoID string, p *assistantwire.RolePipeline) {
	if t, ok := h.s.todoNow(todoID); ok {
		h.s.resumeRolePlan(ctx, t, p)
	}
}
func (h rolePipelineManagerHost) MarkReviewState(ctx context.Context, todoID string, p *assistantwire.RolePipeline, now time.Time) {
	if t, ok := h.s.todoNow(todoID); ok {
		h.s.markRolePipelineReview(ctx, t, p, now)
	}
}

// hotSwapRole changes the current stage's role in place, keeping its workspace and permission ceiling.
func (s *Service) hotSwapRole(ctx context.Context, todoID string, in assistantwire.RolePipelineHotSwapRequest, now time.Time) (*assistantwire.RolePipeline, error) {
	return rolepipeline.HotSwap(ctx, rolePipelineRouteHost{s}, todoID, in, now)
}

// personalHost runs one to-do's personal stage through the rolepipeline component.
type personalHost struct {
	s *Service
	t Todo
}

func (h personalHost) ConnectorTool(name string) bool { return h.s.ext.ConnectorTool(name) }
func (h personalHost) CallTool(ctx context.Context, machine, session, name string, args json.RawMessage, assistant bool) (proto.ToolResult, bool) {
	return h.s.ext.CallTool(ctx, machine, session, name, args, assistant)
}
func (h personalHost) Load(ctx context.Context) (*assistantwire.RolePipeline, error) {
	return h.s.loadRolePipeline(ctx, h.t.ID)
}
func (h personalHost) Save(ctx context.Context, p *assistantwire.RolePipeline, expected int64, now time.Time) (*assistantwire.RolePipeline, error) {
	return h.s.saveRolePipeline(ctx, p, expected, now)
}
func (h personalHost) On(ctx context.Context) bool { return h.s.rolePipelineOn(ctx) }
func (h personalHost) Title() string               { return h.t.Title }
func (h personalHost) Message(ctx context.Context, p *assistantwire.RolePipeline) string {
	return h.s.roleStageMessage(ctx, h.t, p, p.Current)
}
func (h personalHost) Send(ctx context.Context, name string, args json.RawMessage, device string) (proto.ToolResult, bool) {
	sid := cmp.Or(h.t.Origin, h.s.settings(ctx).Main)
	cc := h.s.connectorCallContext(ctx, sid)
	cc.OriginDeviceID = device
	ctx = connector.WithCallContext(connector.WithoutOwnerCaller(ctx), cc)
	if device != "" {
		ctx = connector.ConfirmEach(ctx)
	}
	return h.s.ext.CallTool(ctx, h.s.conversationMachine(ctx, sid, ""), sid, name, args, true)
}
func (h personalHost) Advance(ctx context.Context, saved *assistantwire.RolePipeline, decision assistantwire.RolePipelineDecision, now time.Time) {
	rolepipeline.AdvanceStage(ctx, rolePipelineManagerHost{h.s}, h.t.ID, saved, decision, now)
}
func (h personalHost) Logf(format string, args ...any) { h.s.logf(format, args...) }

func (s *Service) beginPersonalStage(ctx context.Context, t Todo, p *assistantwire.RolePipeline, device string) (*assistantwire.RolePipeline, error) {
	return rolepipeline.ClaimTurn(ctx, personalHost{s, t}, p, device, assistantwire.RoleTurnID(randomHex(16)), time.Now())
}

func (s *Service) pollPersonalStages(ctx context.Context) {
	if s.ext == nil || !s.rolePipelineOn(ctx) {
		return
	}
	var ids []string
	if st, ok := s.store().(interface {
		PersonalRolePipelineIDs(context.Context) ([]string, error)
	}); ok {
		var err error
		if ids, err = st.PersonalRolePipelineIDs(ctx); err != nil {
			s.logf("personal stage poll: %v", err)
			return
		}
	} else {
		s.rolePipelines.mu.Lock()
		for id, p := range s.rolePipelines.byTodo {
			if p.PersonalTurn != nil && p.PersonalTurn.ID != "" {
				ids = append(ids, id)
			}
		}
		s.rolePipelines.mu.Unlock()
	}
	if len(ids) == 0 || s.ensureTodosLoaded(ctx) != nil {
		return
	}
	for _, id := range ids {
		if t, ok := s.todoNow(id); ok && ctx.Err() == nil && t.DoneAt == nil && !t.Cancelled() {
			rolepipeline.PollTurn(ctx, personalHost{s, t}, time.Now())
		}
	}
}

func (h personalHost) Call(ctx context.Context, machine, method string, params, out any) error {
	return h.s.call(ctx, machine, method, params, out)
}
func (h personalHost) CheckRecovered(ctx context.Context, ss assistantwire.RolePipelineStageSession) error {
	if ss.ReadOnly {
		return nil
	}
	confirmed, err := h.s.confirmedExecution(ctx, h.t)
	if err != nil || confirmed == nil {
		return err
	}
	if ss.Cwd != taskRunDir(*confirmed) || string(ss.MachineID) != confirmed.Machine {
		return permconfirm.ErrExecutionPermissionChanged
	}
	sess, _ := h.s.nodeSession(string(ss.MachineID), string(ss.SessionID))
	return h.s.checkStartedPermission(ctx, confirmed, string(ss.MachineID), sess, true)
}
func (h personalHost) Link(ctx context.Context, ss assistantwire.RolePipelineStageSession) error {
	return h.s.linkTodoAgentMembership(ctx, h.t.ID, string(ss.MachineID), string(ss.SessionID), h.t.Title, ss.Cwd, ss.Agent, "", "role-stage", "", todoAgentLinkMode{})
}
func (h personalHost) Release(ctx context.Context, machine assistantwire.RolePipelineMachineID, session assistantwire.RolePipelineSessionID) {
	h.s.releaseRoleStageAgent(ctx, h.t.ID, string(machine), string(session))
}

func (s *Service) pollRoleDeliveries(ctx context.Context) {
	if !s.rolePipelineOn(ctx) {
		return
	}
	s.rolePipelines.mu.Lock()
	pending := rolepipeline.Outstanding(s.rolePipelines.byTodo)
	s.rolePipelines.mu.Unlock()
	for id, p := range pending {
		if t, ok := s.todoNow(id); ok {
			if err := rolepipeline.ReconcileDelivery(ctx, personalHost{s, t}, p, time.Now()); err != nil {
				s.logf("task %s: check handoff: %v", id, err)
			}
		}
	}
}
