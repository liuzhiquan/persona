package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/todo/statestore"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/proto"
)

// rowNamesHub lists a run in the private health space, one outside it, and a chat.
type rowNamesHub struct{ inboxHub }

func (rowNamesHub) DeviceCall(_ context.Context, call assistant.DeviceCall) (json.RawMessage, error) {
	if call.Method != assistantwire.DeviceSessionsList {
		return json.RawMessage(`{}`), nil
	}
	return json.Marshal(map[string]any{"sessions": []proto.Session{
		{SessionID: "private", Title: "Private run", Cwd: identity.HealthDir("/home/owner"), Space: "health", State: proto.StateIdle},
		{SessionID: "conv1", Title: "Chat", Assistant: true, State: proto.StateIdle},
		{SessionID: "s1", Title: "Run", Cwd: "/work", State: proto.StateIdle},
	}})
}

// A row an extension reads names another to-do when the extension is shown that to-do too: its id in every field that
// holds one, and its title in the words the row says of it. Each row here names a to-do of a space kept from
// extensions in one way; the owner's app reads the name, and the extension reads the row without it.
func TestExtensionRowsNameTodosTheExtensionIsShown(t *testing.T) {
	database, store := openTerminalTestDB(t)
	ctx := t.Context()
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	must("settings", store.PutSetting(ctx, "assistant", map[string]any{"tasks_kernel": true, "machine_id": "server"}))
	at := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	done := at.Add(time.Minute)
	const open, closed, openTitle, closedTitle = "todo_apart_open", "todo_apart_done", "Apart: weekly plan", "Apart: finished plan"
	add := func(r db.TodoRow) {
		t.Helper()
		r.CreatedAt, r.UpdatedAt, r.ItemType = at, at, db.ItemTypeTask
		must("create "+r.ID, database.CreateTodo(ctx, r))
	}
	add(db.TodoRow{ID: open, Title: openTitle})
	add(db.TodoRow{ID: closed, Title: closedTitle, PlanID: "plan_x", DoneAt: &done})
	for _, id := range []string{open, closed} {
		_, err := database.LinkTodoAgentOfDoneTask(ctx, id, "server", "private", "Run", identity.HealthDir("/home/owner"), "claude", "", "manual", "", at)
		must("link "+id, err)
	}
	supervise := func(id, state string, review map[string]any) {
		t.Helper()
		review["at"], review["verdict"] = at, state
		raw, err := json.Marshal([]any{review})
		must("review", err)
		must("supervise "+id, database.PutTodoSupervision(ctx, db.TodoSupervisionRow{TodoID: id, Supervisor: "conv1", State: state, UpdatedAt: at, Reviews: raw}))
	}
	add(db.TodoRow{ID: "row_after", Title: "Waits for it", After: []string{open}})
	add(db.TodoRow{ID: "row_split", Title: "Split off it", SplitFrom: open})
	add(db.TodoRow{ID: "row_covered", Title: "Covered by it"})
	_, err := database.SetTodoCoveredBy(ctx, "row_covered", open, at)
	must("cover", err)
	add(db.TodoRow{ID: "row_merged", Title: "Merged into it"})
	must("merge", database.Transaction(ctx, func(tx pgx.Tx) error {
		_, err := db.CloseMergedTodoTx(ctx, tx, "row_merged", open, done, statestore.Machine{})
		return err
	}))
	add(db.TodoRow{ID: "row_superseded", Title: "Prepare the slides", PlanID: "plan_x", StartError: "worker did not start", DoneAt: &done})
	add(db.TodoRow{ID: "row_handoff", Title: "Waits for its result"})
	supervise("row_handoff", "parked", map[string]any{"waiting_on": "todo_handoff", "reason": "Waiting", "until": at.Add(300 * time.Hour),
		"handoff": map[string]any{"id": "msg1", "target": map[string]any{"todo_id": open, "title": openTitle, "check": "The package"}, "round": 1, "machine": "server", "session": "s1"}})
	add(db.TodoRow{ID: "row_follow_up", Title: "Left it for later"})
	supervise("row_follow_up", "accepted", map[string]any{"note": "ok", "deferred_scope": "Later", "follow_up_todo_id": open, "follow_up_mode": "linked"})
	add(db.TodoRow{ID: "row_findings", Title: "Looked into it"})
	findings, err := json.Marshal(map[string]any{"version": 1, "confirmed": 1, "round": 1, "items": []any{
		map[string]any{"id": "followed", "summary": "Left for later", "next": "Look again", "source": "notes", "reported_at": at,
			"disposition":                map[string]any{"id": "followed", "follow_up_todo_id": open, "follow_up_todo_ids": []string{open, closed}},
			"owner_abandoned_follow_ups": map[string]any{closed: map[string]any{"id": "decision_1", "todo_id": closed, "question": "Drop it?", "choice": "Yes"}}},
		map[string]any{"id": "asked", "summary": "Needs a decision", "next": "Ask", "source": "notes", "reported_at": at,
			"disposition": map[string]any{"id": "asked", "needs_user_todo_id": open}},
	}})
	must("findings", err)
	must("supervise row_findings", database.PutTodoSupervision(ctx, db.TodoSupervisionRow{TodoID: "row_findings", Supervisor: "conv1", State: "working", UpdatedAt: at, InvestigationFindings: findings}))
	add(db.TodoRow{ID: "row_brief", Title: "Told apart from it"})
	brief, err := json.Marshal(map[string]any{"id": "brief_1", "created_at": at, "started_by": "owner", "goal": "Brief", "done_when": []string{"Done"},
		"distinct_from": []map[string]string{{"todo_id": open, "reason": "Another subject"}}})
	must("brief", err)
	_, err = database.CreateTaskBrief(ctx, db.TaskBriefRow{ID: "brief_1", CreatedAt: at, UpdatedAt: at, Brief: brief})
	must("create brief", err)
	_, err = database.LinkTaskBriefTodo(ctx, db.TaskBriefTodoRow{TodoID: "row_brief", BriefID: "brief_1", LinkedAt: at})
	must("link brief", err)

	svc := assistant.New(assistant.Options{ID: "assistant", Hub: rowNamesHub{}, Store: func() assistant.Store { return store }, Modules: []modapi.Module{}})
	get := func(role, path string) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set(assistant.RoleHeader, role)
		w := httptest.NewRecorder()
		svc.ServeHTTP(w, r)
		var out map[string]any
		must(path, json.Unmarshal(w.Body.Bytes(), &out))
		return w.Code, out
	}
	if code, _ := get("extension", "/api/v1/todos/"+open); code != http.StatusNotFound {
		t.Fatalf("the to-do the rows name is shown to extensions: %d", code)
	}
	// names are the paths of v that hold the id or the title of either to-do the rows name.
	var names func(path string, v any, out map[string]bool)
	names = func(path string, v any, out map[string]bool) {
		switch v := v.(type) {
		case map[string]any:
			for key, field := range v {
				if key == open || key == closed {
					key = "<id>"
					out[path+"."+key] = true
				}
				names(path+"."+key, field, out)
			}
		case []any:
			for _, element := range v {
				names(path+"[]", element, out)
			}
		case string:
			if slices.ContainsFunc([]string{open, closed, openTitle, closedTitle}, func(s string) bool { return strings.Contains(v, s) }) {
				out[path] = true
			}
		}
	}
	const items = ".supervision.investigation_findings.items[]"
	findingNames := []string{items + ".disposition.follow_up_todo_id", items + ".disposition.follow_up_todo_ids[]", items + ".disposition.needs_user_todo_id",
		items + ".owner_abandoned_follow_ups.<id>", items + ".owner_abandoned_follow_ups.<id>.todo_id"}
	// what the owner's app reads on the row and, for the Core detail, on the task
	wants := map[string][2][]string{
		"row_after":      {{".prerequisites[].title", ".prerequisites[].todo_id"}, nil},
		"row_split":      {{".split_from"}, nil},
		"row_covered":    {{".covered_by"}, nil},
		"row_superseded": {{".view.line.args.todo_id", ".view.line.args.todo_title"}, nil},
		"row_handoff": {{".primary_wait.handoff_todo_id", ".primary_wait.todo_id", ".primary_wait.waiting_on", ".supervision.parked.handoff.title",
			".supervision.parked.handoff.todo_id", ".supervision.reviews[].handoff.target.title", ".supervision.reviews[].handoff.target.todo_id",
			".wait.handoff_todo_id", ".wait.waiting_on"},
			{".supervision.parked.handoff.title", ".supervision.parked.handoff.todo_id", ".supervision.reviews[].handoff.target.title", ".supervision.reviews[].handoff.target.todo_id"}},
		"row_follow_up": {{".supervision.reviews[].follow_up_todo_id"}, {".supervision.reviews[].follow_up_todo_id"}},
		"row_merged":    {{".cancelled_reason", ".done_reason", ".merged_into"}, {".cancelled_reason", ".done_reason"}},
		"row_findings":  {findingNames, findingNames},
		"row_brief":     {{".brief.distinct_from[].todo_id"}, {".brief.distinct_from[].todo_id"}},
	}
	listed := func(role string) map[string]any {
		t.Helper()
		_, out := get(role, "/api/v1/todos")
		rows := map[string]any{}
		for _, row := range out["todos"].([]any) {
			rows[row.(map[string]any)["id"].(string)] = row
		}
		return rows
	}
	owner, extension := listed("full"), listed("extension")
	for id, want := range wants {
		for i, route := range []string{"/api/v1/todos/" + id, "/api/v1/tasks/" + id} {
			key := []string{"todo", "task"}[i]
			_, full := get("full", route)
			_, scoped := get("extension", route)
			reads := map[string][2]any{route: {full[key], scoped[key]}}
			if i == 0 {
				reads["the list's "+id] = [2]any{owner[id], extension[id]}
			}
			for what, read := range reads {
				whole, kept := map[string]bool{}, map[string]bool{}
				names("", read[0], whole)
				names("", read[1], kept)
				delete(whole, ".covered_by_title") // only the owner's list fills it
				if got := slices.Sorted(maps.Keys(whole)); !slices.Equal(got, want[i]) {
					t.Errorf("%s: the owner's app reads the name at %q, want %q", what, got, want[i])
				}
				if len(kept) != 0 {
					t.Errorf("%s: the extension reads the name at %q", what, slices.Sorted(maps.Keys(kept)))
				}
			}
		}
	}
	// The row still says what it waits for and why it closed, without the name.
	at0 := func(v any, path ...string) any {
		for _, key := range path {
			m, ok := v.(map[string]any)
			if !ok {
				return nil
			}
			v = m[key]
		}
		return v
	}
	if got := at0(extension["row_handoff"], "wait", "waiting_on"); got != "Related to-do" {
		t.Errorf("the wait reads %v, want the words for a to-do it does not name", got)
	}
	if got := at0(extension["row_handoff"], "wait", "kind"); got != "todo_handoff" {
		t.Errorf("the wait's kind = %v", got)
	}
	if line := at0(extension["row_superseded"], "view", "line"); fmt.Sprint(line) != "map[key:superseded]" {
		t.Errorf("the superseded line = %v, want its key alone", line)
	}
	if list, _ := at0(extension["row_after"], "prerequisites").([]any); len(list) != 1 || at0(list[0], "title") != "Related to-do" || at0(list[0], "todo_id") != "" {
		t.Errorf("the prerequisite = %v, want it counted without its name", list)
	}
}
