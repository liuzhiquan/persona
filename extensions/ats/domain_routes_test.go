package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAgentRoutesFallbackOnlyForPreHandlerAbsence(t *testing.T) {
	const (
		taskPath   = "/api/v1/tasks/todo_1/agents/machine_1/session_1"
		legacyPath = "/api/v1/todos/todo_1/agents/machine_1/session_1"
	)
	for _, tc := range []struct {
		name      string
		method    string
		status    int
		body      string
		transport error
		wantPaths []string
		wantErr   bool
		detachNil bool
	}{
		{name: "attach success", method: http.MethodPut, status: 204, wantPaths: []string{taskPath}},
		{name: "attach route absent", method: http.MethodPut, status: 404, body: "404 page not found\n", wantPaths: []string{taskPath, legacyPath}},
		{name: "attach business 404", method: http.MethodPut, status: 404, body: `{"code":"task_not_found","error":"gone"}`, wantPaths: []string{taskPath}, wantErr: true},
		{name: "attach forbidden", method: http.MethodPut, status: 403, body: `{"code":"forbidden","error":"no"}`, wantPaths: []string{taskPath}, wantErr: true},
		{name: "attach transport", method: http.MethodPut, transport: context.DeadlineExceeded, wantPaths: []string{taskPath}, wantErr: true},
		{name: "detach route absent", method: http.MethodDelete, status: 404, body: "404 page not found\n", wantPaths: []string{taskPath, legacyPath}},
		{name: "detach business 404 is idempotent", method: http.MethodDelete, status: 404, body: `{"code":"task_not_found","error":"gone"}`, wantPaths: []string{taskPath}, detachNil: true},
		{name: "detach forbidden", method: http.MethodDelete, status: 403, body: `{"code":"forbidden","error":"no"}`, wantPaths: []string{taskPath}, wantErr: true},
		{name: "detach transport", method: http.MethodDelete, transport: context.DeadlineExceeded, wantPaths: []string{taskPath}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			client := newHubClient("http://hub.example", "test-token")
			client.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				paths = append(paths, r.URL.Path)
				if r.Method != tc.method {
					t.Errorf("method = %s, want %s", r.Method, tc.method)
				}
				if tc.transport != nil {
					return nil, tc.transport
				}
				status := tc.status
				body := tc.body
				if r.URL.Path == legacyPath && strings.HasPrefix(r.URL.Path, "/api/v1/todos/") {
					status, body = 204, ""
				}
				return &http.Response{
					StatusCode: status,
					Body:       io.NopCloser(strings.NewReader(body)),
					Header:     make(http.Header),
				}, nil
			})
			var err error
			if tc.method == http.MethodPut {
				err = client.AttachTodo(context.Background(), "todo_1", "machine_1", "session_1")
			} else {
				err = client.DetachTodo(context.Background(), "todo_1", "machine_1", "session_1")
			}
			if tc.detachNil {
				if err != nil {
					t.Fatalf("DetachTodo must preserve 404 idempotence: %v", err)
				}
			} else if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr=%v", err, tc.wantErr)
			}
			if len(paths) != len(tc.wantPaths) {
				t.Fatalf("paths = %v, want %v", paths, tc.wantPaths)
			}
			for i := range paths {
				if paths[i] != tc.wantPaths[i] {
					t.Fatalf("paths = %v, want %v", paths, tc.wantPaths)
				}
			}
		})
	}
}

func TestDecisionWriteFallbackAndNoWriteReplay(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		body      string
		transport error
		wantPaths []string
		wantErr   bool
		wantSkip  string
		wantRef   bool
	}{
		{
			name: "strict route absence retries same payload once", status: 404, body: "404 page not found\n",
			wantPaths: []string{"/api/v1/tasks/todo_1/decisions", "/api/v1/todos/todo_1/decisions"}, wantRef: true,
		},
		{
			name: "business 404 never replays", status: 404, body: `{"code":"task_not_found","error":"gone"}`,
			wantPaths: []string{"/api/v1/tasks/todo_1/decisions"}, wantSkip: "http_404",
		},
		{
			name: "forbidden never replays", status: 403, body: `{"code":"forbidden","error":"no"}`,
			wantPaths: []string{"/api/v1/tasks/todo_1/decisions"}, wantSkip: "http_403",
		},
		{
			name: "server error never replays", status: 500, body: `{"error":"database unavailable"}`,
			wantPaths: []string{"/api/v1/tasks/todo_1/decisions"}, wantErr: true,
		},
		{
			name: "transport failure never replays", transport: context.DeadlineExceeded,
			wantPaths: []string{"/api/v1/tasks/todo_1/decisions"}, wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := newTestQueue(t, DefaultQueueConfig())
			task := enqueueTerminalDecisionTask(t, q, "todo_1")
			var mu sync.Mutex
			var paths, bodies []string
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				raw, _ := io.ReadAll(r.Body)
				mu.Lock()
				paths = append(paths, r.URL.Path)
				bodies = append(bodies, string(raw))
				mu.Unlock()
				if tc.transport != nil {
					return nil, tc.transport
				}
				status, body := tc.status, tc.body
				if strings.HasPrefix(r.URL.Path, "/api/v1/todos/") {
					status, body = 200, `{"inserted":true,"decision":{"id":"dec_1"}}`
				} else if status == 200 {
					body = `{"inserted":true,"decision":{"id":"dec_1"}}`
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
			})}
			writer := NewDecisionWriter("http://hub.example", "test-token", []string{"todos.write"}, client)
			_, err := writer.WriteTaskOutcome(context.Background(), q, task.ID)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr=%v", err, tc.wantErr)
			}
			if tc.transport != nil && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("transport error not preserved: %v", err)
			}
			mu.Lock()
			gotPaths := append([]string(nil), paths...)
			gotBodies := append([]string(nil), bodies...)
			mu.Unlock()
			if len(gotPaths) != len(tc.wantPaths) {
				t.Fatalf("paths = %v, want %v", gotPaths, tc.wantPaths)
			}
			for i := range gotPaths {
				if gotPaths[i] != tc.wantPaths[i] {
					t.Fatalf("paths = %v, want %v", gotPaths, tc.wantPaths)
				}
			}
			if len(gotBodies) == 2 && gotBodies[0] != gotBodies[1] {
				t.Fatalf("fallback changed the decision payload: %q != %q", gotBodies[0], gotBodies[1])
			}
			stored, err := q.GetTask(task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantSkip != "" && stored.DecisionSkipReason != tc.wantSkip {
				t.Fatalf("skip reason = %q, want %q", stored.DecisionSkipReason, tc.wantSkip)
			}
			if tc.wantRef && stored.DecisionWrittenRef == "" {
				t.Fatal("successful write did not record its idempotency ref")
			}
			if !tc.wantRef && tc.wantSkip == "" && stored.DecisionWrittenRef != "" {
				t.Fatal("failed write was incorrectly marked complete")
			}
		})
	}
}

func enqueueTerminalDecisionTask(t *testing.T, q *Queue, todoID string) *Task {
	t.Helper()
	task := mustEnqueue(t, q, EnqueueInput{Title: "Verify release", Labels: map[string]string{PersonaTodoLabel: todoID}})
	_, attempt, err := q.LeaseTask(task.ID, "dispatcher", testMachine, testStart)
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	_, err = q.CompleteAttempt(CompleteAttemptInput{
		TaskID: task.ID, FenceToken: attempt.FenceToken, WorkerID: "dispatcher", Now: testStart.Add(time.Minute),
		Outcome: StateSucceeded, Verdict: VerdictPass, ExitCode: &zero,
	})
	if err != nil {
		t.Fatal(err)
	}
	return task
}
