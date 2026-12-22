package minutesalgo

import (
	"strings"
	"time"
	"unicode"
)

// MatchCalendar selects the calendar item a recording overlaps. When an item
// carries a valid EndAt after At, it matches iff [At, EndAt) overlaps the
// recording span [w.Start, w.To). Otherwise it falls back to the start-only
// window [w.From, w.To) (preserving CalendarAhead). Among candidates of the
// winning kind slice (events before meetings), ranking is deterministic:
// longest overlap wins, then closest start to w.Start, then shorter event span
// when both have valid EndAt, then earlier slice index. A zero recording start
// matches nothing, mirroring recordingwire.MatchWindow's damaged-recording rule.
func MatchCalendar(w CalendarWindow, kinds ...[]CalendarItem) (kind, idx int) {
	if w.Start.IsZero() {
		return -1, -1
	}
	for ki, items := range kinds {
		best := -1
		var bestCand calendarCandidate
		for ii, it := range items {
			if it.At.IsZero() || strings.TrimSpace(it.Title) == "" {
				continue
			}
			cand, ok := scoreCalendarItem(w, it)
			if !ok {
				continue
			}
			if best == -1 || betterCalendarCandidate(cand, bestCand) {
				best, bestCand = ii, cand
			}
		}
		if best != -1 {
			return ki, best
		}
	}
	return -1, -1
}

type calendarCandidate struct {
	overlap time.Duration
	gap     time.Duration
	span    time.Duration
}

func scoreCalendarItem(w CalendarWindow, it CalendarItem) (calendarCandidate, bool) {
	gap := it.At.Sub(w.Start)
	if gap < 0 {
		gap = -gap
	}
	if !it.EndAt.IsZero() && it.EndAt.After(it.At) && !w.To.IsZero() && w.To.After(w.Start) {
		if !it.At.Before(w.To) || !it.EndAt.After(w.Start) {
			return calendarCandidate{}, false
		}
		ovStart := w.Start
		if it.At.After(ovStart) {
			ovStart = it.At
		}
		ovEnd := w.To
		if it.EndAt.Before(ovEnd) {
			ovEnd = it.EndAt
		}
		return calendarCandidate{
			overlap: ovEnd.Sub(ovStart),
			gap:     gap,
			span:    it.EndAt.Sub(it.At),
		}, true
	}
	if !inCalendarWindow(w, it.At) {
		return calendarCandidate{}, false
	}
	return calendarCandidate{gap: gap}, true
}

func betterCalendarCandidate(cand, best calendarCandidate) bool {
	if cand.overlap != best.overlap {
		return cand.overlap > best.overlap
	}
	if cand.gap != best.gap {
		return cand.gap < best.gap
	}
	if cand.span > 0 && best.span > 0 && cand.span != best.span {
		return cand.span < best.span
	}
	return false
}

func inCalendarWindow(w CalendarWindow, at time.Time) bool {
	return !at.Before(w.From) && at.Before(w.To)
}

// MinutesPeople reports who attended: the people the meeting platform says
// joined when it named them, else the calendar attendees. joined is true only
// for the platform capture list. Verbatim move of writers.minutesPeople.
func MinutesPeople(in PeopleInput) (people []string, joined bool) {
	if len(in.CaptureParticipants) > 0 {
		return in.CaptureParticipants, true
	}
	if in.HasCalendar {
		return in.CalendarAttendees, false
	}
	return nil, false
}

// DueDate is s when it is a YYYY-MM-DD day from day (the meeting's,
// YYYY-MM-DD) to a year after it, else "". Days are compared as calendar dates
// (UTC midnights), so a time zone's missing midnight can't move one. Verbatim
// move of writers.dueDate.
func DueDate(s string, day string) string {
	d, err := time.Parse("2006-01-02", strings.TrimSpace(s))
	from, err2 := time.Parse("2006-01-02", day)
	if err != nil || err2 != nil || d.Before(from) || d.After(from.AddDate(1, 0, 0)) {
		return ""
	}
	return d.Format("2006-01-02")
}

// Spoken reports whether name is said in text. A name in Latin letters must be
// a whole word written as given ("Ann" is not in "planning", "Will" is not
// "will"); any other (Chinese and the like, which have no word breaks) is found
// as it is. Verbatim move of writers.spoken.
func Spoken(text, name string) bool {
	latin := true
	for _, c := range name {
		if c > unicode.MaxASCII {
			latin = false
			break
		}
	}
	if !latin {
		return strings.Contains(strings.ToLower(text), strings.ToLower(name))
	}
	for i := 0; ; {
		j := strings.Index(text[i:], name)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(name)
		if !WordByte(text, start-1) && !WordByte(text, end) {
			return true
		}
		i = start + 1
	}
}

// WordByte reports whether text[i] is an ASCII letter or digit (false outside
// text). Verbatim move of writers.wordByte.
func WordByte(text string, i int) bool {
	if i < 0 || i >= len(text) {
		return false
	}
	c := text[i]
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// MinutesWhen renders "2006-01-02 15:04–16:10" in the user's zone (the end's
// date too when it is another day). Verbatim move of writers.minutesWhen.
func MinutesWhen(start, end time.Time, zone *time.Location) string {
	s := start.In(zone)
	e := end.In(zone)
	if s.Format("2006-01-02") == e.Format("2006-01-02") {
		return s.Format("2006-01-02 15:04") + "–" + e.Format("15:04")
	}
	return s.Format("2006-01-02 15:04") + "–" + e.Format("2006-01-02 15:04")
}

// TodoKey is the task key MinutesTaskKey uses: who NUL what.
func TodoKey(who, what string) string { return who + "\x00" + what }

// KeepTodos carries the to-dos made of the previous minutes' actions over to
// the same task for the same person in newActions, so minutes made again don't
// offer what the user already added. It mutates the TodoID field of newActions
// in place. Verbatim move of writers.keepTodos.
func KeepTodos(newActions, oldActions []TodoAction) {
	made := map[string]TodoID{}
	for _, a := range oldActions {
		if a.TodoID != "" {
			made[TodoKey(a.Who, a.What)] = a.TodoID
		}
	}
	for i := range newActions {
		if t, ok := made[TodoKey(newActions[i].Who, newActions[i].What)]; ok {
			newActions[i].TodoID = t
		}
	}
}
