package supervisequeue

import (
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestUnreachableNoteHasClear(t *testing.T) {
	var tracker SetupTracker
	u := tracker.Unreachable()
	if u.Has("conv") {
		t.Fatal("an empty record names a conversation")
	}
	u.Clear("conv") // clearing one never noted is fine
	u.Note("conv", proto.CodeAgyChannelRequired)
	if !tracker.Unreachable().Has("conv") || u.Has("other") {
		t.Fatal("the noted conversation is not unreachable, or another one is")
	}
	u.Clear("conv")
	if u.Has("conv") {
		t.Fatal("a conversation that took a message is still unreachable")
	}
	// The drain clears the tracker for every delivery it counts as done, one confirmed after an in-doubt send too (#38803).
	u.Note("conv", proto.CodeAgyChannelRequired)
	if tracker.Clear("conv"); u.Has("conv") {
		t.Fatal("a conversation the drain saw take a message is still unreachable")
	}
}
