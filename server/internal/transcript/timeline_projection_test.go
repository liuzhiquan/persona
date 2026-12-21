package transcript

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/timelinewire"
)

func TestTimelineEntriesRoundAnchorsAndSelectedFold(t *testing.T) {
	round := patrolRound(10, 0)
	entries := TimelineEntries(round, BackgroundFoldOptions{})
	if len(entries) != 1 {
		t.Fatalf("entries = %+v", entries)
	}
	entry := entries[0]
	if entry.ClassID != timelinewire.TimelineEntryClassPatrolFollowup ||
		entry.Eligibility != timelinewire.TimelineEligibilityMovable || entry.LockReason != "" {
		t.Fatalf("entry = %+v", entry)
	}
	if entry.Anchor.Seq != 10 || entry.Anchor.ThroughSeq != 13 || entry.Anchor.SourceKind != timelinewire.TimelineSourceKindTranscript {
		t.Errorf("anchor = %+v", entry.Anchor)
	}

	onlyPatrol := map[timelinewire.TimelineEntryClass]bool{timelinewire.TimelineEntryClassPatrolFollowup: true}
	if got := FoldBackgroundSelected(round, BackgroundFoldOptions{}, onlyPatrol); len(got) != 1 || got[0].Kind != proto.KindFold {
		t.Fatalf("selected patrol round was not compressed: %+v", got)
	}
	otherClass := map[timelinewire.TimelineEntryClass]bool{timelinewire.TimelineEntryClassSupervision: true}
	if got := FoldBackgroundSelected(round, BackgroundFoldOptions{}, otherClass); len(got) != len(round) {
		t.Fatalf("unselected round changed: %d items", len(got))
	}
	pending := BackgroundFoldOptions{activePendingToolUseIDs: []string{"call-0"}}
	locked := TimelineEntries(round, pending)
	if len(locked) != 1 || locked[0].Eligibility != timelinewire.TimelineEligibilityLockedOutside ||
		locked[0].LockReason != timelinewire.TimelineLockReasonPending {
		t.Fatalf("pending entry = %+v", locked)
	}
	if got := FoldBackgroundSelected(round, pending, onlyPatrol); len(got) != len(round) {
		t.Fatalf("client hint bypassed pending lock: %d items", len(got))
	}
}

func TestTimelineEntriesInvalidAnchorAndIndivisibleMarkerStayOutside(t *testing.T) {
	round := patrolRound(20, 0)
	round[0].TS = time.Time{} // missing start time is incomplete ordering evidence.
	entries := TimelineEntries(round, BackgroundFoldOptions{})
	if len(entries) != 1 || entries[0].LockReason != timelinewire.TimelineLockReasonUnknown {
		t.Fatalf("invalid-anchor entries = %+v", entries)
	}

	round = patrolRound(30, 1)
	round[1].Compact = &proto.Compact{}
	entries = TimelineEntries(round, BackgroundFoldOptions{})
	if len(entries) != 1 || entries[0].ClassID != timelinewire.TimelineEntryClassCompactionRecap ||
		entries[0].Anchor.Seq != 31 {
		t.Fatalf("marker entries = %+v", entries)
	}
	selected := map[timelinewire.TimelineEntryClass]bool{
		timelinewire.TimelineEntryClassPatrolFollowup:  true,
		timelinewire.TimelineEntryClassCompactionRecap: true,
	}
	if got := FoldBackgroundSelected(round, BackgroundFoldOptions{}, selected); len(got) != len(round) {
		t.Fatalf("round containing a compact marker was split or compressed: %d items", len(got))
	}
	pending := BackgroundFoldOptions{activePendingToolUseIDs: []string{"call-1"}}
	entries = TimelineEntries(round, pending)
	if len(entries) != 1 || entries[0].Eligibility != timelinewire.TimelineEligibilityLockedOutside ||
		entries[0].LockReason != timelinewire.TimelineLockReasonPending {
		t.Fatalf("marker inherited the round's pending boundary: %+v", entries)
	}
}

func TestTimelineEntriesLongBackgroundScanProjectsEveryRound(t *testing.T) {
	var items []proto.Item
	seq := 10
	for i := 0; i < 29; i++ {
		items = append(items, patrolRound(seq, i)...)
		seq += 4
	}
	entries := TimelineEntries(items, BackgroundFoldOptions{})
	if len(entries) != 29 {
		t.Fatalf("entries = %d, want one for each of 29 rounds", len(entries))
	}
	for i, entry := range entries {
		if entry.Anchor.Seq != int64(10+4*i) || entry.Anchor.ThroughSeq != int64(13+4*i) {
			t.Fatalf("entry %d anchor = %+v", i, entry.Anchor)
		}
	}
}
