//go:build !assistant_shard || assistant_conversation

package ownercard

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/dialogwire"
	"github.com/nwverse/persona/server/internal/proto"
)

type ownerOnlyCard struct{ reason string }

func onlyTestCard(reason string) ownerOnlyCard { return ownerOnlyCard{reason: reason} }
func ownerOnlyFormOrSecret() ownerOnlyCard     { return onlyTestCard(OnlyFormOrSecret) }
func ownerOnlyOwnerAction() ownerOnlyCard      { return onlyTestCard(OnlyOwnerAction) }
func ownerOnlyExtensionPage() ownerOnlyCard    { return onlyTestCard(OnlyExtensionPage) }
func ownerOnlyDecisionClass() ownerOnlyCard    { return onlyTestCard(OnlyDecisionClass) }
func ownerOnlyApproval() ownerOnlyCard         { return onlyTestCard(OnlyApproval) }
func (c ownerOnlyCard) ownerOnly() bool        { return c.reason != "" }

const (
	outboundSettingsCardPrefix = "ix_outbound_settings_"
	uiConfirmTool              = "extension.ui" // extmgr.UIConfirmTool, without an import cycle in this package
)

func ownerOnlyCardOf(ix proto.Interaction) ownerOnlyCard {
	settings := strings.HasPrefix(ix.ID, outboundSettingsCardPrefix)
	return onlyTestCard(ClassifyOnly(ix, settings, uiConfirmTool))
}

func answerOnlyDeclines(r proto.Resolution) bool { return AnswerOnlyDeclines(r) }

func extensionAnswerRefused(ix proto.Interaction, r proto.Resolution) ownerOnlyCard {
	settings := strings.HasPrefix(ix.ID, outboundSettingsCardPrefix)
	return onlyTestCard(ExtensionAnswerRefused(ix, r, settings, uiConfirmTool))
}

// ownerOnlyCards are every value of the closed set.
func ownerOnlyCards() []ownerOnlyCard {
	return []ownerOnlyCard{ownerOnlyFormOrSecret(), ownerOnlyOwnerAction(), ownerOnlyExtensionPage(),
		ownerOnlyDecisionClass(), ownerOnlyApproval()}
}

// The closed set's values are distinct, each one owner-only, and the zero value is not.
func TestOwnerOnlyCardClosedSet(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range ownerOnlyCards() {
		if !c.ownerOnly() || seen[c.reason] {
			t.Fatalf("value %+v: owner-only %v, repeated %v", c, c.ownerOnly(), seen[c.reason])
		}
		seen[c.reason] = true
	}
	if (ownerOnlyCard{}).ownerOnly() {
		t.Fatal("the zero ownerOnlyCard is owner-only")
	}
}

// ownerOnlyTestCards are cards of every shape the classification tells apart, with the class each one is.
func ownerOnlyTestCards() []struct {
	name string
	ix   proto.Interaction
	want ownerOnlyCard
} {
	none := ownerOnlyCard{}
	perm := func(tool, summary string) proto.Interaction {
		return proto.Interaction{ID: "ix_p", MachineID: "mac", SessionID: "s1", Cwd: "/code/app", Kind: proto.IxPermission,
			ToolName: tool, Summary: summary}
	}
	question := func(class proto.DecisionClass, text string) proto.Interaction {
		return proto.Interaction{ID: "ix_q", MachineID: "mac", SessionID: "s1", Cwd: "/code/app", Kind: proto.IxQuestion,
			DecisionClass: class, Questions: []proto.Question{{Question: text, Options: []proto.QuestionOption{{Label: "Yes"}, {Label: "No"}}}}}
	}
	with := func(ix proto.Interaction, edit func(*proto.Interaction)) proto.Interaction {
		edit(&ix)
		return ix
	}
	terminal := func(question string, options ...string) proto.Interaction {
		d := &dialogwire.Dialog{Question: question}
		for i, label := range options {
			d.Options = append(d.Options, dialogwire.Option{Key: string(rune('1' + i)), Label: label})
		}
		return proto.Interaction{ID: "ix_screen", MachineID: "mac", SessionID: "s1", Cwd: "/code/app", Kind: proto.IxScreen, Dialog: d}
	}
	reversible, irreversible := true, false
	return []struct {
		name string
		ix   proto.Interaction
		want ownerOnlyCard
	}{
		{"plain permission", perm("Bash", "Run the tests"), none},
		{"plain question", question("", "Which branch?"), none},
		{"plain plan", proto.Interaction{ID: "ix_plan", Kind: proto.IxPlan, MachineID: "mac", Plan: "Refactor the parser"}, none},
		{"direction question", question(proto.DecisionDirection, "Which goal first?"), none},
		{"owner-knows question", question(proto.DecisionOwnerKnows, "What should I call it?"), none},
		{"question mentioning delete", question("", "Should I delete the temp files?"), none},
		{"local file edit with a risk word", with(perm("Write", "Write notes.md"), func(ix *proto.Interaction) {
			ix.ToolInput = json.RawMessage(`{"file_path":"notes.md","content":"delete this line"}`)
		}), none},
		{"extension.ui card on a computer", with(perm(uiConfirmTool, "Refresh"), func(ix *proto.Interaction) {}), none},
		{"question its asker can undo", with(question(proto.DecisionDirection, "Rename the branch?"), func(ix *proto.Interaction) { ix.Reversible = &reversible }), none},
		{"terminal dialog", terminal("Do you want to proceed?", "Yes", "No"), none},
		{"secret hand-off (its own check)", with(perm(proto.SecretHandoffTool, "Hand over a key"), func(ix *proto.Interaction) { ix.Secret = true }), none},
		{"outward settings card (its own check)", with(perm("persona_settings", "Change"), func(ix *proto.Interaction) {
			ix.ID, ix.DecisionClass = outboundSettingsCardPrefix+"1", proto.DecisionMoney
		}), none},
		{"form", with(perm("persona_settings", "Connect mail"), func(ix *proto.Interaction) { ix.Fields = []proto.Field{{Key: "user", Label: "User"}} }), ownerOnlyFormOrSecret()},
		{"secret", with(perm("secret_run", "Enter the password"), func(ix *proto.Interaction) { ix.Secret = true }), ownerOnlyFormOrSecret()},
		{"elicitation", proto.Interaction{ID: "ix_e", Kind: proto.IxElicitation, MachineID: "mac"}, ownerOnlyFormOrSecret()},
		{"elicitation on a permission", with(perm("mcp", "Sign in"), func(ix *proto.Interaction) { ix.Elicitation = &proto.Elicitation{Message: "Sign in"} }), ownerOnlyFormOrSecret()},
		{"owner action proposal", with(perm("mail_send", "Send the reply"), func(ix *proto.Interaction) { ix.OwnerProposal, ix.ApprovalBatchID = true, "batch1" }), ownerOnlyOwnerAction()},
		{"owner action batch item", with(perm("Bash", "Run"), func(ix *proto.Interaction) { ix.ApprovalBatchID = "batch1" }), ownerOnlyOwnerAction()},
		{"extension page confirmation", proto.Interaction{ID: "ix_page", Kind: proto.IxPermission, ToolName: uiConfirmTool, SessionID: "page1", Summary: "Archive all?", DecisionClass: proto.DecisionInPerson}, ownerOnlyExtensionPage()},
		{"extension page confirmation without a class", proto.Interaction{ID: "ix_page", Kind: proto.IxPermission, ToolName: uiConfirmTool, SessionID: "page1", Summary: "Archive all?"}, ownerOnlyExtensionPage()},
		{"money question", question(proto.DecisionMoney, "Renew the plan?"), ownerOnlyDecisionClass()},
		{"irreversible permission", with(perm("archive_agent", "Archive"), func(ix *proto.Interaction) { ix.DecisionClass = proto.DecisionIrreversible }), ownerOnlyDecisionClass()},
		{"in-person question", question(proto.DecisionInPerson, "Sign the form?"), ownerOnlyDecisionClass()},
		{"question its asker cannot undo", with(question(proto.DecisionDirection, "Drop the old table?"), func(ix *proto.Interaction) { ix.Reversible = &irreversible }), ownerOnlyDecisionClass()},
		{"permission that sends", perm("gmail_send", "Send the reply"), ownerOnlyApproval()},
		{"terminal dialog that sends", terminal("Do you want to send this message?", "Yes", "No"), ownerOnlyApproval()},
		{"terminal folder trust", terminal("Do you trust the files in this folder?", "Yes, I trust this folder", "No, exit"), ownerOnlyApproval()},
		{"unparsed terminal screen", proto.Interaction{ID: "ix_raw", MachineID: "mac", SessionID: "s1", Kind: proto.IxScreen}, ownerOnlyApproval()},
		{"permission that deletes", perm("Bash", "delete the old branch"), ownerOnlyApproval()},
		{"plan that deletes", proto.Interaction{ID: "ix_plan", Kind: proto.IxPlan, MachineID: "mac", Plan: "Delete the old records"}, ownerOnlyApproval()},
	}
}

func TestOwnerOnlyCardOf(t *testing.T) {
	for _, tc := range ownerOnlyTestCards() {
		if got := ownerOnlyCardOf(tc.ix); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// ownerOnlyTestAnswers are answers of every shape, with whether each one only declines.
func ownerOnlyTestAnswers() []struct {
	name     string
	r        proto.Resolution
	declines bool
} {
	yes, no := true, false
	return []struct {
		name     string
		r        proto.Resolution
		declines bool
	}{
		{"dismiss", proto.Resolution{Dismiss: true}, true}, {"cancel", proto.Resolution{Cancel: true}, true},
		{"deny", proto.Resolution{Allow: &no}, true}, {"deny with a message", proto.Resolution{Allow: &no, Message: "not now"}, true},
		{"deny with blank values", proto.Resolution{Allow: &no, Values: map[string]string{"user": " "}}, true},
		{"plan sent back", proto.Resolution{Approve: &no, Feedback: "write tests first"}, true},
		{"plan sent back to keep planning", proto.Resolution{Approve: &no, Mode: "plan"}, true},
		{"elicitation declined", proto.Resolution{Action: "decline"}, true}, {"elicitation cancelled", proto.Resolution{Action: "cancel"}, true},
		{"empty", proto.Resolution{}, false}, {"allow", proto.Resolution{Allow: &yes}, false},
		{"allow always", proto.Resolution{Allow: &yes, Always: true}, false}, {"deny always", proto.Resolution{Allow: &no, Always: true}, false},
		{"approve", proto.Resolution{Approve: &yes}, false}, {"approve with a mode", proto.Resolution{Approve: &yes, Mode: "default"}, false},
		{"answers", proto.Resolution{Answers: map[string]string{"q": "Yes"}}, false}, {"dismiss with answers", proto.Resolution{Dismiss: true, Answers: map[string]string{"q": "Yes"}}, false},
		{"form values", proto.Resolution{Allow: &yes, Values: map[string]string{"user": "me"}}, false}, {"deny with typed values", proto.Resolution{Allow: &no, Values: map[string]string{"user": "me"}}, false},
		{"deny with an edited text", proto.Resolution{Allow: &no, EditedText: "changed"}, false}, {"deny with a sender", proto.Resolution{Allow: &no, SelectedSender: "bot"}, false},
		{"deny and approve", proto.Resolution{Allow: &no, Approve: &yes}, false}, {"elicitation accepted", proto.Resolution{Action: "accept", Content: map[string]any{"user": "me"}}, false},
		{"decline with content", proto.Resolution{Action: "decline", Content: map[string]any{"user": "me"}}, false},
		{"keys", proto.Resolution{Keys: []string{"enter"}}, false}, {"dismiss with keys", proto.Resolution{Dismiss: true, PreKeys: []string{"down"}}, false},
		{"option", proto.Resolution{Option: "1"}, false}, {"options", proto.Resolution{Options: []string{"1"}}, false}, {"text", proto.Resolution{Text: "yes"}, false},
	}
}

func TestAnswerOnlyDeclines(t *testing.T) {
	for _, tc := range ownerOnlyTestAnswers() {
		if got := answerOnlyDeclines(tc.r); got != tc.declines {
			t.Errorf("%s: declines %v, want %v", tc.name, got, tc.declines)
		}
	}
}

func TestExtensionAnswerRefusedTable(t *testing.T) {
	for _, card := range ownerOnlyTestCards() {
		for _, answer := range ownerOnlyTestAnswers() {
			want := ownerOnlyCard{}
			if card.want.ownerOnly() && !answer.declines {
				want = card.want
			}
			if got := extensionAnswerRefused(card.ix, answer.r); got != want {
				t.Errorf("%s / %s: %+v, want %+v", card.name, answer.name, got, want)
			}
		}
	}
}
