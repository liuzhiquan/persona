package approvaldurable

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testChatTarget = "oc_example_group"

func testGrant(id, text string, now time.Time) CompositeOneShotGrant {
	return CompositeOneShotGrant{
		ID: id, TodoID: "td_1", Channel: "larkcli", Identity: "bot", Target: testChatTarget,
		NormalizedText: text, IssuedAt: now, ExpiresAt: now.Add(CompositeOneShotTTL),
	}
}

// TestCompositeOneShotConcurrentConsumeOnlyOneWins is the single-send invariant:
// many senders matching the same grant race, and exactly one consumes it.
func TestCompositeOneShotConcurrentConsumeOnlyOneWins(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var book CompositeOneShotBook
	book.SeedGrant(testGrant("cos_race", "exact text", now))

	const senders = 32
	var wins atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < senders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, ok := book.ConsumeCandidate("cos_race", now, "larkcli", "bot", testChatTarget, "exact text"); ok {
				wins.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if got := wins.Load(); got != 1 {
		t.Fatalf("consume wins = %d, want exactly 1", got)
	}
}

// TestCompositeOneShotExpiredAndMismatchedCannotSend pins the fail-closed checks at
// the consuming boundary, including a candidate whose text differs after listing.
func TestCompositeOneShotExpiredAndMismatchedCannotSend(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		mutate  func(*CompositeOneShotGrant)
		at      time.Time
		channel string
		target  string
		text    string
	}{
		{"expired", func(g *CompositeOneShotGrant) {}, now.Add(CompositeOneShotTTL), "larkcli", testChatTarget, "exact text"},
		{"wrong text", func(g *CompositeOneShotGrant) {}, now, "larkcli", testChatTarget, "other text"},
		{"wrong target", func(g *CompositeOneShotGrant) {}, now, "larkcli", "oc_other_group", "exact text"},
		{"wrong channel", func(g *CompositeOneShotGrant) {}, now, "lark", testChatTarget, "exact text"},
		{"grant target rewritten", func(g *CompositeOneShotGrant) { g.Target = "oc_other_group" }, now, "larkcli", testChatTarget, "exact text"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var book CompositeOneShotBook
			g := testGrant("cos_1", "exact text", now)
			tc.mutate(&g)
			book.SeedGrant(g)
			if _, ok := book.ConsumeCandidate("cos_1", tc.at, tc.channel, "bot", tc.target, tc.text); ok {
				t.Fatal("consume allowed a send outside the exact unexpired grant")
			}
		})
	}
}

// TestCompositeOneShotRecheckAfterListing is the lock-recheck invariant: a
// sender may hold a candidate copy from an earlier scan, but consumption still
// fails when a revocation or the deadline won after that scan.
func TestCompositeOneShotRecheckAfterListing(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		change func(*oneShotBook) time.Time
	}{
		{"revoked after listing", func(b *oneShotBook) time.Time {
			b.RevokeTodo("td_1")
			return now
		}},
		{"expired after listing", func(b *oneShotBook) time.Time {
			return now.Add(CompositeOneShotTTL)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var book CompositeOneShotBook
			book.SeedGrant(testGrant("cos_1", "exact text", now))
			candidates := book.Candidates(now, "larkcli", "bot", testChatTarget, "exact text")
			if len(candidates) != 1 {
				t.Fatalf("candidates = %d, want 1", len(candidates))
			}
			at := tc.change(&book)
			if _, ok := book.ConsumeCandidate(candidates[0].ID, at, "larkcli", "bot", testChatTarget, "exact text"); ok {
				t.Fatal("stale candidate consumed after revocation or expiry")
			}
		})
	}
}

func TestCompositeOneShotIssueReplacesTodoAndCapsGrants(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var book CompositeOneShotBook
	first := testGrant("cos_old", "old", now)
	book.Issue(first, now)
	replacement := testGrant("cos_new", "new", now)
	book.Issue(replacement, now)
	if got := len(book.Candidates(now, "larkcli", "bot", testChatTarget, "old")); got != 0 {
		t.Fatalf("old same-todo grant still present: %d", got)
	}
	if got := len(book.Candidates(now, "larkcli", "bot", testChatTarget, "new")); got != 1 {
		t.Fatalf("replacement grant candidates = %d, want 1", got)
	}
	for i := 0; i < CompositeOneShotMaxGrants+5; i++ {
		g := testGrant(fmt.Sprintf("cos_cap_%03d", i), "cap", now.Add(time.Duration(i)*time.Second))
		g.TodoID = fmt.Sprintf("td_%d", i)
		book.Issue(g, now)
	}
	book.mu.Lock()
	n := len(book.grants)
	book.mu.Unlock()
	if n != CompositeOneShotMaxGrants {
		t.Fatalf("grant capacity = %d, want %d", n, CompositeOneShotMaxGrants)
	}
}
