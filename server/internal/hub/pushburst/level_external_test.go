package pushburst_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/hub/pushburst"
)

// A push without an explicit level is derived from its kind: cards and decisions P0, finished turns P2, other
// assistant alerts P1.
func TestPushGradingLevelDerivedFromKind(t *testing.T) {
	cases := map[string]string{
		assistantwire.NotifyInput:  assistantwire.LevelP0,
		assistantwire.NotifyDecide: assistantwire.LevelP0,
		assistantwire.NotifyReply:  assistantwire.LevelP0,
		assistantwire.NotifyDone:   assistantwire.LevelP2,
		assistantwire.NotifyPush:   assistantwire.LevelP1,
	}
	for kind, want := range cases {
		if got := pushburst.LevelFor(kind, ""); got != want {
			t.Errorf("pushburst.LevelFor(%q) = %q, want %q", kind, got, want)
		}
		if got := pushburst.LevelFor(kind, assistantwire.LevelP0); got != assistantwire.LevelP0 {
			t.Errorf("an explicit level was overridden for kind %q: %q", kind, got)
		}
	}
}
