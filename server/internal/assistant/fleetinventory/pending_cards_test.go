package fleetinventory

import (
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

// A sub-agent of a task Agent that is itself folded under another row folds under that row, and passes the task Agent
// on its way up (Via): its card is filed under its own session, the row it folds under and the task Agent, the copy
// under the Agent folded under it, once each, and nowhere the want does not name.
func TestFileCardsUnderTheRowsOnTheWayUp(t *testing.T) {
	rows := []proto.Session{
		{MachineID: "mac", SessionID: "s-root"},
		{MachineID: "mac", SessionID: "s-agent", ParentSessionID: "s-root"},
		{MachineID: "mac", SessionID: "s-sub", ParentSessionID: "s-agent", IsSubagent: true},
	}
	f := FoldSessions(rows, nil)
	if _, under, _, _ := f.Placement("s-sub"); under != "s-root" {
		t.Fatalf("s-sub folds under %q, want s-root", under)
	}
	if via := f.Via("s-sub"); len(via) != 1 || via[0] != "s-agent" {
		t.Fatalf("Via(s-sub) = %v, want [s-agent]", via)
	}
	if via := f.Via("s-agent"); via != nil {
		t.Fatalf("Via(s-agent) = %v, want none: it folds straight under s-root", via)
	}
	place := func(_, sid string) (string, string, string, string, []string) {
		m, under, as, side := f.Placement(sid)
		return m, under, as, side, f.Via(sid)
	}
	card := proto.Interaction{ID: "ix-sub", MachineID: "mac", SessionID: "s-sub", Kind: proto.IxScreen, Delegating: true}
	same := func(m string) string { return m }
	want := map[string]map[string]bool{"mac": {"s-root": true, "s-agent": true, "s-sub": true}}
	got := FileCards([]proto.Interaction{card, card}, want, same, place)
	for sid, folded := range map[string]string{"s-sub": "s-root", "s-root": "s-root", "s-agent": "s-agent"} {
		l := got[[2]string{"mac", sid}]
		if len(l) != 1 || l[0].FoldedUnder != folded || !l[0].Delegating {
			t.Errorf("filed under %s: %+v, want the card once, folded under %s", sid, l, folded)
		}
	}
	// the same rows wait only on a supervisor while that card is all they have (the direction tree's Agent rows)
	if held := HeldOnlySessions([]proto.Interaction{card}, same, place); !held[[2]string{"mac", "s-agent"}] || !held[[2]string{"mac", "s-root"}] || !held[[2]string{"mac", "s-sub"}] {
		t.Errorf("held-only sessions %v, want s-sub, s-agent and s-root", held)
	}
	got = FileCards([]proto.Interaction{card}, map[string]map[string]bool{"mac": {"s-root": true}}, same, place)
	if len(got) != 1 || len(got[[2]string{"mac", "s-root"}]) != 1 {
		t.Errorf("want only s-root: filed %v", got)
	}
}
