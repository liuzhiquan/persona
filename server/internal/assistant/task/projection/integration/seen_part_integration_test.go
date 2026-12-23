package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/proto"
)

// seenPartStore answers the history reads the generic in-memory store declines: no task here has any.
type seenPartStore struct{ *prereqTestStore }

func (*seenPartStore) FeedByRef(context.Context, string, []string, int) ([]db.FeedRow, error) {
	return nil, nil
}

func (*seenPartStore) FeedConversations(context.Context, []string, []string) (map[string][]string, error) {
	return map[string][]string{}, nil
}

// seenPartHub lists one session in the private health space and one outside it.
type seenPartHub struct{ prereqTestHub }

func (seenPartHub) DeviceCall(_ context.Context, call assistant.DeviceCall) (json.RawMessage, error) {
	if call.Method != assistantwire.DeviceSessionsList {
		return json.RawMessage(`{}`), nil
	}
	return json.Marshal(map[string]any{"sessions": []proto.Session{
		{SessionID: "private", Title: "Private run", Cwd: identity.HealthDir("/home/owner"), Space: "health", State: proto.StateIdle},
		{SessionID: "public", Title: "Public run", Cwd: "/work", State: proto.StateIdle},
		{SessionID: "conv1", Title: "Chat", Assistant: true, State: proto.StateIdle},
	}})
}

type seenPartEnv struct {
	t     *testing.T
	svc   *assistant.Service
	store *seenPartStore
}

func newSeenPartEnv(t *testing.T) seenPartEnv {
	t.Helper()
	store := &seenPartStore{newPrereqTestStore()}
	if err := store.PutSetting(t.Context(), "assistant", assistant.Settings{MachineID: "server"}); err != nil {
		t.Fatal(err)
	}
	return seenPartEnv{t, assistant.New(assistant.Options{
		ID: "assistant", Hub: seenPartHub{},
		Store: func() assistant.Store { return store }, Modules: []modapi.Module{},
	}), store}
}

func (e seenPartEnv) do(role, method, path, body, tag string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(assistant.RoleHeader, role)
	if tag != "" {
		req.Header.Set("If-None-Match", tag)
	}
	w := httptest.NewRecorder()
	e.svc.ServeHTTP(w, req)
	return w
}

// must is a request of the owner's app that is answered 200, decoded into out unless out is nil.
func (e seenPartEnv) must(method, path, body string, out any) *httptest.ResponseRecorder {
	e.t.Helper()
	w := e.do("full", method, path, body, "")
	if w.Code != http.StatusOK {
		e.t.Fatalf("%s %s = %d: %s", method, path, w.Code, w.Body)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s %s: %v: %s", method, path, err, w.Body)
		}
	}
	return w
}

func (e seenPartEnv) create(title string) string {
	e.t.Helper()
	var out struct{ Todo struct{ ID string } }
	e.must(http.MethodPost, "/api/v1/todos", fmt.Sprintf(`{"title":%q,"item_type":"task"}`, title), &out)
	return out.Todo.ID
}

// rowOf is task id's row of a list response, as raw keys.
func (e seenPartEnv) rowOf(w *httptest.ResponseRecorder, id string) map[string]any {
	e.t.Helper()
	var list struct{ Tasks []map[string]any }
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		e.t.Fatalf("list: %v: %s", err, w.Body)
	}
	for _, row := range list.Tasks {
		if row["id"] == id {
			return row
		}
	}
	e.t.Fatalf("task %s is not listed: %s", id, w.Body)
	return nil
}

// changedRow holds that a client that has the list before a write learns of it: neither the list's ETag nor the task
// revision answers 304 any more. It returns id's new row and the list after the write.
func (e seenPartEnv) changedRow(what string, before *httptest.ResponseRecorder, id string) (map[string]any, *httptest.ResponseRecorder) {
	e.t.Helper()
	tag, revision := before.Header().Get("ETag"), before.Header().Get(assistantwire.TaskRevisionHeader)
	if tag == "" || revision == "" {
		e.t.Fatalf("%s: the list before carried ETag %q and revision %q", what, tag, revision)
	}
	if w := e.do("full", http.MethodGet, "/api/v1/tasks/revision", "", revision); w.Code != http.StatusOK || w.Header().Get(assistantwire.TaskRevisionHeader) == revision {
		e.t.Errorf("%s: the task revision still answers %d %s", what, w.Code, w.Header().Get(assistantwire.TaskRevisionHeader))
	}
	after := e.do("full", http.MethodGet, "/api/v1/tasks", "", tag)
	if after.Code != http.StatusOK || after.Header().Get("ETag") == tag || after.Header().Get(assistantwire.TaskRevisionHeader) == revision {
		e.t.Fatalf("%s: the list still answers %d with ETag %s", what, after.Code, after.Header().Get("ETag"))
	}
	return e.rowOf(after, id), after
}

// unchanged holds that the list answers 304 while nothing was written, so changedRow's 200 is the write's.
func (e seenPartEnv) unchanged(list *httptest.ResponseRecorder) {
	e.t.Helper()
	if w := e.do("full", http.MethodGet, "/api/v1/tasks", "", list.Header().Get("ETag")); w.Code != http.StatusNotModified {
		e.t.Fatalf("an unchanged list answered %d, want 304: %s", w.Code, w.Body)
	}
}

// "Got it" and its Undo each reach a client that has the list (#39005): seen_at comes and goes with a new ETag and a new
// revision, and reads the same on the receipt, the row and the detail.
func TestSeenMarkChangesTheTaskListValidators(t *testing.T) {
	e := newSeenPartEnv(t)
	id := e.create("Send the invitations")
	e.must(http.MethodPatch, "/api/v1/tasks/"+id, `{"done":true}`, nil)
	before := e.must(http.MethodGet, "/api/v1/tasks", "", nil)
	if seen, ok := e.rowOf(before, id)["seen_at"]; ok {
		t.Fatalf("a task nobody looked at carries seen_at %v", seen)
	}
	e.unchanged(before)

	var receipt struct{ Task map[string]any }
	e.must(http.MethodPut, "/api/v1/tasks/"+id+"/seen", "", &receipt)
	row, list := e.changedRow("Got it", before, id)
	if row["seen_at"] == nil || row["seen_at"] != receipt.Task["seen_at"] {
		t.Errorf("the row's seen_at = %v, the receipt's %v", row["seen_at"], receipt.Task["seen_at"])
	}
	var detail struct{ Task map[string]any }
	if e.must(http.MethodGet, "/api/v1/tasks/"+id, "", &detail); detail.Task["seen_at"] != row["seen_at"] {
		t.Errorf("the detail's seen_at = %v, the row's %v", detail.Task["seen_at"], row["seen_at"])
	}
	e.unchanged(list)

	e.must(http.MethodDelete, "/api/v1/tasks/"+id+"/seen", "", nil)
	if row, _ := e.changedRow("Undo", list, id); row["seen_at"] != nil {
		t.Errorf("after Undo the row keeps seen_at %v", row["seen_at"])
	}
}

// Moving a task under another, and out again, each reaches a client that has the list (#39005).
func TestMovingATaskChangesTheTaskListValidators(t *testing.T) {
	e := newSeenPartEnv(t)
	parent, child := e.create("Move house"), e.create("Book the van")
	before := e.must(http.MethodGet, "/api/v1/tasks", "", nil)
	if value, ok := e.rowOf(before, child)["part_of"]; ok {
		t.Fatalf("a task that is no subtask carries part_of %v", value)
	}
	e.unchanged(before)

	e.must(http.MethodPatch, "/api/v1/todos/"+child, fmt.Sprintf(`{"part_of":%q}`, parent), nil)
	row, list := e.changedRow("moving it in", before, child)
	if row["part_of"] != parent {
		t.Errorf("part_of = %v, want %s", row["part_of"], parent)
	}
	if value, ok := e.rowOf(list, parent)["part_of"]; ok {
		t.Errorf("the parent carries part_of %v", value)
	}
	var detail struct{ Task map[string]any }
	if e.must(http.MethodGet, "/api/v1/tasks/"+child, "", &detail); detail.Task["part_of"] != parent {
		t.Errorf("the detail's part_of = %v, want %s", detail.Task["part_of"], parent)
	}
	e.unchanged(list)

	e.must(http.MethodPatch, "/api/v1/todos/"+child, `{"part_of":""}`, nil)
	if row, _ := e.changedRow("moving it out", list, child); row["part_of"] != nil {
		t.Errorf("after moving it out the row keeps part_of %v", row["part_of"])
	}
}

// subtasks are two tasks an extension is shown, each a subtask: one of a parent it is not shown, one of a parent it is.
func (e seenPartEnv) subtasks() (hidden, hiddenChild, shown, shownChild string) {
	t := e.t
	t.Helper()
	hidden, shown = e.create("Private request"), e.create("Move house")
	hiddenChild, shownChild = e.create("Buy the supplies"), e.create("Book the van")
	if _, err := e.svc.TodoLink(t.Context(), assistant.TodoLinkParams{TodoID: hidden, MachineID: "server", SessionID: "private",
		Cwd: identity.HealthDir("/home/owner")}); err != nil {
		t.Fatal(err)
	}
	for child, parent := range map[string]string{hiddenChild: hidden, shownChild: shown} {
		e.must(http.MethodPatch, "/api/v1/todos/"+child, fmt.Sprintf(`{"part_of":%q}`, parent), nil)
	}
	return hidden, hiddenChild, shown, shownChild
}

// An extension's token sees a subtask whose parent is hidden from it, but not the parent's id, in the list or the detail;
// it is told a parent it may see (#39005).
func TestExtensionIsNotToldAHiddenParent(t *testing.T) {
	e := newSeenPartEnv(t)
	hidden, hiddenChild, shown, shownChild := e.subtasks()
	owner := e.must(http.MethodGet, "/api/v1/tasks", "", nil)
	if got := e.rowOf(owner, hiddenChild)["part_of"]; got != hidden {
		t.Fatalf("the owner's row says part_of %v, want %s", got, hidden)
	}

	if w := e.do("extension", http.MethodGet, "/api/v1/tasks/"+hidden, "", ""); w.Code != http.StatusNotFound {
		t.Fatalf("the parent is not hidden from extensions: %d %s", w.Code, w.Body)
	}
	list := e.do("extension", http.MethodGet, "/api/v1/tasks", "", "")
	if list.Code != http.StatusOK {
		t.Fatalf("extension list = %d: %s", list.Code, list.Body)
	}
	for child, want := range map[string]any{hiddenChild: nil, shownChild: shown} {
		if got := e.rowOf(list, child)["part_of"]; got != want {
			t.Errorf("extension list: part_of of %s = %v, want %v", child, got, want)
		}
		detail := e.do("extension", http.MethodGet, "/api/v1/tasks/"+child, "", "")
		var out struct{ Task map[string]any }
		if err := json.Unmarshal(detail.Body.Bytes(), &out); detail.Code != http.StatusOK || err != nil {
			t.Fatalf("extension detail of %s = %d (%v): %s", child, detail.Code, err, detail.Body)
		}
		if got := out.Task["part_of"]; got != want {
			t.Errorf("extension detail: part_of of %s = %v, want %v", child, got, want)
		}
		if child == hiddenChild && strings.Contains(detail.Body.String(), hidden) {
			t.Errorf("the extension's detail names the hidden parent: %s", detail.Body)
		}
	}
	if strings.Contains(list.Body.String(), hidden) {
		t.Errorf("the extension's list names the hidden parent: %s", list.Body)
	}
}

// Every to-do row an extension reads carries part_of with a parent it is shown: the list, the single to-do, the replies
// to its own writes, and a plan in a chat's feed with the copy its card keeps. The owner's app reads part_of on each.
func TestExtensionRowsCarryPartOfWithAShownParent(t *testing.T) {
	e := newSeenPartEnv(t)
	parent, child, shown, shownChild := e.subtasks()
	at := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	tasks := fmt.Sprintf(`[{"title":"Supplies","todo_id":%q,"part_of":%q,"request_gate":%q},{"title":"Van","todo_id":%q,"part_of":%q}]`,
		child, parent, parent, shownChild, shown)
	e.store.plans["plan_1"] = db.TaskPlanRow{ID: "plan_1", Conversation: "conv1", State: "started", Tasks: json.RawMessage(tasks), CreatedAt: at, UpdatedAt: at}
	e.store.feed = append(e.store.feed, db.FeedRow{ID: "feed_1", Conversation: "conv1", Kind: "plan", Ref: "plan_1", At: at,
		Body: json.RawMessage(`{"plan":{"id":"plan_1","conversation":"conv1","state":"started","tasks":` + tasks + `}}`)})

	type row map[string]any
	of := func(rows []row, key, id string) any {
		t.Helper()
		for _, r := range rows {
			if r[key] == id {
				return r["part_of"]
			}
		}
		t.Fatalf("no row for %s in %v", id, rows)
		return nil
	}
	read := func(role, method, path, body string, out any) string {
		t.Helper()
		w := e.do(role, method, path, body, "")
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatalf("%s %s %s = %d: %s", role, method, path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	for _, role := range []string{"full", "extension"} {
		for id, want := range map[string]any{child: parent, shownChild: shown} {
			if role == "extension" && id == child {
				want = nil
			}
			var list struct{ Todos []row }
			var item, edited, bound struct{ Todo row }
			var feed struct {
				Plans map[string]struct{ Tasks []row }
				Items []struct {
					Kind string
					Body struct{ Plan struct{ Tasks []row } }
				}
			}
			bodies := []string{
				read(role, http.MethodGet, "/api/v1/todos", "", &list),
				read(role, http.MethodGet, "/api/v1/todos/"+id, "", &item),
				read(role, http.MethodPatch, "/api/v1/todos/"+id, `{"notes":"Checked by `+role+`"}`, &edited),
				read(role, http.MethodPut, "/api/v1/todos/"+id+"/external-run", `{"source":"workflow","run_id":"run-`+role+id+`","status":"running","updated_at":"2026-12-23T09:00:00Z"}`, &bound),
				read(role, http.MethodGet, "/api/v1/assistant/conversations/conv1/feed", "", &feed),
			}
			if len(feed.Items) != 1 || feed.Items[0].Kind != "plan" {
				t.Fatalf("%s feed: %s", role, bodies[4])
			}
			for where, got := range map[string]any{
				"list": of(list.Todos, "id", id), "single to-do": item.Todo["part_of"], "edit reply": edited.Todo["part_of"],
				"external run reply": bound.Todo["part_of"], "feed plan": of(feed.Plans["plan_1"].Tasks, "todo_id", id),
				"plan card": of(feed.Items[0].Body.Plan.Tasks, "todo_id", id),
			} {
				if got != want {
					t.Errorf("%s, %s: part_of = %v, want %v", role, where, got, want)
				}
			}
			for i, body := range bodies {
				if role == "extension" && strings.Contains(body, parent) {
					t.Errorf("extension answer %d carries %s: %s", i, parent, body)
				}
			}
		}
	}
}
