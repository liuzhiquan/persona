package pushburst_test

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/hub/pushburst"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

func decidePayloadForInterruption(t *testing.T) map[string]any {
	t.Helper()
	var n assistantwire.Notification
	if err := json.Unmarshal([]byte(`{"kind":"decide","title":"t","body":"b","todo":{"id":"todo_1","asked_at":"2026-11-09T05:06:07.123456789Z","recommend":"r"}}`), &n); err != nil {
		t.Fatal(err)
	}
	return pushburst.DecidePayloadIn(assistantwire.AssistantID, "m", "Persona", "conv1", n.Title, n.Body, *n.Todo)
}

// Only a P0 card that holds an agent on an approval breaks through Focus (#18008): routine questions, plans and forms
// are active, a P1 escalation active, a P2 card passive.
func TestCardInterruptionByUrgency(t *testing.T) {
	cases := []struct {
		name  string
		level string
		ix    proto.Interaction
		want  string
	}{
		{"a permission, the card's own level", "", proto.Interaction{Kind: proto.IxPermission}, pushburst.InterruptionTimeSensitive},
		{"a permission at P0", assistantwire.LevelP0, proto.Interaction{Kind: proto.IxPermission}, pushburst.InterruptionTimeSensitive},
		{"a screen dialog at P0", assistantwire.LevelP0, proto.Interaction{Kind: proto.IxScreen}, pushburst.InterruptionTimeSensitive},
		{"a secret handoff", "", proto.Interaction{Kind: proto.IxPermission, ToolName: proto.SecretHandoffTool}, pushburst.InterruptionTimeSensitive},
		{"a question", "", proto.Interaction{Kind: proto.IxQuestion}, pushburst.InterruptionActive},
		{"the assistant asks", assistantwire.LevelP0, proto.Interaction{Kind: proto.IxQuestion, ToolName: "ask_user"}, pushburst.InterruptionActive},
		{"a plan", assistantwire.LevelP0, proto.Interaction{Kind: proto.IxPlan}, pushburst.InterruptionActive},
		{"an MCP form", "", proto.Interaction{Kind: proto.IxElicitation}, pushburst.InterruptionActive},
		{"the manager decides for an agent", "", proto.Interaction{Kind: proto.IxPermission, ToolName: assistantwire.WorkCardTool}, pushburst.InterruptionActive},
		{"a P1 escalated permission", assistantwire.LevelP1, proto.Interaction{Kind: proto.IxPermission}, pushburst.InterruptionActive},
		{"a P1 question", assistantwire.LevelP1, proto.Interaction{Kind: proto.IxQuestion}, pushburst.InterruptionActive},
		{"a P2 permission", assistantwire.LevelP2, proto.Interaction{Kind: proto.IxPermission}, pushburst.InterruptionPassive},
		{"a P2 question", assistantwire.LevelP2, proto.Interaction{Kind: proto.IxQuestion}, pushburst.InterruptionPassive},
	}
	for _, c := range cases {
		if got := pushburst.CardInterruption(c.level, c.ix); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// With default settings (a card's own level, no grading), a question, a plan and a decision are active and only a
// permission is time-sensitive, in every language (Principle 1, defaults first).
func TestInteractionPayloadDefaultInterruption(t *testing.T) {
	for _, l := range []i18n.Lang{i18n.En, i18n.ZhHans, i18n.Ja} {
		for kind, want := range map[string]string{
			proto.IxQuestion: pushburst.InterruptionActive, proto.IxPlan: pushburst.InterruptionActive, proto.IxElicitation: pushburst.InterruptionActive,
			proto.IxPermission: pushburst.InterruptionTimeSensitive, proto.IxScreen: pushburst.InterruptionTimeSensitive,
		} {
			ix := proto.Interaction{ID: "ix_" + kind, MachineID: "m", SessionID: "s", Kind: kind, Summary: "x"}
			aps := pushburst.InteractionPayloadIn(l, ix, "box")["aps"].(map[string]any)
			if aps["interruption-level"] != want || aps["sound"] != "default" {
				t.Errorf("%s %s: aps %v, want %s", l, kind, aps, want)
			}
		}
		// The card's own level counts when nothing else names one.
		ix := proto.Interaction{ID: "ix_p2", Kind: proto.IxPermission, PushLevel: assistantwire.LevelP2}
		if got := pushburst.InteractionPayloadIn(l, ix, "box")["aps"].(map[string]any)["interruption-level"]; got != pushburst.InterruptionPassive {
			t.Errorf("%s: a P2 card's own level gave %v", l, got)
		}
	}
	if got := decidePayloadForInterruption(t)["aps"].(map[string]any)["interruption-level"]; got != pushburst.InterruptionActive {
		t.Fatalf("a decision: %v", got)
	}
}

func TestWithInterruption(t *testing.T) {
	in := map[string]any{"aps": map[string]any{"sound": "default"}, "x": 1}
	out := pushburst.WithInterruption(in, pushburst.InterruptionPassive)
	if out["aps"].(map[string]any)["interruption-level"] != pushburst.InterruptionPassive || in["aps"].(map[string]any)["interruption-level"] != nil {
		t.Fatalf("out %v, in %v", out, in)
	}
	if got := pushburst.WithInterruption(in, ""); got["aps"].(map[string]any)["interruption-level"] != nil {
		t.Fatalf("no level: %v", got)
	}
	if got := pushburst.WithInterruption(map[string]any{"x": 1}, pushburst.InterruptionActive); got["aps"] != nil {
		t.Fatalf("no aps: %v", got)
	}
}
