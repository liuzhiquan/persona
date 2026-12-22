package ownercard

import (
	"strings"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/screen"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// The wording of an Agent's terminal question and of its own questions, from what the card says. Moved here from the
// assistant root with the other dialog rules of this package (#38697).

// maxDialogChoices is how many of a terminal dialog's choices its text names (the bot's card shows as many buttons).
const maxDialogChoices = 8

// TerminalQuestion is a parsed ordinary choice: a question with plain options and nothing about a command, a warning
// or a countdown (the bot's and the main conversation's wording of it). Never forward the raw screen, typed values or
// secrets to the model.
func TerminalQuestion(ix proto.Interaction) bool {
	d := ix.Dialog
	if !SupervisedScreen(ix) || d.Command != "" || d.Warning != "" || d.Risk != "" || d.Deadline != "" || d.DeadlineAction != "" {
		return false
	}
	return Screen(ix) == ""
}

// AgentQuestionForOwner is a question the owner can answer in the conversation: a hook AskUserQuestion, or the same
// dialog read off the terminal. Not a secret, a private turn, a command approval, or a structured owner grant.
func AgentQuestionForOwner(ix proto.Interaction) bool {
	if secretOrForm(ix) || ix.Private || ix.OutwardWrite || ix.OwnerProposal || ix.ApprovalBatchID != "" {
		return false
	}
	switch ix.Kind {
	case proto.IxQuestion:
		return ix.ToolName != "ask_user" && len(ix.Questions) > 0
	case proto.IxScreen:
		return ownerQuestionScreen(ix)
	default:
		return false
	}
}

// ownerQuestionScreen is a parsed terminal question with nothing about a command. Folder trust, bypass permissions
// and a delete warning stay on their own decision classes.
func ownerQuestionScreen(ix proto.Interaction) bool {
	d := ix.Dialog
	if d == nil || strings.TrimSpace(d.Command) != "" || d.Risk == screen.RiskDelete {
		return false
	}
	for _, o := range d.Options {
		label := strings.ToLower(strings.TrimSpace(o.Label))
		if label == "yes, i trust this folder" || label == "yes, allow external imports" {
			return false
		}
		if label == "yes, i accept" && strings.Contains(d.Detail+" "+d.Question, "Bypass Permissions mode") {
			return false
		}
	}
	return SupervisedScreen(ix)
}

// TerminalQuestionText is the question and its choice labels, as plain text in the supervisor's conversation and the
// bot's text fallback. A free-text row may contain what the user is typing, so only selectable labels are quoted.
func TerminalQuestionText(ix proto.Interaction) string {
	d := ix.Dialog
	choices := make([]string, 0, len(d.Options))
	for _, o := range d.Options {
		if o.Kind == "" && o.Label != "" {
			choices = append(choices, textfmt.Clip(textfmt.OneLine(o.Label), 60))
			if len(choices) == maxDialogChoices {
				break
			}
		}
	}
	question := textfmt.Clip(textfmt.OneLine(d.Question), 300)
	if d.Command != "" {
		question += " · $ " + textfmt.Clip(textfmt.OneLine(d.Command), 300)
	}
	if d.Warning != "" {
		question += " · ⚠ " + textfmt.Clip(textfmt.OneLine(d.Warning), 160)
	}
	if len(choices) == 0 {
		return question
	}
	return question + " · " + strings.Join(choices, " / ")
}
