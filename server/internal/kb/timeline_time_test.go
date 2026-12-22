package kb

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// A compression that runs long after its messages (a model that failed for days, a knowledge base switched on over
// old history) dates the project timeline line it adds by those messages, not by when it ran (#38893): a first
// compression by the chat's last message, and each window of a backlog by the newest minute it read.
func TestCompressionDatesTheTimelineByItsMessages(t *testing.T) {
	said := pacingStart().Add(9 * time.Hour)
	clock := &syncClock{now: said}
	e := pacingEngine(t, t.TempDir(), &pacingClock{now: said}, &recordingPacingModel{}, DefaultPacing())
	e.clock = clock.Now
	pacingChat(t, e, "c-late", "alpha", said)
	write := func(at time.Time, text string) {
		t.Helper()
		c := mustChat(t, e, "c-late")
		if err := e.Store.AppendMessages(c, []Line{{At: at, Sender: "Sam", Text: text}}); err != nil {
			t.Fatal(err)
		}
		c = mustChat(t, e, "c-late")
		c.Pending++
		c.LastAt = at
		if err := e.Store.PutChat(c); err != nil {
			t.Fatal(err)
		}
	}
	compress := func() {
		t.Helper()
		if err := e.Compress(context.Background(), mustChat(t, e, "c-late")); err != nil {
			t.Fatal(err)
		}
	}
	stamp := func(at time.Time) string { return at.In(e.Store.Zone()).Format("2006-01-02 15:04") }
	lineAt := func(line string) time.Time {
		t.Helper()
		at, err := time.ParseInLocation("2006-01-02 15:04", strings.TrimPrefix(line, "- ")[:len("2006-01-02 15:04")], e.Store.Zone())
		if err != nil {
			t.Fatalf("timeline line %q: %v", line, err)
		}
		return at
	}
	slug := Slug(pacingProjectNames["alpha"])

	write(said, "kickoff")
	clock.Set(said.Add(48 * time.Hour))
	compress()
	lines := e.Store.Log(slug, 10)
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "- "+stamp(said)+" · ") {
		t.Fatalf("after the first compression, two days late: timeline %q, want one line dated %s", lines, stamp(said))
	}

	// A backlog read in two windows: each line is dated by the newest minute its own window read.
	first, last := said.Add(10*time.Minute), said.Add(19*time.Minute)
	for i := range 10 {
		write(first.Add(time.Duration(i)*time.Minute), fmt.Sprintf("backlog-%d %s", i, strings.Repeat("x", 3000)))
	}
	clock.Set(said.Add(72 * time.Hour))
	compress()
	if !mustChat(t, e, "c-late").CompressMore {
		t.Fatal("the first window read the whole backlog")
	}
	compress()
	lines = e.Store.Log(slug, 10)
	if len(lines) != 3 {
		t.Fatalf("timeline %q, want three lines", lines)
	}
	if at := lineAt(lines[1]); at.Before(first) || !at.Before(last) {
		t.Errorf("the backlog's first window is dated %s, want from %s and before %s", stamp(at), stamp(first), stamp(last))
	}
	if !strings.HasPrefix(lines[2], "- "+stamp(last)+" · ") {
		t.Errorf("the backlog's last window: %q, want it dated %s", lines[2], stamp(last))
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "- "+stamp(clock.Now())) {
			t.Errorf("a line carries the compression time: %q", line)
		}
	}
}

func TestTimelineAtNeverPassesNow(t *testing.T) {
	now := time.Date(2026, 12, 22, 22, 0, 0, 0, time.UTC)
	read, last := now.Add(-50*time.Hour), now.Add(-2*time.Hour)
	for _, tc := range []struct {
		name   string
		newest time.Time
		lastAt time.Time
		want   time.Time
	}{
		{"the window's newest minute", read, last, read},
		{"no timed minute read: the chat's last message", time.Time{}, last, last},
		{"neither: now", time.Time{}, time.Time{}, now},
		{"a message dated after now: now", now.Add(time.Hour), last, now},
	} {
		if got := timelineAt(&Chat{LastAt: tc.lastAt}, compressWindow{newest: tc.newest}, now); !got.Equal(tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A project stretch's date floor is its earliest line, wherever that line is: lines are appended as they are written,
// so a compression that caught up on old messages adds one older than the lines above it.
func TestEarliestTimelineDayTakesTheOldestLine(t *testing.T) {
	lines := []string{
		"- 2026-12-22 18:21 · Team · shipped",
		"- 2026-12-02 09:15 · Team · planned",
		"not a timeline line",
		"- 2026-12-10 12:00 · Team · reviewed",
	}
	if got := earliestTimelineDay(lines); got != "2026-12-02" {
		t.Errorf("earliestTimelineDay = %q, want 2026-12-02", got)
	}
	if got := earliestTimelineDay([]string{"no date here"}); got != "" {
		t.Errorf("earliestTimelineDay without dates = %q, want empty", got)
	}
}
