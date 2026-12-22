package cardpolicy

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/ownercard"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/screen"
)

// A command approval read off the terminal is its supervisor's (Routable), not an ordinary terminal question and not
// the owner's; a dialog the supervisor cannot read or answer is not routed. Moved here from the assistant root, which
// only forwards to Routable and ownercard (#38803).
func TestSupervisedScreenAndUserScreen(t *testing.T) {
	ix := proto.Interaction{ID: "id", MachineID: "mac", SessionID: "s", Kind: proto.IxScreen,
		Dialog: &screen.Dialog{Question: "Do you want to proceed?", Command: "rmdir ~/work/pext && echo removed",
			Warning:        "Dangerous rmdir operation on working directory or its ancestor",
			Deadline:       "Claude Code will automatically block this request in 1:29, to avoid holding up an unattended session",
			DeadlineAction: screen.DeadlineDeny, Rev: "r1",
			Options: []screen.Option{{Key: "1", Label: "Yes", Keys: []string{"1"}}, {Key: "2", Label: "No", Keys: []string{"2"}}}}}
	if !ownercard.SupervisedScreen(ix) || !Routable(ix, true) || ownercard.Screen(ix) != "" || ownercard.TerminalQuestion(ix) {
		t.Fatal("a command approval is its supervisor's, not an ordinary terminal question")
	}
	for name, change := range map[string]func(*proto.Interaction){
		"raw":     func(v *proto.Interaction) { v.Dialog = nil },
		"secret":  func(v *proto.Interaction) { v.Secret = true },
		"private": func(v *proto.Interaction) { v.Private = true },
		"form":    func(v *proto.Interaction) { v.Fields = []proto.Field{{}} },
		"no options": func(v *proto.Interaction) {
			v.Dialog.Options = []screen.Option{{Key: "1", Label: "Other", Kind: screen.KindTypeSomething}}
		},
	} {
		v, d := ix, *ix.Dialog
		v.Dialog = &d
		change(&v)
		if Routable(v, true) {
			t.Errorf("%s dialog went to a supervisor", name)
		}
	}
}
