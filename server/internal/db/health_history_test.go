package db

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func TestHealthStrengthHistoryIncludesUndoAndWorkoutContext(t *testing.T) {
	d, ctx := open(t), context.Background()
	at := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	exercise := assistantwire.StrengthExercise{ID: "00000000-0000-4000-8000-000000000101", Name: "Synthetic press", WeightRule: "stack"}
	if _, _, err := d.HealthStrengthExerciseSave(ctx, exercise); err != nil {
		t.Fatal(err)
	}
	sets := []assistantwire.StrengthSet{
		{ID: "00000000-0000-4000-8000-000000000201", ExerciseID: exercise.ID, Weight: 40, Reps: 10, At: at.Add(10 * time.Minute)},
		{ID: "00000000-0000-4000-8000-000000000202", ExerciseID: exercise.ID, Weight: 35, Reps: 12, At: at.Add(11 * time.Minute)},
		{ID: "00000000-0000-4000-8000-000000000203", ExerciseID: exercise.ID, Weight: 30, Reps: 14, At: at.Add(12 * time.Minute)},
		{ID: "00000000-0000-4000-8000-000000000204", ExerciseID: exercise.ID, Weight: 20, Reps: 20, At: at.Add(48 * time.Hour)},
	}
	if _, err := d.HealthStrengthSetAdd(ctx, sets); err != nil {
		t.Fatal(err)
	}
	workout := assistantwire.StrengthWorkout{ID: "00000000-0000-4000-8000-000000000301", Start: at, End: at.Add(time.Hour), Report: json.RawMessage(`{}`)}
	if _, err := d.HealthStrengthWorkoutAdd(ctx, workout); err != nil {
		t.Fatal(err)
	}
	undone, _, err := d.HealthStrengthSetUndo(ctx, sets[1].ID)
	if err != nil || undone == nil || undone.DeletedAt == nil {
		t.Fatalf("undo: %+v %v", undone, err)
	}

	var seenWorkout, seenUndo, seenUnlinked bool
	var after int64
	pages := 0
	for {
		page, err := d.HealthStrengthHistory(ctx, after, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		pages++
		if pages > 20 {
			t.Fatal("pagination did not reach the end")
		}
		for _, row := range page {
			if row.Seq <= after {
				t.Fatalf("cursor did not advance: after=%d row=%d", after, row.Seq)
			}
			if row.ExerciseName != exercise.Name {
				t.Fatalf("exercise name = %q, want %q", row.ExerciseName, exercise.Name)
			}
			if row.WorkoutID != nil && *row.WorkoutID == workout.ID {
				seenWorkout = true
				if row.WorkoutStart.IsZero() || !row.WorkoutStart.Equal(workout.Start) || row.WorkoutEnd.IsZero() {
					t.Fatalf("workout window missing: %+v", row)
				}
			}
			if row.WorkoutID == nil {
				if !row.WorkoutStart.IsZero() || !row.WorkoutEnd.IsZero() {
					t.Fatalf("unlinked set has a workout window: %+v", row)
				}
				if row.ID == sets[3].ID {
					seenUnlinked = true
				}
			}
			if row.ID == sets[1].ID && row.DeletedAt != nil {
				seenUndo = true
			}
		}
		after = page[len(page)-1].Seq
	}
	if pages < 2 || !seenWorkout || !seenUndo || !seenUnlinked {
		t.Fatalf("pages=%d workout=%v undo=%v unlinked=%v", pages, seenWorkout, seenUndo, seenUnlinked)
	}
	var installations int
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM plugins`).Scan(&installations); err != nil {
		t.Fatal(err)
	}
	if installations != 0 {
		t.Fatalf("test unexpectedly installed %d plugins", installations)
	}
}

// The legacy rows have no installation column, but this exercises the lifecycle states named by #38977 with a real
// plugin row: present, disabled and uninstalled with retained storage. The read result must be identical in each.
func TestHealthHistoryReadsThroughDisableAndRetainedUninstall(t *testing.T) {
	d, ctx := open(t), context.Background()
	row, scope := storageFixture(t, d, "health-history-lifecycle")
	cleanupStorageFixture(t, d, row.ID)
	if _, err := d.ExtensionStorage(ctx, scope, fixtureInitial(), fixtureStorageUpdate("kept")); err != nil {
		t.Fatal(err)
	}
	seed := intakeRow(72)
	if _, _, err := d.HealthIntakeAdd(ctx, seed); err != nil {
		t.Fatal(err)
	}
	read := func(stage string) {
		t.Helper()
		rows, err := d.HealthIntakeChanges(ctx, 0, 10)
		if err != nil || len(rows) != 1 || rows[0].ID != seed.ID {
			t.Fatalf("%s: rows=%+v err=%v", stage, rows, err)
		}
	}
	read("installed")
	if _, err := d.pool.Exec(ctx, `UPDATE plugins SET enabled=false WHERE id=$1`, row.ID); err != nil {
		t.Fatal(err)
	}
	read("disabled")
	if err := d.DeleteExtensionRecordRetainingData(ctx, row, true); err != nil {
		t.Fatal(err)
	}
	read("uninstalled with retained data")
	var retained int
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM extension_storage_spaces WHERE retained AND extension_key=$1`, row.ID).Scan(&retained); err != nil {
		t.Fatal(err)
	}
	if retained != 1 {
		t.Fatalf("retained spaces = %d, want 1", retained)
	}
}

func TestHealthHistoryQueriesDoNotWrite(t *testing.T) {
	d, ctx := open(t), context.Background()
	row := intakeRow(71)
	if _, _, err := d.HealthIntakeAdd(ctx, row); err != nil {
		t.Fatal(err)
	}
	var before int64
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM health_intake`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := d.HealthStrengthHistory(ctx, 0, 10); err != nil {
			t.Fatal(err)
		}
		if _, err := d.HealthIntakeChanges(ctx, 0, 10); err != nil {
			t.Fatal(err)
		}
		if _, err := d.HealthArchiveChanges(ctx, 0, 10, nil); err != nil {
			t.Fatal(err)
		}
	}
	var after int64
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM health_intake`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before != after || before != 1 {
		t.Fatalf("read queries changed rows: before=%d after=%d", before, after)
	}
}
