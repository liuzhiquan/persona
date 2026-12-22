package feed

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// A clipped or clear-floor read restores send and filing facts from the inbox without writing them back. Repeating
// the read from the unchanged stored rows (the next request or a restart) yields the same response.
func TestMessageCardProjectionIsRepeatableAndNeverMutatesStoredRows(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	stored := []assistantwire.FeedItem{
		card("sent-card", feedMessage, "item-sent", at, map[string]string{"draft": "on its way"}),
		card("filed-card", feedMessage, "item-filed", at, map[string]string{"draft": "later"}),
	}
	rawBefore := [][]byte{append([]byte(nil), stored[0].Body...), append([]byte(nil), stored[1].Body...)}
	sentAt, filedAt := at.Add(time.Minute), at.Add(2*time.Minute)
	var lookups []bool
	done := func(_ context.Context, ids []string, sentOnly bool) map[string]time.Time {
		lookups = append(lookups, sentOnly)
		if sentOnly {
			if !reflect.DeepEqual(ids, []string{"item-sent", "item-filed"}) {
				t.Fatalf("sent lookup ids = %v", ids)
			}
			return map[string]time.Time{"item-sent": sentAt}
		}
		if !reflect.DeepEqual(ids, []string{"item-filed"}) {
			t.Fatalf("filed lookup ids = %v", ids)
		}
		return map[string]time.Time{"item-filed": filedAt}
	}

	read := func() []assistantwire.FeedItem {
		page := []assistantwire.FeedItem{
			{ID: stored[0].ID, Kind: feedMessage, Ref: stored[0].Ref, At: at, Body: append([]byte(nil), stored[0].Body...)},
			{ID: stored[1].ID, Kind: feedMessage, Ref: stored[1].Ref, At: at, Body: append([]byte(nil), stored[1].Body...)},
		}
		return PresentMessageCards(t.Context(), page, done)
	}
	first, second := read(), read()
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("two reads of unchanged rows differ:\n%+v\n%+v", first, second)
	}
	for i, want := range []struct{ sent, filed *time.Time }{{&sentAt, nil}, {nil, &filedAt}} {
		var body struct {
			SentAt  *time.Time `json:"sent_at"`
			FiledAt *time.Time `json:"filed_at"`
			Draft   string     `json:"draft"`
		}
		if err := json.Unmarshal(first[i].Body, &body); err != nil {
			t.Fatal(err)
		}
		if !equalTime(body.SentAt, want.sent) || !equalTime(body.FiledAt, want.filed) || body.Draft == "" {
			t.Fatalf("card %d projection = %+v, want sent %v filed %v and its draft kept", i, body, want.sent, want.filed)
		}
	}
	for i := range stored {
		if !bytes.Equal(stored[i].Body, rawBefore[i]) {
			t.Fatalf("stored row %d was mutated: %s -> %s", i, rawBefore[i], stored[i].Body)
		}
	}
	if !reflect.DeepEqual(lookups, []bool{true, false, true, false}) {
		t.Fatalf("read-only lookups = %v, want sent then filed for each read", lookups)
	}
}

func equalTime(got, want *time.Time) bool {
	return got == nil && want == nil || got != nil && want != nil && got.Equal(*want)
}
