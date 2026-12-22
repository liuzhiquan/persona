//go:build !hub_shard || hub_push

package hub

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

// What reaches APNs: the manager's push level picks the card's interruption level, and quiet hours still hush every
// one of them to passive without a sound (the existing downgrade is kept).
func TestCardPushInterruptionOnAPNs(t *testing.T) {
	h, f := testLive(t)
	disablePushGradingForTest(t, h.push)
	day := time.Date(2026, 11, 6, 14, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(day.UnixNano())
	h.push.now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	if err := h.push.setPrefs("phone", NotifyPrefs{Input: true, Done: DoneOff,
		Quiet: QuietHours{Enabled: true, Start: "23:00", End: "07:00", TZ: "UTC"}}); err != nil {
		t.Fatal(err)
	}
	send := []struct {
		ix    proto.Interaction
		level string
		want  string
	}{
		{proto.Interaction{ID: "ix_perm", MachineID: "m", SessionID: "s", Kind: proto.IxPermission, Summary: "run rm"}, "", interruptionTimeSensitive},
		{proto.Interaction{ID: "ix_q", MachineID: "m", SessionID: "s", Kind: proto.IxQuestion, Summary: "pick one"}, "", interruptionActive},
		{proto.Interaction{ID: "ix_plan", MachineID: "m", SessionID: "s", Kind: proto.IxPlan, Summary: "plan"}, assistantwire.LevelP0, interruptionActive},
		{proto.Interaction{ID: "ix_esc", MachineID: "m", SessionID: "s", Kind: proto.IxPermission, Summary: "escalated"}, assistantwire.LevelP1, interruptionActive},
		{proto.Interaction{ID: "ix_bg", MachineID: "m", SessionID: "s", Kind: proto.IxQuestion, Summary: "fyi"}, assistantwire.LevelP2, interruptionPassive},
	}
	for i, s := range send {
		h.notifyInteractionAt(assistantwire.AssistantID, s.ix, "box", false, s.level, "")
		a := apsOf(t, f.calls(t, i+1)[i])
		if a["interruption-level"] != s.want || a["sound"] != "default" {
			t.Fatalf("%s by day: %v, want %s", s.ix.ID, a, s.want)
		}
	}
	// Inside the window even a blocking approval arrives passive and silent.
	clock.Store(day.Add(12 * time.Hour).UnixNano())
	h.notifyInteraction(assistantwire.AssistantID, proto.Interaction{ID: "ix_night", MachineID: "m", SessionID: "s", Kind: proto.IxPermission, Summary: "run rm"}, "box", false)
	if a := apsOf(t, f.calls(t, len(send)+1)[len(send)]); a["interruption-level"] != interruptionPassive || a["sound"] != nil {
		t.Fatalf("a permission inside quiet hours: %v", a)
	}
}

// An assistant push the manager marked P2 itself (an informational summary) is passive; one whose level the hub
// derived, or a P0 / P1 one, names no level and stays active as before.
func TestSummaryPushInterruption(t *testing.T) {
	h, f := gradingHub(t)
	disablePushGradingForTest(t, h.push)
	send := []struct {
		level string
		want  any
	}{
		{assistantwire.LevelP2, interruptionPassive},
		{"", nil},
		{assistantwire.LevelP1, nil},
		{assistantwire.LevelP0, nil},
	}
	for i, s := range send {
		if err := h.deliverPush(gradingNotification(s.level, "key-"+s.level, "summary "+s.level)); err != nil {
			t.Fatal(err)
		}
		if a := apsOf(t, f.calls(t, i+1)[i]); a["interruption-level"] != s.want || a["sound"] != "default" {
			t.Fatalf("an assistant push at %q: %v, want %v", s.level, a, s.want)
		}
	}
}
