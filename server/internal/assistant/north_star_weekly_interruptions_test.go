//go:build !assistant_shard || assistant_schedule

package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/northstar"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

func northStarWeeklyDB(t *testing.T) (*Service, *db.DB, *db.DB, string) {
	t.Helper()
	s, manager, dsn := northStarDBOn(t, newMigratedDatabase(t, db.AllSets))
	hub, err := db.Open(context.Background(), dsn, db.HubSet)
	mustDo(t, err)
	t.Cleanup(hub.Close)
	return s, manager, hub, dsn
}

func northStarWeeklyFindRow(rows []northStarRowOut, id string) *northStarRowOut {
	for i := range rows {
		if rows[i].ID == id {
			return &rows[i]
		}
	}
	return nil
}

func setNorthStarWeeklyOwnConfig(t *testing.T, body string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PERSONA_HOME", home)
	dir := filepath.Join(home, "managers", "assistant")
	mustDo(t, os.MkdirAll(dir, 0o700))
	mustDo(t, os.WriteFile(filepath.Join(dir, "manager.json"), []byte(body), 0o600))
}

// Every timestamp contributes once to every weekly row. Private marker strings belong
// in the source tables only, including the fields that a read-only report must omit.
func seedWeeklyRows(t *testing.T, database *db.DB, instants []time.Time) {
	t.Helper()
	ctx := context.Background()
	setNorthStarWeeklyOwnConfig(t, `{"agents":{"review":{"launcher":"fixture"},"dispatch":{"enabled":true}}}`)
	mustDo(t, database.PutSetting(ctx, northstar.RecordingStartKey, northstar.RecordingStart{At: instants[0].AddDate(0, 0, -40), Build: "fixture"}))
	const path = "/synthetic/private/path"
	older := instants[0].AddDate(0, 0, -60)
	mustDo(t, database.PutSetting(ctx, agentArchivesKey, map[string]agentArchive{
		"weekly-private-archive": {Archived: true, Session: proto.Session{UpdatedAt: older}},
	}))
	var dispatches []dispatchTask
	for i, at := range instants {
		prefix := fmt.Sprintf("weekly-private-%d-", i)
		todo := prefix + "todo"
		mustDo(t, database.CreateTodo(ctx, db.TodoRow{ID: todo, Title: prefix + "title",
			CreatedAt: at.Add(-time.Hour), UpdatedAt: at}))
		tasks, err := json.Marshal([]PlanTask{{TodoID: todo, WorkspaceResolved: &TaskWorkspaceResolved{Path: path, Created: true}}})
		mustDo(t, err)
		mustDo(t, database.CreateTaskPlan(ctx, db.TaskPlanRow{ID: prefix + "plan", Conversation: "main-chat",
			Tasks: tasks, State: "started", CreatedAt: at, UpdatedAt: at}))
		run := prefix + "run"
		review, err := json.Marshal(AutoReview{ID: run, State: "clean", StartedAt: at, EndedAt: &at})
		mustDo(t, err)
		mustDo(t, database.PutTodoSupervision(ctx, db.TodoSupervisionRow{TodoID: todo, DoneWhen: []string{}, AutoReview: review}))
		mustDo(t, database.LinkTodoReviewer(ctx, todo, prefix+"machine", prefix+"reviewer", prefix+"title", path, "", run, at))
		_, err = database.LinkTodoAgentWithSource(ctx, todo, prefix+"machine", prefix+"worker", prefix+"title", path, "claude", "", "worker", prefix+"leader", at)
		mustDo(t, err)
		brief := prefix + "brief"
		_, err = database.CreateTaskBrief(ctx, db.TaskBriefRow{ID: brief, Brief: json.RawMessage(`{}`), CreatedAt: at, UpdatedAt: at})
		mustDo(t, err)
		_, err = database.LinkTaskBriefTodo(ctx, db.TaskBriefTodoRow{TodoID: todo, BriefID: brief, Continues: prefix + "previous", LinkedAt: at})
		mustDo(t, err)
		_, _, err = database.ReviewDoneTodo(ctx, todo, prefix+"reason", true, at)
		mustDo(t, err)
		dispatches = append(dispatches, dispatchTask{Session: prefix + "dispatch", Cwd: path, At: at})
		for _, event := range []db.WorkEvent{
			{At: at, MachineID: prefix + "machine", SessionID: "main-chat", Kind: northstar.NotifyEventKind, Detail: map[string]any{"todo": todo}},
			{At: at, MachineID: prefix + "machine", SessionID: "main-chat", Kind: northstar.SendEventKind, Detail: map[string]any{
				"op": "resume", "origin": northstar.OriginManager, "role": northstar.RoleMain, "outcome": northstar.OutcomeFailed, "reason": "conversation_not_found"}},
			{At: at, Kind: todoReopenedEvent, Detail: map[string]any{"todo": todo, "after": 3600}},
		} {
			mustDo(t, database.AddWorkEvent(ctx, event))
		}
	}
	mustDo(t, database.PutSetting(ctx, dispatchSettingKey, dispatches))
}

func TestNorthStarWeeklyInterruptionsPerFinishedTodo(t *testing.T) {
	ctx := context.Background()
	_, database, hub, _ := northStarWeeklyDB(t)
	loc, err := time.LoadLocation("America/New_York")
	mustDo(t, err)
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, loc)
	mustDo(t, database.PutSetting(ctx, northstar.RecordingStartKey, northstar.RecordingStart{At: time.Date(2026, 10, 1, 0, 0, 0, 0, loc), Build: "fixture"}))
	closed := time.Date(2026, 11, 1, 12, 0, 0, 0, loc)
	for i := 0; i < 10; i++ {
		row := db.TodoRow{ID: fmt.Sprintf("todo-%02d", i), Title: "synthetic", DoneAt: &closed, CreatedAt: closed.Add(-time.Hour), UpdatedAt: closed}
		if i == 0 {
			row.Kind = db.KindConcern
			row.DoneBy = db.DoneByReported
		}
		mustDo(t, database.CreateTodo(ctx, row))
	}
	for _, row := range []db.TodoRow{
		{ID: "todo-failed", Title: "synthetic", DoneAt: &closed, StartError: "did not start", CreatedAt: closed.Add(-time.Hour), UpdatedAt: closed},
		{ID: "todo-cancelled", Title: "synthetic", DoneAt: &closed, DoneBy: db.DoneByCancelled, CreatedAt: closed.Add(-time.Hour), UpdatedAt: closed},
		{ID: "todo-cancelled-state", Title: "synthetic", DoneAt: &closed, CreatedAt: closed.Add(-time.Hour), UpdatedAt: closed},
		{ID: "todo-next-day", Title: "synthetic", DoneAt: &now, CreatedAt: now.Add(-time.Hour), UpdatedAt: now},
	} {
		mustDo(t, database.CreateTodo(ctx, row))
	}
	mustDo(t, database.PutTodoSupervision(ctx, db.TodoSupervisionRow{TodoID: "todo-cancelled-state", DoneWhen: []string{}, State: "cancelled"}))

	events := []db.WorkEvent{
		{At: closed, MachineID: "machine", SessionID: "worker", Kind: northstar.NotifyEventKind, Detail: map[string]any{"todo": "todo-00"}},
		{At: closed.Add(time.Minute), MachineID: "machine", SessionID: "worker", Kind: northstar.NotifyEventKind, Detail: map[string]any{"todo": "todo-01"}},
		{At: closed.Add(2 * time.Minute), MachineID: "machine", SessionID: "worker", Kind: northstar.NotifyEventKind, Detail: map[string]any{"todo": "todo-02"}},
		{At: closed.Add(3 * time.Minute), MachineID: "machine", SessionID: "main-chat", Kind: northstar.NotifyEventKind, Detail: map[string]any{}},
		{At: closed.Add(4 * time.Minute), Kind: todoReopenedEvent, Detail: map[string]any{"todo": "todo-00", "after": 86400.0}},
		{At: closed.Add(5 * time.Minute), Kind: todoReopenedEvent, Detail: map[string]any{"todo": "todo-00", "after": 100.0}},
		{At: closed.Add(6 * time.Minute), Kind: todoReopenedEvent, Detail: map[string]any{"todo": "todo-01", "after": 86401.0}},
		{At: closed.Add(7 * time.Minute), Kind: todoReopenedEvent, Detail: map[string]any{"todo": "todo-02", "after": 100.0}},
	}
	for _, event := range events {
		mustDo(t, database.AddWorkEvent(ctx, event))
	}
	for _, prior := range []Todo{
		{ID: "todo-cancelled", DoneAt: &closed, DoneBy: db.DoneByCancelled},
		{ID: "todo-failed", DoneAt: &closed, StartError: "private launcher detail"},
	} {
		retry := closed.Add(time.Hour)
		detail := reopenedDetail(&prior, db.TodoRow{UpdatedAt: retry})
		mustDo(t, database.AddWorkEvent(ctx, db.WorkEvent{At: retry, Kind: todoReopenedEvent, Detail: detail}))
	}

	weekly, err := northStarWeeklyCommand(ctx, database, hub, "2026-11-04", loc.String(), now)
	mustDo(t, err)
	var row *northStarRowOut
	for i := range weekly.Rows {
		if weekly.Rows[i].ID == "interruptions_per_finished_todo" {
			row = &weekly.Rows[i]
		}
	}
	if row == nil || len(row.Cells) != 4 {
		t.Fatalf("interruptions row: %+v", weekly.Rows)
	}
	last, ok := row.Cells[3].(map[string]any)
	if !ok {
		t.Fatalf("last cell has type %T", row.Cells[3])
	}
	want := map[string]any{
		"interruptions":       4,
		"ratio":               0.4,
		"from_tasks":          3,
		"share_from_tasks":    0.75,
		"reopened_within_24h": 2,
		"n":                   10,
	}
	for key, value := range want {
		if last[key] != value {
			t.Errorf("%s = %#v, want %#v (cell %+v)", key, last[key], value, last)
		}
	}
	early, ok := row.Cells[0].(map[string]any)
	if !ok || early["n"] != 0 || early["ratio"] != "too few" {
		t.Errorf("fewer than ten finished todos produced a ratio: %+v", row.Cells[0])
	}
	dailyTotal, dailyTasks := 0, 0
	for day := 0; day < 7; day++ {
		date := time.Date(2026, 10, 28, 0, 0, 0, 0, loc).AddDate(0, 0, day).Format(time.DateOnly)
		ns, err := northstar.CommandDay(ctx, database, hub, date, "", loc.String(), now)
		mustDo(t, err)
		dailyTotal += ns.Interruptions.Total
		for _, category := range ns.Interruptions.Categories {
			dailyTasks += category.BySource[northstar.FromTask]
		}
	}
	if dailyTotal != 4 || dailyTasks != 3 || last["interruptions"] != dailyTotal || last["from_tasks"] != dailyTasks {
		t.Errorf("weekly cell %+v, seven daily reads total %d tasks %d", last, dailyTotal, dailyTasks)
	}
}
