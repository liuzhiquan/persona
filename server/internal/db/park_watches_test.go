package db

import (
	"encoding/json"
	"testing"
	"time"
)

func TestParkWatchLeaseRoundAndApproval(t *testing.T) {
	d := open(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := d.CreateTodo(ctx, TodoRow{ID: "watch-task", Title: "Monitor build", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	r := ParkWatchRow{TodoID: "watch-task", ParkAt: now, Machine: "computer", Command: "gh run list", Condition: json.RawMessage(`{"trigger":"changed"}`), Until: now.Add(time.Hour), NextAt: now}
	if err := d.PutParkWatch(ctx, r); err != nil {
		t.Fatal(err)
	}
	claimed, err := d.ClaimParkWatches(ctx, now)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	if duplicate, err := d.ClaimParkWatches(ctx, now); err != nil || len(duplicate) != 0 {
		t.Fatal("concurrent claim duplicated execution", err)
	}
	// A new manager can reclaim the abandoned lease, while the old result is rejected.
	recovered, err := d.ClaimParkWatches(ctx, now.Add(4*time.Minute))
	if err != nil || len(recovered) != 1 {
		t.Fatal("abandoned lease lost", err)
	}
	old := claimed[0]
	old.Observation = json.RawMessage(`{"baseline":"old"}`)
	old.NextAt = now.Add(5 * time.Minute)
	if changed, err := d.FinishParkWatch(ctx, old); err != nil || changed {
		t.Fatal("old lease overwrote recovered job", err)
	}
	current := recovered[0]
	current.Observation = json.RawMessage(`{"baseline":"new"}`)
	current.NextAt = now.Add(5 * time.Minute)
	current.WakeKey = "hit@hash"
	if changed, err := d.FinishParkWatch(ctx, current); err != nil || !changed {
		t.Fatal("result not persisted", err)
	}
	if err := d.PutParkWatch(ctx, r); err != nil {
		t.Fatal(err)
	}
	again, err := d.ClaimParkWatches(ctx, now.Add(6*time.Minute))
	if err != nil || len(again) != 1 || again[0].WakeKey != "hit@hash" || string(again[0].Observation) != `{"baseline": "new"}` {
		t.Fatalf("restart reset result: %+v %v", again, err)
	}
	if ok, err := d.ControlParkWatch(ctx, r.TodoID, r.ParkAt, true, now); err != nil || !ok {
		t.Fatal("stop failed", err)
	}
	if changed, err := d.FinishParkWatch(ctx, again[0]); err != nil || changed {
		t.Fatal("in-flight result survived stop", err)
	}
	if err := d.ApproveParkWatch(ctx, "computer", "gh run list", "owner-approval", now); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		machine, command string
		want             bool
	}{{"computer", "gh run list", true}, {"other", "gh run list", false}, {"computer", "gh run list ", false}} {
		got, err := d.ParkWatchApproved(ctx, tc.machine, tc.command)
		if err != nil || got != tc.want {
			t.Fatal("approval scope widened", err)
		}
	}
}

// A check queued while another sweep holds the lease (ControlParkWatch moving next_at) is not written over when that
// sweep finishes; with nothing queued, and for a hit, a stop or a lease another sweep took over, it is as before.
func TestParkWatchCheckQueuedDuringALeaseSurvivesItsFinish(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	queued, scheduled := now.Add(time.Second), now.Add(5*time.Minute)
	leased := func(t *testing.T) (*DB, ParkWatchRow) {
		d := open(t)
		ctx := t.Context()
		if err := d.CreateTodo(ctx, TodoRow{ID: "watch-task", Title: "Monitor build", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		r := ParkWatchRow{TodoID: "watch-task", ParkAt: now, Machine: "computer", Command: "gh run list", Condition: json.RawMessage(`{"trigger":"changed"}`), Until: now.Add(time.Hour), NextAt: now}
		if err := d.PutParkWatch(ctx, r); err != nil {
			t.Fatal(err)
		}
		claimed, err := d.ClaimParkWatches(ctx, now)
		if err != nil || len(claimed) != 1 || !claimed[0].ClaimedNextAt.Equal(now) {
			t.Fatalf("claim: %+v %v", claimed, err)
		}
		return d, claimed[0]
	}
	due := func(t *testing.T, d *DB, at time.Time) []ParkWatchRow {
		rows, err := d.ClaimParkWatches(t.Context(), at)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	queue := func(t *testing.T, d *DB, r ParkWatchRow, stop bool) {
		if ok, err := d.ControlParkWatch(t.Context(), r.TodoID, r.ParkAt, stop, queued); err != nil || !ok {
			t.Fatal("control refused", err)
		}
	}
	finish := func(t *testing.T, d *DB, r ParkWatchRow, want bool) {
		r.Observation, r.NextAt = json.RawMessage(`{"baseline":"checked"}`), scheduled
		if changed, err := d.FinishParkWatch(t.Context(), r); err != nil || changed != want {
			t.Fatalf("finish changed %t, want %t (%v)", changed, want, err)
		}
	}

	t.Run("queued_check_kept", func(t *testing.T) {
		d, r := leased(t)
		queue(t, d, r, false)
		finish(t, d, r, true)
		if rows := due(t, d, queued); len(rows) != 1 || !rows[0].NextAt.Equal(queued) || string(rows[0].Observation) != `{"baseline": "checked"}` {
			t.Fatalf("the queued check was written over by the finished one's schedule: %+v", rows)
		}
	})
	t.Run("nothing_queued_keeps_the_schedule", func(t *testing.T) {
		d, r := leased(t)
		finish(t, d, r, true)
		if rows := due(t, d, scheduled.Add(-time.Second)); len(rows) != 0 {
			t.Fatalf("due before its schedule: %+v", rows)
		}
		if rows := due(t, d, scheduled); len(rows) != 1 || !rows[0].NextAt.Equal(scheduled) {
			t.Fatalf("schedule lost: %+v", rows)
		}
	})
	t.Run("hit_kept", func(t *testing.T) {
		d, r := leased(t)
		queue(t, d, r, false)
		r.WakeKey = "hit@hash"
		finish(t, d, r, true)
		if rows := due(t, d, queued); len(rows) != 1 || rows[0].WakeKey != "hit@hash" {
			t.Fatalf("hit lost: %+v", rows)
		}
	})
	t.Run("stop_during_the_lease_wins", func(t *testing.T) {
		d, r := leased(t)
		queue(t, d, r, true)
		finish(t, d, r, false)
		if rows := due(t, d, scheduled); len(rows) != 0 {
			t.Fatalf("a stopped watch came due again: %+v", rows)
		}
	})
	t.Run("lease_taken_over_rejects_the_old_finish", func(t *testing.T) {
		d, old := leased(t)
		recovered := due(t, d, now.Add(4*time.Minute))
		if len(recovered) != 1 {
			t.Fatalf("abandoned lease not recovered: %+v", recovered)
		}
		queue(t, d, old, false)
		finish(t, d, old, false)
		finish(t, d, recovered[0], true)
		if rows := due(t, d, queued); len(rows) != 1 || !rows[0].NextAt.Equal(queued) {
			t.Fatalf("the queued check was lost after a takeover: %+v", rows)
		}
	})
}
