package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/kernel"
	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

// reviewStore carries settings plus the durable collaboration pipeline. It deliberately has no todoStore surface, so
// the assistant keeps task rows and supervision in memory and task_review exercises its real tool entry without a
// Postgres dependency.
type reviewStore struct {
	*platformtest.MemStore

	mu           sync.Mutex
	pipeRows     map[string][]byte
	pipeRevs     map[string]int64
	pipeTimes    map[string]time.Time
	conflictOnce map[string]bool
	conflictFunc map[string]func(*assistantwire.RolePipeline)
	putCalls     map[string]int
	putErr       error
	feed         map[string]db.FeedRow
	feedFailOnce bool
	reads        map[string]int
	readAt       map[string]int
	readHook     map[string]func(*assistantwire.RolePipeline)
}

func newReviewStore(mem *platformtest.MemStore) *reviewStore {
	return &reviewStore{
		MemStore: mem, pipeRows: map[string][]byte{}, pipeRevs: map[string]int64{}, pipeTimes: map[string]time.Time{},
		conflictOnce: map[string]bool{}, conflictFunc: map[string]func(*assistantwire.RolePipeline){},
		putCalls: map[string]int{}, feed: map[string]db.FeedRow{},
		reads: map[string]int{}, readAt: map[string]int{}, readHook: map[string]func(*assistantwire.RolePipeline){},
	}
}

func (s *reviewStore) AppendFeed(_ context.Context, row db.FeedRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.feedFailOnce {
		s.feedFailOnce = false
		return errors.New("feed store down")
	}
	if s.feed == nil {
		s.feed = map[string]db.FeedRow{}
	}
	s.feed[row.ID] = row
	return nil
}

func (s *reviewStore) feedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.feed)
}

func (s *reviewStore) FeedItem(_ context.Context, id string) (*db.FeedRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.feed[id]
	if !ok {
		return nil, nil
	}
	return &row, nil
}

func (s *reviewStore) FeedByRef(_ context.Context, ref string, kinds []string, limit int) ([]db.FeedRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]db.FeedRow, 0)
	for _, row := range s.feed {
		if row.Ref != ref {
			continue
		}
		match := len(kinds) == 0
		for _, kind := range kinds {
			if row.Kind == kind {
				match = true
				break
			}
		}
		if match {
			out = append(out, row)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *reviewStore) seedPipeline(t *testing.T, id string, p *assistantwire.RolePipeline) {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pipeRows[id] = raw
	s.pipeRevs[id] = 1
	s.pipeTimes[id] = p.UpdatedAt
}

func (s *reviewStore) conflictNextPut(id string) {
	s.mu.Lock()
	s.conflictOnce[id] = true
	s.mu.Unlock()
}

func (s *reviewStore) conflictNextPutWith(id string, mutate func(*assistantwire.RolePipeline)) {
	s.mu.Lock()
	s.conflictOnce[id] = true
	s.conflictFunc[id] = mutate
	s.mu.Unlock()
}

func (s *reviewStore) mutatePipelineReadFrom(id string, at int, mutate func(*assistantwire.RolePipeline)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads[id], s.readAt[id], s.readHook[id] = 0, at, mutate
}

func (s *reviewStore) failPut(err error) {
	s.mu.Lock()
	s.putErr = err
	s.mu.Unlock()
}

func (s *reviewStore) pipelineRevision(id string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pipeRevs[id]
}

func (s *reviewStore) pipelineRaw(id string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.pipeRows[id]...)
}

func (s *reviewStore) pipelineDocument(t *testing.T, id string) assistantwire.RolePipeline {
	t.Helper()
	var p assistantwire.RolePipeline
	if err := json.Unmarshal(s.pipelineRaw(id), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func (s *reviewStore) pipelineWrites(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putCalls[id]
}

func (s *reviewStore) TaskPlansMadeSince(context.Context, time.Time) ([]db.TaskPlanRow, error) {
	return nil, nil
}

func (s *reviewStore) StartedTaskPlansForTodo(context.Context, string) ([]db.TaskPlanRow, error) {
	return nil, nil
}

func (s *reviewStore) TodoRolePipeline(_ context.Context, id string) (*db.TodoRolePipelineRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, ok := s.pipeRows[id]
	if !ok {
		return nil, db.ErrTodoRolePipelineNotFound
	}
	s.reads[id]++
	if s.readAt[id] > 0 && s.reads[id] >= s.readAt[id] && s.readHook[id] != nil {
		var doc assistantwire.RolePipeline
		if json.Unmarshal(raw, &doc) == nil {
			s.readHook[id](&doc)
			if changed, err := json.Marshal(doc); err == nil {
				raw = changed
			}
		}
	}
	return &db.TodoRolePipelineRow{TodoID: id, Pipeline: append(json.RawMessage(nil), raw...), Revision: s.pipeRevs[id], UpdatedAt: s.pipeTimes[id]}, nil
}

func (s *reviewStore) TodoRolePipelines(_ context.Context, ids []string) ([]*db.TodoRolePipelineRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*db.TodoRolePipelineRow, 0, len(ids))
	for _, id := range ids {
		raw, ok := s.pipeRows[id]
		if !ok {
			continue
		}
		out = append(out, &db.TodoRolePipelineRow{TodoID: id, Pipeline: append(json.RawMessage(nil), raw...), Revision: s.pipeRevs[id], UpdatedAt: s.pipeTimes[id]})
	}
	return out, nil
}

func (s *reviewStore) PutTodoRolePipeline(_ context.Context, id string, pipeline json.RawMessage, expected int64, at time.Time) (*db.TodoRolePipelineRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.putCalls[id]++
	if s.putErr != nil {
		return nil, s.putErr
	}
	if s.conflictOnce[id] {
		s.conflictOnce[id] = false
		// Simulate another writer committing a new revision just before this compare-and-set.
		if mutate := s.conflictFunc[id]; mutate != nil {
			delete(s.conflictFunc, id)
			var doc assistantwire.RolePipeline
			if json.Unmarshal(s.pipeRows[id], &doc) == nil {
				mutate(&doc)
				if raw, err := json.Marshal(doc); err == nil {
					s.pipeRows[id] = raw
				}
			}
		}
		s.pipeRevs[id]++
		s.pipeTimes[id] = at.Add(time.Second)
		return nil, db.ErrTodoRolePipelineConflict
	}
	if s.pipeRevs[id] != expected {
		return nil, db.ErrTodoRolePipelineConflict
	}
	s.pipeRevs[id]++
	s.pipeRows[id] = append([]byte(nil), pipeline...)
	s.pipeTimes[id] = at
	return &db.TodoRolePipelineRow{TodoID: id, Pipeline: append(json.RawMessage(nil), pipeline...), Revision: s.pipeRevs[id], UpdatedAt: at}, nil
}

func (s *reviewStore) DeleteTodoRolePipeline(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pipeRows, id)
	delete(s.pipeRevs, id)
	return nil
}

func newReviewService(t *testing.T, hub *roleTestHub) (*assistant.Service, *platformtest.MemStore, *reviewStore) {
	t.Helper()
	ctx := context.Background()
	mem := &platformtest.MemStore{}
	on, off := true, false
	if err := mem.PutSetting(ctx, "assistant", assistant.Settings{
		MachineID: "server", Main: "conv1", CollaborationRoles: &on, PromptDirect: &off,
	}); err != nil {
		t.Fatal(err)
	}
	roles := map[string]assistantwire.ModelTier{
		"codeinsight": {Launcher: "claude", DisplayName: "Code Insight"},
		"dev":         {Launcher: "isoline-claude", DisplayName: "Developer"},
		"review":      {Launcher: "claude", DisplayName: "Reviewer"},
	}
	if err := mem.PutSetting(ctx, models.ModelProfilesKey, models.ModelProfiles{
		Revision: 1, Profiles: []assistantwire.ModelProfile{{ID: "test", Name: "Test", Tiers: roles}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := mem.PutSetting(ctx, models.ModelProfileStateKey, models.ModelProfileState{Active: "test"}); err != nil {
		t.Fatal(err)
	}
	st := newReviewStore(mem)
	svc := assistant.New(assistant.Options{
		Hub: hub, Store: func() assistant.Store { return st }, Logf: func(string, ...any) {},
		Modules: kernel.Builtin(), ID: "assistant",
	})
	put := httptest.NewRequest(http.MethodPut, "/api/v1/assistant", strings.NewReader(`{"collaboration_roles":true}`))
	put.Header.Set(assistantwire.ManagerHeader, "assistant")
	put.Header.Set(assistantwire.RoleHeader, "full")
	w := httptest.NewRecorder()
	svc.ServeHTTP(w, put)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"collaboration_roles":true`) {
		t.Fatalf("enable collaboration roles: status=%d body=%s", w.Code, w.Body.String())
	}
	return svc, mem, st
}

func toolResultText(res proto.ToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		b.WriteString(c.Text)
	}
	return b.String()
}

func createReviewTodo(t *testing.T, svc *assistant.Service, title string) string {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"title": title})
	res := svc.Tool(context.Background(), assistant.ToolCall{
		Name: "task_create", MachineID: "server", SessionID: "conv1", Arguments: raw,
	})
	if res.IsError {
		t.Fatalf("task_create: %s", toolResultText(res))
	}
	var out struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	if err := json.Unmarshal([]byte(toolResultText(res)), &out); err != nil || !strings.HasPrefix(out.Task.ID, "todo_") {
		t.Fatalf("task_create receipt = %q (%v)", toolResultText(res), err)
	}
	return out.Task.ID
}

func reviewTodo(t *testing.T, svc *assistant.Service, id string, args map[string]any) proto.ToolResult {
	t.Helper()
	args["todo_id"] = id
	raw, _ := json.Marshal(args)
	return svc.Tool(context.Background(), assistant.ToolCall{
		Name: "task_review", MachineID: "server", SessionID: "conv1", Arguments: raw,
	})
}

func pendingReviewPipeline(t *testing.T, id string, now time.Time, withSessions bool) *assistantwire.RolePipeline {
	t.Helper()
	head := strings.Repeat("a", 40)
	p := &assistantwire.RolePipeline{
		TodoID:          assistantwire.RolePipelineTodoID(id),
		Title:           "Fix the regression",
		State:           assistantwire.RolePipelinePendingReview,
		Current:         2,
		MaxReworkRounds: 2,
		CreatedAt:       now,
		UpdatedAt:       now,
		Stages: []assistantwire.RolePipelineStage{
			{ID: "investigate", Kind: assistantwire.RoleStageInvestigate, Role: "@codeinsight", ReadOnly: true,
				Contract: assistantwire.RolePipelineStageContract{Artifact: true}},
			{ID: "implement", Kind: assistantwire.RoleStageImplement, Role: "@dev",
				Contract: assistantwire.RolePipelineStageContract{Commit: true}},
			{ID: "review", Kind: assistantwire.RoleStageReview, Role: "@review", ReadOnly: true,
				Contract: assistantwire.RolePipelineStageContract{Commit: true, Verdict: true}},
		},
		Attempts: []assistantwire.RolePipelineAttempt{
			{StageIndex: 0, Role: "@codeinsight", Kind: assistantwire.RoleReceiptDone, ArtifactRef: "findings.md", Accepted: true, At: now},
			{StageIndex: 1, Role: "@dev", Kind: assistantwire.RoleReceiptDone, Head: head, Accepted: true, At: now},
			{StageIndex: 2, Role: "@review", Kind: assistantwire.RoleReceiptDone, Head: head, Verdict: assistantwire.RoleVerdictPass, Accepted: true, At: now},
		},
	}
	if withSessions {
		p.StageSessions = []assistantwire.RolePipelineStageSession{
			{StageIndex: 1, MachineID: "server", SessionID: "s-dev", Cwd: "/code", Agent: "claude", Launcher: "isoline-claude", At: now.Add(-2 * time.Minute)},
			{StageIndex: 2, MachineID: "server", SessionID: "s-review", Cwd: "/code", Agent: "claude", Launcher: "claude", ReadOnly: true, At: now.Add(-time.Minute)},
		}
	}
	return p
}

func readAcceptanceAsk(t *testing.T, mem *platformtest.MemStore, id string) time.Time {
	t.Helper()
	var asks map[string]struct {
		AskedAt time.Time `json:"asked_at"`
	}
	ok, err := mem.Setting(context.Background(), "assistant.acceptance", &asks)
	if err != nil || !ok {
		t.Fatalf("read acceptance asks: ok=%v err=%v", ok, err)
	}
	a, ok := asks[id]
	if !ok || a.AskedAt.IsZero() {
		t.Fatalf("no acceptance ask for %s: %+v", id, asks)
	}
	return a.AskedAt
}

func linkReviewAgent(t *testing.T, svc *assistant.Service, id, machine, session string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/todos/"+id+"/agents/"+machine+"/"+session, nil)
	req.Header.Set(assistantwire.ManagerHeader, "assistant")
	req.Header.Set(assistantwire.RoleHeader, "full")
	w := httptest.NewRecorder()
	svc.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("link agent %s/%s: status=%d body=%s", machine, session, w.Code, w.Body.String())
	}
}

func setReviewSessions(hub *roleTestHub) {
	hub.setSessions([]proto.Session{
		{MachineID: "server", SessionID: "s-dev", Title: "Dev", Cwd: "/code", Agent: "claude", State: proto.StateWorking, Status: "working"},
		{MachineID: "server", SessionID: "s-review", Title: "Review", Cwd: "/code", Agent: "claude", State: proto.StateIdle, Status: "idle"},
	})
}

func todoDetailJSON(t *testing.T, svc *assistant.Service, id string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/todos/"+id, nil)
	req.Header.Set(assistantwire.ManagerHeader, "assistant")
	w := httptest.NewRecorder()
	svc.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET todo %s: status=%d body=%s", id, w.Code, w.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if todo, ok := out["todo"].(map[string]any); ok {
		return todo
	}
	return out
}

func TestTaskReviewPipelineCASConflictRetriesAndReroutes(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &roleTestHub{}
	svc, _, st := newReviewService(t, hub)
	id := createReviewTodo(t, svc, "Retry a pipeline CAS conflict")
	st.seedPipeline(t, id, pendingReviewPipeline(t, id, now, false))

	res := reviewTodo(t, svc, id, map[string]any{"verdict": "accepted", "user_check": true, "note": "Ready for owner"})
	if res.IsError {
		t.Fatalf("task_review accepted user_check: %s", toolResultText(res))
	}
	st.conflictNextPut(id)
	beforeRev := st.pipelineRevision(id)
	res = reviewTodo(t, svc, id, map[string]any{"verdict": "rework", "note": "Add the missing retry test"})
	if res.IsError {
		t.Fatalf("task_review rework after CAS conflict: %s", toolResultText(res))
	}
	doc := st.pipelineDocument(t, id)
	if doc.State != assistantwire.RolePipelineStateRework || doc.Current != 1 || doc.ReworkRounds != 1 {
		t.Fatalf("pipeline after CAS retry = state %q current %d rounds %d", doc.State, doc.Current, doc.ReworkRounds)
	}
	if len(doc.Reworks) != 1 || !strings.Contains(strings.Join(doc.Reworks[0].Findings, "; "), "missing retry test") {
		t.Fatalf("rework evidence = %+v", doc.Reworks)
	}
	if afterRev := st.pipelineRevision(id); afterRev != beforeRev+2 {
		t.Fatalf("pipeline revision = %d, want %d (one simulated conflict write plus the retried save)", afterRev, beforeRev+2)
	}
	if writes := st.pipelineWrites(id); writes != 2 {
		t.Fatalf("pipeline compare-and-set calls = %d, want 2", writes)
	}
	todo := todoDetailJSON(t, svc, id)
	if todo["done_at"] != nil {
		t.Fatalf("rework closed the task: %+v", todo)
	}
	_ = ctx
}

func TestTaskReviewReadOnlyReworkRefusedWithNoSideEffects(t *testing.T) {
	now := time.Now().UTC()
	hub := &roleTestHub{}
	svc, mem, st := newReviewService(t, hub)
	id := createReviewTodo(t, svc, "Refuse read-only rework")
	readOnly := &assistantwire.RolePipeline{
		TodoID: assistantwire.RolePipelineTodoID(id), Title: "Read only", State: assistantwire.RolePipelinePendingReview,
		Current: 0, MaxReworkRounds: 2, CreatedAt: now, UpdatedAt: now,
		Stages: []assistantwire.RolePipelineStage{{ID: "investigate", Kind: assistantwire.RoleStageInvestigate, Role: "@codeinsight", ReadOnly: true,
			Contract: assistantwire.RolePipelineStageContract{Artifact: true}}},
		Attempts: []assistantwire.RolePipelineAttempt{{StageIndex: 0, Role: "@codeinsight", Kind: assistantwire.RoleReceiptDone, ArtifactRef: "findings.md", Accepted: true, At: now}},
	}
	st.seedPipeline(t, id, readOnly)
	if res := reviewTodo(t, svc, id, map[string]any{"verdict": "accepted", "user_check": true, "note": "Ready for owner"}); res.IsError {
		t.Fatalf("accepted user_check: %s", toolResultText(res))
	}
	// Let the owner-facing ask exist, then take a complete snapshot before the refused rework.
	readAcceptanceAsk(t, mem, id)
	rawBefore, revBefore := st.pipelineRaw(id), st.pipelineRevision(id)
	todoBefore := todoDetailJSON(t, svc, id)
	res := reviewTodo(t, svc, id, map[string]any{"verdict": "rework", "note": "Change this from a read-only stage"})
	if !res.IsError || !strings.Contains(strings.ToLower(toolResultText(res)), "read-only") {
		t.Fatalf("read-only rework = %+v %q", res, toolResultText(res))
	}
	if got := st.pipelineRaw(id); string(got) != string(rawBefore) || st.pipelineRevision(id) != revBefore {
		t.Fatalf("refused rework changed the pipeline: rev %d -> %d\nbefore=%s\nafter=%s", revBefore, st.pipelineRevision(id), rawBefore, got)
	}
	todoAfter := todoDetailJSON(t, svc, id)
	supBefore, _ := json.Marshal(todoBefore["supervision"])
	supAfter, _ := json.Marshal(todoAfter["supervision"])
	if string(supBefore) != string(supAfter) {
		t.Fatalf("refused rework changed supervision:\nbefore=%s\nafter=%s", supBefore, supAfter)
	}
	if todoBefore["updated_at"] != todoAfter["updated_at"] || todoAfter["done_at"] != nil {
		t.Fatalf("refused rework changed the task: before=%+v after=%+v", todoBefore, todoAfter)
	}
}

func listProjectedTodo(t *testing.T, svc *assistant.Service, id string) projectedTodo {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/todos", nil)
	req.Header.Set(assistantwire.ManagerHeader, "assistant")
	w := httptest.NewRecorder()
	svc.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/todos: status=%d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Todos []projectedTodo `json:"todos"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	for _, todo := range resp.Todos {
		if todo.ID == id {
			return todo
		}
	}
	t.Fatalf("todo %s missing from project list: %s", id, w.Body.String())
	return projectedTodo{}
}

func TestTaskReviewParkPreservesPipelineAndUnparkRecoversIt(t *testing.T) {
	now := time.Now().UTC()
	hub := &roleTestHub{}
	svc, _, st := newReviewService(t, hub)
	id := createReviewTodo(t, svc, "Park and recover a pipeline task")
	st.seedPipeline(t, id, pendingReviewPipeline(t, id, now, false))
	if res := reviewTodo(t, svc, id, map[string]any{"verdict": "accepted", "user_check": true, "note": "Ready for owner"}); res.IsError {
		t.Fatalf("accepted user_check: %s", toolResultText(res))
	}
	rawBefore := string(st.pipelineRaw(id))
	revBefore := st.pipelineRevision(id)
	res := reviewTodo(t, svc, id, map[string]any{
		"verdict": "parked", "reason": "Wait for the external verification event", "waiting_on": "external_event",
		"until": now.Add(2 * time.Hour).Format(time.RFC3339),
		"evidence": map[string]any{
			"kind": "external_event", "target": "the external verification event",
			"url": "https://example.com/events/123", "wake": "the external event is recorded", "next_actor": "external",
		},
	})
	if res.IsError {
		t.Fatalf("task_review parked: %s", toolResultText(res))
	}
	doc := st.pipelineDocument(t, id)
	if doc.State != assistantwire.RolePipelinePendingReview || doc.Current != 2 || len(doc.Stages) != 3 || len(doc.Attempts) != 3 {
		t.Fatalf("park changed the pipeline document: state=%s current=%d stages=%d attempts=%d", doc.State, doc.Current, len(doc.Stages), len(doc.Attempts))
	}
	if st.pipelineRevision(id) != revBefore || string(st.pipelineRaw(id)) != rawBefore {
		t.Fatalf("park wrote the pipeline document: rev %d -> %d", revBefore, st.pipelineRevision(id))
	}
	todo := todoDetailJSON(t, svc, id)
	sup, _ := todo["supervision"].(map[string]any)
	if state, _ := sup["state"].(string); state != "parked" {
		t.Fatalf("task supervision state after park = %q (%+v)", state, sup)
	}
	if projected := listProjectedTodo(t, svc, id); projected.RolePipeline == nil || projected.RolePipeline.EffectiveState != "task_waiting" {
		t.Fatalf("parked pipeline effective_state = %+v, want task_waiting", projected.RolePipeline)
	}
	// Unparking through the real review entry reopens the writable producing stage and keeps all stages.
	res = reviewTodo(t, svc, id, map[string]any{"verdict": "rework", "note": "Continue after the external event"})
	if res.IsError {
		t.Fatalf("task_review rework after park: %s", toolResultText(res))
	}
	doc = st.pipelineDocument(t, id)
	if doc.State != assistantwire.RolePipelineStateRework || doc.Current != 1 || doc.ReworkRounds != 1 || len(doc.Stages) != 3 || len(doc.Attempts) != 3 {
		t.Fatalf("pipeline after unpark = state=%s current=%d rounds=%d stages=%d attempts=%d", doc.State, doc.Current, doc.ReworkRounds, len(doc.Stages), len(doc.Attempts))
	}
	if len(doc.Reworks) != 1 || !strings.Contains(doc.Reworks[0].Summary, "Continue after") {
		t.Fatalf("unpark rework record = %+v", doc.Reworks)
	}
	projected := listProjectedTodo(t, svc, id)
	if projected.RolePipeline == nil || projected.RolePipeline.EffectiveState != "rework" {
		t.Fatalf("unparked pipeline effective_state = %+v, want rework", projected.RolePipeline)
	}
}

func TestUserCheckFeedbackReopensPipelineAndRoutesToProducer(t *testing.T) {
	now := time.Now().UTC()
	hub := &roleTestHub{}
	svc, mem, st := newReviewService(t, hub)
	setReviewSessions(hub)
	id := createReviewTodo(t, svc, "Owner feedback on a user_check pipeline")
	linkReviewAgent(t, svc, id, "server", "s-dev")
	st.seedPipeline(t, id, pendingReviewPipeline(t, id, now, true))
	if res := reviewTodo(t, svc, id, map[string]any{"verdict": "accepted", "user_check": true, "note": "Ready for the owner"}); res.IsError {
		t.Fatalf("accepted user_check: %s", toolResultText(res))
	}
	if doc := st.pipelineDocument(t, id); doc.State != assistantwire.RolePipelinePendingReview || doc.Current != 2 {
		t.Fatalf("pipeline before owner feedback = state %q current %d", doc.State, doc.Current)
	}
	round := readAcceptanceAsk(t, mem, id).UTC().Format(time.RFC3339Nano)
	body := map[string]any{"todo_id": id, "text": "Please add the missing retry test.", "asked_at": round, "verification": true}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/assistant/conversations/conv1/route", strings.NewReader(string(raw)))
	w := httptest.NewRecorder()
	svc.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("owner feedback route: status=%d body=%s", w.Code, w.Body.String())
	}
	doc := st.pipelineDocument(t, id)
	if doc.State != assistantwire.RolePipelineStateRework || doc.Current != 1 || doc.ReworkRounds != 1 {
		t.Fatalf("pipeline after owner feedback = state %q current %d rounds %d doc=%+v sends=%+v", doc.State, doc.Current, doc.ReworkRounds, doc, hub.sent())
	}
	if len(doc.Reworks) != 1 || !strings.Contains(strings.Join(doc.Reworks[0].Findings, "; "), "missing retry test") {
		t.Fatalf("owner feedback rework = %+v", doc.Reworks)
	}
	todo := todoDetailJSON(t, svc, id)
	if todo["done_at"] != nil || todo["reopened_at"] == nil {
		t.Fatalf("owner feedback did not reopen the task: %+v", todo)
	}
	sup, _ := todo["supervision"].(map[string]any)
	if state, _ := sup["state"].(string); state == "user_check" {
		t.Fatalf("owner feedback left supervision in user_check: %+v", sup)
	}
	sends := hub.sent()
	if len(sends) == 0 {
		t.Fatalf("pipeline rework was not routed to the writable producer session")
	}
	var producerGot bool
	for _, sent := range sends {
		if sent.SessionID == "s-review" {
			t.Fatalf("rework was forwarded to the read-only reviewer session: %+v", sent)
		}
		if sent.SessionID == "s-dev" && strings.Contains(sent.Text, "missing retry test") {
			producerGot = true
		}
	}
	if !producerGot {
		t.Fatalf("writable producer did not receive the owner feedback; sends=%+v", sends)
	}
	// The old verification round is consumed and can no longer Pass the task.
	passBody, _ := json.Marshal(map[string]any{"asked_at": round})
	passReq := httptest.NewRequest(http.MethodPost, "/api/v1/todos/"+id+"/accept", strings.NewReader(string(passBody)))
	passReq.Header.Set(assistantwire.ManagerHeader, "assistant")
	passReq.Header.Set(assistantwire.RoleHeader, "full")
	passW := httptest.NewRecorder()
	svc.ServeHTTP(passW, passReq)
	if passW.Code == http.StatusOK {
		t.Fatalf("stale owner Pass succeeded after feedback: %s", passW.Body.String())
	}
	if doc := st.pipelineDocument(t, id); doc.State != assistantwire.RolePipelineStateRework || doc.Current != 1 {
		t.Fatalf("stale owner Pass changed the pipeline: state=%q current=%d", doc.State, doc.Current)
	}
}

func TestOwnerUserCheckPassCompletesPipeline(t *testing.T) {
	now := time.Now().UTC()
	hub := &roleTestHub{}
	svc, mem, st := newReviewService(t, hub)
	id := createReviewTodo(t, svc, "Owner passes a user_check pipeline")
	st.seedPipeline(t, id, pendingReviewPipeline(t, id, now, false))
	if res := reviewTodo(t, svc, id, map[string]any{"verdict": "accepted", "user_check": true, "note": "Ready for the owner"}); res.IsError {
		t.Fatalf("accepted user_check: %s", toolResultText(res))
	}
	round := readAcceptanceAsk(t, mem, id).UTC().Format(time.RFC3339Nano)
	st.conflictNextPut(id)
	raw, _ := json.Marshal(map[string]any{"asked_at": round})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/todos/"+id+"/accept", strings.NewReader(string(raw)))
	req.Header.Set(assistantwire.ManagerHeader, "assistant")
	req.Header.Set(assistantwire.RoleHeader, "full")
	w := httptest.NewRecorder()
	svc.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("owner Pass: status=%d body=%s", w.Code, w.Body.String())
	}
	doc := st.pipelineDocument(t, id)
	if doc.State != assistantwire.RolePipelineCompleted {
		t.Fatalf("pipeline after owner Pass = state %q, want completed", doc.State)
	}
	todo := todoDetailJSON(t, svc, id)
	if todo["done_at"] == nil {
		t.Fatalf("owner Pass did not close the task: %+v", todo)
	}
	if writes := st.pipelineWrites(id); writes != 2 {
		t.Fatalf("owner Pass pipeline compare-and-set calls = %d, want 2 after one conflict", writes)
	}
}

func TestWorkingToIdleSessionPushUpdatesPipelineEffectiveState(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	on, off := true, false
	mem := &platformtest.MemStore{}
	if err := mem.PutSetting(ctx, "assistant", assistant.Settings{
		MachineID: "server", Main: "conv1", CollaborationRoles: &on, PromptDirect: &off,
	}); err != nil {
		t.Fatal(err)
	}
	session := proto.Session{MachineID: "server", SessionID: "sess_live", Title: "Live task", Cwd: "/code", State: proto.StateWorking, Status: "working"}
	hub := &roleTestHub{}
	hub.setSessions([]proto.Session{session})
	todos := []db.TodoRow{{
		ID: "t_live", Title: "Live task", Origin: "conv1", CreatedAt: now.Add(-time.Hour), UpdatedAt: now,
	}}
	agents := []db.TodoAgentRow{{TodoID: "t_live", MachineID: "server", SessionID: "sess_live", LinkedAt: now}}
	pipelines := map[string][]byte{"t_live": toReviewPipeline(t, "t_live", "sess_live", now)}
	st := newRoleStore(todos, agents, pipelines)
	st.MemStore = mem
	svc := assistant.New(assistant.Options{
		Hub: hub, Store: func() assistant.Store { return st }, Logf: func(string, ...any) {},
		Modules: kernel.Builtin(), ID: "assistant",
	})
	put := httptest.NewRequest(http.MethodPut, "/api/v1/assistant", strings.NewReader(`{"collaboration_roles":true}`))
	put.Header.Set(assistantwire.ManagerHeader, "assistant")
	put.Header.Set(assistantwire.RoleHeader, "full")
	putW := httptest.NewRecorder()
	svc.ServeHTTP(putW, put)
	if putW.Code != http.StatusOK {
		t.Fatalf("enable collaboration roles: status=%d body=%s", putW.Code, putW.Body.String())
	}
	first := listProjectedTodo(t, svc, "t_live")
	if first.RolePipeline == nil || first.RolePipeline.EffectiveState != "running" {
		t.Fatalf("working pipeline effective_state = %+v, want running", first.RolePipeline)
	}
	idle := session
	idle.State, idle.Status = proto.StateIdle, "idle"
	hub.setSessions([]proto.Session{idle})
	before := len(hub.broadcastMessages())
	watch := hub.watchBroadcasts()
	svc.SessionsChanged(ctx, assistant.DeviceSessions{MachineID: "server", Sessions: []proto.Session{idle}})
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		msgs := hub.broadcastMessages()
		pushed := false
		for _, msg := range msgs[before:] {
			var event assistantwire.ChangedEvent
			if json.Unmarshal(msg, &event) == nil && event.Type == assistantwire.TodosChanged {
				pushed = true
				break
			}
		}
		if pushed {
			break
		}
		select {
		case <-watch:
		case <-timer.C:
			t.Fatalf("working -> idle did not push a todos event; broadcasts=%s", hub.broadcastMessages())
		}
	}
	after := listProjectedTodo(t, svc, "t_live")
	if after.RolePipeline == nil || after.RolePipeline.EffectiveState != "receipt_missing" {
		t.Fatalf("idle pipeline effective_state = %+v, want receipt_missing", after.RolePipeline)
	}
	doc := st.pipelineDocumentForTest(t, "t_live")
	if doc.State != assistantwire.RolePipelineRunning || doc.Current != 2 || len(doc.Attempts) != 2 {
		t.Fatalf("live push rewrote or completed the pipeline: %+v", doc)
	}
}

func (s *roleStore) pipelineDocumentForTest(t *testing.T, id string) assistantwire.RolePipeline {
	t.Helper()
	s.mu.Lock()
	raw := append([]byte(nil), s.pipeRows[id]...)
	s.mu.Unlock()
	var p assistantwire.RolePipeline
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func (s *roleStore) UpdateTodoAgentSnapshot(context.Context, string, string, string, string) error {
	return nil
}

func TestAnsweringDecisionCardLeavesNeedsUserAndPushesBlockedProjection(t *testing.T) {
	now := time.Now().UTC()
	hub := &roleTestHub{}
	svc, mem, st := newReviewService(t, hub)
	id := createReviewTodo(t, svc, "Answer a pipeline decision card")
	var seeded assistantwire.RolePipeline
	if err := json.Unmarshal(needsUserPipeline(t, id, "sess_decision", now), &seeded); err != nil {
		t.Fatal(err)
	}
	st.seedPipeline(t, id, &seeded)
	if res := reviewTodo(t, svc, id, map[string]any{"verdict": "accepted", "user_check": true, "note": "Ready for owner"}); res.IsError {
		t.Fatalf("accepted user_check: %s", toolResultText(res))
	}
	res := reviewTodo(t, svc, id, map[string]any{
		"verdict": "needs_user", "why_owner": "priority", "prior_decision": "none",
		"new_context": "Tests passed now", "reason": "Ship now?", "recommend": "Ship",
		"options":         []map[string]any{{"label": "Ship", "leads_to": "Release now"}, {"label": "Wait", "leads_to": "Delay release"}},
		"cost_of_waiting": "Delay release",
	})
	if res.IsError {
		t.Fatalf("task_review needs_user: %s", toolResultText(res))
	}
	open := listProjectedTodo(t, svc, id)
	if open.RolePipeline == nil || open.RolePipeline.EffectiveState != "needs_user" {
		t.Fatalf("open decision effective_state = %+v, want needs_user", open.RolePipeline)
	}
	round := readAcceptanceAsk(t, mem, id).UTC().Format(time.RFC3339Nano)
	before := len(hub.broadcastMessages())
	watch := hub.watchBroadcasts()
	raw, _ := json.Marshal(map[string]any{"asked_at": round, "option": "Ship"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/todos/"+id+"/accept", strings.NewReader(string(raw)))
	req.Header.Set(assistantwire.ManagerHeader, "assistant")
	req.Header.Set(assistantwire.RoleHeader, "full")
	w := httptest.NewRecorder()
	svc.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("answer decision card: status=%d body=%s", w.Code, w.Body.String())
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		msgs := hub.broadcastMessages()
		pushed := false
		for _, msg := range msgs[before:] {
			var event assistantwire.ChangedEvent
			if json.Unmarshal(msg, &event) == nil && event.Type == assistantwire.TodosChanged {
				pushed = true
				break
			}
		}
		if pushed {
			break
		}
		select {
		case <-watch:
		case <-timer.C:
			t.Fatalf("answering the decision card did not push a todos event; broadcasts=%s", hub.broadcastMessages())
		}
	}
	after := listProjectedTodo(t, svc, id)
	if after.RolePipeline == nil || after.RolePipeline.EffectiveState != "blocked" {
		t.Fatalf("answered decision effective_state = %+v, want blocked", after.RolePipeline)
	}
	if after.RolePipeline.State != "needs_user" {
		t.Fatalf("raw pipeline state changed unexpectedly: %q", after.RolePipeline.State)
	}
	todo := todoDetailJSON(t, svc, id)
	sup, _ := todo["supervision"].(map[string]any)
	if state, _ := sup["state"].(string); state == "needs_user" {
		t.Fatalf("supervision stayed needs_user after answer: %+v", sup)
	}

	// Deferring (Later) or hiding a needs_user decision while a blocker puts the task in Waiting must also clear needs_user.
	deferID := createReviewTodo(t, svc, "Defer decision while waiting on blocker")
	var deferSeeded assistantwire.RolePipeline
	if err := json.Unmarshal(needsUserPipeline(t, deferID, "sess_defer", now), &deferSeeded); err != nil {
		t.Fatal(err)
	}
	st.seedPipeline(t, deferID, &deferSeeded)
	if res := reviewTodo(t, svc, deferID, map[string]any{"verdict": "accepted", "user_check": true, "note": "Verify build"}); res.IsError {
		t.Fatalf("accepted user_check: %s", toolResultText(res))
	}
	if uc := listProjectedTodo(t, svc, deferID); uc.RolePipeline == nil || uc.RolePipeline.EffectiveState != "blocked" {
		t.Fatalf("user_check effective_state = %+v, want blocked", uc.RolePipeline)
	}
	if res := reviewTodo(t, svc, deferID, map[string]any{
		"verdict": "needs_user", "why_owner": "priority", "prior_decision": "none",
		"new_context": "Waiting on upstream", "reason": "Proceed now?", "recommend": "Wait",
		"options":         []map[string]any{{"label": "Wait", "leads_to": "Hold"}, {"label": "Force", "leads_to": "Run"}},
		"cost_of_waiting": "None",
	}); res.IsError {
		t.Fatalf("task_review needs_user: %s", toolResultText(res))
	}
	laterRaw, _ := json.Marshal(map[string]any{"round_at": readAcceptanceAsk(t, mem, deferID).UTC().Format(time.RFC3339Nano)})
	laterReq := httptest.NewRequest(http.MethodPut, "/api/v1/todos/"+deferID+"/decision-later", strings.NewReader(string(laterRaw)))
	laterReq.Header.Set(assistantwire.ManagerHeader, "assistant")
	laterReq.Header.Set(assistantwire.RoleHeader, "full")
	laterW := httptest.NewRecorder()
	svc.ServeHTTP(laterW, laterReq)
	if laterW.Code != http.StatusOK {
		t.Fatalf("decision-later status=%d body=%s", laterW.Code, laterW.Body.String())
	}
	deferred := listProjectedTodo(t, svc, deferID)
	if deferred.RolePipeline == nil || deferred.RolePipeline.EffectiveState != "blocked" {
		t.Fatalf("deferred effective_state = %+v, want blocked", deferred.RolePipeline)
	}
	waitPatch := httptest.NewRequest(http.MethodPatch, "/api/v1/todos/"+deferID, strings.NewReader(`{"waiting_kind":"external","waiting_on":"PR merge"}`))
	waitPatch.Header.Set(assistantwire.ManagerHeader, "assistant")
	waitPatch.Header.Set(assistantwire.RoleHeader, "full")
	waitW := httptest.NewRecorder()
	svc.ServeHTTP(waitW, waitPatch)
	if waitW.Code != http.StatusOK {
		t.Fatalf("patch waiting_kind status=%d body=%s", waitW.Code, waitW.Body.String())
	}
	waitingProjected := listProjectedTodo(t, svc, deferID)
	if waitingProjected.RolePipeline == nil || waitingProjected.RolePipeline.EffectiveState != "task_waiting" {
		t.Fatalf("deferred waiting effective_state = %+v, want task_waiting", waitingProjected.RolePipeline)
	}
}

func TestTaskReviewConflictStateChangeDoesNotFallBackToOrdinarySend(t *testing.T) {
	now := time.Now().UTC()
	hub := &roleTestHub{}
	svc, _, st := newReviewService(t, hub)
	setReviewSessions(hub)
	id := createReviewTodo(t, svc, "Conflict changes the pipeline state")
	linkReviewAgent(t, svc, id, "server", "s-dev")
	st.seedPipeline(t, id, pendingReviewPipeline(t, id, now, true))
	if res := reviewTodo(t, svc, id, map[string]any{"verdict": "accepted", "user_check": true, "note": "Ready for owner"}); res.IsError {
		t.Fatalf("accepted user_check: %s", toolResultText(res))
	}
	st.conflictNextPutWith(id, func(p *assistantwire.RolePipeline) {
		p.State = assistantwire.RolePipelineCancelled
		p.ClosedReason = assistantwire.RolePipelineClosedTaskAccepted
	})
	res := reviewTodo(t, svc, id, map[string]any{"verdict": "rework", "note": "Please fix the retry path"})
	if !res.IsError {
		t.Fatalf("state-changing conflict was reported as success: %s", toolResultText(res))
	}
	if sends := hub.sent(); len(sends) != 0 {
		t.Fatalf("state-changing conflict fell back to an ordinary send: %+v", sends)
	}
	doc := st.pipelineDocument(t, id)
	if doc.State != assistantwire.RolePipelineCancelled || doc.Delivery != nil || len(doc.Reworks) != 0 {
		t.Fatalf("state-changing conflict wrote a delivery or rework: %+v", doc)
	}
	if !strings.Contains(toolResultText(res), "reroute failed") && !strings.Contains(toolResultText(res), "collaboration pipeline changed") {
		t.Fatalf("state-changing conflict error = %q", toolResultText(res))
	}
}

func TestTaskReviewPersistentPipelineFailureReturnsError(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"store failure", errors.New("pipeline store down")},
		{"persistent conflict", db.ErrTodoRolePipelineConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hub := &roleTestHub{}
			svc, _, st := newReviewService(t, hub)
			setReviewSessions(hub)
			id := createReviewTodo(t, svc, "Persistent pipeline failure")
			linkReviewAgent(t, svc, id, "server", "s-dev")
			st.seedPipeline(t, id, pendingReviewPipeline(t, id, now, true))
			if res := reviewTodo(t, svc, id, map[string]any{"verdict": "accepted", "user_check": true, "note": "Ready for owner"}); res.IsError {
				t.Fatalf("accepted user_check: %s", toolResultText(res))
			}
			revBefore := st.pipelineRevision(id)
			st.failPut(tc.err)
			res := reviewTodo(t, svc, id, map[string]any{"verdict": "rework", "note": "Fix the broken handler"})
			if !res.IsError {
				t.Fatalf("persistent failure reported success: %s", toolResultText(res))
			}
			if sends := hub.sent(); len(sends) != 0 {
				t.Fatalf("persistent failure sent the rework: %+v", sends)
			}
			doc := st.pipelineDocument(t, id)
			if doc.State != assistantwire.RolePipelinePendingReview || doc.Current != 2 || doc.Delivery != nil || len(doc.Reworks) != 0 {
				t.Fatalf("persistent failure changed the pipeline: %+v", doc)
			}
			if tc.err == db.ErrTodoRolePipelineConflict {
				if st.pipelineRevision(id) != revBefore {
					t.Fatalf("persistent conflict changed revision: %d -> %d", revBefore, st.pipelineRevision(id))
				}
				if writes := st.pipelineWrites(id); writes != 4 {
					t.Fatalf("persistent conflict attempts = %d, want 4", writes)
				}
			}
		})
	}
}

func TestUserCheckFeedbackSameRoundRetryIsIdempotentAfterFeedFailure(t *testing.T) {
	now := time.Now().UTC()
	hub := &roleTestHub{}
	svc, mem, st := newReviewService(t, hub)
	setReviewSessions(hub)
	id := createReviewTodo(t, svc, "Retry owner feedback after a feed failure")
	linkReviewAgent(t, svc, id, "server", "s-dev")
	st.seedPipeline(t, id, pendingReviewPipeline(t, id, now, true))
	if res := reviewTodo(t, svc, id, map[string]any{"verdict": "accepted", "user_check": true, "note": "Ready for the owner"}); res.IsError {
		t.Fatalf("accepted user_check: %s", toolResultText(res))
	}
	round := readAcceptanceAsk(t, mem, id).UTC().Format(time.RFC3339Nano)
	body := map[string]any{"todo_id": id, "text": "Please add the missing retry test.", "asked_at": round, "verification": true}
	raw, _ := json.Marshal(body)
	post := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/assistant/conversations/conv1/route", strings.NewReader(string(raw)))
		w := httptest.NewRecorder()
		svc.ServeHTTP(w, req)
		return w
	}
	feedBefore := st.feedCount()
	st.mu.Lock()
	st.feedFailOnce = true
	st.mu.Unlock()
	first := post()
	if first.Code == http.StatusOK {
		t.Fatalf("feed failure was hidden as success: status=%d body=%s", first.Code, first.Body.String())
	}
	docAfterFailure := st.pipelineDocument(t, id)
	if docAfterFailure.State != assistantwire.RolePipelineStateRework || docAfterFailure.Current != 1 || docAfterFailure.ReworkRounds != 1 {
		t.Fatalf("pipeline after failed feed = %+v", docAfterFailure)
	}
	if st.feedCount() != feedBefore {
		t.Fatalf("failed feed changed feed count: %d -> %d", feedBefore, st.feedCount())
	}
	reviewsBefore, _ := json.Marshal(todoDetailJSON(t, svc, id)["supervision"])
	sendsBefore := len(hub.sent())
	revBefore := st.pipelineRevision(id)
	retry := post()
	if retry.Code != http.StatusOK {
		t.Fatalf("same-round retry: status=%d body=%s", retry.Code, retry.Body.String())
	}
	docAfterRetry := st.pipelineDocument(t, id)
	if docAfterRetry.ReworkRounds != 1 || len(docAfterRetry.Reworks) != 1 || docAfterRetry.Current != 1 ||
		docAfterRetry.Reworks[0].RequestKey != docAfterFailure.Reworks[0].RequestKey {
		t.Fatalf("same-round retry duplicated or changed the rework: before=%+v after=%+v", docAfterFailure, docAfterRetry)
	}
	if st.pipelineRevision(id) != revBefore {
		t.Fatalf("same-round retry rewrote the pipeline: rev %d -> %d", revBefore, st.pipelineRevision(id))
	}
	reviewsAfter, _ := json.Marshal(todoDetailJSON(t, svc, id)["supervision"])
	if string(reviewsAfter) != string(reviewsBefore) {
		t.Fatalf("same-round retry duplicated the supervision ledger review:\nbefore=%s\nafter=%s", reviewsBefore, reviewsAfter)
	}
	if st.feedCount() != feedBefore+1 {
		t.Fatalf("same-round retry feed items = %d, want %d", st.feedCount(), feedBefore+1)
	}
	if len(hub.sent()) != sendsBefore {
		t.Fatalf("same-round retry duplicated the producer delivery: before=%d after=%+v", sendsBefore, hub.sent())
	}
}
