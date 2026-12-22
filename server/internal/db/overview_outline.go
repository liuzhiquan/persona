package db

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// OutlineNodeRow is one row of overview_outline_nodes (#38708). Optional text columns use "" for NULL; ActivityDate
// is a calendar date (its clock part is ignored). AckedRevision is meaningful only when AckedAt is set.
type OutlineNodeRow struct {
	ID                   string
	DirectionID          string
	ParentID             string
	SortOrder            int64
	ActivityDate         time.Time
	Kind                 string
	SourceKind           string
	Title                string
	Summary              string
	Status               string
	SourceConversationID string
	SourceMessageAnchor  string
	SourceTodoID         string
	SourceKey            string
	Revision             int64
	AckedAt              *time.Time
	AckedRevision        int64
	ClearedAt            *time.Time
	UserAdded            bool
	UserLocked           bool
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// OutlinePromptConfigRow is one row of overview_outline_prompt_config; Scope is "global" or a direction id.
type OutlinePromptConfigRow struct {
	Scope                  string
	CustomInstructions     string
	RequireExplicitSubject bool
	UpdatedAt              time.Time
}

var (
	// ErrOutlineNodeNotFound: no node has the id (or the parent named by a write does not exist).
	ErrOutlineNodeNotFound = errors.New("outline node not found")
	// ErrInvalidOutlineNode: the row breaks a table CHECK (closed vocabularies, empty title, self parent).
	ErrInvalidOutlineNode = errors.New("invalid outline node")
	// ErrOutlineNodeProtected: an automatic write reached a node the owner added or edited; nothing changed.
	ErrOutlineNodeProtected = errors.New("outline node is protected by the owner")
)

const outlineNodeColumns = `id, direction_id, COALESCE(parent_id, ''), sort_order, activity_date, kind, source_kind, title,
	summary, status, COALESCE(source_conversation_id, ''), COALESCE(source_message_anchor, ''), COALESCE(source_todo_id, ''),
	COALESCE(source_key, ''), revision, acked_at, COALESCE(acked_revision, 0), cleared_at, user_added, user_locked,
	created_at, updated_at`

func scanOutlineNode(row pgx.Row) (OutlineNodeRow, error) {
	var r OutlineNodeRow
	err := row.Scan(&r.ID, &r.DirectionID, &r.ParentID, &r.SortOrder, &r.ActivityDate, &r.Kind, &r.SourceKind, &r.Title,
		&r.Summary, &r.Status, &r.SourceConversationID, &r.SourceMessageAnchor, &r.SourceTodoID, &r.SourceKey,
		&r.Revision, &r.AckedAt, &r.AckedRevision, &r.ClearedAt, &r.UserAdded, &r.UserLocked, &r.CreatedAt, &r.UpdatedAt)
	return r, err
}

func outlineWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23503":
			return ErrOutlineNodeNotFound
		case "23514", "23505", "22007", "22008":
			return ErrInvalidOutlineNode
		}
	}
	return err
}

func nullText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func outlineDate(t time.Time) string { return t.Format(time.DateOnly) }

// ListOutlineNodes returns every node of one direction, or of every direction when direction is nil, in tree order
// (parents' sort order is applied by the caller; rows come by sort_order, then creation).
func (d *DB) ListOutlineNodes(ctx context.Context, direction *string) ([]OutlineNodeRow, error) {
	rows, err := d.pool.Query(ctx, `SELECT `+outlineNodeColumns+` FROM overview_outline_nodes
		WHERE ($1::text IS NULL OR direction_id = $1) ORDER BY direction_id, sort_order, created_at, id`, direction)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutlineNodeRow
	for rows.Next() {
		r, err := scanOutlineNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetOutlineNode returns ErrOutlineNodeNotFound for an unknown id.
func (d *DB) GetOutlineNode(ctx context.Context, id string) (OutlineNodeRow, error) {
	r, err := scanOutlineNode(d.pool.QueryRow(ctx, `SELECT `+outlineNodeColumns+` FROM overview_outline_nodes WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return OutlineNodeRow{}, ErrOutlineNodeNotFound
	}
	return r, err
}

// GetOutlineNodeBySourceKey finds an automatic node by its extractor identity; found is false when none exists.
func (d *DB) GetOutlineNodeBySourceKey(ctx context.Context, direction, key string) (OutlineNodeRow, bool, error) {
	r, err := scanOutlineNode(d.pool.QueryRow(ctx, `SELECT `+outlineNodeColumns+` FROM overview_outline_nodes
		WHERE direction_id = $1 AND source_key = $2`, direction, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return OutlineNodeRow{}, false, nil
	}
	return r, err == nil, err
}

// InsertOutlineNode stores a new node. A parent in another direction is refused as invalid.
func (d *DB) InsertOutlineNode(ctx context.Context, r OutlineNodeRow) error {
	tag, err := d.pool.Exec(ctx, `INSERT INTO overview_outline_nodes (id, direction_id, parent_id, sort_order, activity_date,
		kind, source_kind, title, summary, status, source_conversation_id, source_message_anchor, source_todo_id, source_key,
		revision, user_added, user_locked, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5::date, $6, $7, $8, $9, $10, $11, $12, $13, $14, GREATEST($15, 1), $16, $17, $18, $18
		WHERE $3::text IS NULL OR EXISTS (SELECT 1 FROM overview_outline_nodes p WHERE p.id = $3 AND p.direction_id = $2)`,
		r.ID, r.DirectionID, nullText(r.ParentID), r.SortOrder, outlineDate(r.ActivityDate), r.Kind, r.SourceKind, r.Title,
		r.Summary, r.Status, nullText(r.SourceConversationID), nullText(r.SourceMessageAnchor), nullText(r.SourceTodoID),
		nullText(r.SourceKey), r.Revision, r.UserAdded, r.UserLocked, r.UpdatedAt)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrOutlineNodeNotFound
	}
	return outlineWriteErr(err)
}

// EditOutlineNode reads the node under a row lock, lets edit change it and writes back the editable columns. A move
// that would put the node under itself or one of its descendants, or into another direction, is refused as invalid.
func (d *DB) EditOutlineNode(ctx context.Context, id string, edit func(*OutlineNodeRow) error) (OutlineNodeRow, error) {
	var out OutlineNodeRow
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		cur, err := scanOutlineNode(tx.QueryRow(ctx, `SELECT `+outlineNodeColumns+` FROM overview_outline_nodes WHERE id = $1 FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOutlineNodeNotFound
		}
		if err != nil {
			return err
		}
		next := cur
		if err := edit(&next); err != nil {
			return err
		}
		if next.ParentID != "" && next.ParentID != cur.ParentID {
			var ok bool
			if err := tx.QueryRow(ctx, `WITH RECURSIVE up AS (
					SELECT id, parent_id, direction_id FROM overview_outline_nodes WHERE id = $1
					UNION ALL SELECT n.id, n.parent_id, n.direction_id FROM overview_outline_nodes n JOIN up ON n.id = up.parent_id)
				SELECT EXISTS (SELECT 1 FROM up WHERE id = $1 AND direction_id = $3)
					AND NOT EXISTS (SELECT 1 FROM up WHERE id = $2)`, next.ParentID, id, cur.DirectionID).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return ErrInvalidOutlineNode
			}
		}
		if err := writeOutlineNode(ctx, tx, next); err != nil {
			return err
		}
		out = next
		return nil
	})
	return out, outlineWriteErr(err)
}

func writeOutlineNode(ctx context.Context, tx pgx.Tx, r OutlineNodeRow) error {
	var ackedRev *int64
	if r.AckedAt != nil {
		ackedRev = &r.AckedRevision
	}
	_, err := tx.Exec(ctx, `UPDATE overview_outline_nodes SET parent_id = $2, sort_order = $3, activity_date = $4::date,
		kind = $5, source_kind = $6, title = $7, summary = $8, status = $9, source_conversation_id = $10,
		source_message_anchor = $11, source_todo_id = $12, revision = $13, acked_at = $14, acked_revision = $15,
		cleared_at = $16, user_added = $17, user_locked = $18, updated_at = $19 WHERE id = $1`,
		r.ID, nullText(r.ParentID), r.SortOrder, outlineDate(r.ActivityDate), r.Kind, r.SourceKind, r.Title, r.Summary,
		r.Status, nullText(r.SourceConversationID), nullText(r.SourceMessageAnchor), nullText(r.SourceTodoID), r.Revision,
		r.AckedAt, ackedRev, r.ClearedAt, r.UserAdded, r.UserLocked, r.UpdatedAt)
	return err
}

// UpdateOutlineNodeAuto is the extractor's write. The owner's protection is enforced in the same statement: a node
// that is user_added or user_locked is never changed, and ErrOutlineNodeProtected says so.
func (d *DB) UpdateOutlineNodeAuto(ctx context.Context, r OutlineNodeRow) error {
	tag, err := d.pool.Exec(ctx, `UPDATE overview_outline_nodes SET title = $2, summary = $3, status = $4, revision = $5,
		activity_date = $6::date, source_conversation_id = COALESCE($7, source_conversation_id),
		source_message_anchor = COALESCE($8, source_message_anchor), source_todo_id = COALESCE($9, source_todo_id),
		cleared_at = $10, updated_at = $11
		WHERE id = $1 AND NOT user_added AND NOT user_locked`,
		r.ID, r.Title, r.Summary, r.Status, r.Revision, outlineDate(r.ActivityDate), nullText(r.SourceConversationID),
		nullText(r.SourceMessageAnchor), nullText(r.SourceTodoID), r.ClearedAt, r.UpdatedAt)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrOutlineNodeProtected
	}
	return outlineWriteErr(err)
}

// SetOutlineSubtreeCleared clears (at != nil) or restores (at == nil) a node and all its descendants, so a cleared
// group takes its items with it and a restore brings them back. It returns how many rows changed.
func (d *DB) SetOutlineSubtreeCleared(ctx context.Context, id string, at *time.Time, now time.Time) (int64, error) {
	tag, err := d.pool.Exec(ctx, `WITH RECURSIVE down AS (
			SELECT id FROM overview_outline_nodes WHERE id = $1
			UNION ALL SELECT n.id FROM overview_outline_nodes n JOIN down ON n.parent_id = down.id)
		UPDATE overview_outline_nodes SET cleared_at = $2, updated_at = $3
		WHERE id IN (SELECT id FROM down) AND cleared_at IS DISTINCT FROM $2`, id, at, now)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() == 0 {
		if _, err := d.GetOutlineNode(ctx, id); err != nil {
			return 0, err
		}
	}
	return tag.RowsAffected(), nil
}

// ClearReadOutlineNodes moves every read, not yet cleared question and task reference of one direction (or of all
// directions when direction is nil) to the cleared view. Groups stay; they show again once they hold an item.
func (d *DB) ClearReadOutlineNodes(ctx context.Context, direction *string, now time.Time) (int64, error) {
	tag, err := d.pool.Exec(ctx, `UPDATE overview_outline_nodes SET cleared_at = $2, updated_at = $2
		WHERE ($1::text IS NULL OR direction_id = $1) AND cleared_at IS NULL AND kind IN ('question', 'task_ref')
			AND acked_at IS NOT NULL AND acked_revision >= revision`, direction, now)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// GetOutlinePromptConfig returns found=false when the scope has no row of its own.
func (d *DB) GetOutlinePromptConfig(ctx context.Context, scope string) (OutlinePromptConfigRow, bool, error) {
	var r OutlinePromptConfigRow
	err := d.pool.QueryRow(ctx, `SELECT scope, custom_instructions, require_explicit_subject, updated_at
		FROM overview_outline_prompt_config WHERE scope = $1`, scope).
		Scan(&r.Scope, &r.CustomInstructions, &r.RequireExplicitSubject, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return OutlinePromptConfigRow{}, false, nil
	}
	return r, err == nil, err
}

// PutOutlinePromptConfig creates or replaces one scope's row.
func (d *DB) PutOutlinePromptConfig(ctx context.Context, r OutlinePromptConfigRow) error {
	_, err := d.pool.Exec(ctx, `INSERT INTO overview_outline_prompt_config (scope, custom_instructions, require_explicit_subject, updated_at)
		VALUES ($1, $2, $3, $4) ON CONFLICT (scope) DO UPDATE SET custom_instructions = EXCLUDED.custom_instructions,
		require_explicit_subject = EXCLUDED.require_explicit_subject, updated_at = EXCLUDED.updated_at`,
		r.Scope, r.CustomInstructions, r.RequireExplicitSubject, r.UpdatedAt)
	return outlineWriteErr(err)
}

// DeleteOutlinePromptConfig resets one scope to its fallback; deleting a missing row is not an error.
func (d *DB) DeleteOutlinePromptConfig(ctx context.Context, scope string) error {
	_, err := d.pool.Exec(ctx, `DELETE FROM overview_outline_prompt_config WHERE scope = $1`, scope)
	return err
}
