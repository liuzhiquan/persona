package db

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// PromoteRelayLater atomically moves exactly the claimed quiet rows into the relay
// state rows in values. A stale revision or consumed row leaves both stores unchanged.
func (d *DB) PromoteRelayLater(ctx context.Context, conversation string, ids []int64, expected map[string]int64, values map[string]any) (map[string]int64, bool, error) {
	if conversation == "" || len(ids) == 0 {
		return nil, false, errors.New("relay promotion requires a conversation and rows")
	}
	conflict := errors.New("relay promotion changed")
	revisions, saved, err := d.settingsRevisionTransaction(ctx, expected, values, nil, func(tx pgx.Tx) error {
		removed, err := tx.Exec(ctx, "DELETE FROM assistant_relay_later WHERE conversation_id = $1 AND id = ANY($2)", conversation, ids)
		if err != nil {
			return err
		}
		if removed.RowsAffected() != int64(len(ids)) {
			return conflict
		}
		// Cancel the durable deadline in this transaction too; a crash must not leave an orphan wake.
		_, err = tx.Exec(ctx, `UPDATE `+d.settingsTable()+` SET value = jsonb_set(
            jsonb_set(value, '{waits}', COALESCE((SELECT jsonb_agg(w) FROM jsonb_array_elements(value->'waits') w
                WHERE NOT (w->>'kind' = 'conversation_fanout_wake' AND w->'fanout'->>'target' = $1)), '[]'::jsonb)),
            '{revision}', to_jsonb(COALESCE((value->>'revision')::bigint, 0) + 1)), revision = revision + 1
            WHERE key = 'assistant.delayed_waits'
            AND EXISTS (SELECT 1 FROM jsonb_array_elements(value->'waits') w
                WHERE w->>'kind' = 'conversation_fanout_wake' AND w->'fanout'->>'target' = $1)
            AND NOT EXISTS (SELECT 1 FROM assistant_relay_later WHERE conversation_id = $1 AND deferred_wake)`, conversation)
		return err
	})
	if errors.Is(err, conflict) {
		return nil, false, nil
	}
	return revisions, saved, err
}
