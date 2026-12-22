package convpins

import (
	"slices"
	"testing"
)

func validOrderSessionID(id string) bool { return id != "" }

func TestNormalizeLeaderOrderBounds(t *testing.T) {
	if got, err := NormalizeLeaderOrder([]string{"", " lead_a ", "lead_a", "dir_abc123"}, validOrderSessionID); err != nil || !slices.Equal(got, []string{"lead_a", "dir_abc123"}) {
		t.Fatalf("normalizeLeaderOrder: got=%v err=%v", got, err)
	}
	if _, err := NormalizeLeaderOrder(make([]string, LeaderOrderMax+1), validOrderSessionID); err == nil {
		t.Fatal("oversized leader order accepted")
	}
}

func TestNormalizeConversationOrderBounds(t *testing.T) {
	if got, err := NormalizeConversationOrder([]string{"", " a ", "a", "b"}, validOrderSessionID); err != nil || !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("normalize: %v %v", got, err)
	}
	if _, err := NormalizeConversationOrder(make([]string, ConversationOrderMax+1), validOrderSessionID); err == nil {
		t.Fatal("oversized order accepted")
	}
}
