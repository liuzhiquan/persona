package db

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ErrSourceTodoLegacyMissing reports that a prior deterministic recording to-do id has no live row. It wraps
// ErrTodoNotFound: the source claim is committed before this is returned, so a later replay keeps reporting deletion
// instead of recreating the row.
var ErrSourceTodoLegacyMissing = fmt.Errorf("%w: the legacy recording to-do was deleted", ErrTodoNotFound)

// CreateSourceTodoOptions extends the ordinary source claim with deterministic recording-todo migration. PriorTodoID
// names an existing todo_mtg_/todo_day_ row; it is claimed by the new source key instead of inserting a new id. The
// source scope, source and key are fixed by the caller and never come from a request body.
type CreateSourceTodoOptions struct {
	PriorTodoID string
}

// CreateSourceTodoWithOptions is CreateSourceTodo plus same-transaction legacy claiming. When PriorTodoID names a
// deleted row, the claim is still committed and ErrSourceTodoLegacyMissing (ErrTodoNotFound) is returned afterwards.
// On a deleted replay the returned row carries the claimed todo ID, which callers must keep returning to clients.
func (d *DB) CreateSourceTodoWithOptions(ctx context.Context, scope, source, key string, row TodoRow,
	opts CreateSourceTodoOptions) (out TodoRow, created bool, err error) {
	if strings.TrimSpace(scope) == "" || strings.TrimSpace(source) == "" || strings.TrimSpace(key) == "" {
		return out, false, errors.New("source scope, source and source_key are required")
	}
	prior := strings.TrimSpace(opts.PriorTodoID)
	if prior != "" && !strings.HasPrefix(prior, "todo_mtg_") && !strings.HasPrefix(prior, "todo_day_") {
		return out, false, errors.New("prior to-do is not a legacy recording id")
	}
	var claimedPriorMissing bool
	err = d.Transaction(ctx, func(tx pgx.Tx) error {
		// Lock a live legacy row before racing another claim or delete. If it is already gone, still insert the
		// source claim below so the deletion is remembered permanently.
		var legacy *TodoRow
		if prior != "" {
			var getErr error
			legacy, getErr = getTodo(ctx, tx, prior, true)
			legacyMissing := errors.Is(getErr, ErrTodoNotFound)
			if getErr != nil && !legacyMissing {
				return getErr
			}
		}
		tag, err := tx.Exec(ctx, `INSERT INTO todo_source_keys (scope, source, source_key, todo_id)
            VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, scope, source, key, row.ID)
		if err != nil {
			return err
		}
		claimed := tag.RowsAffected() == 1
		claimedPriorMissing = claimed && prior != "" && legacy == nil
		if claimed && prior != "" {
			// Point the fresh claim at the legacy id (live or deleted) in the same transaction.
			if _, err := tx.Exec(ctx, `UPDATE todo_source_keys SET todo_id = $4
                WHERE scope = $1 AND source = $2 AND source_key = $3`, scope, source, key, prior); err != nil {
				return err
			}
			if claimedPriorMissing {
				return nil // commit the claim; the sentinel is returned after the transaction
			}
			out = *legacy
			return nil
		}
		if claimed {
			if err := CreateTodoTx(ctx, tx, row); err != nil {
				return err
			}
			out, created = row, true
			return nil
		}
		var id string
		if err := tx.QueryRow(ctx, `SELECT todo_id FROM todo_source_keys
            WHERE scope = $1 AND source = $2 AND source_key = $3`, scope, source, key).Scan(&id); err != nil {
			return err
		}
		existing, err := getTodo(ctx, tx, id, true)
		if err != nil {
			if errors.Is(err, ErrTodoNotFound) {
				out = TodoRow{ID: id}
			}
			return err
		}
		out = *existing
		return nil
	})
	if err != nil {
		return out, false, err
	}
	if claimedPriorMissing {
		return TodoRow{ID: prior}, false, ErrSourceTodoLegacyMissing
	}
	return out, created, nil
}

// CreateSourceTodo commits the source claim and ordinary to-do together. Claims survive deletion,
// so replaying an old source cannot resurrect a to-do the owner deliberately removed.
func (d *DB) CreateSourceTodo(ctx context.Context, scope, source, key string, row TodoRow) (TodoRow, bool, error) {
	return d.CreateSourceTodoWithOptions(ctx, scope, source, key, row, CreateSourceTodoOptions{})
}
