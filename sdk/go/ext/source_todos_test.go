package ext

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSourceTodoAndConfirmationClient(t *testing.T) {
	paths := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case sourceTodoModulePath, sourceTodoLegacyPath:
			var in SourceTodoRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.SourceKey != "message-42" {
				t.Errorf("request: %+v %v", in, err)
			}
			_ = json.NewEncoder(w).Encode(SourceTodoResult{TodoID: "todo_42", Created: true})
		default:
			_ = json.NewEncoder(w).Encode(TodoConfirmation{ID: "confirmation_42", State: "pending"})
		}
	}))
	defer srv.Close()
	c, err := NewHubHTTPClient(srv.URL, "pext_fixture")
	if err != nil {
		t.Fatal(err)
	}
	req := SourceTodoRequest{Source: "connector-A", SourceKey: "message-42", Title: "Follow up"}
	if out, err := c.CreateSourceTodo(context.Background(), req); err != nil || out.TodoID != "todo_42" {
		t.Fatalf("create: %+v %v", out, err)
	}
	if out, err := c.RequestTodoConfirmation(context.Background(), TodoConfirmationRequest{SourceTodoRequest: req}); err != nil || out.State != "pending" {
		t.Fatalf("confirm: %+v %v", out, err)
	}
	if out, err := c.GetTodoConfirmation(context.Background(), "confirmation_42"); err != nil || out.ID != "confirmation_42" {
		t.Fatalf("poll: %+v %v", out, err)
	}
	if _, err := c.GetTodoConfirmation(context.Background(), ""); err == nil {
		t.Fatal("empty id accepted")
	}
	want := []string{"POST " + sourceTodoModulePath, "POST /api/v1/bots/feishu/todo-confirmations", "GET /api/v1/bots/feishu/todo-confirmations/confirmation_42"}
	if len(paths) != len(want) {
		t.Fatal(paths)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("paths: %v", paths)
		}
	}
}

func TestCreateSourceTodoFallback(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantCalls  int
		wantErr    bool
		wantTodoID string
	}{
		{"absent module route falls back once", http.StatusNotFound, `{"error":"Not Found","code":"not_found"}`, 2, false, "todo_legacy"},
		{"method not allowed falls back once", http.StatusMethodNotAllowed, "Method Not Allowed\n", 2, false, "todo_legacy"},
		{"not implemented falls back once", http.StatusNotImplemented, "501 Not Implemented\n", 2, false, "todo_legacy"},
		{"old hub unregistered route authorization falls back once", http.StatusForbidden, `{"error":"this extension was not granted this part of the hub's API","code":"permission_denied"}`, 2, false, "todo_legacy"},
		{"business not found does not fall back", http.StatusNotFound, `{"error":"source row missing","code":"source_not_found"}`, 1, true, ""},
		{"bad request does not fall back", http.StatusBadRequest, `{"error":"bad","code":"invalid"}`, 1, true, ""},
		{"gone does not fall back", http.StatusGone, `{"error":"gone","code":"source_gone"}`, 1, true, ""},
		{"forbidden does not fall back", http.StatusForbidden, `{"error":"forbidden","code":"forbidden"}`, 1, true, ""},
		{"missing todos.write grant does not fall back", http.StatusForbidden, `{"error":"this extension was not granted this part of the hub's API","code":"permission_denied","scope":"todos.write"}`, 1, true, ""},
		{"unavailable does not fall back", http.StatusServiceUnavailable, `{"error":"offline","code":"unavailable"}`, 1, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			type call struct{ path, body, auth, protocol string }
			var calls []call
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				calls = append(calls, call{r.URL.Path, string(raw), r.Header.Get("Authorization"), r.Header.Get("X-Persona-Client-Protocol")})
				if r.URL.Path == sourceTodoModulePath {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tt.status)
					_, _ = io.WriteString(w, tt.body)
					return
				}
				_ = json.NewEncoder(w).Encode(SourceTodoResult{TodoID: "todo_legacy", Created: false})
			}))
			defer srv.Close()
			c, err := NewHubHTTPClient(srv.URL, "pext_fixture")
			if err != nil {
				t.Fatal(err)
			}
			out, err := c.CreateSourceTodo(context.Background(), SourceTodoRequest{
				Source: "connector-A", SourceKey: "message-42", Title: "Follow up",
			})
			if (err != nil) != tt.wantErr {
				t.Fatalf("CreateSourceTodo error = %v, wantErr %v", err, tt.wantErr)
			}
			if len(calls) != tt.wantCalls {
				t.Fatalf("calls = %d (%v), want %d", len(calls), calls, tt.wantCalls)
			}
			if out.TodoID != tt.wantTodoID {
				t.Fatalf("todo id = %q, want %q", out.TodoID, tt.wantTodoID)
			}
			if len(calls) == 2 && (calls[0].body != calls[1].body || calls[0].auth != calls[1].auth || calls[0].protocol != calls[1].protocol) {
				t.Fatalf("fallback did not repeat the body and headers: %+v vs %+v", calls[0], calls[1])
			}
		})
	}
}

func TestCreateSourceTodoTransportErrorSkipsLegacyFallback(t *testing.T) {
	calls := 0
	client, err := NewHubHTTPClient("https://hub.example", "pext_fixture", WithHTTPClient(&http.Client{
		Transport: sourceTodoRoundTripFunc(func(*http.Request) (*http.Response, error) {
			calls++
			return nil, errors.New("connection refused")
		}),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.CreateSourceTodo(context.Background(), SourceTodoRequest{
		Source: "connector-A", SourceKey: "message-42", Title: "Follow up",
	}); err == nil {
		t.Fatal("CreateSourceTodo succeeded with a failing transport")
	}
	if calls != 1 {
		t.Fatalf("transport attempts = %d, want 1 (no fallback)", calls)
	}
}

type sourceTodoRoundTripFunc func(*http.Request) (*http.Response, error)

func (f sourceTodoRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
