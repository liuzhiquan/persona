package channelpace_test

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/channelpace"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestLedgerClassCSnapshotRoundTripKeepsKeysIsolated(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	cut := now.Add(-24 * time.Hour)
	keep := func(at time.Time) bool { return !at.Before(cut) }
	var source channelpace.Ledger
	source.MarkAnswered("m1", "s1", now.Add(-time.Minute))
	source.MarkAnswered("m1", "expired", now.Add(-25*time.Hour))
	source.MarkPushed("chat", "m1", "s1", now.Add(-time.Minute))
	source.MarkPushed("other", "m1", "s1", now.Add(-time.Minute))
	source.MarkPushed("chat", "m1", "expired", now.Add(-25*time.Hour))

	answered, notified := source.HandoverSnapshot(keep, 100)
	if len(answered) != 1 || len(notified) != 2 {
		t.Fatalf("snapshot sizes answered=%d notified=%d, want 1 and 2", len(answered), len(notified))
	}

	var restored channelpace.Ledger
	restored.MarkAnswered("m2", "s2", now)
	restored.HandoverRestore(answered, notified, keep)
	if at, ok := restored.AnsweredAt("m1", "s1"); !ok || !at.Equal(now.Add(-time.Minute)) {
		t.Fatalf("restored answer = %v, %v", at, ok)
	}
	if _, ok := restored.AnsweredAt("m1", "expired"); ok {
		t.Fatal("an expired answer crossed handover")
	}
	if at, ok := restored.AnsweredAt("m2", "s2"); !ok || !at.Equal(now) {
		t.Fatalf("restore did not merge into the live ledger: %v, %v", at, ok)
	}
	if !restored.PushedLately("chat", "m1", "s1", now) || !restored.PushedLately("other", "m1", "s1", now) {
		t.Fatal("restored push marks lost their channel key")
	}
	if restored.PushedLately("chat", "m1", "s2", now) || restored.PushedLately("missing", "m1", "s1", now) {
		t.Fatal("a push mark leaked to another conversation or channel")
	}

	// Malformed packed keys are ignored, and a bounded snapshot never exceeds the limit.
	restored.HandoverRestore(map[string]time.Time{"not-a-tuple": now}, nil, keep)
	if _, ok := restored.AnsweredAt("", ""); ok {
		t.Fatal("a malformed handover key produced an empty conversation")
	}
	limitedAnswered, limitedNotified := source.HandoverSnapshot(nil, 1)
	if len(limitedAnswered) != 1 || len(limitedNotified) != 1 {
		t.Fatalf("limited snapshot sizes answered=%d notified=%d", len(limitedAnswered), len(limitedNotified))
	}
}

func TestLedgerPushMarksAreIsolatedAndExpire(t *testing.T) {
	var l channelpace.Ledger
	now := time.Unix(100, 0)
	l.MarkPushed("examplechat", "server", "s1", now)
	for _, key := range [][3]string{{"otherchat", "server", "s1"}, {"examplechat", "other", "s1"}, {"examplechat", "server", "s2"}} {
		if l.PushedLately(key[0], key[1], key[2], now) {
			t.Fatalf("another channel or conversation inherited the push: %v", key)
		}
	}
	if !l.PushedLately("examplechat", "server", "s1", now) {
		t.Fatal("the delivered push was not recorded")
	}
	now = now.Add(3 * time.Minute)
	if l.PushedLately("examplechat", "server", "s1", now) {
		t.Fatal("the delivered push outlived the three-minute window")
	}
	now = now.Add(time.Hour)
	l.MarkPushed("otherchat", "server", "s2", now)
	_, notified := l.HandoverSnapshot(func(time.Time) bool { return true }, 100)
	if len(notified) != 1 {
		t.Fatalf("old channel marks were not swept: %v", notified)
	}
}

func TestLedgerFollowCountsAndSingleDueRetry(t *testing.T) {
	var l channelpace.Ledger
	if !l.Follow("m1", "s1") {
		t.Fatal("the first follower did not report first")
	}
	if l.Follow("m1", "s1") || l.Followers("m1", "s1") != 2 {
		t.Fatal("the second follower changed the first-follow decision")
	}
	retryAt := time.Unix(100, 0)
	l.FollowResult("m1", "s1", true, retryAt)
	if l.TakeFollowRetry("m1", "s1", retryAt.Add(-time.Second)) {
		t.Fatal("a follow retry became due early")
	}
	if !l.TakeFollowRetry("m1", "s1", retryAt) || l.TakeFollowRetry("m1", "s1", retryAt) {
		t.Fatal("a due follow retry was not consumed exactly once")
	}
	if l.Unfollow("m1", "s1") {
		t.Fatal("one of two followers was reported as the last")
	}
	if !l.Unfollow("m1", "s1") || l.Followers("m1", "s1") != 0 {
		t.Fatal("the last follower did not release the conversation")
	}
}

func TestLedgerFirstCatchUpAfterHoldRecordsNewOccurrence(t *testing.T) {
	var l channelpace.Ledger
	l.HoldAnnounced("held")
	at := time.Unix(200, 0).UTC()
	result := l.CatchUp([]proto.Interaction{
		{ID: "held", CreatedAt: at.Add(-time.Second)},
		{ID: "fresh", CreatedAt: at},
	}, nil)
	if got := l.AnnouncedAt("fresh"); !got.Equal(at) {
		t.Fatalf("catch-up recorded fresh occurrence at %s, want %s", got, at)
	}
	if len(result.Pending()) != 2 {
		t.Fatalf("catch-up pending interactions = %d, want 2", len(result.Pending()))
	}
}

func TestLedgerConnectedCatchUpDoesNotDowngradeAnnouncement(t *testing.T) {
	var l channelpace.Ledger
	l.CatchUp(nil, nil) // The first snapshot establishes the connected baseline.
	newer := proto.Interaction{ID: "ix_current", CreatedAt: time.Unix(300, 0).UTC()}
	if !l.AcceptAnnouncement(newer) {
		t.Fatal("the initial announcement was not accepted")
	}
	older := newer
	older.CreatedAt = newer.CreatedAt.Add(-time.Second)
	result := l.CatchUp([]proto.Interaction{older}, nil)
	if got := l.AnnouncedAt(newer.ID); !got.Equal(newer.CreatedAt) {
		t.Fatalf("stale catch-up downgraded occurrence to %s, want %s", got, newer.CreatedAt)
	}
	if missed := result.Missed(); len(missed) != 0 {
		t.Fatalf("stale catch-up queued %d old cards", len(missed))
	}
	if pending := result.Pending()[newer.ID]; !pending.CreatedAt.Equal(newer.CreatedAt) {
		t.Fatalf("pending occurrence was downgraded to %s", pending.CreatedAt)
	}
}
