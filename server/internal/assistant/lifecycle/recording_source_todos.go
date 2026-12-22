package lifecycle

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

// Recording source todos use one stable claim namespace independent of the extension installation: a confirmed action
// belongs to the owner's recording, not to a package generation. The source_key pins the recording, document revision
// and action id. A recording id names either a meeting or a day, so the two legacy id algorithms can be checked against
// the same key without another request field.
const RecordingTodoSource = "recording.action"

type recordingSourceTodoStore interface {
	SettingsReader
	CreateSourceTodoWithOptions(context.Context, string, string, string, db.TodoRow,
		db.CreateSourceTodoOptions) (db.TodoRow, bool, error)
}

// RecordingSourceTodoEnsurer binds the claim to a late-installed settings store and matches the private host port's
// function shape, so the Assistant root only passes s.store without another forwarding method.
func RecordingSourceTodoEnsurer(store func() SettingsReader) func(context.Context, string, string, string, string, string) (db.TodoRow, bool, bool, error) {
	return func(ctx context.Context, sourceKey, title, notes, dueDate, priorTodoID string) (db.TodoRow, bool, bool, error) {
		return EnsureRecordingSourceTodo(ctx, store(), sourceKey, title, notes, dueDate, priorTodoID)
	}
}

// EnsureRecordingSourceTodo validates one confirmed action and claims its source key and optional legacy row in the
// same transaction. A deleted row returns deleted=true with the claimed ID and no error: the claim is committed, so a
// replay cannot recreate it and keeps the identifier it first returned. The caller publishes a returned live row and
// maps created to its own closed state set.
func EnsureRecordingSourceTodo(ctx context.Context, store SettingsReader, sourceKey, title, notes,
	dueDate, priorTodoID string) (row db.TodoRow, created, deleted bool, err error) {
	wireIn := assistantwire.SourceTodoRequest{Source: RecordingTodoSource, SourceKey: sourceKey, Title: title, Notes: notes}
	if err := ValidateSourceTodo(&wireIn); err != nil {
		return db.TodoRow{}, false, false, fmt.Errorf("%w: %v", ErrSourceTodoInvalid, err)
	}
	var due *time.Time
	if dueDate != "" {
		d, parseErr := time.Parse("2006-01-02", dueDate)
		if parseErr != nil {
			return db.TodoRow{}, false, false, fmt.Errorf("%w: invalid due_date", ErrSourceTodoInvalid)
		}
		due = &d
	}
	st, ok := store.(recordingSourceTodoStore)
	if !ok {
		return db.TodoRow{}, false, false, ErrSourceTodoStoreUnavailable
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return db.TodoRow{}, false, false, err
	}
	planned := PlannedTodo("todo_"+hex.EncodeToString(id[:]), wireIn.Title, wireIn.Notes, db.TodoEdit{}, time.Now().UTC())
	if due != nil {
		planned.DueDate = due
	}
	planned = CreationDefaults(ctx, st, planned, false)
	claimed, made, err := st.CreateSourceTodoWithOptions(ctx, "recording", RecordingTodoSource, wireIn.SourceKey, planned,
		db.CreateSourceTodoOptions{PriorTodoID: priorTodoID})
	if errors.Is(err, db.ErrTodoNotFound) {
		return claimed, false, true, nil
	}
	if err != nil {
		return db.TodoRow{}, false, false, err
	}
	return claimed, made, false, nil
}
