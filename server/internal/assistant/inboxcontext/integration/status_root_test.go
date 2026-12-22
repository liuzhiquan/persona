package integration_test

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/inboxcontext"
)

func TestInboxStatus(t *testing.T) {
	done := time.Now()
	cases := []struct {
		name string
		it   assistant.InboxItem
		want string
	}{
		{"untriaged", assistant.InboxItem{}, assistant.StatusAction},
		{"fyi", assistant.InboxItem{Tier: assistant.TierFYI}, assistant.StatusFYI},
		{"noise", assistant.InboxItem{Tier: assistant.TierNoise, Handling: &assistant.InboxHandling{State: assistant.HandlingLooking}}, assistant.StatusNoise},
		{"looking", assistant.InboxItem{Tier: assistant.TierAction, Handling: &assistant.InboxHandling{State: assistant.HandlingLooking}}, assistant.StatusWorking},
		{"urgent looking", assistant.InboxItem{Tier: assistant.TierAction, Urgent: true, Handling: &assistant.InboxHandling{State: assistant.HandlingLooking}}, assistant.StatusAction},
		{"agent", assistant.InboxItem{Tier: assistant.TierAction, Handling: &assistant.InboxHandling{State: assistant.HandlingAgent}}, assistant.StatusWorking},
		{"waiting", assistant.InboxItem{Tier: assistant.TierAction, Urgent: true, Handling: &assistant.InboxHandling{State: assistant.HandlingWaiting}}, assistant.StatusWorking},
		{"urgent supervisor follow", assistant.InboxItem{Tier: assistant.TierAction, Urgent: true, Last: "one", ExternalRouteOf: "one", ExternalAsked: "event", Handling: &assistant.InboxHandling{State: assistant.HandlingWaiting}}, assistant.StatusAction},
		{"failed", assistant.InboxItem{Tier: assistant.TierAction, Handling: &assistant.InboxHandling{State: assistant.HandlingFailed}}, assistant.StatusAction},
		{"suggestion", assistant.InboxItem{Tier: assistant.TierAction, Handling: &assistant.InboxHandling{State: assistant.HandlingDone}, Suggestion: &assistant.InboxSuggestion{Kind: assistant.SuggestReply}}, assistant.StatusAction},
		{"conclusion", assistant.InboxItem{Tier: assistant.TierFYI, Handling: &assistant.InboxHandling{State: assistant.HandlingDone}, Suggestion: &assistant.InboxSuggestion{Kind: assistant.SuggestConclusion}}, assistant.StatusFYI},
		{"done", assistant.InboxItem{Tier: assistant.TierAction, DoneAt: &done}, ""},
	}
	for _, c := range cases {
		handlingState := ""
		hasHandling := c.it.Handling != nil
		if hasHandling {
			handlingState = c.it.Handling.State
		}
		open := c.it.DoneAt == nil && c.it.MergedInto == ""
		externalReview := c.it.Last != "" && c.it.ExternalRouteOf == c.it.Last && c.it.ExternalAsked != ""
		urgent := c.it.Urgent && (handlingState != assistant.HandlingWaiting || externalReview)
		hasSuggestion := c.it.Suggestion != nil
		suggestionKind := ""
		if hasSuggestion {
			suggestionKind = c.it.Suggestion.Kind
		}
		got := inboxcontext.ItemStatus(open, c.it.Tier, hasSuggestion, suggestionKind, hasHandling, handlingState, urgent)
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
