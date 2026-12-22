package inboxage_test

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/inboxage"
)

// #25965: folded noise gets a 24-hour owner review window before the periodic
// sweep files it, instead of the older 7-day activity window.
func TestNoiseCanAgeOutUses24HourReviewWindow(t *testing.T) {
	now := time.Date(2026, time.December, 8, 12, 0, 0, 0, time.UTC)
	cutoff := inboxage.NoiseCutoff(now)
	if want := now.Add(-24 * time.Hour); !cutoff.Equal(want) {
		t.Fatalf("noise cutoff = %v, want %v", cutoff, want)
	}

	// noiseItem carries exactly the item state noiseCanAgeOut passes to Candidate.
	type noiseItem struct {
		updatedAt  time.Time
		tier       string
		suggestion bool
	}
	canAgeOut := func(it noiseItem) bool {
		noise := it.tier == "noise"
		return inboxage.NewCandidate(it.updatedAt, noise, noise,
			false, false, false, it.suggestion,
			false, false, false, false, false).Eligible(cutoff)
	}
	mkNoise := func(updatedAt time.Time) noiseItem {
		return noiseItem{updatedAt: updatedAt, tier: "noise"}
	}

	// 30h old folded noise is past the review window and has no guards: eligible.
	if !canAgeOut(mkNoise(now.Add(-30 * time.Hour))) {
		t.Fatal("30h-old folded noise should be eligible after the 24h review window")
	}
	// 20h old is still inside the owner review window: must stay open.
	if canAgeOut(mkNoise(now.Add(-20 * time.Hour))) {
		t.Fatal("20h-old folded noise must remain open during the 24h review window")
	}
	// The boundary is strict: exactly 24h old is not before the cutoff.
	if canAgeOut(mkNoise(now.Add(-24 * time.Hour))) {
		t.Fatal("noise exactly at the 24h cutoff should not age out yet (PastCutoff is strict)")
	}
	// Action/FYI/untriaged rows never age via the noise path regardless of age.
	for _, tier := range []string{"action", "fyi", ""} {
		it := mkNoise(now.Add(-30 * time.Hour))
		it.tier = tier
		if canAgeOut(it) {
			t.Fatalf("tier %q must not be noise-aged", tier)
		}
	}
	// A pending suggestion is a work association that keeps the row open.
	withSuggestion := mkNoise(now.Add(-30 * time.Hour))
	withSuggestion.suggestion = true
	if canAgeOut(withSuggestion) {
		t.Fatal("noise with a pending suggestion must not age out")
	}
}
