package kb

import (
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// eventMetaMaxScanBytes caps how many decoded UTF-8 bytes of an event's content
// are inspected for derived metadata (end time, join link, and location).
const eventMetaMaxScanBytes = 4096

var (
	// i18n-ignore: matches localized calendar-event metadata headers in synced content.
	eventStartPrefixes = []string{"开始时间：", "开始时间:", "开始：", "开始:", "start time:", "start_at:", "starts:", "start:"}
	// i18n-ignore: matches localized calendar-event metadata headers in synced content.
	eventEndPrefixes = []string{"结束时间：", "结束时间:", "结束：", "结束:", "end time:", "end_at:", "ends:", "end:"}
	// i18n-ignore: matches localized calendar-event metadata headers in synced content.
	eventWherePrefixes = []string{"地点：", "地点:", "位置：", "位置:", "location:", "where:"}
)

var eventZoneAbbrevs = map[string]int{
	"UTC": 0, "GMT": 0,
	"PST": -8 * 3600, "PDT": -7 * 3600,
	"MST": -7 * 3600, "MDT": -6 * 3600,
	"EST": -5 * 3600, "EDT": -4 * 3600,
	"AKST": -9 * 3600, "AKDT": -8 * 3600,
	"HST": -10 * 3600,
	"JST": 9 * 3600, "KST": 9 * 3600,
	"CET": 1 * 3600, "CEST": 2 * 3600,
	"BST": 1 * 3600,
	"HKT": 8 * 3600, "SGT": 8 * 3600,
	"AEST": 10 * 3600, "AEDT": 11 * 3600,
	"NZST": 12 * 3600, "NZDT": 13 * 3600,
}

var eventOffsetLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05Z07:00",
	"2006-01-02 15:04Z07:00",
	"2006-01-02 15:04:05 -0700",
	"2006-01-02 15:04 -0700",
	"2006-01-02 15:04:05 -07:00",
	"2006-01-02 15:04 -07:00",
	"2006/01/02 15:04:05 -0700",
	"2006/01/02 15:04 -0700",
}

var eventPlainLayouts = []string{
	"2006-01-02 15:04:05",
	"2006-01-02 15:04",
	"2006/01/02 15:04:05",
	"2006/01/02 15:04",
	"2006-01-02T15:04:05",
	"2006-01-02T15:04",
}

// prefixUTF8 returns the longest prefix of s whose byte length is at most maxBytes
// without splitting a multi-byte UTF-8 rune.
func prefixUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for n < len(s) {
		_, size := utf8.DecodeRuneInString(s[n:])
		if n+size > maxBytes {
			break
		}
		n += size
	}
	return s[:n]
}

// applyDerivedEventMeta populates the unexported derived fields from a bounded
// event content prefix so metadata-cache reads match full reads exactly.
func (it *Item) applyDerivedEventMeta(prefix string) {
	it.derivedEndAt, it.derivedEndRaw, it.derivedURL, it.derivedWhere = parseEventContent(prefix, it.At)
}

// EffectiveEndAt returns the event's end time from the explicit EndAt field,
// falling back to a timestamp parsed from its content (resolving zoneless
// timestamps against zone, or UTC when zone is nil). It returns zero when no
// valid end time after At is available.
func (it *Item) EffectiveEndAt(zone *time.Location) time.Time {
	if it == nil {
		return time.Time{}
	}
	if !it.EndAt.IsZero() {
		if it.At.IsZero() || it.EndAt.After(it.At) {
			return it.EndAt
		}
		return time.Time{}
	}
	endAt, endRaw := it.derivedEndAt, it.derivedEndRaw
	if endAt.IsZero() && endRaw == "" && it.Content != "" && !it.contentOmitted {
		endAt, endRaw, _, _ = parseEventContent(prefixUTF8(it.Content, eventMetaMaxScanBytes), it.At)
	}
	if !endAt.IsZero() {
		if it.At.IsZero() || endAt.After(it.At) {
			return endAt
		}
		return time.Time{}
	}
	if endRaw == "" {
		return time.Time{}
	}
	loc := zone
	if loc == nil {
		loc = time.UTC
	}
	for _, layout := range eventPlainLayouts {
		if t, err := time.ParseInLocation(layout, endRaw, loc); err == nil {
			if it.At.IsZero() || t.After(it.At) {
				return t.UTC()
			}
			return time.Time{}
		}
	}
	return time.Time{}
}

// EffectiveURL returns the first validated http(s) URL from the item's URL
// field or parsed from its content. Unsafe schemes and control characters are
// rejected and yield "".
func (it *Item) EffectiveURL() string {
	if it == nil {
		return ""
	}
	if raw := strings.TrimSpace(it.URL); raw != "" {
		if safe := safeEventURL(raw); safe != "" {
			return safe
		}
		if hasUnsafeEventURL(it.URL) {
			return ""
		}
	}
	derived := it.derivedURL
	if derived == "" && it.Content != "" && !it.contentOmitted {
		_, _, derived, _ = parseEventContent(prefixUTF8(it.Content, eventMetaMaxScanBytes), it.At)
	}
	return safeEventURL(derived)
}

// EffectiveWhere returns the event's location from its content when present,
// otherwise its trimmed Where field.
func (it *Item) EffectiveWhere() string {
	if it == nil {
		return ""
	}
	derived := it.derivedWhere
	if derived == "" && it.Content != "" && !it.contentOmitted {
		_, _, _, derived = parseEventContent(prefixUTF8(it.Content, eventMetaMaxScanBytes), it.At)
	}
	if derived != "" {
		return derived
	}
	return strings.TrimSpace(it.Where)
}

func hasUnsafeEventURL(raw string) bool {
	for _, r := range raw {
		if unicode.IsControl(r) {
			return true
		}
	}
	switch extractURIScheme(strings.TrimSpace(raw)) {
	case "javascript", "data", "vbscript":
		return true
	}
	return false
}

// safeEventURL validates a display/join URL: only http and https URLs with a
// non-empty host and no control characters are accepted.
func safeEventURL(raw string) string {
	for _, r := range raw {
		if unicode.IsControl(r) {
			return ""
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	scheme := extractURIScheme(trimmed)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return ""
	}
	return trimmed
}

func parseEventContent(content string, startAt time.Time) (endAt time.Time, endRaw, joinURL, where string) {
	if content == "" {
		return time.Time{}, "", "", ""
	}
	var startVal, endVal string
	var headerLoc *time.Location
	lines := strings.Split(content, "\n")
	for _, line := range lines {
		trimmedLine := strings.TrimSpace(line)
		if trimmedLine == "" {
			continue
		}
		if headerLoc == nil {
			if loc, _ := extractIANAZone(trimmedLine); loc != nil {
				headerLoc = loc
			}
		}
		// Avoid splitting URL-only lines on semicolons that belong to a query/path parameter.
		segments := splitEventSegments(trimmedLine)
		for _, seg := range segments {
			if startVal == "" {
				if v, ok := cutAnyPrefix(seg, eventStartPrefixes); ok {
					startVal = v
					continue
				}
			}
			if endVal == "" {
				if v, ok := cutAnyPrefix(seg, eventEndPrefixes); ok {
					endVal = v
					continue
				}
			}
			if where == "" {
				if v, ok := cutAnyPrefix(seg, eventWherePrefixes); ok {
					where = v
					continue
				}
			}
		}
	}
	joinURL = extractJoinURL(content)
	if endVal == "" {
		return time.Time{}, "", joinURL, where
	}
	startWall := ""
	if startVal != "" {
		startWall = stripEventWallText(startVal)
	}
	if t, raw, ok := parseEventTimestamp(endVal, headerLoc, startAt, startWall); ok {
		if !t.IsZero() && (startAt.IsZero() || t.After(startAt)) {
			endAt = t.UTC()
		} else if raw != "" {
			endRaw = raw
		}
	}
	return endAt, endRaw, joinURL, where
}

func splitEventSegments(line string) []string {
	scheme := extractURIScheme(line)
	if scheme == "http" || scheme == "https" {
		return []string{line}
	}
	var out []string
	start := 0
	for i, r := range line {
		if r == ';' || r == '；' {
			if seg := strings.TrimSpace(line[start:i]); seg != "" {
				out = append(out, seg)
			}
			start = i + len(string(r))
		}
	}
	if seg := strings.TrimSpace(line[start:]); seg != "" {
		out = append(out, seg)
	}
	return out
}

func cutAnyPrefix(s string, prefixes []string) (string, bool) {
	lower := strings.ToLower(s)
	for _, p := range prefixes {
		if strings.HasPrefix(lower, p) {
			return strings.TrimSpace(s[len(p):]), true
		}
	}
	return "", false
}

func extractIANAZone(s string) (loc *time.Location, cleaned string) {
	cleaned = s
	pairs := [][2]string{{"（", "）"}, {"(", ")"}}
	for _, pair := range pairs {
		open, close := pair[0], pair[1]
		search := 0
		for search < len(s) {
			i := strings.Index(s[search:], open)
			if i < 0 {
				break
			}
			i += search
			j := strings.Index(s[i+len(open):], close)
			if j < 0 {
				break
			}
			j += i + len(open)
			candidate := strings.TrimSpace(s[i+len(open) : j])
			if candidate == "UTC" || candidate == "GMT" || (strings.Contains(candidate, "/") && !strings.ContainsAny(candidate, " \t")) {
				if loaded, err := time.LoadLocation(candidate); err == nil {
					without := strings.TrimSpace(s[:i] + " " + s[j+len(close):])
					return loaded, without
				}
			}
			search = j + len(close)
		}
	}
	return nil, cleaned
}

func stripTrailingZoneToken(s string) (base, abbrev string) {
	s = strings.TrimSpace(s)
	idx := strings.LastIndexByte(s, ' ')
	if idx < 0 {
		return s, ""
	}
	tok := s[idx+1:]
	if len(tok) < 2 || len(tok) > 5 {
		return s, ""
	}
	for i := 0; i < len(tok); i++ {
		if tok[i] < 'A' || tok[i] > 'Z' {
			return s, ""
		}
	}
	return strings.TrimSpace(s[:idx]), tok
}

func stripEventWallText(s string) string {
	_, cleaned := extractIANAZone(s)
	base, _ := stripTrailingZoneToken(cleaned)
	return base
}

func parseEventTimestamp(raw string, headerLoc *time.Location, startAt time.Time, startWall string) (parsed time.Time, zoneless string, ok bool) {
	localLoc, cleaned := extractIANAZone(raw)
	loc := localLoc
	if loc == nil {
		loc = headerLoc
	}
	for _, layout := range eventOffsetLayouts {
		if t, err := time.Parse(layout, cleaned); err == nil {
			return t, "", true
		}
	}
	base, abbrev := stripTrailingZoneToken(cleaned)
	for _, layout := range eventPlainLayouts {
		if _, err := time.Parse(layout, base); err != nil {
			continue
		}
		if loc != nil {
			if t, err := time.ParseInLocation(layout, base, loc); err == nil {
				return t, "", true
			}
		}
		if abbrev != "" {
			if off, known := eventZoneAbbrevs[abbrev]; known {
				if t, err := time.ParseInLocation(layout, base, time.FixedZone(abbrev, off)); err == nil {
					return t, "", true
				}
			}
			if inferred, found := inferOffsetFromStart(startAt, startWall, abbrev); found {
				if t, err := time.ParseInLocation(layout, base, inferred); err == nil {
					return t, "", true
				}
			}
		}
		return time.Time{}, base, true
	}
	return time.Time{}, "", false
}

func inferOffsetFromStart(startAt time.Time, startWall, abbrev string) (*time.Location, bool) {
	if startAt.IsZero() || startWall == "" {
		return nil, false
	}
	for _, layout := range eventPlainLayouts {
		wallUTC, err := time.ParseInLocation(layout, startWall, time.UTC)
		if err != nil {
			continue
		}
		diff := wallUTC.Sub(startAt.UTC()).Round(time.Minute)
		if diff < -14*time.Hour || diff > 14*time.Hour {
			return nil, false
		}
		return time.FixedZone(abbrev, int(diff.Seconds())), true
	}
	return nil, false
}

func extractJoinURL(content string) string {
	for _, field := range strings.FieldsFunc(content, func(r rune) bool {
		return unicode.IsSpace(r) || r == '；' || r == '，' || r == '。' || r == '"' || r == '\'' || r == '<' || r == '>'
	}) {
		cleaned := strings.TrimRight(field, ".,;:!?)'\"）】，。；》>]")
		if safe := safeEventURL(cleaned); safe != "" {
			return safe
		}
	}
	return ""
}
