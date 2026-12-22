package inboxreconcile

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	w "github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

type reviewWriter interface {
	SaveExternalReviews(context.Context, []db.InboxRow, []w.ExternalInboxEvent, time.Time, map[[2]string]db.InboxRow) ([][2]string, error)
}

// ReviewReceipts records only committed duplicates, including when PutRows
// had to retry a failed batch one row at a time.
type ReviewReceipts struct {
	writer       reviewWriter
	alternatives map[[2]string]db.InboxRow
	duplicates   map[[2]string]bool
}

func (r *ReviewReceipts) Reserve(key string, alt db.InboxRow) {
	if r.alternatives == nil {
		r.alternatives = make(map[[2]string]db.InboxRow)
	}
	r.alternatives[[2]string{alt.ID, key}] = alt
}

func (r *ReviewReceipts) Writer(store receiptWriter) receiptWriter {
	if w, ok := store.(reviewWriter); ok && len(r.alternatives) > 0 {
		r.writer, r.duplicates = w, map[[2]string]bool{}
		return r
	}
	return store
}

func (r *ReviewReceipts) SaveExternalInboxItems(ctx context.Context, rows []db.InboxRow, events []w.ExternalInboxEvent, now time.Time) error {
	duplicates, err := r.writer.SaveExternalReviews(ctx, rows, events, now, r.alternatives)
	if err == nil {
		for _, key := range duplicates {
			r.duplicates[key] = true
		}
	}
	return err
}

func (r *ReviewReceipts) Duplicate(id string, review *w.InboxExternalReview) bool {
	return review != nil && review.SessionID == "" && r.duplicates[[2]string{id, review.EventKey}]
}

type ReviewStore interface {
	CompareAndSwapInboxReview(context.Context, db.InboxRow, func([]byte) bool) ([]byte, bool, error)
}

// PutReview compares the whole prior Inbox snapshot, including grant, read
// state and owner actions. Only a conflict replaces the rollback snapshot.
// A database error leaves it untouched for a retry.
func PutReview[T any](ctx context.Context, store ReviewStore, next db.InboxRow, before *[]byte,
	normalize func(*T) []byte, logf func(string, ...any)) (failed map[string]bool, superseded bool) {
	current, saved, err := store.CompareAndSwapInboxReview(ctx, next, func(raw []byte) bool {
		var prior T
		return json.Unmarshal(raw, &prior) == nil && bytes.Equal(normalize(&prior), *before)
	})
	if err != nil {
		logf("inbox: saving review: %v", err)
		return map[string]bool{next.ID: true}, false
	}
	if !saved {
		*before = current
		return map[string]bool{next.ID: true}, true
	}
	return nil, false
}
