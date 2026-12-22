package externalsourcestore

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	w "github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

// SaveExternalReviews stores a provisional review only on the row that owns
// its receipt. A retry of that same row and cursor keeps the reservation.
// A mirror retains its own Inbox history, without a second timeout.
func (s *Store) SaveExternalReviews(ctx context.Context, rows []db.InboxRow, events []w.ExternalInboxEvent, now time.Time,
	alternatives map[[2]string]db.InboxRow) ([][2]string, error) {
	var duplicates [][2]string
	err := s.database.Transaction(ctx, func(tx pgx.Tx) error {
		// Follow SaveExternalInboxItems' lock order. No provisional row is
		// visible outside the transaction, even if its receipt loses.
		if err := db.WriteInboxItems(ctx, tx, rows); err != nil {
			return err
		}
		if err := WriteExternalInboxEvents(ctx, tx, events, now); err != nil {
			return err
		}
		// Read after INSERT, in a new statement, so a conflicting concurrent
		// transaction's winning receipt is visible under READ COMMITTED.
		var keys []string
		for _, e := range events {
			if _, ok := alternatives[[2]string{string(e.InboxID), e.Key}]; ok {
				keys = append(keys, e.Key)
			}
		}
		owners, err := tx.Query(ctx, `SELECT id, input->>'inbox_id', input->>'cursor'
			FROM assistant_external_inbox_events WHERE id = ANY($1)
			AND NOT completed AND NOT watch_only`, keys)
		if err != nil {
			return err
		}
		type owner struct{ id, cursor string }
		byKey := map[string]owner{}
		for owners.Next() {
			var key string
			var o owner
			if err := owners.Scan(&key, &o.id, &o.cursor); err != nil {
				owners.Close()
				return err
			}
			byKey[key] = o
		}
		if err := owners.Err(); err != nil {
			return err
		}
		var corrections []db.InboxRow
		for _, event := range events {
			key := [2]string{string(event.InboxID), event.Key}
			alt, ok := alternatives[key]
			if !ok || byKey[event.Key] == (owner{alt.ID, event.Cursor}) {
				continue
			}
			duplicates = append(duplicates, key)
			corrections = append(corrections, alt)
		}
		if len(corrections) == 0 {
			return nil
		}
		return db.WriteInboxItems(ctx, tx, corrections)
	})
	return duplicates, err
}

// CompareAndSwapInboxReview checks the prior snapshot under the row lock.
// A miss returns the winning state and never falls through to an upsert.
func (s *Store) CompareAndSwapInboxReview(ctx context.Context, next db.InboxRow, matches func([]byte) bool) ([]byte, bool, error) {
	var current []byte
	var saved bool
	err := s.database.Transaction(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT data FROM inbox_items WHERE id = $1 FOR UPDATE`, next.ID).Scan(&current)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil || !matches(current) {
			return err
		}
		saved = true
		return db.WriteInboxItems(ctx, tx, []db.InboxRow{next})
	})
	return current, saved && err == nil, err
}
