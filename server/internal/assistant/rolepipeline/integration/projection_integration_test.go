package integration_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/kernel"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

type stubTodoWrites interface {
	CreateTodo(context.Context, db.TodoRow) error
	UpdateTodo(context.Context, string, *string, *string, *bool, time.Time) (*db.TodoRow, error)
	EditTodo(context.Context, string, db.TodoEdit, time.Time) (*db.TodoRow, error)
	SeeTodo(context.Context, string, *time.Time) (*db.TodoRow, error)
	AutoSeeTodo(context.Context, string, time.Time, *time.Time, time.Time) (*db.TodoRow, bool, error)
	RestoreTodo(context.Context, string, time.Time) (*db.TodoRow, error)
	SetTodoSomeday(context.Context, string, *time.Time) (*db.TodoRow, error)
	ClaimTodoReminder(context.Context, string, time.Time, time.Time) (bool, error)
	RetitleTodo(context.Context, string, string, string, time.Time) (*db.TodoRow, bool, error)
	FailTodo(context.Context, string, string, time.Time, ...*db.TodoRun) (*db.TodoRow, error)
	AutoDoneTodo(context.Context, string, string, time.Time, time.Time, func() error, ...*db.TodoRun) (*db.TodoRow, bool, error)
	RetryTodo(context.Context, string, time.Time, ...time.Time) (*db.TodoRow, *db.TodoRun, error)
	DeleteTodo(context.Context, string) error
	LinkTodoSpace(context.Context, string, string, string, time.Time, db.KeptLinks) (string, error)
	UnlinkTodoSpace(context.Context, string, string, string, db.KeptLinks) error
	RenameTodoSpace(context.Context, string, string, string, db.KeptLinks) (bool, error)
	LinkTodoAgentWithSource(context.Context, string, string, string, string, string, string, string, string, string, time.Time, ...*db.TodoRun) ([]string, error)
	LinkTodoAgentOfDoneTask(context.Context, string, string, string, string, string, string, string, string, string, time.Time, ...*db.TodoRun) ([]string, error)
	AutoLinkUnlinkedTodoAgent(context.Context, string, string, string, string, string, string, string, string, string, time.Time, *db.TodoRun) (bool, []string, error)
	UnlinkTodoAgent(context.Context, string, string, string) error
	UpdateTodoAgentSnapshot(context.Context, string, string, string, string) error
	ListTodoDecisions(context.Context, string, bool) ([]db.TodoDecisionRow, error)
	CommitTodoAnswer(context.Context, string, []db.TodoDecisionRow, map[string]any, time.Time) (*db.TodoRow, []db.TodoDecisionRow, error)
	SetTodoDecisionSupersedes(context.Context, string, string, string, time.Time) (*db.TodoDecisionRow, error)
	ReportConcern(context.Context, db.TodoDecisionRow, string) (*db.TodoRow, bool, error)
	SetTodoThread(context.Context, string, db.TodoThread, time.Time) error
	ClearTodoThread(context.Context, string, time.Time) (bool, error)
	SetTodoExternalRun(context.Context, string, assistantwire.TodoExternalRun, time.Time) (*db.TodoRow, error)
	CompareAndSetTodoExternalRun(context.Context, string, db.TodoExternalRunReview, time.Time, *db.TodoExternalRunFollowUp) (*db.TodoRow, error)
	GetTodo(context.Context, string) (*db.TodoRow, error)
	ClearTodoExternalRun(context.Context, string, time.Time) (*db.TodoRow, error)
	SetTodoSource(context.Context, string, db.TodoSource) error
	StopTodoSourceReport(context.Context, string, time.Time) (bool, error)
	PlanTodoSourceReport(context.Context, string, string, time.Time, bool, *time.Time) (bool, error)
	ClaimTodoSourceReport(context.Context, string, time.Time, int) (int, string, bool, bool, error)
	ReleaseTodoSourceReport(context.Context, string) error
	ClearTodoSourcePlan(context.Context, string) (bool, error)
	PutTodoSupervision(context.Context, db.TodoSupervisionRow) error
	ReviewTodo(context.Context, string, string, bool, time.Time, *db.TodoSupervisionRow, *db.FeedRow, db.TodoReviewGuard, func() error) (*db.TodoRow, bool, error)
	LinkTodoReviewer(context.Context, string, string, string, string, string, string, string, time.Time) error
}

type roleTestHub struct {
	mu          sync.Mutex
	sessions    []proto.Session
	broadcasts  []json.RawMessage
	broadcastCh chan struct{}
	sends       []roleSentMessage
}

type roleSentMessage struct {
	Device      string
	SessionID   string
	Text        string
	ClientMsgID string
}

func (h *roleTestHub) sent() []roleSentMessage {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]roleSentMessage(nil), h.sends...)
}

func (h *roleTestHub) broadcastMessages() []json.RawMessage {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]json.RawMessage(nil), h.broadcasts...)
}

func (h *roleTestHub) watchBroadcasts() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.broadcastCh == nil {
		h.broadcastCh = make(chan struct{}, 16)
	}
	return h.broadcastCh
}

func (h *roleTestHub) setSessions(sessions []proto.Session) {
	h.mu.Lock()
	h.sessions = append([]proto.Session(nil), sessions...)
	h.mu.Unlock()
}

func (*roleTestHub) Hello(context.Context) (assistant.Hello, error) {
	return assistant.Hello{
		Owner:     "owner",
		Locale:    "en",
		Assistant: assistantwire.Placement{MachineID: "server", Machines: []string{"server"}},
	}, nil
}

func (h *roleTestHub) DeviceCall(_ context.Context, p assistant.DeviceCall) (json.RawMessage, error) {
	switch p.Method {
	case assistantwire.DeviceDevicesList:
		return json.Marshal(map[string]any{"devices": []assistantwire.Device{{ID: "server", Name: "Server", Kind: "local", Online: true, Reachable: true}}})
	case assistantwire.DeviceSessionsList:
		h.mu.Lock()
		sessions := append([]proto.Session(nil), h.sessions...)
		h.mu.Unlock()
		return json.Marshal(map[string]any{"sessions": sessions})
	case assistantwire.DeviceSessionItems:
		return json.Marshal(map[string]any{"items": []proto.Item{}})
	case assistantwire.DeviceSessionSend:
		var params struct {
			SessionID   string `json:"session_id"`
			Text        string `json:"text"`
			ClientMsgID string `json:"client_msg_id"`
		}
		_ = json.Unmarshal(p.Params, &params)
		h.mu.Lock()
		h.sends = append(h.sends, roleSentMessage{Device: p.Device, SessionID: params.SessionID, Text: params.Text, ClientMsgID: params.ClientMsgID})
		h.mu.Unlock()
		return json.Marshal(map[string]any{"ok": true})
	default:
		return json.Marshal(map[string]any{})
	}
}

func (*roleTestHub) CredentialRevoked(context.Context, string) (bool, error) { return false, nil }
func (*roleTestHub) AppCall(context.Context, assistant.AppCall) (json.RawMessage, error) {
	return json.Marshal(map[string]any{})
}
func (*roleTestHub) NotifyRequest(context.Context, assistant.NotifyRequest) (assistant.NotifyResult, error) {
	return assistant.NotifyResult{}, nil
}
func (h *roleTestHub) Broadcast(_ context.Context, b assistant.Broadcast) {
	h.mu.Lock()
	h.broadcasts = append(h.broadcasts, append(json.RawMessage(nil), b.Message...))
	if h.broadcastCh != nil {
		select {
		case h.broadcastCh <- struct{}{}:
		default:
		}
	}
	h.mu.Unlock()
}
func (*roleTestHub) Snapshot(context.Context, assistant.Snapshot) (assistant.SnapshotResult, error) {
	return assistant.SnapshotResult{}, nil
}
func (*roleTestHub) InboxChanged(context.Context, assistantwire.InboxChanged) {}
func (*roleTestHub) Tell(string, any) error                                   { return nil }

type roleStore struct {
	*platformtest.MemStore
	stubTodoWrites

	mu        sync.Mutex
	todoRows  []db.TodoRow
	agentRows []db.TodoAgentRow
	supRows   []db.TodoSupervisionRow
	pipeRows  map[string][]byte
	pipeRevs  map[string]int64
	pipeTimes map[string]time.Time
}

func newRoleStore(todos []db.TodoRow, agents []db.TodoAgentRow, pipelines map[string][]byte) *roleStore {
	now := time.Now().UTC()
	revs := map[string]int64{}
	times := map[string]time.Time{}
	for id := range pipelines {
		revs[id] = 1
		times[id] = now
	}
	return &roleStore{
		MemStore: &platformtest.MemStore{}, todoRows: todos, agentRows: agents,
		pipeRows: pipelines, pipeRevs: revs, pipeTimes: times,
	}
}

func (s *roleStore) ListTodos(context.Context) ([]db.TodoRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]db.TodoRow(nil), s.todoRows...), nil
}
func (s *roleStore) ListAllTodoSpaces(context.Context) ([]db.TodoSpaceRow, error) { return nil, nil }
func (s *roleStore) ListAllTodoAgents(context.Context) ([]db.TodoAgentRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]db.TodoAgentRow(nil), s.agentRows...), nil
}
func (s *roleStore) ListTodoSupervision(context.Context) ([]db.TodoSupervisionRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]db.TodoSupervisionRow(nil), s.supRows...), nil
}
func (s *roleStore) ListTodoThreads(context.Context) (map[string]db.TodoThread, error) {
	return map[string]db.TodoThread{}, nil
}
func (s *roleStore) ListTodoSources(context.Context) (map[string]db.TodoSource, error) {
	return map[string]db.TodoSource{}, nil
}
func (s *roleStore) ListTodoDecisions(context.Context, string, bool) ([]db.TodoDecisionRow, error) {
	return nil, nil
}
func (s *roleStore) InsertTodoDecision(context.Context, db.TodoDecisionRow) (bool, error) {
	return true, nil
}
func (s *roleStore) OpenTaskPlans(context.Context) ([]db.TaskPlanRow, error) { return nil, nil }
func (s *roleStore) Feed(context.Context, string, time.Time, int) ([]db.FeedRow, error) {
	return nil, nil
}

func (s *roleStore) TodoRolePipeline(_ context.Context, id string) (*db.TodoRolePipelineRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, ok := s.pipeRows[id]
	if !ok {
		return nil, db.ErrTodoRolePipelineNotFound
	}
	return &db.TodoRolePipelineRow{TodoID: id, Pipeline: append(json.RawMessage(nil), raw...),
		Revision: s.pipeRevs[id], UpdatedAt: s.pipeTimes[id]}, nil
}

func (s *roleStore) TodoRolePipelines(_ context.Context, ids []string) ([]*db.TodoRolePipelineRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*db.TodoRolePipelineRow, 0, len(ids))
	for _, id := range ids {
		raw, ok := s.pipeRows[id]
		if !ok {
			continue
		}
		out = append(out, &db.TodoRolePipelineRow{TodoID: id, Pipeline: append(json.RawMessage(nil), raw...),
			Revision: s.pipeRevs[id], UpdatedAt: s.pipeTimes[id]})
	}
	return out, nil
}

func (s *roleStore) PutTodoRolePipeline(_ context.Context, id string, pipeline json.RawMessage, expected int64, at time.Time) (*db.TodoRolePipelineRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pipeRevs[id] != expected {
		return nil, db.ErrTodoRolePipelineConflict
	}
	s.pipeRevs[id]++
	s.pipeRows[id] = append([]byte(nil), pipeline...)
	s.pipeTimes[id] = at
	return &db.TodoRolePipelineRow{TodoID: id, Pipeline: append(json.RawMessage(nil), pipeline...), Revision: s.pipeRevs[id], UpdatedAt: at}, nil
}

func (s *roleStore) DeleteTodoRolePipeline(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pipeRows, id)
	delete(s.pipeRevs, id)
	return nil
}

func toReviewPipeline(t *testing.T, todoID, sessionID string, now time.Time) []byte {
	t.Helper()
	head := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	p := assistantwire.RolePipeline{
		TodoID:          assistantwire.RolePipelineTodoID(todoID),
		Title:           "Fix the regression",
		State:           assistantwire.RolePipelineRunning,
		Current:         2,
		MaxReworkRounds: 2,
		CreatedAt:       now,
		UpdatedAt:       now,
		Stages: []assistantwire.RolePipelineStage{
			{ID: "investigate", Kind: assistantwire.RoleStageInvestigate, Role: "@codeinsight", ReadOnly: true,
				Contract: assistantwire.RolePipelineStageContract{Artifact: true}},
			{ID: "implement", Kind: assistantwire.RoleStageImplement, Role: "@dev",
				Contract: assistantwire.RolePipelineStageContract{Commit: true}},
			{ID: "review", Kind: assistantwire.RoleStageReview, Role: "@review",
				Contract: assistantwire.RolePipelineStageContract{Commit: true, Verdict: true}},
		},
		Attempts: []assistantwire.RolePipelineAttempt{
			{StageIndex: 0, Role: "@codeinsight", Kind: assistantwire.RoleReceiptDone, ArtifactRef: "findings.md", Accepted: true, At: now},
			{StageIndex: 1, Role: "@dev", Kind: assistantwire.RoleReceiptDone, Head: head, Accepted: true, At: now},
		},
		StageSessions: []assistantwire.RolePipelineStageSession{
			{StageIndex: 2, MachineID: "server", SessionID: assistantwire.RolePipelineSessionID(sessionID), At: now},
		},
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

type projectedTodo struct {
	ID           string `json:"id"`
	RolePipeline *struct {
		State          string `json:"state"`
		EffectiveState string `json:"effective_state"`
		Current        int    `json:"current"`
		Stages         []struct {
			Done     bool `json:"done"`
			Current  bool `json:"current"`
			SentBack bool `json:"sent_back"`
		} `json:"stages"`
	} `json:"role_pipeline"`
}

func TestTodoListProjectsAuthoritativePipelineEffectiveState(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	doneAt := now.Add(-time.Minute)
	off := false
	on := true
	mem := &platformtest.MemStore{}
	if err := mem.PutSetting(ctx, "assistant", assistant.Settings{
		MachineID: "server", Main: "conv1", CollaborationRoles: &on, PromptDirect: &off,
	}); err != nil {
		t.Fatal(err)
	}

	resetAt := now.Add(time.Hour)
	type seed struct {
		id      string
		todo    db.TodoRow
		session proto.Session
		want    string
	}
	seeds := []seed{
		{id: "t_working", want: "running", todo: db.TodoRow{},
			session: proto.Session{State: proto.StateWorking, Status: "working"}},
		{id: "t_stopped", want: "receipt_missing", todo: db.TodoRow{},
			session: proto.Session{State: proto.StateIdle, Status: "idle"}},
		{id: "t_interrupted", want: "interrupted", todo: db.TodoRow{},
			session: proto.Session{State: proto.StateUnread, Status: "unread", TurnError: "connection lost"}},
		{id: "t_limited", want: "usage_limit", todo: db.TodoRow{},
			session: proto.Session{State: proto.StateIdle, Status: "idle", TurnError: "usage limit reached", TurnErrorKind: proto.TurnErrorUsageLimit, TurnErrorResetsAt: &resetAt}},
		{id: "t_waiting", want: "task_waiting", todo: db.TodoRow{WaitingKind: db.WaitingKindExternal, WaitingOn: "PR merge"},
			session: proto.Session{State: proto.StateWorking, Status: "working"}},
		{id: "t_done", want: "closed", todo: db.TodoRow{DoneAt: &doneAt},
			session: proto.Session{State: proto.StateWorking, Status: "working"}},
		{id: "t_failed", want: "failed", todo: db.TodoRow{StartError: "launcher missing"},
			session: proto.Session{State: proto.StateWorking, Status: "working"}},
		{id: "t_failed_done", want: "failed", todo: db.TodoRow{StartError: "launcher missing", DoneAt: &doneAt},
			session: proto.Session{State: proto.StateWorking, Status: "working"}},
	}

	todos := make([]db.TodoRow, 0, len(seeds))
	agents := make([]db.TodoAgentRow, 0, len(seeds))
	pipelines := map[string][]byte{}
	sessions := make([]proto.Session, 0, len(seeds))
	for _, sd := range seeds {
		row := sd.todo
		row.ID, row.Title, row.Origin = sd.id, "Task "+sd.id, "conv1"
		row.CreatedAt, row.UpdatedAt = now.Add(-time.Hour), now
		todos = append(todos, row)
		sid := "sess_" + sd.id
		agents = append(agents, db.TodoAgentRow{TodoID: sd.id, MachineID: "server", SessionID: sid, LinkedAt: now})
		pipelines[sd.id] = toReviewPipeline(t, sd.id, sid, now)
		session := sd.session
		session.MachineID, session.SessionID = "server", sid
		session.Title, session.Cwd = "Task", "/code"
		sessions = append(sessions, session)
	}

	hub := &roleTestHub{}
	hub.setSessions(sessions)
	st := newRoleStore(todos, agents, pipelines)
	svc := assistant.New(assistant.Options{
		Hub: hub, Store: func() assistant.Store { return st }, Logf: func(string, ...any) {},
		Modules: kernel.Builtin(), ID: "assistant",
	})
	put := httptest.NewRequest(http.MethodPut, "/api/v1/assistant", strings.NewReader(`{"collaboration_roles":true}`))
	put.Header.Set(assistantwire.ManagerHeader, "assistant")
	put.Header.Set(assistantwire.RoleHeader, "full")
	putW := httptest.NewRecorder()
	svc.ServeHTTP(putW, put)
	if putW.Code != http.StatusOK || !strings.Contains(putW.Body.String(), `"collaboration_roles":true`) {
		t.Fatalf("enable collaboration roles: status=%d body=%s", putW.Code, putW.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/todos", nil)
	req.Header.Set(assistantwire.ManagerHeader, "assistant")
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/todos status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Todos []projectedTodo `json:"todos"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v body=%s", err, rec.Body.String())
	}
	got := map[string]projectedTodo{}
	for _, todo := range resp.Todos {
		got[todo.ID] = todo
	}
	for _, sd := range seeds {
		todo, ok := got[sd.id]
		if !ok || todo.RolePipeline == nil {
			t.Fatalf("%s missing role_pipeline: %+v", sd.id, todo)
		}
		rp := todo.RolePipeline
		if rp.EffectiveState != sd.want {
			t.Fatalf("%s effective_state = %q, want %q (raw state %q)", sd.id, rp.EffectiveState, sd.want, rp.State)
		}
		if rp.State != "running" || rp.Current != 2 {
			t.Fatalf("%s stored document was rewritten: %+v", sd.id, rp)
		}
		if len(rp.Stages) != 3 || !rp.Stages[0].Done || !rp.Stages[1].Done || rp.Stages[2].Done {
			t.Fatalf("%s stage done records = %+v", sd.id, rp.Stages)
		}
	}
}

func needsUserPipeline(t *testing.T, todoID, sessionID string, now time.Time) []byte {
	t.Helper()
	var p assistantwire.RolePipeline
	if err := json.Unmarshal(toReviewPipeline(t, todoID, sessionID, now), &p); err != nil {
		t.Fatal(err)
	}
	p.State = assistantwire.RolePipelineNeedsUser
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestTodoListProjectsNeedsUserOnlyForOpenDecisions(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	doneAt := now.Add(-time.Minute)
	on, off := true, false
	mem := &platformtest.MemStore{}
	if err := mem.PutSetting(ctx, "assistant", assistant.Settings{
		MachineID: "server", Main: "conv1", CollaborationRoles: &on, PromptDirect: &off,
	}); err != nil {
		t.Fatal(err)
	}
	type seed struct {
		id      string
		todo    db.TodoRow
		sup     *db.TodoSupervisionRow
		session proto.Session
		want    string
	}
	seeds := []seed{
		{id: "t_needs_open", want: "needs_user",
			sup:     &db.TodoSupervisionRow{TodoID: "t_needs_open", Supervisor: "conv1", State: "needs_user", Reviews: json.RawMessage("[]"), UpdatedAt: now},
			session: proto.Session{State: proto.StateIdle, Status: "idle"}},
		{id: "t_needs_blocked", want: "blocked", session: proto.Session{State: proto.StateIdle, Status: "idle"}},
		{id: "t_needs_parked", want: "task_waiting", todo: db.TodoRow{WaitingKind: db.WaitingKindExternal, WaitingOn: "PR merge"},
			session: proto.Session{State: proto.StateIdle, Status: "idle"}},
		{id: "t_needs_rework_active", want: "rework",
			sup:     &db.TodoSupervisionRow{TodoID: "t_needs_rework_active", Supervisor: "conv1", State: "rework", Reviews: json.RawMessage("[]"), UpdatedAt: now},
			session: proto.Session{State: proto.StateWorking, Status: "working"}},
		{id: "t_needs_rework_blocked", want: "blocked",
			sup:     &db.TodoSupervisionRow{TodoID: "t_needs_rework_blocked", Supervisor: "conv1", State: "rework", Reviews: json.RawMessage("[]"), UpdatedAt: now},
			session: proto.Session{State: proto.StateIdle, Status: "idle"}},
		{id: "t_needs_owner_decision", want: "needs_user",
			todo:    db.TodoRow{WaitingKind: db.WaitingKindOwnerDecision, WaitingOn: "Choose the rollout"},
			sup:     &db.TodoSupervisionRow{TodoID: "t_needs_owner_decision", Supervisor: "conv1", State: "needs_user", Reviews: json.RawMessage("[]"), UpdatedAt: now},
			session: proto.Session{State: proto.StateIdle, Status: "idle"}},
		{id: "t_needs_owner_action_blocked", want: "blocked",
			todo:    db.TodoRow{WaitingKind: db.WaitingKindOwnerAction, WaitingOn: "Approve the deploy"},
			session: proto.Session{State: proto.StateIdle, Status: "idle"}},
		{id: "t_needs_done", want: "closed", todo: db.TodoRow{DoneAt: &doneAt},
			session: proto.Session{State: proto.StateIdle, Status: "idle"}},
		{id: "t_needs_user_check", want: "blocked",
			sup:     &db.TodoSupervisionRow{TodoID: "t_needs_user_check", Supervisor: "conv1", State: "user_check", Reviews: json.RawMessage("[]"), UpdatedAt: now},
			session: proto.Session{State: proto.StateIdle, Status: "idle"}},
	}
	todos := make([]db.TodoRow, 0, len(seeds))
	agents := make([]db.TodoAgentRow, 0, len(seeds))
	pipelines := map[string][]byte{}
	sessions := make([]proto.Session, 0, len(seeds))
	var supRows []db.TodoSupervisionRow
	for _, sd := range seeds {
		row := sd.todo
		row.ID, row.Title, row.Origin = sd.id, "Task "+sd.id, "conv1"
		row.CreatedAt, row.UpdatedAt = now.Add(-time.Hour), now
		todos = append(todos, row)
		sid := "sess_" + sd.id
		agents = append(agents, db.TodoAgentRow{TodoID: sd.id, MachineID: "server", SessionID: sid, LinkedAt: now})
		pipelines[sd.id] = needsUserPipeline(t, sd.id, sid, now)
		session := sd.session
		session.MachineID, session.SessionID = "server", sid
		session.Title, session.Cwd = "Task", "/code"
		sessions = append(sessions, session)
		if sd.sup != nil {
			supRows = append(supRows, *sd.sup)
		}
	}
	hub := &roleTestHub{}
	hub.setSessions(sessions)
	st := newRoleStore(todos, agents, pipelines)
	st.MemStore = mem
	st.supRows = supRows
	svc := assistant.New(assistant.Options{
		Hub: hub, Store: func() assistant.Store { return st }, Logf: func(string, ...any) {},
		Modules: kernel.Builtin(), ID: "assistant",
	})
	put := httptest.NewRequest(http.MethodPut, "/api/v1/assistant", strings.NewReader(`{"collaboration_roles":true}`))
	put.Header.Set(assistantwire.ManagerHeader, "assistant")
	put.Header.Set(assistantwire.RoleHeader, "full")
	putW := httptest.NewRecorder()
	svc.ServeHTTP(putW, put)
	if putW.Code != http.StatusOK || !strings.Contains(putW.Body.String(), `"collaboration_roles":true`) {
		t.Fatalf("enable collaboration roles: status=%d body=%s", putW.Code, putW.Body.String())
	}
	for _, sd := range seeds {
		projected := listProjectedTodo(t, svc, sd.id)
		if projected.RolePipeline == nil || projected.RolePipeline.EffectiveState != sd.want {
			t.Fatalf("%s effective_state = %+v, want %q", sd.id, projected.RolePipeline, sd.want)
		}
		if sd.want == "needs_user" || sd.want == "blocked" || sd.want == "rework" {
			rp := projected.RolePipeline
			if rp.Current < 0 || rp.Current >= len(rp.Stages) || !rp.Stages[rp.Current].Current {
				t.Fatalf("%s %s projection lost the current stage marker: %+v", sd.id, sd.want, rp.Stages)
			}
		}
		if sd.want == "task_waiting" || sd.want == "closed" {
			rp := projected.RolePipeline
			for i, st := range rp.Stages {
				if st.Current || st.SentBack {
					t.Fatalf("%s %s stage %d kept current/sent_back: %+v", sd.id, sd.want, i, rp.Stages)
				}
			}
		}
	}
	detail := todoDetailJSON(t, svc, "t_needs_blocked")
	rp, _ := detail["role_pipeline"].(map[string]any)
	if rp == nil || rp["effective_state"] != "blocked" {
		t.Fatalf("blocked detail projection = %+v", detail["role_pipeline"])
	}
}

func TestCoreTaskPipelineSummaryReconcilesOwnPlacementNotWaitingChildRollup(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	off, on := false, true
	mem := &platformtest.MemStore{}
	if err := mem.PutSetting(ctx, "assistant", assistant.Settings{
		MachineID: "server", Main: "conv1", CollaborationRoles: &on, PromptDirect: &off,
	}); err != nil {
		t.Fatal(err)
	}
	todos := []db.TodoRow{
		{ID: "t_parent_own", Title: "Parent task", Origin: "conv1", CreatedAt: now.Add(-time.Hour), UpdatedAt: now},
		{ID: "t_child_wait", Title: "Waiting child", Origin: "conv1", PartOf: "t_parent_own", WaitingKind: db.WaitingKindExternal, WaitingOn: "PR merge", CreatedAt: now.Add(-time.Hour), UpdatedAt: now},
	}
	agents := []db.TodoAgentRow{{TodoID: "t_parent_own", MachineID: "server", SessionID: "sess_parent", LinkedAt: now}}
	pipelines := map[string][]byte{"t_parent_own": needsUserPipeline(t, "t_parent_own", "sess_parent", now)}
	hub := &roleTestHub{}
	hub.setSessions([]proto.Session{{MachineID: "server", SessionID: "sess_parent", Title: "Task", Cwd: "/code", State: proto.StateIdle, Status: "idle"}})
	st := newRoleStore(todos, agents, pipelines)
	st.MemStore = mem
	svc := assistant.New(assistant.Options{
		Hub: hub, Store: func() assistant.Store { return st }, Logf: func(string, ...any) {},
		Modules: kernel.Builtin(), ID: "assistant",
	})
	put := httptest.NewRequest(http.MethodPut, "/api/v1/assistant", strings.NewReader(`{"collaboration_roles":true,"tasks_kernel":true}`))
	put.Header.Set(assistantwire.ManagerHeader, "assistant")
	put.Header.Set(assistantwire.RoleHeader, "full")
	putW := httptest.NewRecorder()
	svc.ServeHTTP(putW, put)
	if putW.Code != http.StatusOK {
		t.Fatalf("enable collaboration roles + tasks kernel: status=%d body=%s", putW.Code, putW.Body.String())
	}

	parentRow := listProjectedTodo(t, svc, "t_parent_own")
	if parentRow.RolePipeline == nil || parentRow.RolePipeline.EffectiveState != string(assistantwire.RolePipelineEffectiveStateTaskWaiting) {
		t.Fatalf("list row effective_state = %+v, want %q from waiting child rollup", parentRow.RolePipeline, assistantwire.RolePipelineEffectiveStateTaskWaiting)
	}

	tasksReq := httptest.NewRequest(http.MethodGet, "/api/v1/tasks", nil)
	tasksReq.Header.Set(assistantwire.ManagerHeader, "assistant")
	tasksRec := httptest.NewRecorder()
	svc.ServeHTTP(tasksRec, tasksReq)
	if tasksRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/tasks status=%d body=%s", tasksRec.Code, tasksRec.Body.String())
	}
	var taskList assistantwire.TaskList
	if err := json.Unmarshal(tasksRec.Body.Bytes(), &taskList); err != nil {
		t.Fatalf("decode tasks: %v", err)
	}
	var parentTask *assistantwire.TaskSummary
	for i := range taskList.Tasks {
		if taskList.Tasks[i].ID == "t_parent_own" {
			parentTask = &taskList.Tasks[i]
			break
		}
	}
	if parentTask == nil || parentTask.RolePipeline == nil {
		t.Fatalf("missing Core task summary for t_parent_own: %+v", taskList.Tasks)
	}
	if parentTask.RolePipeline.EffectiveState != assistantwire.RolePipelineEffectiveStateBlocked {
		t.Fatalf("Core task effective_state = %q, want %q from parent's own placement", parentTask.RolePipeline.EffectiveState, assistantwire.RolePipelineEffectiveStateBlocked)
	}
}
