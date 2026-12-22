package ext

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

func TestTaskMutationMethodsUseStrictRoutesAndBodies(t *testing.T) {
	notes := "updated"
	done := true
	project := "core"
	updatedAt := time.Date(2026, 12, 22, 8, 30, 0, 0, time.UTC)
	tests := []struct {
		name     string
		method   string
		path     string
		wantBody string
		call     func(context.Context, *HubHTTPClient) error
	}{
		{
			name: "get", method: http.MethodGet, path: "/api/v1/tasks/task_1",
			call: func(ctx context.Context, c *HubHTTPClient) error {
				_, err := c.GetTask(ctx, "task_1")
				return err
			},
		},
		{
			name: "create", method: http.MethodPost, path: "/api/v1/tasks",
			wantBody: `{"title":"Ship it","notes":"details","project":"core","kind":"coding"}`,
			call: func(ctx context.Context, c *HubHTTPClient) error {
				_, err := c.CreateTask(ctx, CreateTaskRequest{
					Title: "Ship it", Notes: "details", Project: &project, Kind: "coding",
				})
				return err
			},
		},
		{
			name: "update", method: http.MethodPatch, path: "/api/v1/tasks/task_1",
			wantBody: `{"notes":"updated","done":true}`,
			call: func(ctx context.Context, c *HubHTTPClient) error {
				_, err := c.UpdateTask(ctx, "task_1", UpdateTaskRequest{Notes: &notes, Done: &done})
				return err
			},
		},
		{
			name: "clear responsible", method: http.MethodPatch, path: "/api/v1/tasks/task_1",
			wantBody: `{"responsible":null}`,
			call: func(ctx context.Context, c *HubHTTPClient) error {
				_, err := c.UpdateTask(ctx, "task_1", UpdateTaskRequest{ClearResponsible: true})
				return err
			},
		},
		{
			name: "outcome", method: http.MethodPost, path: "/api/v1/tasks/task_1/decisions",
			wantBody: `{"question":"Result","choice":"Merged","reason":"checks passed","source":"outcome","ref":"run-7"}`,
			call: func(ctx context.Context, c *HubHTTPClient) error {
				_, err := c.RecordTaskOutcome(ctx, "task_1", TaskOutcomeRequest{
					Question: "Result", Choice: "Merged", Reason: "checks passed", Ref: "run-7",
				})
				return err
			},
		},
		{
			name: "set external run", method: http.MethodPut, path: "/api/v1/tasks/task_1/external-run",
			wantBody: `{"source":"workflow","run_id":"run-7","status":"running","summary":"building","updated_at":"2026-12-22T08:30:00Z"}`,
			call: func(ctx context.Context, c *HubHTTPClient) error {
				_, err := c.SetTaskExternalRun(ctx, "task_1", wire.TodoEventExternalRun{
					Source: "workflow", RunID: "run-7", Status: wire.TodoEventExternalRunStatusRunning,
					Summary: "building", UpdatedAt: updatedAt,
				})
				return err
			},
		},
		{
			name: "clear external run", method: http.MethodDelete, path: "/api/v1/tasks/task_1/external-run",
			call: func(ctx context.Context, c *HubHTTPClient) error {
				_, err := c.ClearTaskExternalRun(ctx, "task_1")
				return err
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.method || r.URL.Path != tc.path {
					t.Errorf("request = %s %s, want %s %s", r.Method, r.URL.Path, tc.method, tc.path)
				}
				assertJSONRequestBody(t, r, tc.wantBody)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{
					"task":{"id":"task_1","title":"Ship it","notes":"details","done_reason":"merged"},
					"decision":{"id":"dec_1","todo_id":"task_1","choice":"Merged","source":"outcome"},
					"inserted":true,"changed":true
				}`)
			}))
			defer srv.Close()
			c, err := NewHubHTTPClient(srv.URL, "pext_fixture")
			if err != nil {
				t.Fatal(err)
			}
			if err := tc.call(context.Background(), c); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGetTaskDecodesDetailAndOutcomeResult(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/tasks/task_1":
			_, _ = io.WriteString(w, `{"task":{
				"id":"task_1","title":"Ship it","notes":"details","done_by":"machine/session",
				"done_reason":"merged","cancelled_reason":"","project":"core",
				"external_run":{"source":"workflow","run_id":"run-7","status":"done","updated_at":"2026-12-22T08:30:00Z"}
			}}`)
		case "/api/v1/tasks/task_1/decisions":
			_, _ = io.WriteString(w, `{"decision":{"id":"dec_1","todo_id":"task_1","source":"outcome"},"inserted":false}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c, _ := NewHubHTTPClient(srv.URL, "pext_fixture")
	task, err := c.GetTask(context.Background(), "task_1")
	if err != nil {
		t.Fatal(err)
	}
	if task.Notes != "details" || task.DoneBy != "machine/session" || task.DoneReason != "merged" || task.Project != "core" {
		t.Fatalf("task detail = %+v", task)
	}
	if task.ExternalRun == nil || task.ExternalRun.RunID != "run-7" || task.ExternalRun.Status != wire.TodoEventExternalRunStatusDone {
		t.Fatalf("external run = %+v", task.ExternalRun)
	}
	outcome, err := c.RecordTaskOutcome(context.Background(), "task_1", TaskOutcomeRequest{Question: "Result", Choice: "Merged"})
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Decision.ID != "dec_1" || outcome.Decision.Source != "outcome" || outcome.Inserted {
		t.Fatalf("outcome = %+v", outcome)
	}
}

func TestUpdateTaskRejectsConflictingResponsibleFields(t *testing.T) {
	c, _ := NewHubHTTPClient("http://127.0.0.1:1", "pext_fixture")
	_, err := c.UpdateTask(context.Background(), "task_1", UpdateTaskRequest{
		Responsible:      &wire.TodoEventResponsible{Kind: "person", Name: "Owner"},
		ClearResponsible: true,
	})
	if err == nil {
		t.Fatal("expected set-and-clear responsible to fail before sending")
	}
}

func TestPersonalItemMutationMethodsUseStrictRoutesAndBodies(t *testing.T) {
	title := "Buy oat milk"
	done := true
	priority := "high"
	tests := []struct {
		name     string
		method   string
		path     string
		wantBody string
		call     func(context.Context, *HubHTTPClient) error
	}{
		{
			name: "get", method: http.MethodGet, path: "/api/v1/modules/personal-todos/items/pt_1",
			call: func(ctx context.Context, c *HubHTTPClient) error {
				_, err := c.GetPersonalTodoItem(ctx, "pt_1")
				return err
			},
		},
		{
			name: "create", method: http.MethodPost, path: "/api/v1/modules/personal-todos/items",
			wantBody: `{"title":"Buy milk","due_date":"2026-12-23","priority":"high","checklist":[{"title":"oat","done":false}]}`,
			call: func(ctx context.Context, c *HubHTTPClient) error {
				_, err := c.CreatePersonalTodoItem(ctx, CreatePersonalTodoItemRequest{
					Title: "Buy milk", DueDate: "2026-12-23", Priority: &priority,
					Checklist: []PersonalTodoStep{{Title: "oat"}},
				})
				return err
			},
		},
		{
			name: "update", method: http.MethodPatch, path: "/api/v1/modules/personal-todos/items/pt_1",
			wantBody: `{"title":"Buy oat milk","done":true}`,
			call: func(ctx context.Context, c *HubHTTPClient) error {
				_, err := c.UpdatePersonalTodoItem(ctx, "pt_1", UpdatePersonalTodoItemRequest{Title: &title, Done: &done})
				return err
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.method || r.URL.Path != tc.path {
					t.Errorf("request = %s %s, want %s %s", r.Method, r.URL.Path, tc.method, tc.path)
				}
				assertJSONRequestBody(t, r, tc.wantBody)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"item":{"id":"pt_1","title":"Buy oat milk","due_date":"2026-12-23"}}`)
			}))
			defer srv.Close()
			c, _ := NewHubHTTPClient(srv.URL, "pext_fixture")
			if err := tc.call(context.Background(), c); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGetPersonalTodoItemDecodesCalendarFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"item":{
			"id":"pt_1","title":"Buy milk","due_date":"2026-12-23","section":"errands",
			"restored_at":"2026-12-22T08:30:00Z","checklist":[{"title":"oat","done":true}]
		}}`)
	}))
	defer srv.Close()
	c, _ := NewHubHTTPClient(srv.URL, "pext_fixture")
	item, err := c.GetPersonalTodoItem(context.Background(), "pt_1")
	if err != nil {
		t.Fatal(err)
	}
	if item.DueDate != "2026-12-23" || item.Section != "errands" || item.RestoredAt == nil || !item.RestoredAt.Equal(time.Date(2026, 12, 22, 8, 30, 0, 0, time.UTC)) {
		t.Fatalf("item = %+v", item)
	}
}

func assertJSONRequestBody(t *testing.T, r *http.Request, want string) {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	if want == "" {
		if len(raw) != 0 {
			t.Fatalf("request body = %s, want empty", raw)
		}
		return
	}
	var gotValue, wantValue any
	if err := json.Unmarshal(raw, &gotValue); err != nil {
		t.Fatalf("request body %s: %v", raw, err)
	}
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Fatalf("request body = %s, want JSON %s", raw, want)
	}
}
