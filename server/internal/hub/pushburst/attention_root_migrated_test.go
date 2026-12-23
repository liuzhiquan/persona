package pushburst_test

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/hub/pushburst"
)

// Immersive focus trusts a push's track only from the assistant that reports the mode: another manager naming the
// track in focus is held like any push that is not about it.
func TestAttentionFocusTrackOnlyFromTheAssistant(t *testing.T) {
	attn := assistantwire.Attention{Mode: assistantwire.AttentionImmersive, Until: time.Now().Add(time.Hour),
		Focus: &assistantwire.AttentionFocus{Track: "qa-plain"}}
	own := pushburst.Policy{Manager: assistantwire.AssistantID, Track: "qa-plain"}
	if got := pushburst.AttentionPush(own, assistantwire.LevelP0).Track; got != "qa-plain" {
		t.Fatalf("the assistant's track %q, want qa-plain", got)
	}
	if v := assistantwire.DecideAttention(attn, pushburst.AttentionPush(own, assistantwire.LevelP0)); v.Hold {
		t.Fatalf("the assistant's P0 in focus was held: %+v", v)
	}
	other := pushburst.Policy{Manager: "ext-other", Track: "qa-plain"}
	if got := pushburst.AttentionPush(other, assistantwire.LevelP0).Track; got != "" {
		t.Fatalf("another manager's track %q, want none", got)
	}
	if v := assistantwire.DecideAttention(attn, pushburst.AttentionPush(other, assistantwire.LevelP0)); !v.Hold {
		t.Fatalf("another manager's P0 naming the focus went: %+v", v)
	}
}
