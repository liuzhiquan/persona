package hub

import (
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/hub/pushburst"
	"github.com/nwverse/persona/server/internal/proto"
)

// summaryInterruption is the interruption level of an assistant push (assistantwire.NotifyPush) the manager marked
// P2 itself: an informational summary arrives in Notification Center without lighting the screen. "" for every other
// push: the payload names none, and APNs delivers it as active, as before.
func summaryInterruption(policy pushPolicy) string {
	if policy.kind == assistantwire.NotifyPush && policy.level == assistantwire.LevelP2 && !policy.derivedLevel {
		return pushburst.InterruptionPassive
	}
	return ""
}

const (
	interruptionPassive       = pushburst.InterruptionPassive
	interruptionActive        = pushburst.InterruptionActive
	interruptionTimeSensitive = pushburst.InterruptionTimeSensitive
	interruptionDecide        = pushburst.InterruptionDecide
)

func cardInterruption(level string, ix proto.Interaction) string {
	return pushburst.CardInterruption(level, ix)
}

func withInterruption(payload map[string]any, level string) map[string]any {
	return pushburst.WithInterruption(payload, level)
}
