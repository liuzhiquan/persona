package db

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// Health history's narrow, unbound legacy read adapter (#38977). These methods only SELECT the tables the Health
// module used. They never inspect a plugin installation, start a runtime, acquire a writer lease or write a row:
// an installation is not what makes these records readable, and uninstalling or disabling the module must not hide
// them. A later ownership transfer may replace the source behind the manager's history entry; until then these are
// the unclaimed rows.

// HealthStrengthHistory lists the latest state of each changed strength set after seq, including undo tombstones,
// in commit order. The exercise name and workout window are read with the set so a page or export does not need the
// module's catalog routes.
func (d *DB) HealthStrengthHistory(ctx context.Context, after int64, limit int) ([]assistantwire.HealthStrengthHistoryRow, error) {
	rows, err := d.pool.Query(ctx, `SELECT s.id::text, s.exercise_id::text, coalesce(e.name, ''), s.weight::double precision,
		s.reps, s.warmup, s.at, s.workout_id::text, s.draft_id::text, s.seq, s.created_at, s.deleted_at,
		w.start_at, w.end_at
		FROM health_strength_sets s
		LEFT JOIN health_strength_exercises e ON e.id = s.exercise_id
		LEFT JOIN health_strength_workouts w ON w.id = s.workout_id
		WHERE s.seq > $1 ORDER BY s.seq LIMIT $2`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []assistantwire.HealthStrengthHistoryRow{}
	for rows.Next() {
		var v assistantwire.HealthStrengthHistoryRow
		var workoutStart, workoutEnd *time.Time
		if err := rows.Scan(&v.ID, &v.ExerciseID, &v.ExerciseName, &v.Weight, &v.Reps, &v.Warmup, &v.At,
			&v.WorkoutID, &v.DraftID, &v.Seq, &v.CreatedAt, &v.DeletedAt, &workoutStart, &workoutEnd); err != nil {
			return nil, err
		}
		// A set without a linked workout has no window; zero time is omitted from the wire object.
		if workoutStart != nil {
			v.WorkoutStart = workoutStart.UTC()
		}
		if workoutEnd != nil {
			v.WorkoutEnd = workoutEnd.UTC()
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
