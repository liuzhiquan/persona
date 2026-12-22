package usagequota

import (
	"testing"
	"time"
)

func TestParseCursorAboutJSONAndText(t *testing.T) {
	jsonRaw := []byte(`{
  "cliVersion": "2026.11.17-f532c45",
  "subscriptionTier": "Ultra",
  "userEmail": "me@example.com"
}`)
	got, ok := ParseCursorAbout(jsonRaw)
	if !ok || got.Tier() != "Ultra" || got.Email() != "me@example.com" || got.CLIVersion() != "2026.11.17-f532c45" {
		t.Fatalf("ParseCursorAbout(json) = %+v, %v", got, ok)
	}

	textRaw := []byte("\x1b[1mAbout Cursor CLI\x1b[0m\n\nCLI Version         2026.11.17-f532c45\nSubscription Tier   Pro\nUser Email          dev@example.com\n")
	got, ok = ParseCursorAbout(textRaw)
	if !ok || got.Tier() != "Pro" || got.Email() != "dev@example.com" || got.CLIVersion() != "2026.11.17-f532c45" {
		t.Fatalf("ParseCursorAbout(text) = %+v, %v", got, ok)
	}

	if _, ok := ParseCursorAbout([]byte("   ")); ok {
		t.Fatal("expected empty about output to fail")
	}
}

func TestCursorAccountNameAndKey(t *testing.T) {
	cases := map[string]string{
		"":             "Cursor",
		"Ultra":        "Cursor Ultra",
		"pro":          "Cursor Pro",
		"Cursor Ultra": "Cursor Ultra",
		"pro_plus":     "Cursor Pro Plus",
	}
	for in, want := range cases {
		if got := CursorAccountName(in); got != want {
			t.Errorf("CursorAccountName(%q) = %q, want %q", in, got, want)
		}
	}

	if got := CursorAccountKey(""); got != "" {
		t.Fatalf("empty email key = %q, want empty", got)
	}
	k1 := CursorAccountKey("Me@Example.com")
	k2 := CursorAccountKey("  me@example.com ")
	if k1 == "" || k1 != k2 || len(k1) != 64 {
		t.Fatalf("unexpected account keys: %q vs %q", k1, k2)
	}
}

func TestParseCursorResetDate(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)

	// Year rollover: Dec 22 -> Jan 11 means Jan 11, 2027.
	got, ok := ParseCursorResetDate("Jan 11", now)
	if !ok || got.Year() != 2027 || got.Month() != time.January || got.Day() != 11 {
		t.Fatalf("rollover Jan 11 = %v, %v", got, ok)
	}

	// Same year: Dec 22 -> Dec 31 means Dec 31, 2026.
	got, ok = ParseCursorResetDate("Dec 31", now)
	if !ok || got.Year() != 2026 || got.Month() != time.December || got.Day() != 31 {
		t.Fatalf("same-year Dec 31 = %v, %v", got, ok)
	}

	// Explicit year.
	got, ok = ParseCursorResetDate("Feb 5, 2027", now)
	if !ok || got.Year() != 2027 || got.Month() != time.February || got.Day() != 5 {
		t.Fatalf("explicit year = %v, %v", got, ok)
	}

	// RFC3339.
	got, ok = ParseCursorResetDate("2027-01-11T00:00:00Z", now)
	if !ok || !got.Equal(time.Date(2027, 1, 11, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("rfc3339 = %v, %v", got, ok)
	}

	if _, ok := ParseCursorResetDate("not-a-date", now); ok {
		t.Fatal("expected invalid date to fail")
	}
}

func TestParseCursorUsagePanel(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	panel := []byte("\x1b[2K" + `
 Usage • Ultra                                                                                          Resets Jan 11
 Monthly plan and on-demand usage

 Category        Current             Usage
 Included        41% used            █████████████████████████████████░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░
   Auto          33% used            ██████████████████████████░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░
   API           100% used           ████████████████████████████████████████████████████████████████████████████████
 On-Demand       Disabled            ————————————————————————————————————————————————————————————————————————————————

 View in dashboard:  cursor.com/dashboard?tab=usage

 Esc to close
`)
	if !HasCursorUsagePanelOutput(panel) {
		t.Fatal("expected HasCursorUsagePanelOutput to return true")
	}

	acct, ok := ParseCursorUsagePanel(panel, CursorAbout{tier: "Ultra", email: "me@example.com"}, now)
	if !ok {
		t.Fatal("expected ParseCursorUsagePanel to succeed")
	}
	if acct.Provider != "cursor" || acct.Name != "Cursor Ultra" || acct.Plan != "Ultra" || acct.AccountLabel != "me@example.com" {
		t.Fatalf("unexpected account metadata: %+v", acct)
	}
	if len(acct.Windows) != 3 {
		t.Fatalf("expected 3 windows (Included, API, Auto), got %d: %+v", len(acct.Windows), acct.Windows)
	}
	// Sorted by Model ("", "API", "Auto").
	if acct.Windows[0].Model != "" || acct.Windows[0].UsedPercent != 41 || acct.Windows[0].Label != "30d" || acct.Windows[0].ResetsAt == nil || acct.Windows[0].ResetsAt.Year() != 2027 {
		t.Fatalf("unexpected plan window: %+v", acct.Windows[0])
	}
	if acct.Windows[1].Model != "API" || acct.Windows[1].UsedPercent != 100 {
		t.Fatalf("unexpected API window: %+v", acct.Windows[1])
	}
	if acct.Windows[2].Model != "Auto" || acct.Windows[2].UsedPercent != 33 {
		t.Fatalf("unexpected Auto window: %+v", acct.Windows[2])
	}

	// Fallback tier from panel header when about.Tier is empty.
	acct2, ok := ParseCursorUsagePanel(panel, CursorAbout{}, now)
	if !ok || acct2.Name != "Cursor Ultra" || acct2.Plan != "Ultra" || acct2.AccountLabel != "" {
		t.Fatalf("expected header tier fallback, got %+v, %v", acct2, ok)
	}

	// Auth error output without rows returns false.
	if _, ok := ParseCursorUsagePanel([]byte("Not logged in. Run cursor-agent login"), CursorAbout{}, now); ok {
		t.Fatal("expected auth error to fail")
	}
}

func TestParseCursorUsagePanelInkTUICursorPositioningBordersAndCompactColon(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)

	// Ink TUI output using CSI cursor positioning (no newlines), box-drawing borders, and compact colon syntax.
	inkRaw := []byte(
		"\x1b[2J\x1b[1;1H╭────────────────────────────────────────╮" +
			"\x1b[2;1H│\x1b[2;3HUsage • Pro\x1b[2;28HResets Jan 11\x1b[2;42H│" +
			"\x1b[4;1H│\x1b[4;3HIncluded:\x1b[4;14H41% used\x1b[4;42H│" +
			"\x1b[5;1H│\x1b[5;5HAuto:\x1b[5;14H33% used\x1b[5;42H│" +
			"\x1b[6;1H│\x1b[6;5HAPI:\x1b[6;14H100% used\x1b[6;42H│" +
			"\x1b[8;1H│\x1b[8;3HEsc to close\x1b[8;42H│",
	)
	if !HasCursorUsagePanelOutput(inkRaw) {
		t.Fatal("expected HasCursorUsagePanelOutput to match Ink CSI cursor-positioned panel")
	}
	acct, ok := ParseCursorUsagePanel(inkRaw, CursorAbout{tier: "Pro", email: "me@example.com"}, now)
	if !ok {
		t.Fatal("expected ParseCursorUsagePanel to parse Ink CSI cursor-positioned panel")
	}
	if acct.Name != "Cursor Pro" || acct.AccountLabel != "me@example.com" || len(acct.Windows) != 3 {
		t.Fatalf("unexpected Ink parsed account: %+v", acct)
	}
	if acct.Windows[0].Model != "" || acct.Windows[0].UsedPercent != 41 ||
		acct.Windows[1].Model != "API" || acct.Windows[1].UsedPercent != 100 ||
		acct.Windows[2].Model != "Auto" || acct.Windows[2].UsedPercent != 33 {
		t.Fatalf("unexpected Ink parsed windows: %+v", acct.Windows)
	}
}

func TestShouldProbeCursor(t *testing.T) {
	base := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	futureReset := base.Add(24 * time.Hour)

	if !ShouldProbeCursor(base, time.Time{}, false, time.Time{}, false, false, false) {
		t.Fatal("unseen should probe once")
	}
	// Within 5m min interval: suppressed unless manual.
	if ShouldProbeCursor(base.Add(4*time.Minute), base, true, futureReset, true, true, false) {
		t.Fatal("should not probe within 5m min interval")
	}
	if !ShouldProbeCursor(base.Add(1*time.Minute), base, true, futureReset, true, false, true) {
		t.Fatal("manual refresh should bypass min interval")
	}
	// Idle with windows after 5m: do not wake up.
	if ShouldProbeCursor(base.Add(10*time.Minute), base, true, futureReset, true, false, false) {
		t.Fatal("idle machine with valid windows should not probe")
	}
	// Active with windows after 5m: probe.
	if !ShouldProbeCursor(base.Add(5*time.Minute), base, true, futureReset, true, true, false) {
		t.Fatal("active machine after 5m should probe")
	}
	// Elapsed reset after 5m: probe even when idle.
	if !ShouldProbeCursor(base.Add(6*time.Minute), base, true, base.Add(5*time.Minute), true, false, false) {
		t.Fatal("elapsed reset should trigger probe")
	}
	// Failed/empty probe backs off for 30m even when active.
	if ShouldProbeCursor(base.Add(20*time.Minute), base, false, time.Time{}, true, true, false) {
		t.Fatal("failed probe should back off for 30m")
	}
	if !ShouldProbeCursor(base.Add(30*time.Minute), base, false, time.Time{}, true, false, false) {
		t.Fatal("failed probe should retry at 30m")
	}
	if !ShouldProbeCursor(base.Add(2*time.Minute), base, false, time.Time{}, true, false, true) {
		t.Fatal("manual refresh should bypass 30m backoff")
	}
}
