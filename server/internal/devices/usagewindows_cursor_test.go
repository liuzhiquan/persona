package devices

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestMergeCursorUsageAccountsByAccountKey(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	reset := time.Date(2027, 1, 11, 23, 59, 59, 0, time.UTC)
	const (
		cursorMonthlyMinutes = 30 * 24 * 60
		key                  = "cursor-opaque-account-key-0123456789abcdef0123456789abcdef012345"
	)

	m1 := proto.UsageAccount{
		Provider:        "cursor",
		Name:            "Cursor Ultra",
		Plan:            "Ultra",
		AccountLabel:    "me@example.com",
		CodexAccountKey: key,
		Local:           true,
		Machines:        []string{"Desk"},
		Origin:          "m1/cursor-cli:" + key[:16],
		SampledAt:       now.Add(-2 * time.Minute),
		Windows: []proto.UsageWindow{
			{Label: "30d", WindowMinutes: cursorMonthlyMinutes, UsedPercent: 39, ResetsAt: &reset},
			{Label: "30d", WindowMinutes: cursorMonthlyMinutes, UsedPercent: 30, Model: "Auto", ResetsAt: &reset},
			{Label: "30d", WindowMinutes: cursorMonthlyMinutes, UsedPercent: 95, Model: "API", ResetsAt: &reset},
		},
	}
	m2 := proto.UsageAccount{
		Provider:        "cursor",
		Name:            "Cursor Ultra",
		Plan:            "Ultra",
		AccountLabel:    "me@example.com",
		CodexAccountKey: key,
		Local:           true,
		Machines:        []string{"Laptop"},
		Origin:          "m2/cursor-cli:" + key[:16],
		SampledAt:       now,
		Windows: []proto.UsageWindow{
			{Label: "30d", WindowMinutes: cursorMonthlyMinutes, UsedPercent: 41, ResetsAt: &reset},
			{Label: "30d", WindowMinutes: cursorMonthlyMinutes, UsedPercent: 33, Model: "Auto", ResetsAt: &reset},
			{Label: "30d", WindowMinutes: cursorMonthlyMinutes, UsedPercent: 100, Model: "API", ResetsAt: &reset},
		},
	}

	got := mergeUsageAccounts([]proto.UsageAccount{m1, m2}, now)
	if len(got) != 1 {
		t.Fatalf("expected 1 merged Cursor row, got %d: %+v", len(got), got)
	}
	row := got[0]
	if row.Provider != "cursor" || row.Name != "Cursor Ultra" || row.Plan != "Ultra" || row.AccountLabel != "me@example.com" {
		t.Fatalf("unexpected merged metadata: %+v", row)
	}
	if len(row.Machines) != 2 || row.Machines[0] != "Desk" || row.Machines[1] != "Laptop" {
		t.Fatalf("expected merged machines [Desk Laptop], got %v", row.Machines)
	}
	if len(row.Windows) != 3 || row.Windows[0].UsedPercent != 41 {
		t.Fatalf("expected newest 41%% plan window plus Auto/API buckets, got %+v", row.Windows)
	}
}
