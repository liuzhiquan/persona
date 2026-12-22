package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/repositorystore"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/proto"
)

// plannedRunHub lists the conversation the plans here belong to.
type plannedRunHub struct{ inboxHub }

func (plannedRunHub) DeviceCall(_ context.Context, call assistant.DeviceCall) (json.RawMessage, error) {
	if call.Method != assistantwire.DeviceSessionsList {
		return json.RawMessage(`{}`), nil
	}
	return json.Marshal(map[string]any{"sessions": []proto.Session{{SessionID: "conv1", Title: "Chat", Assistant: true, State: proto.StateIdle}}})
}

// plansUnreadable is a store whose plans cannot be read just now.
type plansUnreadable struct{ *repositorystore.Store }

func (plansUnreadable) TaskPlan(context.Context, string) (*db.TaskPlanRow, error) {
	return nil, errors.New("synthetic: plans cannot be read")
}

// A task's page says who its plan names until an Agent works on the task. The launch is the one the manager resolved; an
// extension's token is not told.
func TestTaskDetailNamesWhoItsPlanStarts(t *testing.T) {
	database, store := openTerminalTestDB(t)
	ctx := t.Context()
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	must("settings", store.PutSetting(ctx, "assistant", map[string]any{"tasks_kernel": true, "machine_id": "server"}))
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	done := at.Add(time.Minute)
	resolved := map[string]any{"machine_id": "example-computer", "runtime": "claude", "model": "example-model"}
	add := func(id, planState string, launch map[string]any, row db.TodoRow) {
		t.Helper()
		row.ID, row.Title, row.Origin, row.PlanID, row.ItemType, row.CreatedAt, row.UpdatedAt = id, "Prepare "+id, "conv1", "plan_"+id, db.ItemTypeTask, at, at
		must("create "+id, database.CreateTodo(ctx, row))
		task := map[string]any{"title": row.Title, "prompt": "Synthetic", "machine": "example-computer", "cwd": "/work", "launcher": "work", "todo_id": id}
		if launch != nil {
			task["resolved"] = launch
		}
		tasks, err := json.Marshal([]any{task})
		must("tasks of "+id, err)
		must("plan of "+id, database.CreateTaskPlan(ctx, db.TaskPlanRow{ID: row.PlanID, Conversation: "conv1", Tasks: tasks, State: planState, CreatedAt: at, UpdatedAt: at}))
	}
	add("not_started", "started", resolved, db.TodoRow{})
	add("start_failed", "started", resolved, db.TodoRow{StartError: "worker did not start", DoneAt: &done})
	add("never_ran", "started", resolved, db.TodoRow{})
	add("worked_on", "started", resolved, db.TodoRow{})
	add("finished", "started", resolved, db.TodoRow{DoneAt: &done})
	add("plan_open", "open", resolved, db.TodoRow{})           // waits for the owner's Start
	add("plan_dismissed", "dismissed", resolved, db.TodoRow{}) // the owner chose not to start it
	add("not_resolved", "started", nil, db.TodoRow{})
	link := func(id, session, startError string) {
		t.Helper()
		_, err := database.LinkTodoAgent(ctx, id, "example-computer", session, "Run", "/work", "claude", startError, at)
		must("link "+id, err)
	}
	link("worked_on", "s1", "")
	link("never_ran", "s2", "worker did not start")

	serve := func(st assistant.Store) *assistant.Service {
		return assistant.New(assistant.Options{ID: "assistant", Hub: plannedRunHub{}, Store: func() assistant.Store { return st }, Modules: []modapi.Module{}})
	}
	read := func(svc *assistant.Service, role, id string) *assistantwire.TaskPlannedRun {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+id, nil)
		r.Header.Set(assistant.RoleHeader, role)
		w := httptest.NewRecorder()
		svc.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s reads %s: %d %s", role, id, w.Code, w.Body)
		}
		var out struct {
			Task struct {
				PlannedRun *assistantwire.TaskPlannedRun `json:"planned_run"`
			} `json:"task"`
		}
		must("decode "+id, json.Unmarshal(w.Body.Bytes(), &out))
		return out.Task.PlannedRun
	}
	svc := serve(store)
	planned := func(role, id string) *assistantwire.TaskPlannedRun { t.Helper(); return read(svc, role, id) }
	want := assistantwire.TaskPlannedRun{MachineID: "example-computer", Runtime: "claude", Model: "example-model"}
	for _, id := range []string{"not_started", "start_failed", "never_ran"} {
		if got := planned("full", id); got == nil || *got != want {
			t.Errorf("%s: planned run = %+v, want %+v", id, got, want)
		}
	}
	for _, id := range []string{"worked_on", "finished", "plan_open", "plan_dismissed", "not_resolved"} {
		if got := planned("full", id); got != nil {
			t.Errorf("%s: planned run = %+v, want none", id, got)
		}
	}
	if got := planned("extension", "not_started"); got != nil {
		t.Errorf("an extension reads the planned run: %+v", got)
	}
	// the page still opens when the plan cannot be read; it only does not say who
	if got := read(serve(plansUnreadable{store}), "full", "not_started"); got != nil {
		t.Errorf("planned run without its plan = %+v, want none", got)
	}
}
