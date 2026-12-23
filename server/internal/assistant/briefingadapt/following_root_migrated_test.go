package briefingadapt_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/briefingadapt"
	"github.com/nwverse/persona/server/internal/assistant/feedwindow"
	"github.com/nwverse/persona/server/internal/modapi"
)

// The Inbox follow-up rules behind a routine's model facts, moved from the assistant root (#34788). The root's
// integration test still covers the InboxItem -> BriefInboxSignal conversion and the briefing run.

const (
	followNowWaiting     = "waiting"
	followNowCheckDue    = "check_due"
	followNowFollowUpAsk = "follow_up_ask"
)

func briefFollowingTestTime(at time.Time) *time.Time { return &at }

func briefFollowingTestItem(id, state string, checkAt *time.Time) modapi.BriefInboxSignal {
	return modapi.BriefInboxSignal{ID: id, Title: id, Now: state, Open: true, CheckAt: checkAt}
}

func briefFollowingTestTitles(rows []modapi.BriefFollow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Title
	}
	return out
}

// briefFollowingTestCopy copies every field these tests ask the pure function to read, including pointed-to state.
func briefFollowingTestCopy(items []modapi.BriefInboxSignal) []modapi.BriefInboxSignal {
	out := append([]modapi.BriefInboxSignal(nil), items...)
	for i := range out {
		if items[i].WaitingSince != nil {
			at := *items[i].WaitingSince
			out[i].WaitingSince = &at
		}
		if items[i].CheckAt != nil {
			at := *items[i].CheckAt
			out[i].CheckAt = &at
		}
	}
	return out
}

// Exactly 24 hours is not over a day. Done matters, other states and incomplete handling records never enter either list.
func TestBriefFollowingWaitingAgeThreshold(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	today := now
	items := []modapi.BriefInboxSignal{
		{ID: "23h", Title: "23h", Now: followNowWaiting, Open: true, WaitingSince: briefFollowingTestTime(now.Add(-23 * time.Hour))},
		{ID: "24h", Title: "24h", Now: followNowWaiting, Open: true, WaitingSince: briefFollowingTestTime(now.Add(-24 * time.Hour))},
		{ID: "25h", Title: "25h", Now: followNowWaiting, Open: true, WaitingSince: briefFollowingTestTime(now.Add(-25 * time.Hour))},
		{ID: "done", Title: "done", Now: followNowWaiting, Open: false, WaitingSince: briefFollowingTestTime(now.Add(-48 * time.Hour)), CheckAt: &today},
		{ID: "looking", Title: "looking", Now: "looking", Open: true, WaitingSince: briefFollowingTestTime(now.Add(-48 * time.Hour)), CheckAt: &today},
		{ID: "folded", Title: "folded", Now: "folded", Open: true, WaitingSince: briefFollowingTestTime(now.Add(-48 * time.Hour)), CheckAt: &today},
		{ID: "confirm", Title: "confirm", Now: "confirm_reply", Open: true, WaitingSince: briefFollowingTestTime(now.Add(-48 * time.Hour)), CheckAt: &today},
		{ID: "nil-handling", Title: "nil-handling", Now: followNowWaiting, Open: true},
		{ID: "nil-since", Title: "nil-since", Now: followNowWaiting, Open: true},
	}
	waiting, due := briefingadapt.Following(items, now, time.UTC)
	want := []modapi.BriefFollow{{Title: "25h"}}
	if !reflect.DeepEqual(waiting, want) {
		t.Fatalf("waiting = %+v, want %+v", waiting, want)
	}
	if len(due) != 0 {
		t.Fatalf("due = %+v, want no rows", due)
	}
}

// At 18:00 UTC it is already 02:00 the next day in Shanghai. The whole local day belongs in due, not the UTC day.
func TestBriefFollowingTodayUsesOwnerZoneAcrossUTCDate(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 13, 18, 0, 0, 0, time.UTC)     // 2026-11-14 02:00 in loc.
	day := time.Date(2026, 11, 13, 16, 0, 0, 0, time.UTC)     // 2026-11-14 00:00 in loc.
	nextDay := time.Date(2026, 11, 14, 16, 0, 0, 0, time.UTC) // 2026-11-15 00:00 in loc.
	items := []modapi.BriefInboxSignal{
		briefFollowingTestItem("later-today", followNowWaiting, briefFollowingTestTime(now.Add(2*time.Hour))),
		briefFollowingTestItem("tomorrow", followNowWaiting, briefFollowingTestTime(nextDay)),
		briefFollowingTestItem("yesterday", followNowWaiting, briefFollowingTestTime(day.Add(-time.Nanosecond))),
		briefFollowingTestItem("already-due", followNowWaiting, briefFollowingTestTime(now.Add(-time.Hour))),
		briefFollowingTestItem("local-start", followNowWaiting, briefFollowingTestTime(day)),
	}
	waiting, due := briefingadapt.Following(items, now, loc)
	if len(waiting) != 0 {
		t.Fatalf("waiting = %+v, want no rows", waiting)
	}
	want := []string{"local-start", "already-due", "later-today"}
	if got := briefFollowingTestTitles(due); !reflect.DeepEqual(got, want) {
		t.Fatalf("due titles = %v, want %v", got, want)
	}
}

// A matter already handed back is due even without a check time. Done and unrelated states stay out.
func TestBriefFollowingAlwaysListsReturnedFollowUps(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	items := []modapi.BriefInboxSignal{
		{ID: "follow-up", Title: "follow-up", Now: followNowFollowUpAsk, Open: true, Who: "Owner", Next: "Decide whether to continue"},
		briefFollowingTestItem("check-due", followNowCheckDue, nil),
		{ID: "done-check", Title: "done-check", Now: followNowCheckDue, Open: false},
		briefFollowingTestItem("needs-you", "needs_you", briefFollowingTestTime(now)),
		briefFollowingTestItem("ordinary-waiting", followNowWaiting, nil),
	}
	waiting, due := briefingadapt.Following(items, now, time.UTC)
	if len(waiting) != 0 {
		t.Fatalf("waiting = %+v, want no rows", waiting)
	}
	want := []modapi.BriefFollow{
		{Title: "check-due"},
		{Title: "follow-up", Who: "Owner", Next: "Decide whether to continue"},
	}
	if !reflect.DeepEqual(due, want) {
		t.Fatalf("due = %+v, want %+v", due, want)
	}
}

// Both lists are deterministic and capped at five: age and check time first, ids breaking ties, missing check times last.
func TestBriefFollowingSortsAndLimits(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	waitingItems := []modapi.BriefInboxSignal{
		{ID: "w-new", Title: "w-new", Now: followNowWaiting, Open: true, WaitingSince: briefFollowingTestTime(now.Add(-26 * time.Hour))},
		{ID: "w-tie-b", Title: "w-tie-b", Now: followNowWaiting, Open: true, WaitingSince: briefFollowingTestTime(now.Add(-40 * time.Hour))},
		{ID: "w-old", Title: "w-old", Now: followNowWaiting, Open: true, WaitingSince: briefFollowingTestTime(now.Add(-50 * time.Hour))},
		{ID: "w-extra", Title: "w-extra", Now: followNowWaiting, Open: true, WaitingSince: briefFollowingTestTime(now.Add(-25 * time.Hour))},
		{ID: "w-tie-a", Title: "w-tie-a", Now: followNowWaiting, Open: true, WaitingSince: briefFollowingTestTime(now.Add(-40 * time.Hour))},
		{ID: "w-mid", Title: "w-mid", Now: followNowWaiting, Open: true, WaitingSince: briefFollowingTestTime(now.Add(-30 * time.Hour))},
	}
	waiting, _ := briefingadapt.Following(waitingItems, now, time.UTC)
	wantWaiting := []string{"w-old", "w-tie-a", "w-tie-b", "w-mid", "w-new"}
	if got := briefFollowingTestTitles(waiting); !reflect.DeepEqual(got, wantWaiting) {
		t.Fatalf("waiting titles = %v, want %v", got, wantWaiting)
	}

	day := feedwindow.DayStart(now)
	tie := day.Add(2 * time.Hour)
	dueItems := []modapi.BriefInboxSignal{
		briefFollowingTestItem("d-nil-b", followNowFollowUpAsk, nil),
		briefFollowingTestItem("d-later", followNowWaiting, briefFollowingTestTime(day.Add(5*time.Hour))),
		briefFollowingTestItem("d-tie-b", followNowWaiting, briefFollowingTestTime(tie)),
		briefFollowingTestItem("d-first", followNowWaiting, briefFollowingTestTime(day.Add(time.Hour))),
		briefFollowingTestItem("d-nil-a", followNowCheckDue, nil),
		briefFollowingTestItem("d-tie-a", followNowWaiting, briefFollowingTestTime(tie)),
	}
	_, due := briefingadapt.Following(dueItems, now, time.UTC)
	wantDue := []string{"d-first", "d-tie-a", "d-tie-b", "d-later", "d-nil-a"}
	if got := briefFollowingTestTitles(due); !reflect.DeepEqual(got, wantDue) {
		t.Fatalf("due titles = %v, want %v", got, wantDue)
	}
}

// Only one-line, clipped title / who / next cross into the model. A matter can be in both lists; the input is untouched.
func TestBriefFollowingFormatsTextWithoutChangingInput(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	checkAt := now.Add(time.Hour)
	items := []modapi.BriefInboxSignal{
		{
			ID: "both", Title: "  Weekly report\nneeds a reply  ", Now: followNowWaiting, Open: true,
			WaitingSince: briefFollowingTestTime(now.Add(-25 * time.Hour)),
			Who:          "  Reviewer\n team ", Next: " Ask\nfor an update ", CheckAt: &checkAt,
		},
		{
			ID: "long", Title: strings.Repeat("t", 61), Now: followNowCheckDue, Open: true,
			Who: strings.Repeat("w", 81), Next: strings.Repeat("n", 81),
		},
		{ID: "nil-follow", Title: "No follow", Now: followNowFollowUpAsk, Open: true},
	}
	before := briefFollowingTestCopy(items)
	waiting, due := briefingadapt.Following(items, now, time.UTC)
	plain := modapi.BriefFollow{Title: "Weekly report needs a reply", Who: "Reviewer team", Next: "Ask for an update"}
	if want := []modapi.BriefFollow{plain}; !reflect.DeepEqual(waiting, want) {
		t.Fatalf("waiting = %+v, want %+v", waiting, want)
	}
	wantDue := []modapi.BriefFollow{
		plain,
		{Title: strings.Repeat("t", 60) + "…", Who: strings.Repeat("w", 80) + "…", Next: strings.Repeat("n", 80) + "…"},
		{Title: "No follow"},
	}
	if !reflect.DeepEqual(due, wantDue) {
		t.Fatalf("due = %+v, want %+v", due, wantDue)
	}
	if !reflect.DeepEqual(items, before) {
		t.Fatalf("the input changed:\n got %+v\nwant %+v", items, before)
	}
}
