package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistant/repositorystore"
	"github.com/nwverse/persona/server/internal/assistant/startops"
	"github.com/nwverse/persona/server/internal/assistant/task/taskapp"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/devices"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/wireids"
)

type independentTaskHub struct {
	*workspaceStartHub
	taskMu     sync.Mutex
	database   *db.DB
	fail       bool
	delivered  map[string]string
	opSessions map[string]string
	beforeSend func(proto.Session)
}

func (h *independentTaskHub) DeviceCall(ctx context.Context, p assistant.DeviceCall) (json.RawMessage, error) {
	if p.Method == assistantwire.DeviceAssistantPrepare {
		var params struct {
			Dir string `json:"dir"`
		}
		_ = json.Unmarshal(p.Params, &params)
		cwd := "/home/server/.persona/assistant"
		if params.Dir != "" {
			cwd = "/home/server/" + params.Dir
		}
		return json.Marshal(map[string]any{"cwd": cwd})
	}
	if p.Method == assistantwire.DeviceAssistantSend {
		var params map[string]any
		if err := json.Unmarshal(p.Params, &params); err != nil {
			return nil, err
		}
		if params["session_id"] == nil || params["session_id"] == "" {
			h.wsMu.Lock()
			h.backendStarts = append(h.backendStarts, params)
			h.nextSessionSeq++
			sid := fmt.Sprintf("sess-fresh-%d", h.nextSessionSeq)
			if op, _ := params["op_id"].(string); op != "" {
				if h.opSessions == nil {
					h.opSessions = map[string]string{}
				}
				h.opSessions[op] = sid
			}
			h.wsMu.Unlock()
			session := proto.Session{MachineID: p.Device, SessionID: sid, Assistant: true, Status: proto.StatusIdle, UpdatedAt: time.Now().UTC()}
			if space, _ := params["space"].(string); space != "" {
				session.Space = space
			}
			h.resumeFakeHub.mu.Lock()
			h.resumeFakeHub.sessions[p.Device] = append(h.resumeFakeHub.sessions[p.Device], session)
			h.resumeFakeHub.mu.Unlock()
			return json.Marshal(map[string]any{"session_id": sid})
		}
	}
	if p.Method == proto.MethodStartStatus {
		var in proto.StartStatusParams
		_ = json.Unmarshal(p.Params, &in)
		h.wsMu.Lock()
		sid := h.opSessions[string(in.OpID)]
		if sid == "" && h.nextSessionSeq == 1 {
			sid = "sess-fresh-1"
		}
		h.wsMu.Unlock()
		if sid != "" {
			return json.Marshal(proto.StartStatus{State: proto.StartStatusStarted, SessionID: wireids.SessionID(sid)})
		}
	}
	if p.Method == assistantwire.DeviceSessionSendOnce {
		var in struct {
			SessionID string `json:"session_id"`
			Text      string `json:"text"`
			ID        string `json:"client_msg_id"`
		}
		if err := json.Unmarshal(p.Params, &in); err != nil {
			return nil, err
		}
		session := proto.Session{MachineID: p.Device, SessionID: in.SessionID}
		if h.beforeSend != nil {
			h.beforeSend(session)
		}
		h.taskMu.Lock()
		defer h.taskMu.Unlock()
		if h.fail {
			return nil, errors.New("temporary first delivery failure")
		}
		h.delivered[in.ID] = in.Text
		return json.RawMessage(`{"ok":true}`), nil
	}
	return h.workspaceStartHub.DeviceCall(ctx, p)
}
func newIndependentTaskService(t *testing.T, database *db.DB) (*assistant.Service, *independentTaskHub) {
	t.Helper()
	h := &independentTaskHub{workspaceStartHub: newWorkspaceStartHub("/example/home", "/code/app"), database: database, delivered: map[string]string{}}
	s := restartIndependentTaskService(t, h, database)
	requireCleanupHTTP(t, s, http.MethodPut, "/api/v1/assistant", map[string]string{"machine_id": "server", "main": "conv1"})
	return s, h
}
func restartIndependentTaskService(t *testing.T, h *independentTaskHub, database *db.DB) *assistant.Service {
	t.Helper()
	options := assistant.Options{Hub: h, Logf: func(string, ...any) {}}
	if database != nil {
		store := repositorystore.New(database)
		options.Store = func() assistant.Store { return store }
	}
	s := assistant.New(options)
	t.Cleanup(s.Close)
	return s
}

type independentTaskReceipt struct {
	Session proto.Session `json:"session"`
	TaskID  string        `json:"task_id"`
}

func startIndependentTask(t *testing.T, s *assistant.Service, text, op string, status int) independentTaskReceipt {
	t.Helper()
	return startIndependentTaskInSpace(t, s, "", text, op, status)
}

func startIndependentTaskInSpace(t *testing.T, s *assistant.Service, space, text, op string, status int) independentTaskReceipt {
	t.Helper()
	req := map[string]any{"task": true, "prompt": text, "machine_id": "server"}
	if space != "" {
		req["space"] = space
	}
	body, _ := json.Marshal(req)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/assistant/conversations", strings.NewReader(string(body)))
	r.Header.Set(assistant.RoleHeader, "full")
	if op != "" {
		r.Header.Set("X-Persona-Op-Id", op)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	var receipt independentTaskReceipt
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &receipt) != nil || receipt.Session.SessionID == "" || receipt.TaskID == "" {
		t.Fatalf("task start: %d %s", w.Code, w.Body)
	}
	return receipt
}

func TestTaskConversationAPICreatesIndependentTasksWithoutAGroup(t *testing.T) {
	s, h := newIndependentTaskService(t, nil)
	a := startIndependentTask(t, s, "TASK_A_PRIVATE_MARKER", "", http.StatusOK)
	b := startIndependentTask(t, s, "TASK_B_PRIVATE_MARKER", "", http.StatusOK)
	if a.Session.SessionID == b.Session.SessionID || a.TaskID == b.TaskID || len(h.delivered) != 2 {
		t.Fatalf("tasks shared execution: A=%+v B=%+v", a, b)
	}
	for _, receipt := range []independentTaskReceipt{a, b} {
		row := request[struct {
			Todo assistant.Todo `json:"todo"`
		}](t, s, http.MethodGet, "/api/v1/todos/"+receipt.TaskID, "full", nil, http.StatusOK).Todo
		if row.Thread != nil || row.Origin != receipt.Session.SessionID || row.Supervision == nil || len(row.Agents) != 1 || row.Agents[0].SessionID != receipt.Session.SessionID {
			t.Fatalf("task lost isolation or overview supervision: %+v", row)
		}
	}
	got := s.Context(t.Context(), assistant.ContextParams{MachineID: "server", SessionID: b.Session.SessionID, PrepareRecovery: true})
	if !strings.Contains(got.Text, "TASK_B_PRIVATE_MARKER") || strings.Contains(got.Text+got.Recovery, "TASK_A_PRIVATE_MARKER") {
		t.Fatalf("B inherited A: %+v", got)
	}
}

func TestTaskConversationPersistsBindingBeforeDeliveryAndAcrossRestart(t *testing.T) {
	database := openIsolatedManagerDB(t)
	s, h := newIndependentTaskService(t, database)
	checked := false
	h.beforeSend = func(session proto.Session) {
		row, err := database.GetTodo(t.Context(), taskapp.ConversationID(session))
		if err != nil || row == nil {
			t.Fatalf("instruction preceded task persistence: %v", err)
		}
		links, err := database.ListAllTodoAgents(t.Context())
		if err != nil || len(links) != 1 || links[0].TodoID != row.ID || links[0].SessionID != session.SessionID || links[0].Via != taskapp.ConversationVia {
			t.Fatalf("instruction preceded its binding: %+v %v", links, err)
		}
		checked = true
	}
	receipt := startIndependentTask(t, s, "PERSISTED_TASK_REQUEST", "", http.StatusOK)
	if !checked {
		t.Fatal("first delivery was not checked")
	}
	s.Close()
	restored := restartIndependentTaskService(t, h, database)
	got := restored.Context(t.Context(), assistant.ContextParams{MachineID: "server", SessionID: receipt.Session.SessionID, PrepareRecovery: true})
	if !strings.Contains(got.Text, receipt.TaskID) || !strings.Contains(got.Text, "PERSISTED_TASK_REQUEST") {
		t.Fatalf("restart lost task context: %+v", got)
	}
}

func TestTaskConversationUnknownStartReconcilesWithoutAnotherExecution(t *testing.T) {
	database := openIsolatedManagerDB(t)
	s, h := newIndependentTaskService(t, database)
	h.fail = true
	first := startIndependentTask(t, s, "RECOVERED_ORIGINAL_REQUEST", "00000000-0000-4000-8000-000000000017", http.StatusServiceUnavailable)
	s.Close()
	h.fail = false
	restored := restartIndependentTaskService(t, h, database)
	second := startIndependentTask(t, restored, "RECOVERED_ORIGINAL_REQUEST", "00000000-0000-4000-8000-000000000017", http.StatusOK)
	if first.Session.SessionID != second.Session.SessionID || first.TaskID != second.TaskID || len(h.backendStarts) != 1 || len(h.delivered) != 1 {
		t.Fatalf("recovery created another execution: first=%+v second=%+v starts=%d deliveries=%v", first, second, len(h.backendStarts), h.delivered)
	}
}

func TestTaskConversationAPIRejectsReadOnlyAndMain(t *testing.T) {
	s, h := newIndependentTaskService(t, nil)
	request[struct{}](t, s, http.MethodPost, "/api/v1/assistant/conversations", "readonly", map[string]any{"task": true, "prompt": "work"}, http.StatusForbidden)
	request[struct{}](t, s, http.MethodPost, "/api/v1/assistant/conversations", "full", map[string]any{"task": true, "prompt": "work", "main": true}, http.StatusConflict)
	if len(h.backendStarts) != 0 || len(h.delivered) != 0 {
		t.Fatal("refused input started work")
	}
}

func TestTaskConversationToolUsesTheSameTaskEntry(t *testing.T) {
	s, h := newIndependentTaskService(t, nil)
	out, err := runToolJSON(t, s, "conv1", "conversation_new", map[string]any{"task": true, "text": "Write a travel checklist", "machine_id": "server"})
	if err != nil || !strings.Contains(out, "Task: todo_") || len(h.delivered) != 1 {
		t.Fatalf("tool lost task mode: %s %v", out, err)
	}
}

func TestTaskConversationRelinkPreservesIsolationInMemoryAndPostgres(t *testing.T) {
	for _, persisted := range []bool{false, true} {
		t.Run(fmt.Sprint(persisted), func(t *testing.T) {
			var database *db.DB
			if persisted {
				database = openIsolatedManagerDB(t)
			}
			s, h := newIndependentTaskService(t, database)
			a := startIndependentTask(t, s, "TASK_A_REQUEST", "", http.StatusOK)
			b := startIndependentTask(t, s, "TASK_B_REQUEST", "", http.StatusOK)
			link := assistant.TodoLinkParams{TodoID: b.TaskID, MachineID: b.Session.MachineID, SessionID: b.Session.SessionID}
			if _, err := s.TodoLink(t.Context(), link); err != nil {
				t.Fatal(err)
			}
			assertIsolated := func(s *assistant.Service) {
				got := s.Context(t.Context(), assistant.ContextParams{MachineID: b.Session.MachineID, SessionID: b.Session.SessionID, PrepareRecovery: true})
				if !strings.Contains(got.Text, `kind="task"`) || !strings.Contains(got.Text, "TASK_B_REQUEST") || strings.Contains(got.Text+got.Recovery, "TASK_A_REQUEST") {
					t.Fatalf("membership update lost isolation: %+v", got)
				}
			}
			assertIsolated(s)
			link.TodoID = a.TaskID
			if _, err := s.TodoLink(t.Context(), link); err == nil {
				t.Fatal("isolated execution reassigned to a different task")
			}
			assertIsolated(s)
			if database != nil {
				// Reproduce a pre-fix membership writer, then reconstruct solely from durable rows.
				if _, err := database.LinkTodoAgentWithSource(t.Context(), b.TaskID, b.Session.MachineID, b.Session.SessionID, "", "", "", "", "manual", "", time.Now()); err != nil {
					t.Fatal(err)
				}
				s.Close()
				s = restartIndependentTaskService(t, h, database)
				assertIsolated(s)
				link.TodoID = b.TaskID
				if _, err := s.TodoLink(t.Context(), link); err != nil {
					t.Fatal(err)
				}
				if err := database.ReleaseTodoAgent(t.Context(), b.TaskID, b.Session.MachineID, b.Session.SessionID, time.Now()); err != nil {
					t.Fatal(err)
				}
				s.Close()
				s = restartIndependentTaskService(t, h, database)
				assertIsolated(s)
				link.TodoID = b.TaskID
				if _, err := s.TodoLink(t.Context(), link); err != nil {
					t.Fatal(err)
				}
				s.Close()
				s = restartIndependentTaskService(t, h, database)
				assertIsolated(s)
				if err := database.UnlinkTodoAgent(t.Context(), b.TaskID, b.Session.MachineID, b.Session.SessionID); err != nil {
					t.Fatal(err)
				}
				s.Close()
				assertIsolated(restartIndependentTaskService(t, h, database))
			}
		})
	}
}

type startOpMemStore = startops.MemStore

type taskConversationTrackStore struct {
	*platformtest.MemStore
	*startOpMemStore
	mu     sync.Mutex
	tracks []db.Track
	feed   []db.FeedRow
}

func (s *taskConversationTrackStore) Tracks(context.Context) ([]db.Track, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]db.Track(nil), s.tracks...), nil
}

func (s *taskConversationTrackStore) AppendFeed(_ context.Context, row db.FeedRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.feed = append(s.feed, row)
	return nil
}

func (s *taskConversationTrackStore) OpenTaskPlans(context.Context) ([]db.TaskPlanRow, error) {
	return nil, nil
}

func (s *taskConversationTrackStore) Feed(_ context.Context, conv string, _ time.Time, _ int) ([]db.FeedRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []db.FeedRow
	for _, row := range s.feed {
		if row.Conversation == conv {
			out = append(out, row)
		}
	}
	return out, nil
}

type taskConversationSpaceDevices struct{ *devices.Devices }

func (taskConversationSpaceDevices) NodeAnnounced(_, capability string) bool {
	return capability == nodeproto.TrackSpaces
}

func TestTaskConversationSpacePrivacyOnlyStaysOutOfMain(t *testing.T) {
	st := &taskConversationTrackStore{
		MemStore:        &platformtest.MemStore{},
		startOpMemStore: startops.NewMemStore(nil, 0),
		tracks: []db.Track{
			{Slug: "private-only", Title: "Private Only", Kind: "orchestration", Template: "space", ConfigOverride: json.RawMessage(`{"space_privacy":true}`)},
			{Slug: "private-none", Title: "Private None", Kind: "orchestration", Template: "space", ConfigOverride: json.RawMessage(`{"space_privacy":true,"context":"none"}`)},
			{Slug: "public-space", Title: "Public Space", Kind: "orchestration", Template: "space"},
		},
	}
	h := &independentTaskHub{workspaceStartHub: newWorkspaceStartHub("/example/home", "/code/app"), delivered: map[string]string{}}
	s := assistant.New(assistant.Options{Hub: h, Devices: taskConversationSpaceDevices{devices.New(devices.Options{})}, Store: func() assistant.Store { return st }, Logf: func(string, ...any) {}})
	t.Cleanup(s.Close)
	requireCleanupHTTP(t, s, http.MethodPut, "/api/v1/assistant", map[string]string{"machine_id": "server", "main": "conv1"})

	mainFeed := func() []assistant.FeedItem {
		t.Helper()
		var out struct {
			Items []assistant.FeedItem `json:"items"`
		}
		if err := json.Unmarshal(requireCleanupHTTP(t, s, http.MethodGet, "/api/v1/assistant/conversations/conv1/feed", nil), &out); err != nil {
			t.Fatalf("decode main feed: %v", err)
		}
		return out.Items
	}
	hasFeedTask := func(items []assistant.FeedItem, taskID string) bool {
		for _, item := range items {
			if item.Kind == "task" && item.Ref == taskID {
				return true
			}
		}
		return false
	}

	// Space with only space_privacy: true (no sensitive categories or tighter usage rules) must stay out of main.
	priv := startIndependentTaskInSpace(t, s, "private-only", "PRIVATE_ONLY_SPACE_TASK_TITLE", "", http.StatusOK)
	privTodo := request[struct {
		Todo assistant.Todo `json:"todo"`
	}](t, s, http.MethodGet, "/api/v1/todos/"+priv.TaskID, "full", nil, http.StatusOK).Todo
	if privTodo.Origin != priv.Session.SessionID || privTodo.Supervision != nil {
		t.Fatalf("space_privacy task lost origin or gained main supervision: %+v", privTodo)
	}
	if items := mainFeed(); hasFeedTask(items, priv.TaskID) {
		t.Fatalf("space_privacy task wrote overview feed to main: %+v", items)
	}

	// Retry reconciliation after transient first-delivery failure also keeps private-only work out of main.
	h.fail = true
	retryOp := "00000000-0000-4000-8000-000000000042"
	first := startIndependentTaskInSpace(t, s, "private-only", "PRIVATE_RETRY_TASK_TITLE", retryOp, http.StatusServiceUnavailable)
	h.fail = false
	second := startIndependentTaskInSpace(t, s, "private-only", "PRIVATE_RETRY_TASK_TITLE", retryOp, http.StatusOK)
	if first.TaskID != second.TaskID || first.Session.SessionID != second.Session.SessionID {
		t.Fatalf("retry created another task: first=%+v second=%+v", first, second)
	}
	retryTodo := request[struct {
		Todo assistant.Todo `json:"todo"`
	}](t, s, http.MethodGet, "/api/v1/todos/"+second.TaskID, "full", nil, http.StatusOK).Todo
	if retryTodo.Supervision != nil || hasFeedTask(mainFeed(), second.TaskID) {
		t.Fatalf("reconciled space_privacy task leaked to main: todo=%+v feed=%+v", retryTodo, mainFeed())
	}

	// Space with space_privacy: true and context: none receives no main supervision, no overview feed, and no automatic context.
	none := startIndependentTaskInSpace(t, s, "private-none", "PRIVATE_NONE_TASK_TITLE", "", http.StatusOK)
	noneTodo := request[struct {
		Todo assistant.Todo `json:"todo"`
	}](t, s, http.MethodGet, "/api/v1/todos/"+none.TaskID, "full", nil, http.StatusOK).Todo
	if noneTodo.Supervision != nil || hasFeedTask(mainFeed(), none.TaskID) {
		t.Fatalf("private context:none task leaked to main: todo=%+v", noneTodo)
	}
	if ctxRes := s.Context(t.Context(), assistant.ContextParams{MachineID: "server", SessionID: none.Session.SessionID, PrepareRecovery: true}); ctxRes.Text != "" || ctxRes.Recovery != "" {
		t.Fatalf("context:none leaked automatic context: %+v", ctxRes)
	}

	// Ordinary public space retains main supervision and overview feed.
	pub := startIndependentTaskInSpace(t, s, "public-space", "PUBLIC_SPACE_TASK_TITLE", "", http.StatusOK)
	pubTodo := request[struct {
		Todo assistant.Todo `json:"todo"`
	}](t, s, http.MethodGet, "/api/v1/todos/"+pub.TaskID, "full", nil, http.StatusOK).Todo
	if pubTodo.Origin != pub.Session.SessionID || pubTodo.Supervision == nil || pubTodo.Supervision.Supervisor != "conv1" {
		t.Fatalf("public space task lost main supervision: %+v", pubTodo)
	}
	if items := mainFeed(); !hasFeedTask(items, pub.TaskID) {
		t.Fatalf("public space task missing main overview feed: %+v", items)
	}
}
