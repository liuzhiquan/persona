package ownercard

import (
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/screen"
)

func TestTerminalQuestionAndItsText(t *testing.T) {
	choice := func() proto.Interaction {
		return proto.Interaction{Kind: proto.IxScreen, Dialog: &screen.Dialog{Question: "Which edition?", Options: []screen.Option{
			{Key: "1", Label: "Pocket"}, {Key: "2", Label: "Large"}, {Key: "3", Kind: screen.KindTypeSomething, Label: "Other", Text: "typed words"}}}}
	}
	ix := choice()
	if !TerminalQuestion(ix) || !AgentQuestionForOwner(ix) {
		t.Fatal("a plain choice is an ordinary terminal question the owner can answer in the conversation")
	}
	if got := TerminalQuestionText(ix); got != "Which edition? · Pocket / Large" || strings.Contains(got, "typed words") {
		t.Fatalf("TerminalQuestionText = %q, want the question and its selectable labels only", got)
	}
	for name, change := range map[string]func(*proto.Interaction){
		"command": func(v *proto.Interaction) { v.Dialog.Command = "rm -rf build" },
		"warning": func(v *proto.Interaction) { v.Dialog.Warning = "careful" },
		"trust":   func(v *proto.Interaction) { v.Dialog.Options[0].Label = "Yes, I trust this folder" },
	} {
		v := choice()
		change(&v)
		if TerminalQuestion(v) {
			t.Errorf("%s: still an ordinary terminal question", name)
		}
		if name != "warning" && AgentQuestionForOwner(v) {
			t.Errorf("%s: still a question for the owner in the conversation", name)
		}
	}
	v := choice()
	v.Dialog.Command, v.Dialog.Warning = "make deploy", "it ships"
	if got := TerminalQuestionText(v); !strings.Contains(got, "$ make deploy") || !strings.Contains(got, "⚠ it ships") {
		t.Fatalf("TerminalQuestionText = %q, want the command and the warning named", got)
	}
	secret := proto.Interaction{Kind: proto.IxQuestion, ToolName: "AskUserQuestion", Questions: []proto.Question{{Question: "Which?"}}, Secret: true}
	if AgentQuestionForOwner(secret) || !AgentQuestionForOwner(proto.Interaction{Kind: proto.IxQuestion, ToolName: "AskUserQuestion", Questions: secret.Questions}) {
		t.Fatal("an Agent's own question is the owner's to answer in the conversation, a secret one is not")
	}
}
