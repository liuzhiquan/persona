package overviewdigest

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

func met(n int) []db.TodoCriterion {
	out := make([]db.TodoCriterion, n)
	for i := range out {
		out[i].State = "met"
	}
	return out
}

func TestApplyStalledAcceptance(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	done := now.Add(-6 * time.Minute)
	open := func() assistantwire.OverviewDigestItem {
		return assistantwire.OverviewDigestItem{ID: "todo-1", Kind: assistantwire.OverviewDigestKindTodo, Open: true}
	}
	item := open()
	if !ApplyStalledAcceptance(&item, done, met(2), now) {
		t.Fatal("a finished, fully met task past the settle time was not promoted")
	}
	if item.Kind != assistantwire.OverviewDigestKindAcceptance || item.WaitingKind != assistantwire.OverviewDigestWaitAcceptance || !item.WaitingSince.Equal(done) {
		t.Fatalf("promoted item = %+v", item)
	}
	for name, tc := range map[string]struct {
		item     func() assistantwire.OverviewDigestItem
		done     time.Time
		criteria []db.TodoCriterion
	}{
		"too early":       {open, now.Add(-4 * time.Minute), met(1)},
		"unmet criterion": {open, done, []db.TodoCriterion{{State: "met"}, {State: "pending"}}},
		"no criteria":     {open, done, nil},
		"no done report":  {open, time.Time{}, met(1)},
		"closed": {func() assistantwire.OverviewDigestItem {
			i := open()
			i.Open = false
			return i
		}, done, met(1)},
		"owner decision already waiting": {func() assistantwire.OverviewDigestItem {
			i := open()
			i.WaitingKind = assistantwire.OverviewDigestWaitDecision
			return i
		}, done, met(1)},
	} {
		it := tc.item()
		if ApplyStalledAcceptance(&it, tc.done, tc.criteria, now) || it.Kind == assistantwire.OverviewDigestKindAcceptance {
			t.Errorf("%s: promoted %+v", name, it)
		}
	}
}
