package writers

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	ai "github.com/nwverse/persona/server/internal/aiwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/modules/recording/writers/writerstest"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/recordingwire"
)

// The merging call of a long meeting: the parts' notes, each item at its cited line, a point or decision of a topic
// after its topic (#6563).
func TestGoldenMinutesMerge(t *testing.T) {
	start := time.Date(2026, 11, 10, 14, 0, 0, 0, goldenZone)
	in := prompts.KBMinutesMergeInput{
		Meeting: prompts.KBMinutesInput{Title: "发布评审", Meeting: "周会", Start: start, End: start.Add(2 * time.Hour), Weekday: "周二",
			Minutes: 120, Language: "zh-CN", Attendees: []string{"Ada", "Bo"}, Location: "三号会议室"},
		Parts: []prompts.KBMinutesPart{
			{Part: 1, From: "14:00:00", To: "14:59:50", Attendees: []string{"Ada"},
				Points: []prompts.KBMinutesNote{{Line: 3, Text: "导出超过 4 MB 的条目会被丢掉", Who: "Ada", Topic: "导出"},
					{Line: 12, Text: "回归测试覆盖不到老版本"}},
				Decisions: []prompts.KBMinutesNote{{Line: 40, Text: "这一版先保留上限", Topic: "导出"}}},
			{Part: 2, From: "15:00:00", To: "15:59:50", Where: "三号会议室",
				Decisions: []prompts.KBMinutesNote{{Photo: 2, Text: "白板上的排期照此执行", Topic: "发布排期"}},
				Actions:   []prompts.KBMinutesNote{{Line: 410, Text: "补上回归测试", Who: "Bo", By: "周五前", DueDate: "2026-11-13"}},
				Open:      []prompts.KBMinutesNote{{Line: 700, Text: "上限按条还是按录音"}}},
		},
	}
	writerstest.Golden(t, ".", "minutes_merge.system", prompts.RenderKBMinutesMerge(prompts.KBOwner{Owner: "示例用户"}))
	writerstest.Golden(t, ".", "minutes_merge.user", prompts.RenderKBMinutesMergeInput(in))
}

// What the model's answer must hold to count: something citing a line it read; a copy citing nothing doesn't hide one
// that does; a date only for a deadline said; a name in Latin letters only as a whole word written so.
func TestMinutesAnswerRules(t *testing.T) {
	e := ruleEngine()
	r := &Recording{ID: recID, StartedAt: time.Date(2026, 11, 10, 14, 0, 0, 0, goldenZone), Duration: 600,
		Calendar: &recordingwire.RecordingCalendar{Attendees: []string{"Ada"}}}
	read := []minutesLine{{N: 1, At: 0, Text: "we will ship on Friday, planning with Ann"}, {N: 2, At: 10, Text: "张三 来写测试"}}
	build := func(reply string) (*Minutes, error) {
		var a minutesAnswer
		if err := json.Unmarshal([]byte(reply), &a); err != nil {
			t.Fatal(err)
		}
		return e.buildMinutes(r, a, read, goldenZone, i18n.ZhHans)
	}
	for _, empty := range []string{`{}`, `{"title":"无法总结"}`, `{"points":[{"text":"","line":1}]}`,
		`{"headline":"只有结论","conclusions":[{"text":"定了","line":1}],"topics":[{"title":"空的"}]}`} {
		if _, err := build(empty); !errors.Is(err, errMinutesUnusable) {
			t.Errorf("%s: %v", empty, err)
		}
	}
	m, err := build(`{"attendees":["Will","Ann","Annie","张三","Ada","Zoe"],
	  "decisions":[{"text":"Ship Friday","line":999},{"text":"Ship Friday","line":1}],
	  "actions":[{"who":"Will","what":"ship","line":1},{"who":"张三","what":"写测试","due_date":"2026-11-12","line":2},
	             {"who":"Ann","what":"plan","by":"周四","due_date":"2026-11-12","line":1},{"what":"old","by":"去年","due_date":"2025-11-12","line":1}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Decisions) != 1 || m.Decisions[0].At != 0 {
		t.Errorf("decisions %+v", m.Decisions)
	}
	if got := strings.Join(m.Attendees, ","); got != "Ada,Ann,张三" {
		t.Errorf("attendees %s", got)
	}
	byWhat := map[string]MinutesAction{}
	for _, a := range m.Actions {
		byWhat[a.What] = a
	}
	if len(m.Actions) != 4 || byWhat["ship"].Who != "" || byWhat["plan"].Who != "Ann" || byWhat["plan"].DueDate != "2026-11-12" ||
		byWhat["old"].DueDate != "" || byWhat["写测试"].Who != "张三" || byWhat["写测试"].DueDate != "" {
		t.Errorf("actions %+v", m.Actions)
	}
	for in, want := range map[[2]string]bool{{"Ann said", "Ann"}: true, {"planning", "Ann"}: false, {"we will", "Will"}: false,
		{"Will, go", "Will"}: true, {"ask O'Neil", "O'Neil"}: true, {"张三来了", "张三"}: true, {"Bo2 left", "Bo"}: false} {
		if got := spoken(in[0], in[1]); got != want {
			t.Errorf("spoken(%q, %q) = %v", in[0], in[1], got)
		}
	}
	if dueDate("2026-11-10", "2026-11-10") != "2026-11-10" || dueDate("2026-11-09", "2026-11-10") != "" || dueDate("2027-11-11", "2026-11-10") != "" {
		t.Error("dueDate range")
	}
}

func TestMinutesUnusableAnswers(t *testing.T) {
	for _, unusable := range []error{ai.ErrNoObject, ai.ErrRefused, fmt.Errorf("%w (max_tokens 6000)", ai.ErrTruncated), &json.SyntaxError{}} {
		if !unusableAnswer(unusable) {
			t.Errorf("%v should count", unusable)
		}
	}
	if unusableAnswer(errors.New("ai: HTTP 503: overloaded")) {
		t.Error("an HTTP error should not count")
	}
	for _, unusable := range []error{ai.ErrUnterminated, fmt.Errorf("part 1 of 2: %w", ai.ErrNoObject)} {
		if !unusableAnswer(unusable) {
			t.Errorf("%v should count", unusable)
		}
	}
}

func TestMinutesChunkLimit(t *testing.T) {
	chunks, partial := chunkLines([]minutesLine{{N: 1, Text: "aaaa"}, {N: 2, Text: "bbbb"}, {N: 3, Text: "cccc"}}, 10, 25, 2)
	if len(chunks) != 2 || !partial {
		t.Errorf("chunks %v partial %v", chunks, partial)
	}
}

func TestMinutesModelLine(t *testing.T) {
	var l modelLine
	for in, want := range map[string]modelLine{`12`: 12, `"12"`: 12, `"[12]"`: 12, `"L7"`: 7, `"#3"`: 3, `0`: 0, `-2`: 0, `1.5`: 0, `"x"`: 0, `null`: 0, `{}`: 0} {
		l = 0
		if err := json.Unmarshal([]byte(in), &l); err != nil || l != want {
			t.Errorf("%s: %d %v", in, l, err)
		}
	}
}

func TestCalendarRequiresRecordingTime(t *testing.T) {
	at := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	r := &Recording{Kind: recordingwire.RecordingMeeting, StartedAt: at, Writer: &recordingwire.RecordingWriter{By: "ext:notes"}}
	event := &Item{At: at, Title: "Example review"}
	items := []*Item{event}
	if matchCalendar(r, items) != nil || minutesWhen(r, time.UTC) != "2026-12-10" {
		t.Fatal("date-only minutes acquired a calendar time")
	}
	m := &Minutes{Start: at, End: at.Add(time.Minute)}
	m.ApplyRecordingSpan(r, time.UTC)
	if !m.Start.IsZero() || !m.End.IsZero() || m.When != "2026-12-10" {
		t.Fatalf("earlier material retained a clock: %+v", m)
	}
	r.Duration = 60
	if matchCalendar(r, items) != event {
		t.Fatal("lost a timed midnight meeting")
	}
	r.Duration, r.Writer = 0, nil
	if matchCalendar(r, items) != event {
		t.Fatal("lost a native recording")
	}
}

type fakeMatchCore struct {
	recordingwire.Core
	mu       sync.Mutex
	recs     map[recordingwire.ID]*Recording
	events   []recordingwire.CalendarItem
	meetings []recordingwire.CalendarItem
	puts     int
	indexed  int
	recMu    sync.Mutex
	meetMu   sync.Mutex
	filesMu  sync.RWMutex
	metaMu   sync.Mutex
	now      time.Time
}

func (c *fakeMatchCore) ReadOnly() bool                  { return false }
func (c *fakeMatchCore) Zone() *time.Location            { return time.UTC }
func (c *fakeMatchCore) KBDoc() recordingwire.KBDocStore { return nil }
func (c *fakeMatchCore) Now() time.Time                  { return c.now }
func (c *fakeMatchCore) Logf(string, ...any)             {}
func (c *fakeMatchCore) Locks() recordingwire.Locks {
	return recordingwire.Locks{
		Recordings: &c.recMu,
		Meeting:    &c.meetMu,
		Files:      &c.filesMu,
		FilesRead:  c.filesMu.RLocker(),
		Meta:       &c.metaMu,
	}
}
func (c *fakeMatchCore) Recording(id recordingwire.ID) (*Recording, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.recs[id]
	if !ok {
		return nil, false
	}
	cp := *r
	if r.Meeting != nil {
		m := *r.Meeting
		cp.Meeting = &m
	}
	cp.Items = append([]string(nil), r.Items...)
	return &cp, true
}
func (c *fakeMatchCore) Recordings() []*Recording {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*Recording, 0, len(c.recs))
	for _, r := range c.recs {
		cp := *r
		out = append(out, &cp)
	}
	return out
}
func (c *fakeMatchCore) CalendarItems(kind recordingwire.CalendarKind) []recordingwire.CalendarItem {
	if kind == recordingwire.CalendarEvents {
		return c.events
	}
	return c.meetings
}
func (c *fakeMatchCore) RecordingName(r *Recording) string {
	switch r.NameSource() {
	case recordingwire.NamedByRename:
		return r.Renamed
	case recordingwire.NamedByTitle:
		return r.Title
	case recordingwire.NamedByCalendar:
		return r.CalendarTitle()
	case recordingwire.NamedByModel:
		return r.AITitle
	default:
		return "recording"
	}
}
func (c *fakeMatchCore) PutMeta(r *Recording) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.puts++
	cp := *r
	if r.Meeting != nil {
		m := *r.Meeting
		cp.Meeting = &m
	}
	cp.Items = append([]string(nil), r.Items...)
	c.recs[r.ID] = &cp
	return nil
}
func (c *fakeMatchCore) Index(recordingwire.IndexEntry) {
	c.mu.Lock()
	c.indexed++
	c.mu.Unlock()
}

func TestMatchRecordingsSafeBackfill(t *testing.T) {
	pst := time.FixedZone("PST", -8*3600)
	evStart := time.Date(2026, 12, 21, 16, 30, 0, 0, pst)
	evEnd := time.Date(2026, 12, 21, 18, 0, 0, 0, pst)
	recStart := time.Date(2026, 12, 21, 17, 29, 0, 0, pst)
	recEnd := time.Date(2026, 12, 21, 17, 39, 0, 0, pst)

	const (
		idLateUnnamed = "11111111-1111-4111-8111-111111111111"
		idManualTitle = "22222222-2222-4222-8222-222222222222"
		idExisting    = "33333333-3333-4333-8333-333333333333"
		idNoOverlap   = "44444444-4444-4444-8444-444444444444"
	)

	existingRef := &recordingwire.MeetingRef{Kind: recordingwire.MeetingRefEvents, ID: "ev-kept", Name: "Kept event"}
	farStart := time.Date(2026, 12, 21, 20, 0, 0, 0, pst)
	farEnd := farStart.Add(15 * time.Minute)

	core := &fakeMatchCore{
		now: evEnd.Add(48 * time.Hour),
		events: []recordingwire.CalendarItem{
			{Kind: recordingwire.CalendarEvents, ID: "ev-long", Title: "Afternoon sync", At: evStart, EndAt: evEnd},
		},
		recs: map[recordingwire.ID]*Recording{
			idLateUnnamed: {
				ID: idLateUnnamed, Kind: recordingwire.RecordingMeeting, Complete: true, Chars: 120,
				Revision: 10, MatchedRev: 10, MatchVersion: 0,
				StartedAt: recStart, EndedAt: &recEnd, Duration: 600,
				MinutesState: recordingwire.MinutesReady, MinutesRev: 10,
				Name: "recording",
			},
			idManualTitle: {
				ID: idManualTitle, Kind: recordingwire.RecordingMeeting, Complete: true, Chars: 120,
				Revision: 10, MatchedRev: 10, MatchVersion: 0,
				StartedAt: recStart, EndedAt: &recEnd, Duration: 600,
				Renamed: "My custom title", Name: "My custom title",
				MinutesState: recordingwire.MinutesReady, MinutesRev: 10,
			},
			idExisting: {
				ID: idExisting, Kind: recordingwire.RecordingMeeting, Complete: true, Chars: 120,
				Revision: 10, MatchedRev: 10, MatchVersion: 0,
				StartedAt: recStart, EndedAt: &recEnd, Duration: 600,
				Meeting: existingRef, Name: "Kept event",
				MinutesState: recordingwire.MinutesReady, MinutesRev: 10,
			},
			idNoOverlap: {
				ID: idNoOverlap, Kind: recordingwire.RecordingMeeting, Complete: true, Chars: 120,
				Revision: 10, MatchedRev: 10, MatchVersion: 0,
				StartedAt: farStart, EndedAt: &farEnd, Duration: 900,
				Name: "Ad hoc note",
			},
		},
	}

	eng := &engine{Store: newStore(core, &storeState{})}
	eng.matchRecordings(core.now)

	// Unnamed late recording is safely linked without re-planning minutes.
	late := core.recs[idLateUnnamed]
	if late.Meeting == nil || late.Meeting.ID != "ev-long" {
		t.Fatalf("expected late recording matched to ev-long, got %+v", late.Meeting)
	}
	if late.MatchVersion != recordingwire.MatchVersionSpanOverlap {
		t.Fatalf("MatchVersion = %d, want %d", late.MatchVersion, recordingwire.MatchVersionSpanOverlap)
	}
	if late.Name != "Afternoon sync" {
		t.Fatalf("unnamed recording name = %q, want %q", late.Name, "Afternoon sync")
	}
	if late.MinutesState != recordingwire.MinutesReady || late.MinutesRev != 10 {
		t.Fatalf("backfill must not re-plan minutes: state=%q rev=%d", late.MinutesState, late.MinutesRev)
	}

	// Manual rename is preserved while Meeting ref is attached.
	manual := core.recs[idManualTitle]
	if manual.Meeting == nil || manual.Meeting.ID != "ev-long" {
		t.Fatalf("manual recording should still link ev-long, got %+v", manual.Meeting)
	}
	if manual.Name != "My custom title" || manual.Renamed != "My custom title" {
		t.Fatalf("manual rename overwritten: name=%q renamed=%q", manual.Name, manual.Renamed)
	}

	// Existing Meeting match is never overwritten.
	kept := core.recs[idExisting]
	if kept.Meeting == nil || kept.Meeting.ID != "ev-kept" {
		t.Fatalf("existing meeting overwritten: %+v", kept.Meeting)
	}

	// Non-overlapping recording is not rewritten on disk.
	if core.puts != 2 {
		t.Fatalf("PutMeta called %d times, want 2 (only matched backfill entries)", core.puts)
	}
}
