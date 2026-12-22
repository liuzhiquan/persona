package todocli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/nwverse/persona/sdk/go/ext"
)

type cliWrite struct {
	method, path, body string
}

func TestTaskDomainCommandsResolveOldBindingAndUseTaskRoutes(t *testing.T) {
	var mu sync.Mutex
	var writes []cliWrite
	setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == tasksPath {
			w.Header().Set("X-Persona-Tasks-Owner-Rows", "1")
			_, _ = io.WriteString(w, `{"tasks":[{"id":"todo_t","manager":"other","title":"Task","notes":"Old"}]}`)
			return
		}
		if r.URL.Path == personalItemsPath {
			_, _ = io.WriteString(w, `{"items":[]}`)
			return
		}
		if r.URL.Path == assistantPath {
			_, _ = io.WriteString(w, `{"timezone":"UTC"}`)
			return
		}
		if r.URL.Query().Get("manager") != "other" {
			t.Errorf("%s lost the resolved manager", r.URL.Path)
		}
		switch r.URL.Path {
		case tasksPath + "/todo_t":
			switch r.Method {
			case http.MethodGet:
				_, _ = io.WriteString(w, `{"task":{"id":"todo_t","manager":"other","title":"Task","notes":"Fresh"}}`)
			case http.MethodPatch:
				body, _ := io.ReadAll(r.Body)
				mu.Lock()
				writes = append(writes, cliWrite{r.Method, r.URL.Path, string(body)})
				mu.Unlock()
				_, _ = io.WriteString(w, `{"task":{"id":"todo_t","manager":"other","title":"Task","notes":"Fresh"}}`)
			default:
				t.Errorf("unexpected method %s", r.Method)
			}
		case tasksPath + "/todo_t/decisions":
			body, _ := io.ReadAll(r.Body)
			if r.Method == http.MethodPost {
				mu.Lock()
				writes = append(writes, cliWrite{r.Method, r.URL.Path, string(body)})
				mu.Unlock()
				_, _ = io.WriteString(w, `{"decision":{"id":"dec_1","question":"Ready?","choice":"Yes"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"decisions":[{"question":"Before?","choice":"Now"}]}`)
		default:
			t.Errorf("unexpected legacy or unknown path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})

	// bind writes the old ID/manager-only binding. A later cwd invocation must
	// resolve its domain through the full ledger before choosing the PATCH route.
	runJSON(t, "bind", "todo_t")
	if err := os.Mkdir("child", 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir("child")
	runJSON(t, "done")
	runJSON(t, "note", "todo_t", "--replace", "Fresh")
	runJSON(t, "decide", "todo_t", "Ready?", "Yes")
	show := runJSON(t, "show", "todo_t", "--rounds", "0")
	if !strings.Contains(show, "Before?") || !strings.Contains(show, "Fresh") {
		t.Fatalf("show did not decode task detail and decisions: %s", show)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(writes) != 3 {
		t.Fatalf("writes = %+v", writes)
	}
	want := []cliWrite{
		{http.MethodPatch, tasksPath + "/todo_t", `{"done":true}`},
		{http.MethodPatch, tasksPath + "/todo_t", `{"notes":"Fresh"}`},
		{http.MethodPost, tasksPath + "/todo_t/decisions", `{"question":"Ready?","choice":"Yes"}`},
	}
	for i := range want {
		if writes[i] != want[i] {
			t.Errorf("write %d = %+v, want %+v", i, writes[i], want[i])
		}
	}
}

func TestPersonalItemCommandsAndTaskDecisionRoute(t *testing.T) {
	var paths []string
	setup(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case tasksPath:
			w.Header().Set("X-Persona-Tasks-Owner-Rows", "1")
			_, _ = io.WriteString(w, `{"tasks":[]}`)
		case personalItemsPath:
			_, _ = io.WriteString(w, `{"items":[{"id":"todo_p","title":"Personal","notes":"Check"}]}`)
		case personalItemsPath + "/todo_p":
			if r.URL.Query().Get("manager") != "assistant" {
				t.Error("personal item request lost its manager routing")
			}
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, `{"item":{"id":"todo_p","title":"Personal","notes":"Check"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"item":{"id":"todo_p","title":"Personal","notes":"Check"}}`)
		case tasksPath + "/todo_p/decisions":
			if r.URL.Query().Get("manager") != "assistant" {
				t.Error("decision request lost its manager routing")
			}
			_, _ = io.WriteString(w, `{"decisions":[]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	show := runJSON(t, "show", "todo_p", "--rounds", "1")
	if !strings.Contains(show, "Personal") {
		t.Fatal(show)
	}
	runJSON(t, "done", "todo_p")
	for _, path := range paths {
		if strings.Contains(path, "/api/v1/todos/") {
			t.Fatalf("personal command used legacy route: %v", paths)
		}
	}
}

func TestTaskWriteFallbackOnlyForPreHandlerAbsence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body       string
		wantErr    bool
		wantLegacy int
	}{
		{"business_404", http.StatusNotFound, `{"code":"task_not_found","error":"task is gone"}`, true, 0},
		{"forbidden_403", http.StatusForbidden, `{"code":"forbidden","error":"not allowed"}`, true, 0},
		{"route_404", http.StatusNotFound, "404 page not found\n", false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			legacyCalls := 0
			setup(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case tasksPath:
					w.Header().Set("X-Persona-Tasks-Owner-Rows", "1")
					_, _ = io.WriteString(w, `{"tasks":[{"id":"todo_t","manager":"assistant","title":"Task"}]}`)
				case personalItemsPath:
					_, _ = io.WriteString(w, `{"items":[]}`)
				case tasksPath + "/todo_t":
					if r.Method != http.MethodPatch {
						t.Errorf("unexpected method %s", r.Method)
					}
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
				case todosPath + "/todo_t":
					legacyCalls++
					_, _ = io.WriteString(w, `{"todo":{"id":"todo_t","title":"Task"}}`)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			})
			err := Run(t.Context(), []string{"done", "todo_t", "--json"}, nil, io.Discard)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr=%v", err, tc.wantErr)
			}
			if legacyCalls != tc.wantLegacy {
				t.Fatalf("legacy calls = %d, want %d", legacyCalls, tc.wantLegacy)
			}
		})
	}
}

func TestPersonalBusiness404NeverFallsBackToLegacyWrite(t *testing.T) {
	legacyCalls := 0
	setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case tasksPath:
			w.Header().Set("X-Persona-Tasks-Owner-Rows", "1")
			_, _ = io.WriteString(w, `{"tasks":[]}`)
		case personalItemsPath:
			_, _ = io.WriteString(w, `{"items":[{"id":"todo_p","title":"Personal"}]}`)
		case personalItemsPath + "/todo_p":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "Not Found\n")
		case todosPath + "/todo_p":
			legacyCalls++
			_, _ = io.WriteString(w, `{"todo":{"id":"todo_p"}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	if err := Run(t.Context(), []string{"done", "todo_p", "--json"}, nil, io.Discard); err == nil {
		t.Fatal("expected the personal item's business 404")
	}
	if legacyCalls != 0 {
		t.Fatal("personal missing-item 404 was ambiguously replayed against /todos")
	}
}

func TestLegacyFallbackDoesNotReplayTransportFailure(t *testing.T) {
	calls := 0
	_, _, err := requestWithLegacyFallback(ext.OwnerLedgerDomainTask, tasksPath+"/todo_t", todosPath+"/todo_t", true,
		func(string) (json.RawMessage, error) {
			calls++
			return nil, context.DeadlineExceeded
		})
	if !errors.Is(err, context.DeadlineExceeded) || calls != 1 {
		t.Fatalf("err=%v calls=%d; a timeout must not be retried", err, calls)
	}
}
