package feed

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// CardDoneAt is the inbox's read-only completion lookup for message cards: sentOnly selects a recorded reply that
// went out from the card, otherwise the item's filing time. The root supplies it; the feed never writes a row here.
type CardDoneAt func(ctx context.Context, ids []string, sentOnly bool) map[string]time.Time

// PresentMessageCards restores send and filing facts on the message cards of a paged, open or clear-floor read.
// A recorded reply fills a missing sent_at; a card without one gets filed_at while its inbox item is filed. The
// facts are projected onto the returned page only: reading old or cleared data neither repairs stored feed rows nor
// broadcasts a change, so a restart repeats the same read without a write. Full and raw reads keep their separate
// durable reconciliation.
func PresentMessageCards(ctx context.Context, items []assistantwire.FeedItem, done CardDoneAt) []assistantwire.FeedItem {
	ids := unsentCardRefs(items)
	if len(ids) == 0 {
		return items
	}
	sent := done(ctx, ids, true)
	for i, it := range items {
		if it.Kind != feedMessage || cardSentAt(it) != nil {
			continue
		}
		if at, ok := sent[it.Ref]; ok && !at.Before(it.At) {
			items[i] = patchMessageCard(it, "sent_at", at.UTC())
		}
	}
	ids = unsentCardRefs(items)
	if len(ids) == 0 {
		return items
	}
	filed := done(ctx, ids, false)
	for i, it := range items {
		if it.Kind != feedMessage || cardSentAt(it) != nil {
			continue
		}
		if at, ok := filed[it.Ref]; ok {
			items[i] = patchMessageCard(it, "filed_at", at.UTC())
		}
	}
	return items
}

// unsentCardRefs is the distinct inbox items whose cards on items do not say a reply went out.
func unsentCardRefs(items []assistantwire.FeedItem) []string {
	var ids []string
	for _, it := range items {
		if it.Kind == feedMessage && cardSentAt(it) == nil && !slices.Contains(ids, it.Ref) {
			ids = append(ids, it.Ref)
		}
	}
	return ids
}

// patchMessageCard adds key at to the card's JSON body, leaving every other field as it was.
func patchMessageCard(it assistantwire.FeedItem, key string, at time.Time) assistantwire.FeedItem {
	var body map[string]json.RawMessage
	_ = json.Unmarshal(it.Body, &body)
	if body == nil {
		body = map[string]json.RawMessage{}
	}
	raw, _ := json.Marshal(at)
	body[key] = raw
	it.Body, _ = json.Marshal(body)
	return it
}
