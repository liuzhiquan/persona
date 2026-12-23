package db

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceTodoConcurrentCreationAndScopeIsolation(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	now := time.Now().UTC()
	var created atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	ids := make(chan string, 32)
	for i := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			row, inserted, err := d.CreateSourceTodo(ctx, "owner-A/extension-A", "connector-A", "message-42", TodoRow{ID: fmt.Sprintf("source_todo_%d", i), Title: "Follow up", CreatedAt: now, UpdatedAt: now})
			if err != nil {
				t.Errorf("create: %v", err)
				return
			}
			if inserted {
				created.Add(1)
			}
			if row.Kind != "" || row.PlanID != "" || row.PartOf != "" || row.Origin != "" {
				t.Errorf("not an ordinary personal to-do: %+v", row)
			}
			ids <- row.ID
		}()
	}
	close(start)
	wg.Wait()
	close(ids)
	if created.Load() != 1 {
		t.Fatalf("created %d, want 1", created.Load())
	}
	var id string
	for got := range ids {
		if id == "" {
			id = got
		}
		if got != id {
			t.Fatalf("different ids: %s / %s", id, got)
		}
	}
	for i, scope := range []string{"owner-B/extension-A", "owner-A/extension-B"} {
		row, inserted, err := d.CreateSourceTodo(ctx, scope, "connector-A", "message-42", TodoRow{ID: fmt.Sprintf("scoped_%d", i), Title: "Other scope", CreatedAt: now, UpdatedAt: now})
		if err != nil || !inserted || row.ID == id {
			t.Fatalf("scope isolation: %+v %v %v", row, inserted, err)
		}
	}
	row, inserted, err := d.CreateSourceTodo(ctx, "owner-A/extension-A", "connector-B", "message-42", TodoRow{ID: "other_source", Title: "Other source", CreatedAt: now, UpdatedAt: now})
	if err != nil || !inserted || row.ID == id {
		t.Fatalf("source isolation: %+v %v %v", row, inserted, err)
	}
	var count int
	if err := d.pool.QueryRow(ctx, "SELECT count(*) FROM todos").Scan(&count); err != nil || count != 4 {
		t.Fatalf("rows=%d err=%v", count, err)
	}
}

func TestSourceTodoRollbackAndDeletedReplay(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	now := time.Now().UTC()
	bad := TodoRow{ID: "bad", Title: "Invalid", ItemType: "invalid", CreatedAt: now, UpdatedAt: now}
	if _, _, err := d.CreateSourceTodo(ctx, "owner", "connector-A", "message-42", bad); err == nil {
		t.Fatal("invalid row accepted")
	}
	good := TodoRow{ID: "good", Title: "Original", CreatedAt: now, UpdatedAt: now}
	row, created, err := d.CreateSourceTodo(ctx, "owner", "connector-A", "message-42", good)
	if err != nil || !created {
		t.Fatalf("claim was not rolled back: %+v %v %v", row, created, err)
	}
	good.ID = "replacement"
	good.Title = "Changed"
	row, created, err = d.CreateSourceTodo(ctx, "owner", "connector-A", "message-42", good)
	if err != nil || created || row.ID != "good" || row.Title != "Original" {
		t.Fatalf("replay changed original: %+v %v %v", row, created, err)
	}
	if _, err := d.pool.Exec(ctx, "DELETE FROM todos WHERE id='good'"); err != nil {
		t.Fatal(err)
	}
	row, created, err = d.CreateSourceTodo(ctx, "owner", "connector-A", "message-42", good)
	if err != ErrTodoNotFound || created || row.ID != "good" {
		t.Fatalf("deleted replay: row=%+v created=%v err=%v, want claimed id good", row, created, err)
	}
}

// TestSourceTodoLegacyClaimSameTransactionAndDeleteReplay covers the recording migration: an existing deterministic
// todo_mtg_/todo_day_ row is claimed (not duplicated), a missing legacy row commits the claim and reports the deleted
// sentinel, and every later replay keeps reporting deletion without inserting a replacement.
func TestSourceTodoLegacyClaimSameTransactionAndDeleteReplay(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	now := time.Now().UTC()
	legacy := TodoRow{ID: "todo_mtg_0123456789abcdef", Title: "Original action", CreatedAt: now, UpdatedAt: now}
	if err := d.CreateTodo(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	fresh := TodoRow{ID: "todo_fresh_should_not_exist", Title: "Replacement", CreatedAt: now, UpdatedAt: now}
	row, created, err := d.CreateSourceTodoWithOptions(ctx, "recording", "recording.action", "rec:2:a1", fresh,
		CreateSourceTodoOptions{PriorTodoID: legacy.ID})
	if err != nil || created || row.ID != legacy.ID || row.Title != "Original action" {
		t.Fatalf("legacy claim: row=%+v created=%v err=%v", row, created, err)
	}
	var count int
	if err := d.pool.QueryRow(ctx, "SELECT count(*) FROM todos WHERE id='todo_fresh_should_not_exist'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("fresh replacement inserted: count=%d err=%v", count, err)
	}
	// Replaying with a different proposed id returns the claimed legacy row and never writes the new one.
	fresh.ID = "todo_other_replay_id"
	row, created, err = d.CreateSourceTodoWithOptions(ctx, "recording", "recording.action", "rec:2:a1", fresh,
		CreateSourceTodoOptions{PriorTodoID: legacy.ID})
	if err != nil || created || row.ID != legacy.ID {
		t.Fatalf("replay: row=%+v created=%v err=%v", row, created, err)
	}

	if err := d.DeleteTodo(ctx, legacy.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, created, err = d.CreateSourceTodoWithOptions(ctx, "recording", "recording.action", "rec:2:a1", fresh,
			CreateSourceTodoOptions{PriorTodoID: legacy.ID})
		if !errors.Is(err, ErrTodoNotFound) || created {
			t.Fatalf("deleted replay: created=%v err=%v, want ErrTodoNotFound", created, err)
		}
	}
	if err := d.pool.QueryRow(ctx, "SELECT count(*) FROM todos WHERE id=$1", legacy.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("deleted row resurrected: count=%d err=%v", count, err)
	}

	// A legacy id that was already deleted before the first claim still commits the source claim, so the first and
	// later attempts agree on deleted and no replacement appears.
	gone := "todo_day_fedcba9876543210"
	_, created, err = d.CreateSourceTodoWithOptions(ctx, "recording", "recording.action", "day:1:a2", fresh,
		CreateSourceTodoOptions{PriorTodoID: gone})
	if !errors.Is(err, ErrTodoNotFound) || created {
		t.Fatalf("already-deleted first claim: created=%v err=%v", created, err)
	}
	var claimed string
	if err := d.pool.QueryRow(ctx, `SELECT todo_id FROM todo_source_keys
        WHERE scope='recording' AND source='recording.action' AND source_key='day:1:a2'`).Scan(&claimed); err != nil {
		t.Fatal(err)
	}
	if claimed != gone {
		t.Fatalf("claim points at %q, want %q", claimed, gone)
	}
}
