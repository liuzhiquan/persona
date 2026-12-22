// Cursor CLI subscription usage parsing and probe debounce state machine.
// Subprocess execution (cursor-agent about and headless PTY /usage) stays in internal/node/agentexec/cursor.

package usagequota

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/lazyre"
	"github.com/nwverse/persona/server/internal/proto"
)

const (
	// CursorUsagePrefix is the reporting source prefix for local cursor-agent CLI probes.
	CursorUsagePrefix = "cursor-cli:"
	// CursorMinInterval is the minimum interval between scheduled Cursor CLI probes.
	CursorMinInterval = 5 * time.Minute
	// CursorIdleBackoff is the retry interval after a probe fails or returns no subscription windows.
	CursorIdleBackoff = 30 * time.Minute
	// CursorMonthlyWindowMinutes is the nominal 30-day span for Cursor's monthly plan allowance.
	CursorMonthlyWindowMinutes = 30 * 24 * 60
)

var (
	cursorPanelHeaderRE = lazyre.New(`(?i)\bUsage\s*[•·|-]\s*([A-Za-z0-9][A-Za-z0-9 +._-]{0,31})`)
	cursorPanelResetsRE = lazyre.New(`(?i)\bResets\s+([A-Za-z]{3,9}\s+\d{1,2}(?:,\s*\d{4})?|\d{4}-\d{2}-\d{2}(?:T[0-9:.+-]+Z?)?)`)
	cursorPanelRowRE    = lazyre.New(`(?i)(?:^|[\s│┃|])(Included|Auto|API)\s*:?\s+([0-9]+(?:\.[0-9]+)?)%\s*(used|remaining)\b`)
	cursorAuthDeniedRE  = lazyre.New(`(?i)\b(401|403)\b|not (logged|signed) in|signed out|cursor-agent login|authentication (failed|required)|unauthorized|please log in`)
	cursorOSCESCRE      = lazyre.New(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	cursorCSIPosRE      = lazyre.New(`\x1b\[(?:\d+(?:;\d+)*[Hf]|\d*E)`)
	cursorCSIESCRE      = lazyre.New(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
)

// CursorAbout holds non-secret identity and plan metadata returned by `cursor-agent about`.
type CursorAbout struct {
	tier       string
	email      string
	cliVersion string
}

// Tier returns the parsed Cursor subscription tier.
func (a CursorAbout) Tier() string { return a.tier }

// Email returns the parsed signed-in user email.
func (a CursorAbout) Email() string { return a.email }

// CLIVersion returns the parsed cursor-agent CLI version.
func (a CursorAbout) CLIVersion() string { return a.cliVersion }

// CleanCursorTerminalOutput strips ANSI/OSC escape sequences and non-printable control characters
// while preserving line breaks so parsers see deterministic text.
func CleanCursorTerminalOutput(raw []byte) string {
	s := string(raw)
	s = cursorOSCESCRE.ReplaceAllString(s, " ")
	// Preserve row boundaries when Ink TUI repositions the cursor instead of emitting newlines.
	s = cursorCSIPosRE.ReplaceAllString(s, " ")
	s = cursorCSIESCRE.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' || r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ParseCursorAbout parses either `cursor-agent about --format json` or plain-text `cursor-agent about`
// output, extracting subscription tier and user email without reading any credential files.
func ParseCursorAbout(data []byte) (CursorAbout, bool) {
	cleaned := strings.TrimSpace(CleanCursorTerminalOutput(data))
	if cleaned == "" {
		return CursorAbout{}, false
	}
	// JSON format (`cursor-agent about --format json`).
	if start := strings.IndexByte(cleaned, '{'); start >= 0 {
		if end := strings.LastIndexByte(cleaned, '}'); end > start {
			var doc struct {
				CLIVersion       string `json:"cliVersion"`
				SubscriptionTier string `json:"subscriptionTier"`
				UserEmail        string `json:"userEmail"`
			}
			if json.Unmarshal([]byte(cleaned[start:end+1]), &doc) == nil {
				out := CursorAbout{
					tier:       CleanText(doc.SubscriptionTier, 64),
					email:      CleanText(doc.UserEmail, 128),
					cliVersion: CleanText(doc.CLIVersion, 64),
				}
				if out.tier != "" || out.email != "" || out.cliVersion != "" {
					return out, true
				}
			}
		}
	}
	// Plain-text fallback (`cursor-agent about`).
	var out CursorAbout
	for _, line := range strings.Split(cleaned, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		switch {
		case strings.HasPrefix(lower, "subscription tier"):
			val := strings.TrimSpace(strings.TrimPrefix(trimmed[len("subscription tier"):], ":"))
			out.tier = CleanText(val, 64)
		case strings.HasPrefix(lower, "user email"):
			val := strings.TrimSpace(strings.TrimPrefix(trimmed[len("user email"):], ":"))
			out.email = CleanText(val, 128)
		case strings.HasPrefix(lower, "cli version"):
			val := strings.TrimSpace(strings.TrimPrefix(trimmed[len("cli version"):], ":"))
			out.cliVersion = CleanText(val, 64)
		}
	}
	if out.tier == "" && out.email == "" && out.cliVersion == "" {
		return CursorAbout{}, false
	}
	return out, true
}

// CursorAccountName formats the display title for a Cursor subscription plan (for example "Cursor Ultra").
func CursorAccountName(plan string) string {
	plan = CleanText(plan, 64)
	if plan == "" {
		return "Cursor"
	}
	words := strings.FieldsFunc(plan, func(r rune) bool { return unicode.IsSpace(r) || r == '_' })
	if len(words) == 0 {
		return "Cursor"
	}
	if !strings.EqualFold(words[0], "cursor") {
		words = append([]string{"Cursor"}, words...)
	}
	for i, w := range words {
		r, size := utf8.DecodeRuneInString(w)
		words[i] = string(unicode.ToUpper(r)) + w[size:]
	}
	return strings.Join(words, " ")
}

// CursorAccountKey returns an opaque SHA-256 hex digest for a Cursor account email so raw emails
// never serve as cross-machine grouping keys. Returns "" when email is empty.
func CursorAccountKey(email string) string {
	norm := strings.ToLower(strings.TrimSpace(email))
	if norm == "" {
		return ""
	}
	return HashKey("cursor:" + norm)
}

// ParseCursorResetDate parses the reset date printed by Cursor's `/usage` panel (for example
// "Jan 11", "January 11", "Jan 11, 2027", or RFC3339) relative to now.
func ParseCursorResetDate(s string, now time.Time) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), true
	}
	loc := now.Location()
	if loc == nil {
		loc = time.UTC
	}
	ref := now.In(loc)
	for _, layout := range []string{"2006-01-02", "Jan 2, 2006", "January 2, 2006"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 0, loc).UTC(), true
		}
	}
	for _, layout := range []string{"Jan 2", "January 2"} {
		t, err := time.ParseInLocation(layout, s, loc)
		if err != nil {
			continue
		}
		// Pick the year whose date is not more than 24h in the past (handles Dec -> Jan rollover).
		for y := ref.Year(); y <= ref.Year()+1; y++ {
			cand := time.Date(y, t.Month(), t.Day(), 23, 59, 59, 0, loc)
			if !cand.Before(ref.Add(-24 * time.Hour)) {
				return cand.UTC(), true
			}
		}
	}
	return time.Time{}, false
}

// HasCursorUsagePanelOutput reports whether raw PTY output already contains a complete Cursor
// `/usage` panel (at least one Included/Auto/API percentage row and either the footer or reset line).
func HasCursorUsagePanelOutput(raw []byte) bool {
	cleaned := CleanCursorTerminalOutput(raw)
	if cleaned == "" {
		return false
	}
	if !cursorPanelRowRE.MatchString(cleaned) {
		return false
	}
	lower := strings.ToLower(cleaned)
	return strings.Contains(lower, "esc to close") ||
		strings.Contains(lower, "view in dashboard") ||
		strings.Contains(lower, "on-demand") ||
		cursorPanelResetsRE.MatchString(cleaned)
}

// ParseCursorUsagePanel parses the rendered output of Cursor CLI's interactive `/usage` panel
// into a Persona UsageAccount. It returns false when auth failed or no live usage windows exist.
func ParseCursorUsagePanel(raw []byte, about CursorAbout, now time.Time) (proto.UsageAccount, bool) {
	cleaned := CleanCursorTerminalOutput(raw)
	if cleaned == "" {
		return proto.UsageAccount{}, false
	}
	if cursorAuthDeniedRE.MatchString(cleaned) && !cursorPanelRowRE.MatchString(cleaned) {
		return proto.UsageAccount{}, false
	}

	plan := CleanText(about.tier, 64)
	if plan == "" {
		if m := cursorPanelHeaderRE.FindStringSubmatch(cleaned); m != nil {
			plan = CleanText(m[1], 64)
		}
	}

	var resetsAt *time.Time
	if m := cursorPanelResetsRE.FindStringSubmatch(cleaned); m != nil {
		if t, ok := ParseCursorResetDate(m[1], now); ok {
			resetsAt = &t
		}
	}

	type bucket struct {
		model string
		used  float64
	}
	seen := map[string]bool{}
	var buckets []bucket
	for _, m := range cursorPanelRowRE.FindAllStringSubmatch(cleaned, -1) {
		pct, err := strconv.ParseFloat(m[2], 64)
		if err != nil {
			continue
		}
		if strings.EqualFold(m[3], "remaining") {
			pct = 100 - pct
		}
		used := ClampPercent(pct)
		cat := strings.ToLower(strings.TrimSpace(m[1]))
		var model string
		switch cat {
		case "included":
			model = ""
		case "auto":
			model = "Auto"
		case "api":
			model = "API"
		default:
			continue
		}
		if seen[cat] {
			continue
		}
		seen[cat] = true
		buckets = append(buckets, bucket{model: model, used: used})
	}
	if len(buckets) == 0 {
		return proto.UsageAccount{}, false
	}

	wins := make([]proto.UsageWindow, 0, len(buckets))
	for _, b := range buckets {
		w := proto.UsageWindow{
			Label:         proto.WindowLabel(CursorMonthlyWindowMinutes),
			WindowMinutes: CursorMonthlyWindowMinutes,
			UsedPercent:   b.used,
			Model:         b.model,
		}
		if resetsAt != nil {
			t := *resetsAt
			w.ResetsAt = &t
		}
		wins = append(wins, w)
	}
	wins = LiveWindows(wins, now)
	if len(wins) == 0 {
		return proto.UsageAccount{}, false
	}
	sort.SliceStable(wins, func(i, j int) bool {
		if wins[i].WindowMinutes != wins[j].WindowMinutes {
			return wins[i].WindowMinutes < wins[j].WindowMinutes
		}
		return wins[i].Model < wins[j].Model
	})

	return proto.UsageAccount{
		Provider:     "cursor",
		Name:         CursorAccountName(plan),
		Plan:         plan,
		AccountLabel: CleanText(about.email, 128),
		Windows:      wins,
		SampledAt:    now.UTC(),
	}, true
}

// ShouldProbeCursor is the refresh debounce state machine for the local Cursor CLI probe:
// manual refreshes run immediately; unseen installations run once; otherwise CursorMinInterval (5m)
// gates all scheduled probes, active sessions or elapsed resets trigger a re-read, and failed or
// windowless probes back off to CursorIdleBackoff (30m) even while active.
func ShouldProbeCursor(now, prevAt time.Time, hasWindows bool, nextReset time.Time, seen, active, manual bool) bool {
	if manual {
		return true
	}
	if !seen {
		return true
	}
	if now.Sub(prevAt) < CursorMinInterval {
		return false
	}
	if active && hasWindows {
		return true
	}
	if !nextReset.IsZero() && !now.Before(nextReset) {
		return true
	}
	if !hasWindows && now.Sub(prevAt) >= CursorIdleBackoff {
		return true
	}
	return false
}
