package intake

import (
	"sort"
	"time"
)

// KindSummary is one today's total, goal and active entries.
type KindSummary struct {
	Today   Amount
	Goal    int
	Entries []Entry
}

// DayTotal is one local calendar day's active totals.
type DayTotal struct {
	Date    string
	Water   Amount
	Protein Amount
}

// Dashboard is the bounded page projection. It contains no notes outside the
// explicit entry list and is never used by the home-status provider verbatim.
type Dashboard struct {
	Water   KindSummary
	Protein KindSummary
	Days    []DayTotal
	Zone    string
	From    time.Time
	Until   time.Time
}

func locationOrUTC(loc *time.Location) *time.Location {
	if loc == nil {
		return time.UTC
	}
	return loc
}

// dayStart resolves a civil date in loc. When DST springs forward at midnight,
// Go normalizes the nonexistent time to the previous day; ZoneBounds moves the
// boundary to the transition instant so the date does not start early.
func dayStart(year int, month time.Month, day int, loc *time.Location) time.Time {
	loc = locationOrUTC(loc)
	cal := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	y, m, d := cal.Date()
	t := time.Date(y, m, d, 0, 0, 0, 0, loc)
	if t.Year() != y || t.Month() != m || t.Day() != d {
		_, end := t.ZoneBounds()
		if !end.IsZero() {
			return end.In(loc)
		}
	}
	return t
}

func dayRange(now time.Time, loc *time.Location, days int) (time.Time, time.Time) {
	loc = locationOrUTC(loc)
	y, m, d := now.In(loc).Date()
	return dayStart(y, m, d+1-days, loc), dayStart(y, m, d+1, loc)
}

func summarize(entries []Entry, settings Settings, now time.Time, loc *time.Location, days int) Dashboard {
	loc = locationOrUTC(loc)
	if days < 1 {
		days = 1
	}
	y, m, d := now.In(loc).Date()
	from, until := dayRange(now, loc, days)
	v := Dashboard{
		Water:   KindSummary{Goal: settings.Water.Goal, Entries: []Entry{}},
		Protein: KindSummary{Goal: settings.Protein.Goal, Entries: []Entry{}},
		Days:    make([]DayTotal, days),
		Zone:    loc.String(),
		From:    from,
		Until:   until,
	}
	byDate := make(map[string]int, days)
	water := make([]int64, days)
	protein := make([]int64, days)
	for i := range v.Days {
		date := time.Date(y, m, d+1-days+i, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
		v.Days[i].Date = date
		byDate[date] = i
	}
	for _, entry := range entries {
		if entry.DeletedAt != nil {
			continue
		}
		i, ok := byDate[entry.At.In(loc).Format(time.DateOnly)]
		if !ok {
			continue
		}
		switch entry.Kind {
		case KindWater:
			water[i] += entry.Amount.tenths
			if i == days-1 {
				v.Water.Entries = append(v.Water.Entries, entry)
			}
		case KindProtein:
			protein[i] += entry.Amount.tenths
			if i == days-1 {
				v.Protein.Entries = append(v.Protein.Entries, entry)
			}
		}
	}
	for i := range v.Days {
		v.Days[i].Water = AmountFromTenths(water[i])
		v.Days[i].Protein = AmountFromTenths(protein[i])
	}
	sort.Slice(v.Water.Entries, func(i, j int) bool {
		a, b := v.Water.Entries[i], v.Water.Entries[j]
		if a.At.Equal(b.At) {
			return a.ID > b.ID
		}
		return a.At.After(b.At)
	})
	sort.Slice(v.Protein.Entries, func(i, j int) bool {
		a, b := v.Protein.Entries[i], v.Protein.Entries[j]
		if a.At.Equal(b.At) {
			return a.ID > b.ID
		}
		return a.At.After(b.At)
	})
	v.Water.Today = v.Days[days-1].Water
	v.Protein.Today = v.Days[days-1].Protein
	return v
}
