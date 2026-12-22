package remind

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"
)

const testToken = "test-token"

// recorded is one request the fake hub received.
type recorded struct {
	method, path, auth, contentType, body string
}

// fakeHub records every request and answers with status and reply.
type fakeHub struct {
	mu   sync.Mutex
	reqs []recorded
}

func (f *fakeHub) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func (f *fakeHub) last(t *testing.T) recorded {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) == 0 {
		t.Fatal("the hub got no request")
	}
	return f.reqs[len(f.reqs)-1]
}

func newFakeHub(t *testing.T, status int, reply string) (*fakeHub, *httptest.Server) {
	t.Helper()
	f := &fakeHub{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, recorded{
			method:      r.Method,
			path:        r.URL.EscapedPath(),
			auth:        r.Header.Get("Authorization"),
			contentType: r.Header.Get("Content-Type"),
			body:        string(b),
		})
		f.mu.Unlock()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

var allScopes = []string{ScopeNotify, ScopeTodos}

const n1OldHubUnregisteredRoute403Body = `{"error":"this extension was not granted this part of the hub's API","code":"permission_denied"}`

type n1ModuleReply struct {
	name   string
	status int
	body   string
}

// n1AbsentModuleReplies are the strict pre-handler shapes of a route an N-1 hub
// does not register for extension callers.
var n1AbsentModuleReplies = []n1ModuleReply{
	{"serve mux 404", http.StatusNotFound, "404 page not found\n"},
	{"standard JSON 404", http.StatusNotFound, `{"error":"Not Found","code":"not_found"}`},
	{"method not allowed 405", http.StatusMethodNotAllowed, "Method Not Allowed\n"},
	{"not implemented 501", http.StatusNotImplemented, "501 Not Implemented\n"},
	{"old hub unregistered route 403", http.StatusForbidden, n1OldHubUnregisteredRoute403Body},
}

// n1ModuleRefusals are replies from a registered module or a real authorization
// refusal: none may be replayed against the legacy write path.
var n1ModuleRefusals = []n1ModuleReply{
	{"module business 404", http.StatusNotFound, "Not Found\n"},
	{"coded business 404", http.StatusNotFound, `{"error":"missing item","code":"personal_todo_not_found"}`},
	{"bad request 400", http.StatusBadRequest, "Bad Request\n"},
	{"server error 500", http.StatusInternalServerError, "Internal Server Error\n"},
	{"missing todos.write grant 403", http.StatusForbidden, `{"error":"this extension was not granted this part of the hub's API","code":"permission_denied","scope":"todos.write"}`},
	{"explicit JSON 501", http.StatusNotImplemented, `{"error":"not implemented","code":"not_implemented"}`},
}

// newModuleFallbackHub answers the personal item routes with moduleStatus/moduleBody and the legacy
// todo routes with a successful envelope, recording both attempts.
func newModuleFallbackHub(t *testing.T, moduleStatus int, moduleBody string) (*fakeHub, *httptest.Server) {
	t.Helper()
	f := &fakeHub{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, recorded{
			method: r.Method, path: r.URL.EscapedPath(), auth: r.Header.Get("Authorization"),
			contentType: r.Header.Get("Content-Type"), body: string(b),
		})
		f.mu.Unlock()
		if r.URL.Path == personalTodoItemsPath || strings.HasPrefix(r.URL.Path, personalTodoItemsPath+"/") {
			w.WriteHeader(moduleStatus)
			_, _ = io.WriteString(w, moduleBody)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"todo":{"id":"todo-old"}}`)
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeHub) all(t *testing.T) []recorded {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recorded(nil), f.reqs...)
}

func TestScopeConstants(t *testing.T) {
	if ScopeNotify != "notify" || ScopeTodos != "todos.write" {
		t.Fatalf("scopes = %q, %q; want notify, todos.write", ScopeNotify, ScopeTodos)
	}
}

func TestCan(t *testing.T) {
	tests := []struct {
		name   string
		hub    *Hub
		scope  string
		expect bool
	}{
		{"granted notify", NewHub("https://example.com", testToken, []string{ScopeNotify}), ScopeNotify, true},
		{"todos not granted", NewHub("https://example.com", testToken, []string{ScopeNotify}), ScopeTodos, false},
		{"no scopes", NewHub("https://example.com", testToken, nil), ScopeNotify, false},
		{"no token", NewHub("https://example.com", "", allScopes), ScopeNotify, false},
		{"no url", NewHub("", testToken, allScopes), ScopeTodos, false},
		{"nil hub", nil, ScopeNotify, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.hub.Can(tt.scope); got != tt.expect {
				t.Fatalf("Can(%q) = %v, want %v", tt.scope, got, tt.expect)
			}
		})
	}
}

func TestNotify(t *testing.T) {
	notice := Notice{Title: "家庭管家：2 项需要处理", Body: "已过期：纯牛奶", ID: "household-2026-11-10", UI: "household"}
	tests := []struct {
		name    string
		status  int
		reply   string
		wantErr string // substring; "" means no error
	}{
		{"sent", http.StatusOK, `{"sent":true}`, ""},
		{"not sent is not an error", http.StatusOK, `{"sent":false,"reason":"no device"}`, ""},
		{"server error", http.StatusInternalServerError, "boom", "HTTP 500"},
		{"unauthorized", http.StatusUnauthorized, `{"error":"bad token"}`, "HTTP 401"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, srv := newFakeHub(t, tt.status, tt.reply)
			h := NewHub(srv.URL, testToken, allScopes)
			err := h.Notify(context.Background(), notice)
			if f.count() != 1 {
				t.Fatalf("requests = %d, want 1", f.count())
			}
			if tt.wantErr == "" && err != nil {
				t.Fatalf("Notify: %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("Notify error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}

	t.Run("request", func(t *testing.T) {
		f, srv := newFakeHub(t, http.StatusOK, `{"sent":true}`)
		if err := NewHub(srv.URL, testToken, allScopes).Notify(context.Background(), notice); err != nil {
			t.Fatalf("Notify: %v", err)
		}
		r := f.last(t)
		if r.method != http.MethodPost || r.path != "/api/v1/notify" {
			t.Fatalf("request = %s %s, want POST /api/v1/notify", r.method, r.path)
		}
		if r.auth != "Bearer "+testToken {
			t.Fatalf("Authorization = %q", r.auth)
		}
		if r.contentType != "application/json" {
			t.Fatalf("Content-Type = %q", r.contentType)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(r.body), &got); err != nil {
			t.Fatalf("body is not JSON: %v", err)
		}
		want := map[string]any{
			"title": notice.Title,
			"body":  notice.Body,
			"level": "active",
			"id":    notice.ID,
			"ui":    notice.UI,
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("body[%q] = %v, want %v", k, got[k], v)
			}
		}
	})

	t.Run("scope not granted sends nothing", func(t *testing.T) {
		f, srv := newFakeHub(t, http.StatusOK, `{"sent":true}`)
		h := NewHub(srv.URL, testToken, []string{ScopeTodos})
		if err := h.Notify(context.Background(), notice); err == nil {
			t.Fatal("Notify without the notify scope: no error")
		}
		if f.count() != 0 {
			t.Fatalf("requests = %d, want 0", f.count())
		}
	})

	t.Run("unreachable hub", func(t *testing.T) {
		_, srv := newFakeHub(t, http.StatusOK, `{}`)
		addr := srv.URL
		srv.Close()
		if err := NewHub(addr, testToken, allScopes).Notify(context.Background(), notice); err == nil {
			t.Fatal("Notify to a closed server: no error")
		}
	})
}

func TestErrorBodyIsClipped(t *testing.T) {
	long := strings.Repeat("错误", 200) + "\n\n  more"
	_, srv := newFakeHub(t, http.StatusBadGateway, long)
	err := NewHub(srv.URL, testToken, allScopes).Notify(context.Background(), Notice{Title: "t"})
	if err == nil {
		t.Fatal("no error for HTTP 502")
	}
	msg := err.Error()
	prefix, tail, ok := strings.Cut(msg, "：")
	if !ok || !strings.Contains(prefix, "HTTP 502") {
		t.Fatalf("error = %q, want the status before the body", msg)
	}
	if len(tail) > 200 {
		t.Fatalf("body part is %d bytes, want at most 200", len(tail))
	}
	if !utf8.ValidString(tail) {
		t.Fatalf("body part is not valid UTF-8: %q", tail)
	}
	if strings.ContainsAny(tail, "\n\t") {
		t.Fatalf("body part is not one line: %q", tail)
	}
}

func TestClipBytes(t *testing.T) {
	tests := []struct {
		name string
		in   string
		n    int
		want string
	}{
		{"short", "abc", 200, "abc"},
		{"exact", strings.Repeat("a", 200), 200, strings.Repeat("a", 200)},
		{"ascii cut", strings.Repeat("a", 201), 200, strings.Repeat("a", 200)},
		{"multibyte not split", strings.Repeat("鸡", 100), 200, strings.Repeat("鸡", 66)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := clipBytes(tt.in, tt.n)
			if got != tt.want {
				t.Fatalf("clipBytes len=%d, want len=%d", len(got), len(tt.want))
			}
		})
	}
}

func TestCreateTodo(t *testing.T) {
	todo := Todo{Title: "补货：纯牛奶（已过期）", Notes: "家庭管家自动创建", DueDate: "2026-11-10"}

	t.Run("request and id", func(t *testing.T) {
		f, srv := newFakeHub(t, http.StatusCreated, `{"item":{"id":"todo-1"}}`)
		id, err := NewHub(srv.URL, testToken, allScopes).CreateTodo(context.Background(), todo)
		if err != nil {
			t.Fatalf("CreateTodo: %v", err)
		}
		if id != "todo-1" {
			t.Fatalf("id = %q, want todo-1", id)
		}
		r := f.last(t)
		if r.method != http.MethodPost || r.path != personalTodoItemsPath {
			t.Fatalf("request = %s %s, want POST %s", r.method, r.path, personalTodoItemsPath)
		}
		if r.auth != "Bearer "+testToken {
			t.Fatalf("Authorization = %q", r.auth)
		}
		var got map[string]string
		if err := json.Unmarshal([]byte(r.body), &got); err != nil {
			t.Fatalf("body is not JSON: %v", err)
		}
		want := map[string]string{"title": todo.Title, "notes": todo.Notes, "due_date": todo.DueDate}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("body[%q] = %q, want %q", k, got[k], v)
			}
		}
	})

	tests := []struct {
		name    string
		status  int
		reply   string
		wantErr string
		notMade bool // createNotMade: creating it again cannot duplicate it
	}{
		{"no id in reply", http.StatusCreated, `{"item":{}}`, "编号", false},
		{"bad request", http.StatusBadRequest, "bad", "HTTP 400", true},
		{"conflict", http.StatusConflict, "conflict", "HTTP 409", true},
		{"too many requests", http.StatusTooManyRequests, "slow down", "HTTP 429", true},
		{"request timeout is unknown", http.StatusRequestTimeout, "late", "HTTP 408", false},
		{"server error", http.StatusInternalServerError, "nope", "HTTP 500", false},
		{"assistant in doubt", http.StatusBadGateway, `{"code":"assistant_in_doubt","delivered":"unknown"}`, "HTTP 502", false},
		{"module create unavailable after commit", http.StatusServiceUnavailable, "Service Unavailable\n", "HTTP 503", false},
		{"generic unavailable is ambiguous", http.StatusServiceUnavailable, `{"error":"ledger unavailable","code":"unavailable"}`, "HTTP 503", false},
		{"assistant offline may follow dispatch", http.StatusServiceUnavailable, `{"error":"the assistant is offline","code":"assistant_offline"}`, "HTTP 503", false},
		{"offline code with unknown delivery is ambiguous", http.StatusServiceUnavailable, `{"error":"connection lost","code":"assistant_offline","delivered":"unknown"}`, "HTTP 503", false},
		{"manager offline before dispatch", http.StatusServiceUnavailable, `{"error":"the manager is offline","code":"manager_offline"}`, "HTTP 503", true},
		{"authorization unavailable before dispatch", http.StatusServiceUnavailable, `{"error":"a manager did not answer","code":"manager_unreachable"}`, "HTTP 503", true},
		{"token store unavailable before dispatch", http.StatusServiceUnavailable, `{"error":"the hub could not check the token","code":"token_store_unavailable"}`, "HTTP 503", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, srv := newFakeHub(t, tt.status, tt.reply)
			id, err := NewHub(srv.URL, testToken, allScopes).CreateTodo(context.Background(), todo)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("CreateTodo error = %v, want it to contain %q", err, tt.wantErr)
			}
			if id != "" {
				t.Fatalf("id = %q on error, want empty", id)
			}
			if f.count() != 1 {
				t.Fatalf("requests = %d, want 1 without fallback", f.count())
			}
			if got := createNotMade(err); got != tt.notMade {
				t.Fatalf("createNotMade(error) = %v, want %v", got, tt.notMade)
			}
		})
	}

	t.Run("hub not listening is not made", func(t *testing.T) {
		_, srv := newFakeHub(t, http.StatusOK, `{"todo":{"id":"todo-1"}}`)
		srv.Close()
		_, err := NewHub(srv.URL, testToken, allScopes).CreateTodo(context.Background(), todo)
		if err == nil || !createNotMade(err) {
			t.Fatalf("CreateTodo error = %v, want one createNotMade accepts", err)
		}
	})

	t.Run("connection lost after the request is unknown", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
		}))
		t.Cleanup(srv.Close)
		_, err := NewHub(srv.URL, testToken, allScopes).CreateTodo(context.Background(), todo)
		if err == nil || createNotMade(err) {
			t.Fatalf("CreateTodo error = %v, want an unknown outcome", err)
		}
	})

	t.Run("scope not granted sends nothing", func(t *testing.T) {
		f, srv := newFakeHub(t, http.StatusOK, `{"todo":{"id":"todo-1"}}`)
		h := NewHub(srv.URL, testToken, []string{ScopeNotify})
		if _, err := h.CreateTodo(context.Background(), todo); err == nil {
			t.Fatal("CreateTodo without the todos.write scope: no error")
		}
		if f.count() != 0 {
			t.Fatalf("requests = %d, want 0", f.count())
		}
	})
}

func TestCreateTodoModuleRouteFallback(t *testing.T) {
	todo := Todo{Title: "补货：纯牛奶", Notes: "家庭管家自动创建", DueDate: "2026-11-10"}

	for _, tt := range n1AbsentModuleReplies {
		t.Run(tt.name+" repeats once on the legacy path", func(t *testing.T) {
			f, srv := newModuleFallbackHub(t, tt.status, tt.body)
			id, err := NewHub(srv.URL, testToken, allScopes).CreateTodo(context.Background(), todo)
			if err != nil || id != "todo-old" {
				t.Fatalf("CreateTodo = %q, %v; want todo-old", id, err)
			}
			reqs := f.all(t)
			if len(reqs) != 2 || reqs[0].method != http.MethodPost || reqs[0].path != personalTodoItemsPath ||
				reqs[1].method != http.MethodPost || reqs[1].path != legacyTodosPath {
				t.Fatalf("requests = %+v", reqs)
			}
			if reqs[0].body != reqs[1].body || reqs[0].auth != reqs[1].auth || reqs[0].contentType != reqs[1].contentType {
				t.Fatalf("fallback changed the body or headers: %+v vs %+v", reqs[0], reqs[1])
			}
		})
	}

	for _, tt := range n1ModuleRefusals {
		t.Run(tt.name+" does not fall back", func(t *testing.T) {
			f, srv := newModuleFallbackHub(t, tt.status, tt.body)
			id, err := NewHub(srv.URL, testToken, allScopes).CreateTodo(context.Background(), todo)
			if err == nil || id != "" {
				t.Fatalf("CreateTodo = %q, %v; want an error", id, err)
			}
			if f.count() != 1 {
				t.Fatalf("requests = %d, want 1 without fallback", f.count())
			}
		})
	}
}

func TestDoneTodoModuleRouteFallback(t *testing.T) {
	for _, tt := range n1AbsentModuleReplies {
		t.Run(tt.name+" repeats once on the legacy path", func(t *testing.T) {
			f, srv := newModuleFallbackHub(t, tt.status, tt.body)
			if err := NewHub(srv.URL, testToken, allScopes).DoneTodo(context.Background(), "todo-1"); err != nil {
				t.Fatalf("DoneTodo: %v", err)
			}
			reqs := f.all(t)
			if len(reqs) != 2 || reqs[0].path != personalTodoItemsPath+"/todo-1" || reqs[1].path != legacyTodosPath+"/todo-1" {
				t.Fatalf("requests = %+v", reqs)
			}
			if reqs[0].body != reqs[1].body || reqs[0].auth != reqs[1].auth {
				t.Fatalf("fallback changed the body or headers: %+v vs %+v", reqs[0], reqs[1])
			}
		})
	}

	for _, tt := range n1ModuleRefusals {
		t.Run(tt.name+" does not fall back", func(t *testing.T) {
			f, srv := newModuleFallbackHub(t, tt.status, tt.body)
			err := NewHub(srv.URL, testToken, allScopes).DoneTodo(context.Background(), "todo-1")
			if tt.status == http.StatusNotFound {
				if err != nil {
					t.Fatalf("DoneTodo on an already-gone item: %v", err)
				}
			} else if err == nil {
				t.Fatal("DoneTodo succeeded, want the module error")
			}
			if f.count() != 1 {
				t.Fatalf("requests = %d, want 1 without fallback", f.count())
			}
		})
	}
}

func TestDoneTodo(t *testing.T) {
	t.Run("request", func(t *testing.T) {
		f, srv := newFakeHub(t, http.StatusOK, `{}`)
		if err := NewHub(srv.URL, testToken, allScopes).DoneTodo(context.Background(), "todo-1"); err != nil {
			t.Fatalf("DoneTodo: %v", err)
		}
		r := f.last(t)
		if r.method != http.MethodPatch || r.path != personalTodoItemsPath+"/todo-1" {
			t.Fatalf("request = %s %s, want PATCH %s/todo-1", r.method, r.path, personalTodoItemsPath)
		}
		if r.auth != "Bearer "+testToken {
			t.Fatalf("Authorization = %q", r.auth)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(r.body), &got); err != nil {
			t.Fatalf("body is not JSON: %v", err)
		}
		if len(got) != 1 || got["done"] != true {
			t.Fatalf("body = %s, want {\"done\":true}", r.body)
		}
	})

	t.Run("id is escaped in the path", func(t *testing.T) {
		f, srv := newFakeHub(t, http.StatusOK, `{}`)
		if err := NewHub(srv.URL, testToken, allScopes).DoneTodo(context.Background(), "a/b"); err != nil {
			t.Fatalf("DoneTodo: %v", err)
		}
		if p := f.last(t).path; p != personalTodoItemsPath+"/a%2Fb" {
			t.Fatalf("path = %q, want %s/a%%2Fb", p, personalTodoItemsPath)
		}
	})

	tests := []struct {
		name    string
		status  int
		wantErr bool
	}{
		{"done", http.StatusOK, false},
		{"no content", http.StatusNoContent, false},
		{"already gone is success", http.StatusNotFound, false},
		{"server error", http.StatusInternalServerError, true},
		{"forbidden", http.StatusForbidden, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, srv := newFakeHub(t, tt.status, "")
			err := NewHub(srv.URL, testToken, allScopes).DoneTodo(context.Background(), "todo-1")
			if (err != nil) != tt.wantErr {
				t.Fatalf("DoneTodo error = %v, wantErr %v", err, tt.wantErr)
			}
			wantCalls := 1
			if tt.status == http.StatusNotFound {
				wantCalls = 2 // an absent route gets one legacy attempt; its 404 is also success
			}
			if f.count() != wantCalls {
				t.Fatalf("requests = %d, want %d", f.count(), wantCalls)
			}
		})
	}

	t.Run("empty id sends nothing", func(t *testing.T) {
		f, srv := newFakeHub(t, http.StatusOK, `{}`)
		if err := NewHub(srv.URL, testToken, allScopes).DoneTodo(context.Background(), ""); err == nil {
			t.Fatal("DoneTodo with an empty id: no error")
		}
		if f.count() != 0 {
			t.Fatalf("requests = %d, want 0", f.count())
		}
	})

	t.Run("scope not granted sends nothing", func(t *testing.T) {
		f, srv := newFakeHub(t, http.StatusOK, `{}`)
		h := NewHub(srv.URL, testToken, []string{ScopeNotify})
		if err := h.DoneTodo(context.Background(), "todo-1"); err == nil {
			t.Fatal("DoneTodo without the todos.write scope: no error")
		}
		if f.count() != 0 {
			t.Fatalf("requests = %d, want 0", f.count())
		}
	})
}

func TestTrailingSlashInURL(t *testing.T) {
	f, srv := newFakeHub(t, http.StatusOK, `{"sent":true}`)
	if err := NewHub(srv.URL+"/", testToken, allScopes).Notify(context.Background(), Notice{Title: "t"}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if p := f.last(t).path; p != "/api/v1/notify" {
		t.Fatalf("path = %q, want /api/v1/notify", p)
	}
}

func TestCreateTodoOutcomeAcrossReminderRuns(t *testing.T) {
	newReminder := func(t *testing.T, srv *httptest.Server) *Reminder {
		t.Helper()
		return &Reminder{
			Hub:    NewHub(srv.URL, testToken, allScopes),
			Path:   filepath.Join(t.TempDir(), "remind.json"),
			Config: Config{Mode: "todos"},
		}
	}
	home := manyOutHome(1)

	for _, tc := range []struct{ name, body string }{
		{"module post-commit 503", "Service Unavailable\n"},
		{"assistant_offline after a dispatched bus drop", `{"error":"the assistant is offline","code":"assistant_offline"}`},
	} {
		t.Run(tc.name+" is not replayed", func(t *testing.T) {
			var posts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != personalTodoItemsPath {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				posts.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()

			r := newReminder(t, srv)
			if err := r.Run(context.Background(), home, at(9, 0), cst); err == nil {
				t.Fatal("first Run returned nil, want the uncertain create error")
			}
			if err := r.Run(context.Background(), home, at(9, 10), cst); err != nil {
				t.Fatalf("second Run: %v", err)
			}
			if got := posts.Load(); got != 1 {
				t.Fatalf("create POSTs = %d, want 1: an outcome that may be committed must not be replayed", got)
			}
		})
	}

	t.Run("manager_offline before dispatch is retried on the next run", func(t *testing.T) {
		var posts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != personalTodoItemsPath {
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if posts.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, `{"error":"the manager is offline","code":"manager_offline"}`)
				return
			}
			_, _ = io.WriteString(w, `{"item":{"id":"todo-1"}}`)
		}))
		defer srv.Close()

		r := newReminder(t, srv)
		if err := r.Run(context.Background(), home, at(9, 0), cst); err == nil {
			t.Fatal("first Run returned nil, want the offline create error")
		}
		if err := r.Run(context.Background(), home, at(9, 10), cst); err != nil {
			t.Fatalf("second Run: %v", err)
		}
		if err := r.Run(context.Background(), home, at(9, 20), cst); err != nil {
			t.Fatalf("third Run: %v", err)
		}
		if got := posts.Load(); got != 2 {
			t.Fatalf("create POSTs = %d, want 2: one retry and no replay after the id is stored", got)
		}
	})
}

// Hub must satisfy API.
var _ API = (*Hub)(nil)
