package durablehistory

import (
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/timelinewire"
)

func TestFinalizePageTimelineNegotiationAndReadScopes(t *testing.T) {
	items := []proto.Item{
		bgSourceUser(10, "patrol", proto.SourcePatrol),
		bgText(11, "patrol answer"),
		bgClose(12),
	}
	raw := Page{Items: items}
	legacy := FinalizePage(raw, Params{})
	if len(legacy.TimelineEntries) != 0 || len(legacy.Items) != len(items) {
		t.Fatalf("legacy page changed: entries=%+v items=%d", legacy.TimelineEntries, len(legacy.Items))
	}

	metaOnly := FinalizePage(raw, Params{TimelineMeta: true})
	if len(metaOnly.TimelineEntries) != 1 || len(metaOnly.Items) != len(items) {
		t.Fatalf("metadata-only page: entries=%+v items=%d", metaOnly.TimelineEntries, len(metaOnly.Items))
	}
	entry := metaOnly.TimelineEntries[0]
	if entry.ClassID != timelinewire.TimelineEntryClassPatrolFollowup ||
		entry.Eligibility != timelinewire.TimelineEligibilityMovable || entry.Anchor.Seq != 10 || entry.Anchor.ThroughSeq != 12 {
		t.Fatalf("entry = %+v", entry)
	}

	wrongClass := FinalizePage(raw, Params{FoldClasses: "supervision"})
	if countDHBackgroundFolds(wrongClass.Items) != 0 || len(wrongClass.TimelineEntries) != 1 {
		t.Fatalf("unselected class: folds=%d entries=%+v", countDHBackgroundFolds(wrongClass.Items), wrongClass.TimelineEntries)
	}
	selected := FinalizePage(raw, Params{FoldClasses: "patrol_followup"})
	if countDHBackgroundFolds(selected.Items) != 1 || len(selected.TimelineEntries) != 1 {
		t.Fatalf("selected page: folds=%d entries=%+v", countDHBackgroundFolds(selected.Items), selected.TimelineEntries)
	}
	if selected.TimelineEntries[0].Anchor.ThroughSeq != 12 {
		t.Fatalf("metadata was recomputed after folding: %+v", selected.TimelineEntries[0])
	}

	after := 9
	afterPage := FinalizePage(raw, Params{FoldClasses: "patrol_followup", After: &after})
	if countDHBackgroundFolds(afterPage.Items) != 0 || len(afterPage.Items) != len(items) || len(afterPage.TimelineEntries) != 1 {
		t.Fatalf("after_seq semantics changed: folds=%d items=%d entries=%+v",
			countDHBackgroundFolds(afterPage.Items), len(afterPage.Items), afterPage.TimelineEntries)
	}

	from, through := 10, 12
	rangePage := FinalizePage(raw, Params{FoldClasses: "patrol_followup", From: &from, Through: &through})
	strictPage := FinalizePage(raw, Params{FoldClasses: "patrol_followup", Strict: true})
	for name, page := range map[string]Page{"range": rangePage, "strict": strictPage} {
		if countDHBackgroundFolds(page.Items) != 0 || len(page.Items) != len(items) || len(page.TimelineEntries) != 1 {
			t.Fatalf("%s semantics changed: folds=%d items=%d entries=%+v",
				name, countDHBackgroundFolds(page.Items), len(page.Items), page.TimelineEntries)
		}
	}
}
