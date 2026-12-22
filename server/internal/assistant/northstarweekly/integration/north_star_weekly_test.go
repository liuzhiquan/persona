package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/archiveread"
	"github.com/nwverse/persona/server/internal/assistant/dbpools/pooltest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

const (
	settingsKey        = "assistant"
	agentArchivesKey   = "sessions.archived"
	dispatchSettingKey = "agents.dispatch.tasks"
	dispatchKeepMost   = 200
	sourceReview       = "review"
	todoReopenedEvent  = "todo_reopened"
	workspaceNew       = assistantwire.WorkspaceModeNew
	workspaceExisting  = assistantwire.WorkspaceModeExisting
	workspaceNone      = assistantwire.WorkspaceModeNone
)

type dispatchTask struct {
	FromMachine string    `json:"from_machine"`
	FromSession string    `json:"from_session"`
	Machine     string    `json:"machine"`
	Session     string    `json:"session"`
	Cwd         string    `json:"cwd,omitempty"`
	Title       string    `json:"title,omitempty"`
	At          time.Time `json:"at"`
}

type agentArchive = archiveread.Record

type PlanTask = assistant.PlanTask
type TaskWorkspace = assistant.TaskWorkspace
type TaskWorkspaceResolved = assistant.TaskWorkspaceResolved
type AutoReview = assistant.AutoReview

type weeklyNorthStar struct {
	ReadingDay string            `json:"reading_day"`
	TimeZone   string            `json:"time_zone"`
	Weeks      []northStarWeek   `json:"weeks"`
	Rows       []northStarRowOut `json:"rows"`
}

type northStarWeek struct {
	Start string `json:"start"`
	End   string `json:"end"`

	since time.Time
	until time.Time
}

type northStarRowOut struct {
	ID       string `json:"id"`
	Cells    []any  `json:"cells,omitempty"`
	Snapshot any    `json:"snapshot,omitempty"`
}

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func northStarWeeklyDB(t *testing.T) (*db.DB, *db.DB, *db.DB, string) {
	t.Helper()
	return northStarWeeklyDBMode(t, false)
}

func northStarWeeklyFreshDB(t *testing.T) (*db.DB, *db.DB, *db.DB, string) {
	t.Helper()
	return northStarWeeklyDBMode(t, true)
}

func northStarWeeklyDBMode(t *testing.T, fresh bool) (*db.DB, *db.DB, *db.DB, string) {
	t.Helper()
	ctx := context.Background()
	dsn := pooltest.Migrated(t, db.AllSets, fresh)
	manager, err := db.Open(ctx, dsn, db.ManagerSet)
	mustDo(t, err)
	t.Cleanup(manager.Close)
	hub, err := db.Open(ctx, dsn, db.HubSet)
	mustDo(t, err)
	t.Cleanup(hub.Close)
	// northStarDBOn gave the root fixture these roles and its default zone. Write the profile directly: the weekly
	// command only reads it, so these tests do not need a running Service.
	mustDo(t, manager.PutSetting(ctx, settingsKey, assistant.Settings{
		Timezone: "Asia/Shanghai",
		Main:     "main-chat",
		Leaders:  []string{"dot-chat"},
	}))
	return manager, manager, hub, dsn
}

func setSettings(t *testing.T, database *db.DB, fn func(*assistant.Settings)) {
	t.Helper()
	ctx := context.Background()
	var settings assistant.Settings
	_, err := database.Setting(ctx, settingsKey, &settings)
	mustDo(t, err)
	fn(&settings)
	mustDo(t, database.PutSetting(ctx, settingsKey, settings))
}

func refusedAsReadOnly(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "25006"
}

func northStarWeeklyCommand(ctx context.Context, manager, hub *db.DB, date, tz string, now time.Time) (weeklyNorthStar, error) {
	report, err := assistant.NorthStarWeeklyAt(ctx, manager, hub, date, tz, now)
	if err != nil {
		return weeklyNorthStar{}, err
	}
	out := weeklyNorthStar{
		ReadingDay: report.ReadingDay(),
		TimeZone:   report.TimeZone(),
		Weeks:      make([]northStarWeek, len(report.Weeks())),
		Rows:       make([]northStarRowOut, len(report.Rows())),
	}
	for i, week := range report.Weeks() {
		out.Weeks[i] = northStarWeek{Start: week.Start(), End: week.End(), since: week.Since(), until: week.Until()}
	}
	for i, row := range report.Rows() {
		out.Rows[i] = northStarRowOut{ID: row.ID(), Cells: row.Cells(), Snapshot: row.Snapshot()}
	}
	return out, nil
}

func TestNorthStarWeeklyCommandEndsAtReadingDayAcrossClockChange(t *testing.T) {
	_, _, _, dsn := northStarWeeklyDB(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PERSONA_HOME", home)
	t.Setenv("PERSONA_DATABASE_URL", dsn)
	var stdout, stderr bytes.Buffer
	err := assistant.NorthStarCommand(context.Background(), []string{
		"--weekly", "--date", "2026-11-04", "--tz", "America/New_York",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("weekly readout failed: %v (%s)", err, stderr.String())
	}
	var out struct {
		ReadingDay string `json:"reading_day"`
		TimeZone   string `json:"time_zone"`
		Weeks      []struct {
			Start string `json:"start"`
			End   string `json:"end"`
		} `json:"weeks"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("weekly output is not JSON: %v\n%s", err, stdout.String())
	}
	if out.ReadingDay != "2026-11-04" || out.TimeZone != "America/New_York" {
		t.Fatalf("reading context: %+v", out)
	}
	want := [][2]string{
		{"2026-10-07", "2026-10-13"},
		{"2026-10-14", "2026-10-20"},
		{"2026-10-21", "2026-10-27"},
		{"2026-10-28", "2026-11-03"},
	}
	if len(out.Weeks) != len(want) {
		t.Fatalf("got %d weeks, want %d: %+v", len(out.Weeks), len(want), out.Weeks)
	}
	for i, week := range out.Weeks {
		if week.Start != want[i][0] || week.End != want[i][1] {
			t.Errorf("week %d = %s..%s, want %s..%s", i, week.Start, week.End, want[i][0], want[i][1])
		}
	}
}
