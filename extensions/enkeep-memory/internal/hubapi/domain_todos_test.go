package hubapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
)

func TestTodosReadsBothDomainsPagesAndHydratesTasks(t *testing.T) {
	var mu sync.Mutex
	var taskCursors []string
	var detailIDs []string
	personalCalls := 0
	h := newDomainTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case tasksPath:
			if r.URL.Query().Get("include") != ext.TaskIncludeOwnerRows || r.URL.Query().Get("limit") != "200" {
				t.Errorf("task list query = %s", r.URL.RawQuery)
			}
			cursor := r.URL.Query().Get("cursor")
			mu.Lock()
			taskCursors = append(taskCursors, cursor)
			mu.Unlock()
			w.Header().Set(ext.TaskOwnerRowsHeader, "1")
			switch cursor {
			case "":
				writeDomainJSON(t, w, `{"tasks":[
					{"id":"t1","title":"Task one","created_at":"2026-12-21T09:00:00Z","updated_at":"2026-12-22T10:00:00Z"},
					{"id":"old","title":"Outside window","updated_at":"2026-12-19T10:00:00Z"}
				],"next_cursor":"cursor-2"}`)
			case "cursor-2":
				writeDomainJSON(t, w, `{"tasks":[
					{"id":"t2","title":"Task two","updated_at":"2026-12-22T11:00:00Z"}
				]}`)
			default:
				t.Errorf("unexpected cursor %q", cursor)
				http.Error(w, "bad cursor", http.StatusBadRequest)
			}
		case tasksPath + "/t1":
			recordDetail(t, r, &mu, &detailIDs)
			writeDomainJSON(t, w, `{"task":{
				"id":"t1","done_at":"2026-12-22T10:30:00Z","done_by":"machine/session",
				"done_reason":"merged","project":"core","kind":"coding"
			}}`)
		case tasksPath + "/t2":
			recordDetail(t, r, &mu, &detailIDs)
			writeDomainJSON(t, w, `{"task":{
				"id":"t2","done_at":"2026-12-22T11:30:00Z",
				"cancelled_at":"2026-12-22T11:40:00Z","cancelled_reason":"superseded",
				"reopened_at":"2026-12-22T11:35:00Z"
			}}`)
		case personalItemsPath:
			mu.Lock()
			personalCalls++
			mu.Unlock()
			writeDomainJSON(t, w, `{"items":[
				{"id":"t1","title":"duplicate personal row","updated_at":"2026-12-22T12:00:00Z"},
				{"id":"p2","title":"Personal two","updated_at":"2026-12-22T12:30:00Z",
					"done_at":"2026-12-22T12:40:00Z","restored_at":"2026-12-22T12:35:00Z"},
				{"id":"p-old","title":"Old personal","updated_at":"2026-12-18T10:00:00Z"}
			]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	since := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	got, err := h.Todos(context.Background(), since)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("todos = %+v, want t1, t2 and p2", got)
	}
	byID := map[string]Todo{}
	for _, todo := range got {
		byID[todo.ID] = todo
	}
	t1 := byID["t1"]
	if !t1.Done || t1.Outcome != "done" || t1.Reason != "merged" || t1.By != "machine/session" ||
		t1.Project != "core" || t1.Kind != "coding" || !t1.Closed.Equal(time.Date(2026, 12, 22, 10, 30, 0, 0, time.UTC)) {
		t.Errorf("t1 = %+v", t1)
	}
	t2 := byID["t2"]
	if t2.Outcome != "cancelled" || t2.Reason != "superseded" || t2.Reopened != 1 {
		t.Errorf("t2 = %+v", t2)
	}
	p2 := byID["p2"]
	if !p2.Done || p2.Outcome != "done" || p2.Reopened != 1 {
		t.Errorf("p2 = %+v", p2)
	}
	if _, ok := byID["old"]; ok {
		t.Error("old task should be filtered before hydration")
	}
	if _, ok := byID["p-old"]; ok {
		t.Error("old personal item should be filtered")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(taskCursors) != 2 || taskCursors[0] != "" || taskCursors[1] != "cursor-2" {
		t.Errorf("task cursors = %v", taskCursors)
	}
	if len(detailIDs) != 2 {
		t.Errorf("hydrated details = %v, want only t1 and t2", detailIDs)
	}
	if personalCalls != 1 {
		t.Errorf("personal calls = %d", personalCalls)
	}
}

func TestTodosMarkerLossOnLaterPageDiscardsPartialRead(t *testing.T) {
	var legacyCalls, detailCalls int
	h := newDomainTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case tasksPath:
			if r.URL.Query().Get("cursor") == "" {
				w.Header().Set(ext.TaskOwnerRowsHeader, "1")
				writeDomainJSON(t, w, `{"tasks":[{"id":"t1","updated_at":"2026-12-22T10:00:00Z"}],"next_cursor":"c2"}`)
				return
			}
			// The older hub ignored include=owner_rows. Its first page cannot
			// prove completeness either, so the whole dual-domain read is dropped.
			writeDomainJSON(t, w, `{"tasks":[{"id":"t2","updated_at":"2026-12-22T11:00:00Z"}]}`)
		case "/api/v1/todos":
			legacyCalls++
			writeDomainJSON(t, w, `{"todos":[{"id":"legacy","title":"Complete ledger","updated_at":"2026-12-22T10:00:00Z","done_at":"2026-12-22T10:30:00Z","done_reason":"merged"}]}`)
		case tasksPath + "/t1", tasksPath + "/t2":
			detailCalls++
			writeDomainJSON(t, w, `{"task":{"id":"`+r.URL.Path[len(tasksPath)+1:]+`"}}`)
		case personalItemsPath:
			t.Error("personal list must not run after the Tasks marker fails")
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	got, err := h.Todos(context.Background(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "legacy" || got[0].Reason != "merged" {
		t.Fatalf("todos = %+v", got)
	}
	if legacyCalls != 1 || detailCalls != 0 {
		t.Fatalf("legacy calls=%d detail calls=%d", legacyCalls, detailCalls)
	}
}

func TestTodosTaskListRouteAbsentUsesCompleteLegacyLedger(t *testing.T) {
	legacyCalls := 0
	h := newDomainTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case tasksPath:
			http.NotFound(w, r)
		case "/api/v1/todos":
			legacyCalls++
			writeDomainJSON(t, w, `{"todos":[{"id":"legacy","updated_at":"2026-12-22T10:00:00Z"}]}`)
		case personalItemsPath:
			t.Error("personal list must not run after task-list fallback")
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	got, err := h.Todos(context.Background(), time.Time{})
	if err != nil || len(got) != 1 || got[0].ID != "legacy" {
		t.Fatalf("todos=%+v err=%v", got, err)
	}
	if legacyCalls != 1 {
		t.Fatalf("legacy calls = %d", legacyCalls)
	}
}

func TestTodosPersonalModuleAbsenceAndFailure(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		wantErr   bool
		wantTodos int
	}{
		{name: "absent module degrades to tasks", status: http.StatusNotFound, wantTodos: 1},
		{name: "server error fails incomplete read", status: http.StatusInternalServerError, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newDomainTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case tasksPath:
					w.Header().Set(ext.TaskOwnerRowsHeader, "1")
					writeDomainJSON(t, w, `{"tasks":[{"id":"t1","updated_at":"2026-12-22T10:00:00Z"}]}`)
				case tasksPath + "/t1":
					writeDomainJSON(t, w, `{"task":{"id":"t1"}}`)
				case personalItemsPath:
					w.WriteHeader(tc.status)
					if tc.status == http.StatusInternalServerError {
						writeDomainJSON(t, w, `{"code":"internal","error":"database unavailable"}`)
						return
					}
					_, _ = w.Write([]byte("404 page not found\n"))
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			})
			got, err := h.Todos(context.Background(), time.Time{})
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
			if !tc.wantErr && len(got) != tc.wantTodos {
				t.Fatalf("todos=%+v", got)
			}
			if tc.wantErr && got != nil {
				t.Fatalf("incomplete read returned partial rows: %+v", got)
			}
		})
	}
}

func TestTodosHydrationNotFoundAndServerFailure(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		body      string
		wantErr   bool
		wantCount int
	}{
		{name: "business 404 hides one row", status: http.StatusNotFound, body: `{"code":"task_not_found","error":"gone"}`, wantCount: 0},
		{name: "server failure fails whole read", status: http.StatusInternalServerError, body: `{"code":"internal","error":"database unavailable"}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newDomainTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case tasksPath:
					w.Header().Set(ext.TaskOwnerRowsHeader, "1")
					writeDomainJSON(t, w, `{"tasks":[{"id":"t1","updated_at":"2026-12-22T10:00:00Z"}]}`)
				case tasksPath + "/t1":
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				case personalItemsPath:
					writeDomainJSON(t, w, `{"items":[]}`)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			})
			got, err := h.Todos(context.Background(), time.Time{})
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
			if !tc.wantErr && len(got) != tc.wantCount {
				t.Fatalf("todos=%+v", got)
			}
		})
	}
}

func TestTodosHydrationRouteAbsentUsesLegacyDetailOnce(t *testing.T) {
	legacyDetailCalls := 0
	h := newDomainTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case tasksPath:
			w.Header().Set(ext.TaskOwnerRowsHeader, "1")
			writeDomainJSON(t, w, `{"tasks":[{"id":"t1","updated_at":"2026-12-22T10:00:00Z"}]}`)
		case tasksPath + "/t1":
			http.NotFound(w, r)
		case "/api/v1/todos/t1":
			legacyDetailCalls++
			writeDomainJSON(t, w, `{"todo":{"id":"t1","done_at":"2026-12-22T10:30:00Z","done_reason":"legacy merged"}}`)
		case personalItemsPath:
			writeDomainJSON(t, w, `{"items":[]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	got, err := h.Todos(context.Background(), time.Time{})
	if err != nil || len(got) != 1 || got[0].Reason != "legacy merged" {
		t.Fatalf("todos=%+v err=%v", got, err)
	}
	if legacyDetailCalls != 1 {
		t.Fatalf("legacy detail calls = %d", legacyDetailCalls)
	}
}

func TestTodoDecisionsCanonicalQueryAndStrictFallback(t *testing.T) {
	for _, tc := range []struct {
		name          string
		primaryStatus int
		primaryBody   string
		wantPaths     []string
		wantErr       bool
	}{
		{
			name: "canonical all decisions", primaryStatus: http.StatusOK,
			wantPaths: []string{tasksPath + "/t1/decisions"},
		},
		{
			name: "route absent falls back once", primaryStatus: http.StatusNotFound, primaryBody: "404 page not found\n",
			wantPaths: []string{tasksPath + "/t1/decisions", "/api/v1/todos/t1/decisions"},
		},
		{
			name: "business 404 does not fall back", primaryStatus: http.StatusNotFound,
			primaryBody: `{"code":"task_not_found","error":"gone"}`,
			wantPaths:   []string{tasksPath + "/t1/decisions"}, wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var paths []string
			h := newDomainTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				paths = append(paths, r.URL.Path)
				mu.Unlock()
				if r.URL.Query().Get("all") != "1" {
					t.Errorf("query = %q", r.URL.RawQuery)
				}
				if r.URL.Path == tasksPath+"/t1/decisions" && tc.primaryStatus != http.StatusOK {
					w.WriteHeader(tc.primaryStatus)
					_, _ = w.Write([]byte(tc.primaryBody))
					return
				}
				writeDomainJSON(t, w, `{"decisions":[{"question":"Ship?","choice":"Yes","reason":"green","source":"card","superseded_by":"d2","created_at":"2026-12-22T10:00:00Z"}]}`)
			})
			got, err := h.TodoDecisions(context.Background(), "t1")
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
			if !tc.wantErr && (len(got) != 1 || !got[0].Replaced || got[0].Text != "Ship? → Yes（green）") {
				t.Fatalf("decisions = %+v", got)
			}
			mu.Lock()
			defer mu.Unlock()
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

func newDomainTestHTTP(t *testing.T, handler http.HandlerFunc) *HTTP {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &HTTP{Base: srv.URL, Token: "tok-placeholder"}
}

func writeDomainJSON(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	_, err := w.Write([]byte(body))
	if err != nil {
		t.Errorf("write response: %v", err)
	}
}

func recordDetail(t *testing.T, r *http.Request, mu *sync.Mutex, ids *[]string) {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	*ids = append(*ids, r.URL.Path[len(tasksPath)+1:])
}
