package integration_test

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/managerhost"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
	"github.com/nwverse/persona/server/internal/devices"
	"github.com/nwverse/persona/server/internal/modapi"
)

func TestTodoDirectionInheritanceFromSupervisionChainPostgres(t *testing.T) {
	dsn := os.Getenv(dbtest.Env)
	if dsn == "" {
		t.Skip(dbtest.Env + " is required for the Postgres direction inheritance integration test")
	}
	ctx := t.Context()
	st, err := db.Open(ctx, dsn, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.TruncateForTest(ctx); err != nil {
		t.Fatal(err)
	}

	const dirLead = "lead-dir-1"
	now := time.Now().UTC().Truncate(time.Second)
	if err := st.PutSetting(ctx, "assistant", map[string]any{
		"main":    "main-chat",
		"leaders": []string{dirLead},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSetting(ctx, "assistant.directions", map[string]any{
		dirLead: map[string]any{"name": "Platform Direction"},
	}); err != nil {
		t.Fatal(err)
	}

	hub := conversationHub{assistant.NewBusHub(assistant.BusOptions{})}
	_, fleet := managerhost.New(devices.Options{Store: st}, func(err error) { t.Errorf("host: %v", err) })
	// Configure the DB todo state machine before seeding supervision rows; svc reloads lazily on first HTTP call.
	svc := assistant.New(assistant.Options{
		Hub:     hub,
		Devices: fleet,
		Store:   func() assistant.Store { return st },
		Modules: []modapi.Module{},
	})

	// Seed a legacy parent todo supervised by the direction leader without stored direction_id.
	if err := st.CreateTodo(ctx, db.TodoRow{
		ID: "todo_parent_sup", Title: "Supervised parent", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutTodoSupervision(ctx, db.TodoSupervisionRow{
		TodoID: "todo_parent_sup", Supervisor: dirLead, State: "active", UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	// Seed a task-leader todo supervised by dirLead, linked to box/leader-sess-1 with source "leader",
	// and a worker todo supervised by box/leader-sess-1 without stored direction_id.
	if err := st.CreateTodo(ctx, db.TodoRow{
		ID: "todo_task_leader", Title: "Task leader", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutTodoSupervision(ctx, db.TodoSupervisionRow{
		TodoID: "todo_task_leader", Supervisor: dirLead, State: "active", UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LinkTodoAgentWithSource(ctx, "todo_task_leader", "box", "leader-sess-1", "Leader", "/repo/app", "claude", "", "leader", "", now); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateTodo(ctx, db.TodoRow{
		ID: "todo_worker_parent", Title: "Worker parent", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutTodoSupervision(ctx, db.TodoSupervisionRow{
		TodoID: "todo_worker_parent", Supervisor: "box/leader-sess-1", State: "active", UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	// CreateTodo intentionally writes direction_stored=true. Restore legacy rows
	// explicitly before the service's first snapshot, using the test's isolated database.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `UPDATE todos SET direction_stored = false WHERE id IN ('todo_parent_sup', 'todo_task_leader', 'todo_worker_parent')`); err != nil {
		t.Fatal(err)
	}

	postTodo := func(body string) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/todos", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
			t.Fatalf("POST /api/v1/todos (%s): status=%d body=%s", body, rec.Code, rec.Body.String())
		}
		var resp struct {
			ID   string `json:"id"`
			Todo struct {
				ID string `json:"id"`
			} `json:"todo"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v body=%s", err, rec.Body.String())
		}
		if resp.ID != "" {
			return resp.ID
		}
		return resp.Todo.ID
	}
	createToolTodo := func(caller, argsJSON, title string) *db.TodoRow {
		t.Helper()
		res := svc.Tool(ctx, assistant.ToolCall{
			MachineID: "server",
			SessionID: caller,
			Name:      "todo_create",
			Arguments: json.RawMessage(argsJSON),
		})
		if res.IsError {
			t.Fatalf("todo_create(%s): error %+v", argsJSON, res.Content)
		}
		rows, err := st.ListTodos(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for i := range rows {
			if rows[i].Title == title {
				return &rows[i]
			}
		}
		t.Fatalf("created todo %q not found in store", title)
		return nil
	}

	// Child under a directly supervised parent inherits the supervisor's direction.
	childRow := createToolTodo("main-chat", `{"title":"Child of supervised parent","part_of":"todo_parent_sup"}`, "Child of supervised parent")
	if !childRow.DirectionStored || childRow.DirectionID != dirLead {
		t.Fatalf("child direction = (%q, stored=%v), want (%q, true)", childRow.DirectionID, childRow.DirectionStored, dirLead)
	}

	// Child under a task-leader-supervised worker parent inherits the unique direction above the task leader.
	nestedRow := createToolTodo("main-chat", `{"title":"Child of task-leader worker","part_of":"todo_worker_parent"}`, "Child of task-leader worker")
	if !nestedRow.DirectionStored || nestedRow.DirectionID != dirLead {
		t.Fatalf("nested child direction = (%q, stored=%v), want (%q, true)", nestedRow.DirectionID, nestedRow.DirectionStored, dirLead)
	}

	// PATCH explicitly clears the same supervised parent after legacy inheritance.
	req := httptest.NewRequestWithContext(ctx, http.MethodPatch, "/api/v1/todos/todo_parent_sup", strings.NewReader(`{"direction_id":""}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear direction: %d %s", rec.Code, rec.Body.String())
	}
	cleared, err := st.GetTodo(ctx, "todo_parent_sup")
	if err != nil || !cleared.DirectionStored || cleared.DirectionID != "" {
		t.Fatalf("clear was not stored: %+v %v", cleared, err)
	}
	child := createToolTodo("main-chat", `{"title":"Child of cleared parent","part_of":"todo_parent_sup"}`, "Child of cleared parent")
	if !child.DirectionStored || child.DirectionID != "" {
		t.Fatalf("cleared parent leaked direction: %+v", child)
	}

	// A task-leader caller supplies Origin without a parent.
	_, err = svc.CommitInboxTask(ctx, db.TodoRow{ID: "todo_origin_child", Title: "Child from task leader", Origin: "box/leader-sess-1", CreatedAt: now, UpdatedAt: now}, func(ctx context.Context, row db.TodoRow) error { return st.CreateTodo(ctx, row) })
	if err != nil {
		t.Fatal(err)
	}
	originChild, err := st.GetTodo(ctx, "todo_origin_child")
	if err != nil {
		t.Fatal(err)
	}
	if !originChild.DirectionStored || originChild.DirectionID != dirLead {
		t.Fatalf("origin fallback: %+v", originChild)
	}

	// Explicit manual creation without a direction or parent remains unassigned.
	manualID := postTodo(`{"title":"Manual standalone item"}`)
	manualRow, err := st.GetTodo(ctx, manualID)
	if err != nil {
		t.Fatal(err)
	}
	if !manualRow.DirectionStored || manualRow.DirectionID != "" {
		t.Fatalf("manual todo direction = (%q, stored=%v), want (\"\", true)", manualRow.DirectionID, manualRow.DirectionStored)
	}
	// Relinking uses exactly the same launch timestamp for the released memory
	// interval and the persisted interval, including a start in the preceding minute.
	firstAt := time.Now().UTC().Truncate(time.Microsecond).Add(-70 * time.Second)
	secondAt := firstAt.Add(60 * time.Second)
	if err := svc.LinkTodoAgent(managerhost.WithAgentStartTime(ctx, firstAt), manualID, "box", "moving-session", "Worker", "/repo", "claude"); err != nil {
		t.Fatal(err)
	}
	if err := svc.LinkTodoAgent(managerhost.WithAgentStartTime(ctx, secondAt), childRow.ID, "box", "moving-session", "Worker", "/repo", "claude"); err != nil {
		t.Fatal(err)
	}
	agents, err := st.ListAllTodoAgents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var storedRelease *time.Time
	for _, agent := range agents {
		if agent.TodoID == manualID && agent.SessionID == "moving-session" {
			storedRelease = agent.ReleasedAt
		}
		if agent.TodoID == childRow.ID && agent.SessionID == "moving-session" && !agent.LinkedAt.Equal(secondAt) {
			t.Fatalf("stored linked_at: %v", agent.LinkedAt)
		}
	}
	if storedRelease == nil || !storedRelease.Equal(secondAt) {
		t.Fatalf("stored released_at: %v", storedRelease)
	}
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/todos", nil))
	var listed struct {
		Todos []assistant.Todo `json:"todos"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &listed) != nil {
		t.Fatalf("list linked todos: %d %s", rec.Code, rec.Body.String())
	}
	var memoryRelease *time.Time
	for _, todo := range listed.Todos {
		if todo.ID != manualID {
			continue
		}
		for _, agent := range todo.Agents {
			if agent.SessionID == "moving-session" {
				memoryRelease = agent.ReleasedAt
			}
		}
	}
	if memoryRelease == nil || !memoryRelease.Equal(*storedRelease) {
		t.Fatalf("memory/Postgres released_at diverged: %v vs %v", memoryRelease, storedRelease)
	}

}
