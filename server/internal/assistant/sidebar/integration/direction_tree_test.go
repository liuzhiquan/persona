package integration_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistant/todo/projection"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/proto"
)

const directionTreePath = "/api/v1/assistant/directions/tree"
const conversationTreePath = directionTreePath + "?conversation_homes=1"

type directionTreeStore struct {
	*platformtest.MemStore
	directionTodoWrites
	todos       []db.TodoRow
	agents      []db.TodoAgentRow
	supervision []db.TodoSupervisionRow
	states      map[string]db.TodoStateRow
}

func newDirectionTreeStore(t *testing.T, settings assistant.Settings) *directionTreeStore {
	t.Helper()
	store := &directionTreeStore{MemStore: &platformtest.MemStore{}}
	if err := store.PutSetting(t.Context(), "assistant", settings); err != nil {
		t.Fatal(err)
	}
	return store
}

func (s *directionTreeStore) ListTodos(context.Context) ([]db.TodoRow, error) { return s.todos, nil }
func (s *directionTreeStore) ListAllTodoSpaces(context.Context) ([]db.TodoSpaceRow, error) {
	return nil, nil
}
func (s *directionTreeStore) ListAllTodoAgents(context.Context) ([]db.TodoAgentRow, error) {
	return s.agents, nil
}
func (s *directionTreeStore) ListTodoSupervision(context.Context) ([]db.TodoSupervisionRow, error) {
	return s.supervision, nil
}
func (s *directionTreeStore) ListTodoThreads(context.Context) (map[string]db.TodoThread, error) {
	return nil, nil
}
func (s *directionTreeStore) ListTodoSources(context.Context) (map[string]db.TodoSource, error) {
	return nil, nil
}
func (s *directionTreeStore) ListTodoStates(_ context.Context, ids []string) (map[string]db.TodoStateRow, error) {
	out := make(map[string]db.TodoStateRow, len(ids))
	for _, id := range ids {
		if row, ok := s.states[id]; ok {
			out[id] = row
		}
	}
	return out, nil
}

func newDirectionTreeService(t *testing.T, store *directionTreeStore, h assistant.Hub) *assistant.Service {
	t.Helper()
	return assistant.New(assistant.Options{
		ID: "assistant", Hub: h, Store: func() assistant.Store { return store }, Modules: []modapi.Module{},
	})
}

type directionTreeHub struct {
	*hub
	rowsByMachine map[string][]proto.Session
	deviceLists   atomic.Int64
}

func (h *directionTreeHub) DeviceCall(ctx context.Context, call assistant.DeviceCall) (json.RawMessage, error) {
	switch call.Method {
	case assistant.DeviceSessionsList:
		return json.Marshal(map[string][]proto.Session{"sessions": h.rowsByMachine[call.Device]})
	case assistant.DeviceDevicesList:
		h.deviceLists.Add(1)
	}
	return h.hub.DeviceCall(ctx, call)
}

type directionTreeNode struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Secretary bool   `json:"secretary"`
	Counts    struct {
		Planned  int `json:"planned"`
		NeedsYou int `json:"needs_you"`
		Working  int `json:"working"`
	} `json:"counts"`
	Tasks []struct {
		ID     string `json:"id"`
		Agents []struct {
			SessionID string `json:"session_id"`
		} `json:"agents"`
	} `json:"tasks"`
}

func (n directionTreeNode) taskIDs() []string {
	ids := make([]string, 0, len(n.Tasks))
	for _, task := range n.Tasks {
		ids = append(ids, task.ID)
	}
	return ids
}

func directionTreeGET[T any](t *testing.T, svc *assistant.Service, path string) T {
	t.Helper()
	w := httptest.NewRecorder()
	svc.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	var out T
	if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != http.StatusOK || err != nil {
		t.Fatalf("GET %s: %d %s (%v)", path, w.Code, w.Body, err)
	}
	return out
}

func TestDirectionTreePlacesTasksWithTheirLiveConversation(t *testing.T) {
	for _, mode := range []struct {
		name string
		v2   bool
	}{{"legacy task projection", false}, {"current task projection", true}} {
		t.Run(mode.name, func(t *testing.T) {
			store := newDirectionTreeStore(t, assistant.Settings{
				MachineID: "box", MainMachineID: "box", Main: "main", Leaders: []string{"pinned"}, TodosV2: &mode.v2,
			})
			now := time.Now().UTC()
			endedAt := now.Add(-time.Hour)
			if err := store.PutSetting(t.Context(), "assistant.directions", map[string]any{
				"ended": map[string]any{"machine_id": "box", "by": "user", "at": endedAt.Add(-time.Hour), "ended_at": endedAt},
			}); err != nil {
				t.Fatal(err)
			}
			// The node can still list these rows while the assistant's archive and deletion records take effect.
			store.SetRaw("assistant.archived", []byte(`{"archived":{"machine_id":"box","by":"user","at":"2025-01-01T12:00:00Z"}}`))
			store.SetRaw(db.ConversationDeletionsKey, []byte(`{"[\"box\",\"deleted\"]":{"machine_id":"box","session_id":"deleted","at":"2025-01-01T12:00:00Z"}}`))
			for _, row := range []struct{ id, conversation, origin, direction string }{
				{"linked", "garden", "painting", ""},
				{"legacy", "", "painting", ""},
				{"pinned-work", "garden", "", "pinned"},
				{"ended-work", "ended", "ended", "ended"},
				{"main-work", "main", "", ""},
				{"archive-work", "archived", "", ""},
				{"deleted-work", "deleted", "", ""},
				{"missing-work", "missing", "", ""},
				{"agent-work", "agent-only", "", ""},
				{"manual-work", "", "", ""},
			} {
				store.todos = append(store.todos, db.TodoRow{
					ID: row.id, Title: "Sort the supplies", ConversationID: row.conversation, Origin: row.origin,
					DirectionID: row.direction, CreatedAt: now.Add(-2 * time.Hour), UpdatedAt: now,
				})
			}
			store.supervision = []db.TodoSupervisionRow{
				{TodoID: "linked", Supervisor: "main"},
				{TodoID: "pinned-work", Supervisor: "pinned"},
				{TodoID: "ended-work", Supervisor: "main"},
			}
			h := &hub{rows: []proto.Session{
				{SessionID: "main", Assistant: true, Title: "Main"},
				{SessionID: "pinned", Assistant: true, Title: "Reading list"},
				{SessionID: "ended", Assistant: true, Title: "Old plans"},
				{SessionID: "garden", Assistant: true, Title: "Garden ideas"},
				{SessionID: "painting", Assistant: true, Title: "Painting classes"},
				{SessionID: "agent-only", Title: "Standalone Agent"},
				{SessionID: "archived", Assistant: true, Title: "Old garden ideas"},
				{SessionID: "deleted", Assistant: true, Title: "Old art supplies"},
			}}
			svc := newDirectionTreeService(t, store, h)
			legacy := directionTreeGET[struct {
				Directions    []directionTreeNode `json:"directions"`
				Conversations json.RawMessage     `json:"conversations"`
			}](t, svc, directionTreePath)
			if legacy.Conversations != nil || len(legacy.Directions) != 2 {
				t.Fatalf("legacy tree changed shape: %+v", legacy)
			}
			fallback := []string{"agent-work", "archive-work", "deleted-work", "ended-work", "main-work", "manual-work", "missing-work"}
			legacyFallback := slices.Sorted(slices.Values(append(slices.Clone(fallback), "legacy", "linked")))
			sec := legacy.Directions[1]
			if got := slices.Sorted(slices.Values(sec.taskIDs())); !sec.Secretary || !slices.Equal(got, legacyFallback) || sec.Counts.Planned != len(got) {
				t.Fatalf("legacy secretary tasks: got %v, want %v (%+v)", got, legacyFallback, sec)
			}

			tree := directionTreeGET[struct {
				Directions    []directionTreeNode `json:"directions"`
				Conversations []directionTreeNode `json:"conversations"`
			}](t, svc, conversationTreePath)
			if len(tree.Directions) != 2 || len(tree.Conversations) != 2 {
				t.Fatalf("modern tree groups: %+v", tree)
			}
			if pinned := tree.Directions[0]; pinned.ID != "pinned" || !slices.Equal(pinned.taskIDs(), []string{"pinned-work"}) {
				t.Fatalf("pinned direction: %+v", pinned)
			}
			sec = tree.Directions[1]
			if got := slices.Sorted(slices.Values(sec.taskIDs())); !sec.Secretary || !slices.Equal(got, fallback) {
				t.Fatalf("modern secretary tasks: got %v, want %v", got, fallback)
			}
			for i, want := range []struct{ id, name, task string }{
				{"garden", "Garden ideas", "linked"}, {"painting", "Painting classes", "legacy"},
			} {
				got := tree.Conversations[i]
				if got.ID != want.id || got.Name != want.name || !slices.Equal(got.taskIDs(), []string{want.task}) || got.Counts.Planned != 1 {
					t.Fatalf("conversation %d: %+v, want %+v", i, got, want)
				}
			}
			item := directionTreeGET[struct {
				Todo struct {
					Supervision struct {
						Supervisor string `json:"supervisor"`
					} `json:"supervision"`
				} `json:"todo"`
			}](t, svc, "/api/v1/todos/linked")
			if got := item.Todo.Supervision.Supervisor; got != "main" {
				t.Fatalf("display placement changed supervision: %q", got)
			}
		})
	}
}

func TestDirectionTreeUsesRecordedConversationHostWithoutDeviceProbe(t *testing.T) {
	store := newDirectionTreeStore(t, assistant.Settings{MachineID: "box", MainMachineID: "box", Main: "main"})
	store.SetRaw("assistant.origins", []byte(`{"chat-herbs":{"machine_id":"remote","origin":"user","by":"start"}}`))
	now := time.Now().UTC()
	store.todos = []db.TodoRow{{ID: "herbs", Title: "Compare herbs for shade", ConversationID: "chat-herbs", CreatedAt: now, UpdatedAt: now}}
	h := &directionTreeHub{hub: &hub{}, rowsByMachine: map[string][]proto.Session{
		"box":    {{SessionID: "main", Assistant: true}},
		"remote": {{SessionID: "chat-herbs", Assistant: true, Title: "Kitchen garden"}},
	}}
	tree := directionTreeGET[struct {
		Conversations []directionTreeNode `json:"conversations"`
	}](t, newDirectionTreeService(t, store, h), conversationTreePath)
	if len(tree.Conversations) != 1 || tree.Conversations[0].ID != "chat-herbs" ||
		!slices.Equal(tree.Conversations[0].taskIDs(), []string{"herbs"}) {
		t.Fatalf("recorded conversation host was not used: %+v", tree.Conversations)
	}
	if got := h.deviceLists.Load(); got != 0 {
		t.Fatalf("tree performed %d remote device discovery calls", got)
	}

	emptyStore := newDirectionTreeStore(t, assistant.Settings{MachineID: "box", Main: "main"})
	empty := directionTreeGET[map[string]json.RawMessage](t, newDirectionTreeService(t, emptyStore, h), conversationTreePath)
	if empty["conversations"] != nil {
		t.Fatalf("empty conversations must be omitted: %s", empty["conversations"])
	}
}

func TestDirectionTreePlacesHeldForBriefingDecisionsOutOfConversationAttention(t *testing.T) {
	for _, mode := range []struct {
		name string
		v2   bool
	}{{"legacy task projection", false}, {"current task projection", true}} {
		t.Run(mode.name, func(t *testing.T) {
			ctx := t.Context()
			store := newDirectionTreeStore(t, assistant.Settings{
				MachineID: "box", MainMachineID: "box", Main: "main", TodosV2: &mode.v2,
			})
			now := time.Now().UTC()
			asked := now.Add(-time.Hour)
			store.todos = []db.TodoRow{
				{ID: "held", Title: "Pick the release window", ConversationID: "main", CreatedAt: asked, UpdatedAt: now},
				{ID: "immediate", Title: "Choose the rollout", ConversationID: "main", CreatedAt: asked, UpdatedAt: now},
			}
			store.supervision = []db.TodoSupervisionRow{
				{TodoID: "held", Supervisor: "main", State: "needs_user"},
				{TodoID: "immediate", Supervisor: "main", State: "needs_user"},
			}
			canWait, cannotWait := true, false
			if mode.v2 {
				store.states = map[string]db.TodoStateRow{
					"held":      {State: db.TodoStateRecord{Lifecycle: "open", ExecutionState: "waiting_owner", AskID: projection.DecisionAskID(asked), CanWait: &canWait}, Legacy: db.TodoStateLegacy{UpdatedAt: now}},
					"immediate": {State: db.TodoStateRecord{Lifecycle: "open", ExecutionState: "waiting_owner", AskID: projection.DecisionAskID(asked), CanWait: &cannotWait}, Legacy: db.TodoStateLegacy{UpdatedAt: now}},
				}
			}
			ask := func(forBriefing bool) map[string]any {
				return map[string]any{
					"message_id": "", "machine_id": "box", "session_id": "", "changed": "", "how": "",
					"asked_at": asked.Format(time.RFC3339Nano), "conclusion": true, "outcome": "decide",
					"recommend": "Wednesday", "why_owner": "timing", "for_briefing": forBriefing,
				}
			}
			if err := store.PutSetting(ctx, "assistant.acceptance", map[string]any{
				"held": ask(true), "immediate": ask(false),
			}); err != nil {
				t.Fatal(err)
			}
			h := &hub{rows: []proto.Session{{SessionID: "main", Assistant: true, Title: "Main"}}}
			svc := newDirectionTreeService(t, store, h)
			tree := directionTreeGET[struct {
				Directions []directionTreeNode `json:"directions"`
			}](t, svc, conversationTreePath)
			if len(tree.Directions) != 1 || !tree.Directions[0].Secretary {
				t.Fatalf("secretary group: %+v", tree.Directions)
			}
			sec := tree.Directions[0]
			if got := slices.Sorted(slices.Values(sec.taskIDs())); !slices.Equal(got, []string{"immediate"}) {
				t.Fatalf("conversation attention tasks: got %v, want only the immediate decision", got)
			}
			if sec.Counts.NeedsYou != 1 || sec.Counts.Working != 0 {
				t.Fatalf("conversation attention counts: %+v, want needs_you=1 working=0", sec.Counts)
			}
		})
	}
}

func TestDirectionTreeReleasesCanonicalHeldDecisionAfterBriefingClearsAndSLAExpiry(t *testing.T) {
	ctx := t.Context()
	store := newDirectionTreeStore(t, assistant.Settings{MachineID: "box", MainMachineID: "box", Main: "main"})
	now := time.Now().UTC()
	asked := now.Add(-time.Hour)
	expired := now.Add(-49 * time.Hour)
	canWait := true
	store.todos = []db.TodoRow{{ID: "decision", Title: "Choose the rollout", ConversationID: "main", CreatedAt: asked, UpdatedAt: now}}
	store.supervision = []db.TodoSupervisionRow{{TodoID: "decision", Supervisor: "main", State: "needs_user"}}
	task := func(at time.Time, forBriefing bool) map[string]any {
		return map[string]any{
			"message_id": "", "machine_id": "box", "session_id": "", "changed": "", "how": "",
			"asked_at": at.Format(time.RFC3339Nano), "conclusion": true, "outcome": "decide",
			"recommend": "Wednesday", "why_owner": "timing", "for_briefing": forBriefing,
		}
	}
	setAcceptance := func(at time.Time, forBriefing bool) {
		t.Helper()
		if err := store.PutSetting(ctx, "assistant.acceptance", map[string]any{"decision": task(at, forBriefing)}); err != nil {
			t.Fatal(err)
		}
		store.states = map[string]db.TodoStateRow{
			"decision": {State: db.TodoStateRecord{Lifecycle: "open", ExecutionState: "waiting_owner", AskID: projection.DecisionAskID(at), CanWait: &canWait}, Legacy: db.TodoStateLegacy{UpdatedAt: now}},
		}
	}
	h := &hub{rows: []proto.Session{{SessionID: "main", Assistant: true, Title: "Main"}}}
	read := func() directionTreeNode {
		t.Helper()
		tree := directionTreeGET[struct {
			Directions []directionTreeNode `json:"directions"`
		}](t, newDirectionTreeService(t, store, h), conversationTreePath)
		if len(tree.Directions) != 1 {
			t.Fatalf("secretary group: %+v", tree.Directions)
		}
		return tree.Directions[0]
	}
	// Phase 1: the canonical decision is held and absent from conversation attention.
	setAcceptance(asked, true)
	if sec := read(); len(sec.taskIDs()) != 0 || sec.Counts.NeedsYou != 0 {
		t.Fatalf("held canonical decision: tasks=%v counts=%+v, want hidden", sec.taskIDs(), sec.Counts)
	}
	// Phase 2: the persisted briefing clear takes effect on the next read.
	setAcceptance(asked, false)
	if sec := read(); !slices.Equal(sec.taskIDs(), []string{"decision"}) || sec.Counts.NeedsYou != 1 {
		t.Fatalf("cleared canonical decision: tasks=%v counts=%+v, want visible needs_you=1", sec.taskIDs(), sec.Counts)
	}
	// Phase 3: with ForBriefing set again, the SLA expiry makes the same task visible on the next read.
	setAcceptance(expired, true)
	if sec := read(); !slices.Equal(sec.taskIDs(), []string{"decision"}) || sec.Counts.NeedsYou != 1 {
		t.Fatalf("SLA-expired canonical decision: tasks=%v counts=%+v, want visible needs_you=1", sec.taskIDs(), sec.Counts)
	}
}

func TestDirectionTreeKeepsHeldDecisionWithRunningAgentInWorking(t *testing.T) {
	ctx := t.Context()
	for _, canonical := range []bool{false, true} {
		name := "legacy"
		if canonical {
			name = "canonical"
		}
		t.Run(name, func(t *testing.T) {
			store := newDirectionTreeStore(t, assistant.Settings{MachineID: "box", MainMachineID: "box", Main: "main"})
			now := time.Now().UTC()
			asked := now.Add(-time.Hour)
			store.todos = []db.TodoRow{{ID: "working", Title: "Run the migration", ConversationID: "main", CreatedAt: asked, UpdatedAt: now}}
			store.supervision = []db.TodoSupervisionRow{{TodoID: "working", Supervisor: "main", State: "needs_user"}}
			store.agents = []db.TodoAgentRow{{TodoID: "working", MachineID: "box", SessionID: "worker", LinkedAt: asked}}
			if err := store.PutSetting(ctx, "assistant.acceptance", map[string]any{"working": map[string]any{
				"message_id": "", "machine_id": "box", "session_id": "", "changed": "", "how": "",
				"asked_at": asked.Format(time.RFC3339Nano), "conclusion": true, "outcome": "decide",
				"recommend": "Wednesday", "why_owner": "timing", "for_briefing": true,
			}}); err != nil {
				t.Fatal(err)
			}
			if canonical {
				canWait := true
				store.states = map[string]db.TodoStateRow{"working": {State: db.TodoStateRecord{Lifecycle: "open", ExecutionState: "waiting_owner", AskID: projection.DecisionAskID(asked), CanWait: &canWait}, Legacy: db.TodoStateLegacy{UpdatedAt: now}}}
			}
			h := &directionTreeHub{hub: &hub{}, rowsByMachine: map[string][]proto.Session{
				"box": {{MachineID: "box", SessionID: "worker", Title: "Worker", State: proto.StateWorking, Status: proto.StatusWorking, UpdatedAt: now}},
			}}
			tree := directionTreeGET[struct {
				Directions []directionTreeNode `json:"directions"`
			}](t, newDirectionTreeService(t, store, h), conversationTreePath)
			if len(tree.Directions) != 1 {
				t.Fatalf("secretary group: %+v", tree.Directions)
			}
			sec := tree.Directions[0]
			if got := sec.taskIDs(); !slices.Equal(got, []string{"working"}) {
				t.Fatalf("running task with held decision: got %v, want the working task preserved", got)
			}
			if sec.Counts.Working != 1 || sec.Counts.NeedsYou != 0 {
				t.Fatalf("running task counts: %+v, want working=1 needs_you=0", sec.Counts)
			}
		})
	}
}

// directionTodoWrites satisfies the todo store seam without allowing this fixture to mutate its seeded rows.
type directionTodoWrites interface {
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
	InsertTodoDecision(context.Context, db.TodoDecisionRow) (bool, error)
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
