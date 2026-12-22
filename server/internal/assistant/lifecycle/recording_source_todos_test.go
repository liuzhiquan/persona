package lifecycle

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/db"
)

type recordingTodoStoreFake struct {
	row       db.TodoRow
	created   bool
	err       error
	prior     string
	due       *time.Time
	sourceKey string
}

func (f *recordingTodoStoreFake) Setting(context.Context, string, any) (bool, error) {
	return false, nil
}

func (f *recordingTodoStoreFake) CreateSourceTodoWithOptions(_ context.Context, _, _, sourceKey string,
	row db.TodoRow, opts db.CreateSourceTodoOptions) (db.TodoRow, bool, error) {
	f.sourceKey, f.prior = sourceKey, opts.PriorTodoID
	if f.due != nil {
		row.DueDate = f.due
	}
	return f.row, f.created, f.err
}

func TestEnsureRecordingSourceTodoValidationAndDeletedState(t *testing.T) {
	ctx := context.Background()
	if _, _, _, err := EnsureRecordingSourceTodo(ctx, nil, "k", "", "", "", ""); !errors.Is(err, ErrSourceTodoInvalid) {
		t.Fatalf("empty title err = %v, want invalid", err)
	}
	if _, _, _, err := EnsureRecordingSourceTodo(ctx, nil, "k", "T", "", "not-a-date", ""); !errors.Is(err, ErrSourceTodoInvalid) {
		t.Fatalf("bad due date err = %v, want invalid", err)
	}
	if _, _, _, err := EnsureRecordingSourceTodo(ctx, nil, "k", "T", "", "", ""); !errors.Is(err, ErrSourceTodoStoreUnavailable) {
		t.Fatalf("missing store err = %v, want unavailable", err)
	}

	st := &recordingTodoStoreFake{err: db.ErrSourceTodoLegacyMissing}
	row, created, deleted, err := EnsureRecordingSourceTodo(ctx, st, "rec:2:a1", "Title", "", "", "todo_mtg_0123456789abcdef")
	if err != nil || created || !deleted || row.ID != "" {
		t.Fatalf("deleted: row=%+v created=%v deleted=%v err=%v", row, created, deleted, err)
	}
	if st.prior != "todo_mtg_0123456789abcdef" || st.sourceKey != "rec:2:a1" {
		t.Fatalf("store binding prior=%q key=%q", st.prior, st.sourceKey)
	}

	st = &recordingTodoStoreFake{row: db.TodoRow{ID: "todo_new", Title: "Title"}, created: true}
	row, created, deleted, err = EnsureRecordingSourceTodo(ctx, st, "rec:2:a1", "Title", "notes", "2026-12-24", "")
	if err != nil || !created || deleted || row.ID != "todo_new" {
		t.Fatalf("created: row=%+v created=%v deleted=%v err=%v", row, created, deleted, err)
	}
}
