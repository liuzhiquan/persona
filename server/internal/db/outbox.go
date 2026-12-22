package db

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// ---- the manager's outbox (manager_outbox) ----

// OutboxItem is one thing a manager hands the hub once it is back: a push or an apps' live update, in the order made.
type OutboxItem struct {
	Seq       int64
	ID        string
	Kind      string // push, broadcast
	Body      []byte // as the live call would have sent it
	CreatedAt time.Time
	// CardSource and CardOwner are the push's card-ledger identity, written in the same transaction as the
	// outbox item and bounded with it. Empty for untracked pushes and rows from older managers.
	CardSource string
	CardOwner  string
	// Result is the final notification receipt JSON persisted on the item after the hub answered, so a later
	// retry settles the card ledger locally without asking the hub again. Empty while the outcome is still unknown.
	Result string
}

// OutboxAdd keeps it for the hub (made at it.CreatedAt; an id kept already is not kept twice). Live updates made
// before staleBefore go now (they would not be handed over), and of it.Kind only the newest keep are kept: the oldest
// go first, and one kind never crowds out the other.
func (d *DB) OutboxAdd(ctx context.Context, it OutboxItem, keep int, staleBefore time.Time) error {
	return d.fencedWriteTx(ctx, "manager_outbox", func(ctx context.Context, tx pgx.Tx) error {
		if err := insertOutbox(ctx, tx, it); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM manager_outbox WHERE kind = 'broadcast' AND created_at < $1`, staleBefore); err != nil {
			return err
		}
		return boundOutbox(ctx, tx, it.Kind, keep)
	})
}

func boundOutbox(ctx context.Context, q execer, kind string, keep int) error {
	_, err := q.Exec(ctx, `DELETE FROM manager_outbox WHERE kind = $1 AND seq <= (SELECT seq FROM manager_outbox WHERE kind = $1
        ORDER BY seq DESC OFFSET $2 LIMIT 1)`, kind, keep)
	return err
}

func insertOutbox(ctx context.Context, q execer, it OutboxItem) error {
	_, err := q.Exec(ctx, `INSERT INTO manager_outbox (id, kind, body, created_at, card_source, card_owner)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (id) DO NOTHING`,
		it.ID, it.Kind, it.Body, it.CreatedAt, it.CardSource, it.CardOwner)
	return err
}

// UpdateSettingWithPushes commits notification receipts and pending pushes together.
func (d *DB) UpdateSettingWithPushes(ctx context.Context, key string, at time.Time, edit func(json.RawMessage) (json.RawMessage, []assistantwire.Notification, error)) error {
	return d.TransactionContext(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := d.updateSettingTx(ctx, tx, key, func(raw json.RawMessage) (json.RawMessage, error) {
			next, items, err := edit(raw)
			if err != nil {
				return nil, err
			}
			return next, insertOutboxPushes(ctx, tx, at, items)
		})
		return err
	})
}

func insertOutboxPushes(ctx context.Context, tx pgx.Tx, at time.Time, items []assistantwire.Notification) error {
	if len(items) == 0 {
		return nil
	}
	if err := checkFencedWriterTx(ctx, tx, "manager_outbox"); err != nil {
		return err
	}
	for _, item := range items {
		body, err := json.Marshal(item)
		if err != nil {
			return err
		}
		if err := insertOutbox(ctx, tx, OutboxItem{Kind: "push", ID: item.ID, Body: body, CreatedAt: at}); err != nil {
			return err
		}
	}
	return boundOutbox(ctx, tx, "push", 1000)
}

// OutboxDropSourcePushes removes a source producer's canceled or expired items.
// Items created after its health read are left for the next pass.
func (d *DB) OutboxDropSourcePushes(ctx context.Context, prefix string, knownAt time.Time, keep []string) error {
	if keep == nil {
		keep = []string{}
	}
	return d.fencedWrite(ctx, "manager_outbox", func(ctx context.Context, q writerFenceQuerier) error {
		_, err := q.Exec(ctx, `DELETE FROM manager_outbox WHERE kind = 'push' AND starts_with(id, $1)
			AND created_at < $2 AND NOT (id = ANY($3))`, prefix, knownAt, keep)
		return err
	})
}

// OutboxItems are the oldest limit items kept, in order.
func (d *DB) OutboxItems(ctx context.Context, limit int) ([]OutboxItem, error) {
	return d.OutboxItemsAfter(ctx, 0, limit)
}

// OutboxItemsAfter reads the next page without revisiting deferred rows.
func (d *DB) OutboxItemsAfter(ctx context.Context, after int64, limit int) ([]OutboxItem, error) {
	rows, err := d.pool.Query(ctx, `SELECT seq, id, kind, body, created_at, card_source, card_owner, result
		FROM manager_outbox WHERE seq > $1 ORDER BY seq LIMIT $2`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxItem
	for rows.Next() {
		var it OutboxItem
		if err := rows.Scan(&it.Seq, &it.ID, &it.Kind, &it.Body, &it.CreatedAt, &it.CardSource, &it.CardOwner, &it.Result); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// OutboxCount is how many are kept.
func (d *DB) OutboxCount(ctx context.Context) (int, error) {
	var n int
	err := d.pool.QueryRow(ctx, `SELECT count(*) FROM manager_outbox`).Scan(&n)
	return n, err
}

// OutboxSaveResults persists final notification receipts on their outbox rows in one transaction, before the card
// ledger is settled, so a later retry can finish settlement locally even when the hub cannot be asked again.
func (d *DB) OutboxSaveResults(ctx context.Context, results []assistantwire.OutboxNotificationResult) error {
	if len(results) == 0 {
		return nil
	}
	return d.fencedWriteTx(ctx, "manager_outbox", func(ctx context.Context, tx pgx.Tx) error {
		for _, item := range results {
			res := item.Result
			if string(item.ID) == "" || !res.OK || res.Unknown || res.Queued {
				continue
			}
			raw, err := json.Marshal(res)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE manager_outbox SET result = $2 WHERE id = $1`, string(item.ID), string(raw)); err != nil {
				return err
			}
		}
		return nil
	})
}

// OutboxDone removes the items the hub took (or that are no use any more).
func (d *DB) OutboxDone(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return d.fencedWrite(ctx, "manager_outbox", func(ctx context.Context, q writerFenceQuerier) error {
		_, err := q.Exec(ctx, `DELETE FROM manager_outbox WHERE id = ANY($1)`, ids)
		return err
	})
}

// ---- what managers handed the hub (handed_over) ----

// HandOverFirst records manager's item id and reports whether it is new (not handed over within keep); older records
// go.
func (d *DB) HandOverFirst(ctx context.Context, manager, id string, keep time.Duration) (bool, error) {
	if _, err := d.pool.Exec(ctx, `DELETE FROM handed_over WHERE at < now() - $1::interval`, keep.String()); err != nil {
		return false, err
	}
	tag, err := d.pool.Exec(ctx, `INSERT INTO handed_over (manager, id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, manager, id)
	return tag.RowsAffected() == 1, err
}

// HandOverForget drops the record of manager's item id (it was not delivered: it may come again).
func (d *DB) HandOverForget(ctx context.Context, manager, id string) error {
	_, err := d.pool.Exec(ctx, `DELETE FROM handed_over WHERE manager = $1 AND id = $2`, manager, id)
	return err
}

// HandOverSaveResult stores the final notification receipt for an item already recorded by HandOverFirst, so a
// duplicate after a hub restart replays the same outcome instead of losing it.
func (d *DB) HandOverSaveResult(ctx context.Context, manager, id string, res assistantwire.NotifyResult) error {
	raw, err := json.Marshal(res)
	if err != nil {
		return err
	}
	_, err = d.pool.Exec(ctx, `UPDATE handed_over SET result = $3 WHERE manager = $1 AND id = $2`, manager, id, string(raw))
	return err
}

// ErrHandOverResultCorrupt marks a persisted handed_over receipt whose JSON cannot be decoded; callers treat it as
// a missing receipt rather than a transient store failure so one corrupt row does not block outbox replay.
var ErrHandOverResultCorrupt = errors.New("handover result JSON is corrupt")

// HandOverResult returns the stored final notification receipt for manager's item id. Found is false for an item
// handed over by an older hub (whose result column is empty) or after its handover record expired. A corrupt stored
// JSON receipt returns ErrHandOverResultCorrupt, distinct from a database read error.
func (d *DB) HandOverResult(ctx context.Context, manager, id string) (assistantwire.NotifyResult, bool, error) {
	var raw string
	err := d.pool.QueryRow(ctx, `SELECT result FROM handed_over WHERE manager = $1 AND id = $2`, manager, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return assistantwire.NotifyResult{}, false, nil
	}
	if err != nil {
		return assistantwire.NotifyResult{}, false, err
	}
	if raw == "" {
		return assistantwire.NotifyResult{}, false, nil
	}
	var res assistantwire.NotifyResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return assistantwire.NotifyResult{}, false, errors.Join(ErrHandOverResultCorrupt, err)
	}
	return res, true, nil
}
