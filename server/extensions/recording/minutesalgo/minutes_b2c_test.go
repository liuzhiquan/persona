package minutesalgo

import (
	"strings"
	"testing"
	"time"
)

// --- ChunkLines ------------------------------------------------------------

func TestChunkLinesBoundariesAndPartial(t *testing.T) {
	// All fit in one chunk.
	lines := []Line{{N: 1, Text: "aaaa"}, {N: 2, Text: "bbbb"}}
	chunks, partial := ChunkLines(lines, 1000, 100, 3)
	if partial || len(chunks) != 1 {
		t.Fatalf("single-fit: chunks=%d partial=%v", len(chunks), partial)
	}
	if len(chunks[0]) != 2 {
		t.Fatalf("single chunk should keep both lines")
	}
	// Empty input.
	if c, p := ChunkLines(nil, 10, 25, 2); c != nil || p {
		t.Fatalf("empty: c=%v p=%v", c, p)
	}
	// Splits and caps at max chunks with partial.
	chunks, partial = ChunkLines([]Line{{N: 1, Text: "aaaa"}, {N: 2, Text: "bbbb"}, {N: 3, Text: "cccc"}}, 10, 25, 2)
	if len(chunks) != 2 || !partial {
		t.Fatalf("split: chunks=%d partial=%v", len(chunks), partial)
	}
}

func TestLineWeightIncludesSpeakerMarker(t *testing.T) {
	plain := Line{N: 1, Text: "Short sentence"}
	tagged := Line{N: 1, Text: "Short sentence", Speaker: "s12", Unsure: true}
	if LineWeight(tagged) <= LineWeight(plain) {
		t.Fatalf("tagged weight %d should exceed plain %d", LineWeight(tagged), LineWeight(plain))
	}
	persona := Line{N: 1, Text: "Short sentence", Persona: true}
	if LineWeight(persona) <= LineWeight(plain) {
		t.Fatalf("persona weight should exceed plain")
	}
}

// --- RenderMinutesLines ----------------------------------------------------

func TestRenderMinutesLinesFormats(t *testing.T) {
	start := time.Date(2026, 11, 10, 14, 0, 0, 0, time.UTC)
	zone := time.UTC
	lines := []Line{
		{N: 1, At: 0, Text: "hello"},
		{N: 2, At: 10, Text: "world", Speaker: "s2"},
		{N: 3, At: 20, Text: "maybe", Speaker: "s1", Unsure: true},
		{N: 4, At: 30, Text: "bot", Persona: true},
		{Photo: 1, At: 40, Text: "whiteboard"},
		{Artifact: 2, At: 50, Text: "doc"},
	}
	got := RenderMinutesLines(lines, start, zone)
	want := strings.Join([]string{
		"[1] 14:00:00 hello",
		"[2] 14:00:10 〔S2〕 world",
		"[3] 14:00:20 〔S1?〕 maybe",
		"[4] 14:00:30 〔Persona〕 bot",
		"[P1] 14:00:40 photo: whiteboard",
		"[M2] 14:00:50 doc",
	}, "\n")
	if got != want {
		t.Fatalf("render:\n%s\nwant:\n%s", got, want)
	}
}

// --- NotedLines ------------------------------------------------------------

func TestNotedLinesCollectsCitations(t *testing.T) {
	read := []Line{{N: 1}, {N: 2}, {N: 3}, {N: 4}}
	parts := []NotedPart{{Debates: []NotedDebate{{
		Positions: []NotedPosition{{Line: 2, Also: []NotedAlso{{Line: 3}}}},
	}}}}
	kept := NotedLines(read, parts)
	var nums []int
	for _, l := range kept {
		nums = append(nums, l.N)
	}
	if len(nums) != 2 || nums[0] != 2 || nums[1] != 3 {
		t.Fatalf("kept %v want [2 3]", nums)
	}
}

func TestNotedLinesNotesAndOutcome(t *testing.T) {
	read := []Line{{N: 1}, {N: 2}, {N: 3}, {N: 4}, {Photo: 1}, {Artifact: 1}}
	parts := []NotedPart{{
		Points:  []NotedCitation{{Line: 1}},
		Actions: []NotedCitation{{Photo: 1}},
		Open:    []NotedCitation{{Artifact: 1}},
		Debates: []NotedDebate{{Positions: []NotedPosition{{Line: 2}}, OutcomeLine: 4}},
	}}
	kept := NotedLines(read, parts)
	// 1 (point), photo1, artifact1, 2 (position), 4 (outcome); line3 not cited.
	var keys []string
	for _, l := range kept {
		if l.Photo > 0 {
			keys = append(keys, "P"+itoa(l.Photo))
		} else if l.Artifact > 0 {
			keys = append(keys, "M"+itoa(l.Artifact))
		} else {
			keys = append(keys, "L"+itoa(l.N))
		}
	}
	want := []string{"L1", "L2", "L4", "P1", "M1"}
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Fatalf("kept %v want %v", keys, want)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// --- MatchCalendar ---------------------------------------------------------

func TestMatchCalendarOverlapAndTieBreak(t *testing.T) {
	start := time.Date(2026, 11, 10, 14, 0, 0, 0, time.UTC)
	window := CalendarWindow{Start: start, From: start.Add(-15 * time.Minute), To: start.Add(30 * time.Minute)}
	events := []CalendarItem{
		{At: start.Add(-10 * time.Minute), Title: "before"}, // in window
		{At: start.Add(5 * time.Minute), Title: "closest"},  // closest
		{At: start.Add(40 * time.Minute), Title: "after end"},
		{At: time.Time{}, Title: "no time"},
		{At: start, Title: "   "}, // blank title
	}
	meetings := []CalendarItem{{At: start.Add(2 * time.Minute), Title: "meeting"}}
	// Events kind wins over meetings kind even though meeting is closer.
	ki, ii := MatchCalendar(window, events, meetings)
	if ki != 0 || ii != 1 {
		t.Fatalf("got kind=%d idx=%d want 0,1 (closest event)", ki, ii)
	}
	// With no events, meetings match.
	ki, ii = MatchCalendar(window, nil, meetings)
	if ki != 1 || ii != 0 {
		t.Fatalf("meetings fallback got %d,%d want 1,0", ki, ii)
	}
	// Tie in distance keeps the earlier slice element (strict <).
	tie := []CalendarItem{
		{At: start.Add(5 * time.Minute), Title: "first"},
		{At: start.Add(-5 * time.Minute), Title: "second"},
	}
	if _, ii := MatchCalendar(window, tie); ii != 0 {
		t.Fatalf("tie should keep first index, got %d", ii)
	}
	// Nothing in window.
	if ki, ii := MatchCalendar(window, []CalendarItem{{At: start.Add(2 * time.Hour), Title: "x"}}); ki != -1 || ii != -1 {
		t.Fatalf("no match got %d,%d", ki, ii)
	}
	// Zero start matches nothing.
	if ki, _ := MatchCalendar(CalendarWindow{}, events); ki != -1 {
		t.Fatalf("zero start must not match")
	}
}

func TestMatchCalendarSpanOverlapAndRanking(t *testing.T) {
	loc := time.FixedZone("PST", -8*3600)
	evStart := time.Date(2026, 12, 21, 16, 30, 0, 0, loc)
	evEnd := time.Date(2026, 12, 21, 18, 0, 0, 0, loc)

	// Late recording (17:29-17:39) inside 16:30-18:00 event must match.
	recStart := time.Date(2026, 12, 21, 17, 29, 0, 0, loc)
	recEnd := time.Date(2026, 12, 21, 17, 39, 0, 0, loc)
	lateWin := CalendarWindow{Start: recStart, From: recStart.Add(-15 * time.Minute), To: recEnd}
	if ki, ii := MatchCalendar(lateWin, []CalendarItem{{At: evStart, EndAt: evEnd, Title: "Long sync"}}); ki != 0 || ii != 0 {
		t.Fatalf("late recording should match ongoing event, got %d,%d", ki, ii)
	}

	// Recording starting before event within CalendarAhead=15m and continuing into it overlaps.
	earlyStart := evStart.Add(-10 * time.Minute)
	earlyWin := CalendarWindow{Start: earlyStart, From: earlyStart.Add(-15 * time.Minute), To: evStart.Add(10 * time.Minute)}
	if ki, ii := MatchCalendar(earlyWin, []CalendarItem{{At: evStart, EndAt: evEnd, Title: "Long sync"}}); ki != 0 || ii != 0 {
		t.Fatalf("early start entering event should match, got %d,%d", ki, ii)
	}

	// Recording starting after event ended must not match the finished event.
	afterStart := evEnd.Add(5 * time.Minute)
	afterWin := CalendarWindow{Start: afterStart, From: afterStart.Add(-15 * time.Minute), To: afterStart.Add(20 * time.Minute)}
	if ki, ii := MatchCalendar(afterWin,
		[]CalendarItem{
			{At: evStart, EndAt: evEnd, Title: "Finished"},
			{At: evEnd, EndAt: evEnd.Add(time.Hour), Title: "Next"},
		}); ki != 0 || ii != 1 {
		t.Fatalf("expected back-to-back next event (0,1), got %d,%d", ki, ii)
	}

	// No EndAt retains CalendarAhead=15m fallback.
	noEndWin := CalendarWindow{Start: evStart.Add(10 * time.Minute), From: evStart.Add(-5 * time.Minute), To: evStart.Add(25 * time.Minute)}
	if ki, ii := MatchCalendar(noEndWin, []CalendarItem{{At: evStart, Title: "No end"}}); ki != 0 || ii != 0 {
		t.Fatalf("no-end fallback should match within ahead window, got %d,%d", ki, ii)
	}
	tooLateNoEnd := CalendarWindow{Start: evStart.Add(20 * time.Minute), From: evStart.Add(5 * time.Minute), To: evStart.Add(35 * time.Minute)}
	if ki, ii := MatchCalendar(tooLateNoEnd, []CalendarItem{{At: evStart, Title: "No end"}}); ki != -1 || ii != -1 {
		t.Fatalf("no-end event older than 15m should not match, got %d,%d", ki, ii)
	}

	// Multiple overlapping events: longest overlap wins over closer start.
	multiStart := time.Date(2026, 12, 21, 10, 0, 0, 0, loc)
	multiWin := CalendarWindow{Start: multiStart, From: multiStart.Add(-15 * time.Minute), To: multiStart.Add(60 * time.Minute)}
	candidates := []CalendarItem{
		{At: multiStart, EndAt: multiStart.Add(10 * time.Minute), Title: "Brief overlap"},
		{At: multiStart.Add(-15 * time.Minute), EndAt: multiStart.Add(60 * time.Minute), Title: "Full overlap"},
	}
	if ki, ii := MatchCalendar(multiWin, candidates); ki != 0 || ii != 1 {
		t.Fatalf("longest overlap should win (0,1), got %d,%d", ki, ii)
	}

	// Equal overlap and equal start gap: shorter event span wins over all-day block.
	sameOverlap := []CalendarItem{
		{At: multiStart, EndAt: multiStart.Add(12 * time.Hour), Title: "All-day block"},
		{At: multiStart, EndAt: multiStart.Add(time.Hour), Title: "Exact meeting"},
	}
	if ki, ii := MatchCalendar(multiWin, sameOverlap); ki != 0 || ii != 1 {
		t.Fatalf("shorter span should beat all-day block on tie (0,1), got %d,%d", ki, ii)
	}

	// Events kind still wins over meetings kind even when meeting has longer overlap.
	if ki, ii := MatchCalendar(multiWin,
		[]CalendarItem{{At: multiStart, EndAt: multiStart.Add(5 * time.Minute), Title: "Event"}},
		[]CalendarItem{{At: multiStart, EndAt: multiStart.Add(60 * time.Minute), Title: "Meeting"}}); ki != 0 || ii != 0 {
		t.Fatalf("events kind must win over meetings kind, got %d,%d", ki, ii)
	}
}

// --- MinutesPeople ---------------------------------------------------------

func TestMinutesPeople(t *testing.T) {
	if p, joined := MinutesPeople(PeopleInput{CaptureParticipants: []string{"Ada", "Bo"}}); !joined || len(p) != 2 {
		t.Errorf("capture: %v %v", p, joined)
	}
	if p, joined := MinutesPeople(PeopleInput{HasCalendar: true, CalendarAttendees: []string{"Cy"}}); joined || len(p) != 1 || p[0] != "Cy" {
		t.Errorf("calendar: %v %v", p, joined)
	}
	// Empty capture falls through to calendar.
	if p, joined := MinutesPeople(PeopleInput{CaptureParticipants: []string{}, HasCalendar: true, CalendarAttendees: []string{"Cy"}}); joined || len(p) != 1 {
		t.Errorf("empty capture should fall through: %v %v", p, joined)
	}
	if p, joined := MinutesPeople(PeopleInput{}); joined || p != nil {
		t.Errorf("none: %v %v", p, joined)
	}
}

// --- DueDate ---------------------------------------------------------------

func TestDueDate(t *testing.T) {
	if got := DueDate("2026-11-10", "2026-11-10"); got != "2026-11-10" {
		t.Errorf("same day %q", got)
	}
	if got := DueDate("2026-11-09", "2026-11-10"); got != "" {
		t.Errorf("before day should be empty, got %q", got)
	}
	if got := DueDate("2027-11-11", "2026-11-10"); got != "" {
		t.Errorf("over a year should be empty, got %q", got)
	}
	if got := DueDate(" 2026-12-01 ", "2026-11-10"); got != "2026-12-01" {
		t.Errorf("trimmed %q", got)
	}
	if got := DueDate("not-a-date", "2026-11-10"); got != "" {
		t.Errorf("garbage %q", got)
	}
	// Exactly one year after is allowed.
	if got := DueDate("2027-11-10", "2026-11-10"); got != "2027-11-10" {
		t.Errorf("one year after %q", got)
	}
}

// --- Spoken / WordByte -----------------------------------------------------

func TestSpoken(t *testing.T) {
	cases := map[[2]string]bool{
		{"Ann said", "Ann"}:      true,
		{"planning", "Ann"}:      false,
		{"we will", "Will"}:      false,
		{"Will, go", "Will"}:     true,
		{"ask O'Neil", "O'Neil"}: true,
		{"张三来了", "张三"}:           true,
		{"Bo2 left", "Bo"}:       false,
		{"Bob and Bo", "Bo"}:     true,
		{"", "Ann"}:              false,
	}
	for kv, want := range cases {
		if got := Spoken(kv[0], kv[1]); got != want {
			t.Errorf("Spoken(%q,%q)=%v want %v", kv[0], kv[1], got, want)
		}
	}
}

func TestWordByte(t *testing.T) {
	if !WordByte("abc", 0) || !WordByte("a1", 1) {
		t.Error("alnum should be word byte")
	}
	if WordByte("a b", 1) || WordByte("abc", 3) || WordByte("abc", -1) {
		t.Error("space/out-of-range should not be word byte")
	}
}

// --- MinutesWhen -----------------------------------------------------------

func TestMinutesWhenSameAndNextDay(t *testing.T) {
	zone := time.FixedZone("X", 8*3600)
	start := time.Date(2026, 11, 10, 14, 0, 0, 0, zone)
	end := start.Add(70 * time.Minute)
	if got := MinutesWhen(start, end, zone); got != "2026-11-10 14:00–15:10" {
		t.Errorf("same day %q", got)
	}
	next := start.Add(20 * time.Hour)
	if got := MinutesWhen(start, next, zone); got != "2026-11-10 14:00–2026-11-11 10:00" {
		t.Errorf("next day %q", got)
	}
}

// --- KeepTodos -------------------------------------------------------------

func TestKeepTodos(t *testing.T) {
	new := []TodoAction{{Who: "Bo", What: "Ship", TodoID: ""}, {Who: "Ada", What: "Doc", TodoID: "existing"}}
	old := []TodoAction{{Who: "Bo", What: "Ship", TodoID: "t1"}, {Who: "Cy", What: "Other", TodoID: "t2"}}
	KeepTodos(new, old)
	if new[0].TodoID != "t1" {
		t.Errorf("Bo should carry t1, got %q", new[0].TodoID)
	}
	if new[1].TodoID != "existing" {
		t.Errorf("unmatched must keep its own id, got %q", new[1].TodoID)
	}
}

// --- FirstN ----------------------------------------------------------------

func TestFirstN(t *testing.T) {
	if got := FirstN([]int{1, 2, 3}, 2); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Errorf("FirstN cap %v", got)
	}
	full := []int{1, 2}
	if got := FirstN(full, 5); len(got) != 2 {
		t.Errorf("FirstN below n should return all")
	}
}
