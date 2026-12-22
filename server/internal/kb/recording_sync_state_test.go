package kb

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/recordingwire"
)

func TestRecordingStatesEmptyAndDeletedOrder(t *testing.T) {
	e := kbdocTestEngine(t)
	kept, deleted := e.RecordingSyncStates()
	if kept == nil || len(kept) != 0 {
		t.Fatalf("kept = %#v, want a non-nil empty slice", kept)
	}
	if deleted == nil || len(deleted) != 0 {
		t.Fatalf("deleted = %#v, want a non-nil empty slice", deleted)
	}

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	for _, id := range []string{
		"ffffffff-ffff-4fff-8fff-ffffffffffff",
		"22222222-2222-4222-8222-222222222222",
	} {
		if ok, err := e.DeleteRecording(id, now); ok || err != nil {
			t.Fatalf("tombstone %s: ok=%v err=%v", id, ok, err)
		}
	}
	_, gotDeleted := e.RecordingSyncStates()
	want := []recordingwire.ID{
		"22222222-2222-4222-8222-222222222222",
		"ffffffff-ffff-4fff-8fff-ffffffffffff",
	}
	if len(gotDeleted) != len(want) || gotDeleted[0] != want[0] || gotDeleted[1] != want[1] {
		t.Fatalf("deleted = %v, want %v", gotDeleted, want)
	}
}

func TestRecordingStatesProjectionMatchesLegacySync(t *testing.T) {
	e := kbdocTestEngine(t)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	olderStart := now.Add(-2 * time.Hour)
	newerStart := now.Add(-time.Hour)

	older := recUpload(3, olderStart, true, "older")
	older.Title = "Weekly notes"
	if _, err := e.PutRecording(recID, older, now); err != nil {
		t.Fatal(err)
	}
	trimmedAt := now.Add(-time.Minute)
	changeRecordingMeta(t, e, recID, func(r *Recording) { r.TrimmedAt = &trimmedAt })

	dayID := "33333333-3333-4333-8333-333333333333"
	day := recUpload(7, newerStart, false)
	day.Kind = RecordingDay
	if _, err := e.PutRecording(dayID, day, now); err != nil {
		t.Fatal(err)
	}
	recapAt := now.Add(-30 * time.Second)
	changeRecordingMeta(t, e, dayID, func(r *Recording) {
		r.Day = "2026-12-22"
		r.Part = 2
		r.Next = 9
		r.Base = 7
		r.RecapState = recordingwire.MinutesReady
		r.RecapFinal = true
		r.RecapFinalAt = &recapAt
	})

	kept, deleted := e.RecordingSyncStates()
	if len(deleted) != 0 || deleted == nil {
		t.Fatalf("deleted = %v, want empty non-nil", deleted)
	}
	if len(kept) != 2 || string(kept[0].ID) != dayID || string(kept[1].ID) != recID {
		t.Fatalf("newest-first order = %+v", kept)
	}

	gotDay := kept[0]
	if gotDay.Kind != RecordingDay || gotDay.Day != "2026-12-22" || gotDay.Part != 2 {
		t.Fatalf("day identity = %+v", gotDay)
	}
	if gotDay.Next == nil || *gotDay.Next != 9 || gotDay.Base == nil || *gotDay.Base != 7 {
		t.Fatalf("day cursors = next %v base %v", gotDay.Next, gotDay.Base)
	}
	if gotDay.RecapState != recordingwire.MinutesReady || !gotDay.RecapFinal ||
		gotDay.RecapFinalAt == nil || !gotDay.RecapFinalAt.Equal(recapAt) {
		t.Fatalf("day recap = %+v", gotDay)
	}

	gotMeeting := kept[1]
	if gotMeeting.Name != "Weekly notes" || gotMeeting.NameSource != NamedByTitle {
		t.Fatalf("meeting name = %q source %q", gotMeeting.Name, gotMeeting.NameSource)
	}
	if gotMeeting.Revision != 3 || !gotMeeting.Complete || !gotMeeting.StartedAt.Equal(olderStart) {
		t.Fatalf("meeting core state = %+v", gotMeeting)
	}
	if gotMeeting.MinutesState != "" || gotMeeting.TrimmedAt == nil || !gotMeeting.TrimmedAt.Equal(trimmedAt) {
		t.Fatalf("meeting minutes/trim = %+v", gotMeeting)
	}
	if gotMeeting.Next != nil || gotMeeting.Base != nil || gotMeeting.Kind == RecordingDay {
		t.Fatalf("non-day gained day fields: %+v", gotMeeting)
	}
}
