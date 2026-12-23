package lifecycle

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
)

func TestEnsureRecordingSourceTodoDeletedReplayKeepsClaimedIDPG(t *testing.T) {
	base := os.Getenv(dbtest.Env)
	if base == "" {
		t.Skip(dbtest.Env + " not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	own, done, err := dbtest.Own(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(done)
	store, err := db.Open(ctx, own, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	const sourceKey = "rec-pg-deleted:1:a1"
	first, created, deleted, err := EnsureRecordingSourceTodo(ctx, store, sourceKey, "Title", "", "", "")
	if err != nil || !created || deleted || !strings.HasPrefix(first.ID, "todo_") {
		t.Fatalf("first ensure: row=%+v created=%v deleted=%v err=%v", first, created, deleted, err)
	}
	if err := store.DeleteTodo(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	replay, created, deleted, err := EnsureRecordingSourceTodo(ctx, store, sourceKey, "Title", "", "", "")
	if err != nil || created || !deleted || replay.ID != first.ID {
		t.Fatalf("deleted replay: row=%+v created=%v deleted=%v err=%v, want id %q",
			replay, created, deleted, err, first.ID)
	}
}
