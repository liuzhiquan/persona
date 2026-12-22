package ownercard

import (
	"strings"

	"github.com/nwverse/persona/server/internal/proto"
)

// Reasons an extension or scoped credential may only decline a card. The empty reason is an ordinary card.
const (
	OnlyNone          = ""
	OnlyFormOrSecret  = "form_or_secret"
	OnlyOwnerAction   = "owner_action"
	OnlyExtensionPage = "extension_page"
	OnlyDecisionClass = "decision_class"
	OnlyApproval      = "owner_approval"
)

// ClassifyOnly is the owner-only closed set. settingsCard says the id belongs to a settings/tone/appointment card,
// whose own confirmation flow decides whether it is sensitive before this backstop applies.
func ClassifyOnly(ix proto.Interaction, settingsCard bool, uiConfirmTool string) string {
	switch {
	case ix.ToolName == proto.SecretHandoffTool || proto.SecretRunEnvInteraction(ix) || settingsCard:
		return OnlyNone
	case secretOrForm(ix) || ix.Elicitation != nil:
		return OnlyFormOrSecret
	case ix.OwnerProposal || ix.ApprovalBatchID != "":
		return OnlyOwnerAction
	case ix.ToolName == uiConfirmTool && ix.MachineID == "" && ix.Cwd == "":
		return OnlyExtensionPage
	}
	switch ix.DecisionClass {
	case proto.DecisionMoney, proto.DecisionIrreversible, proto.DecisionInPerson:
		return OnlyDecisionClass
	}
	if ix.Reversible != nil && !*ix.Reversible {
		return OnlyDecisionClass
	}
	switch {
	case (ix.Kind == proto.IxPermission || ix.Kind == proto.IxPlan) && Approval(ix) != "",
		ix.Kind == proto.IxScreen && Screen(ix) != "":
		return OnlyApproval
	}
	return OnlyNone
}

// AnswerOnlyDeclines reports whether r only says no: a dismiss, a question's cancel, a denied permission, a plan sent
// back, or a declined elicitation, with at most the words that go with a no (message, feedback). Anything that would
// act (an allow or approval, answers, field values, keys, an option, an edited text, a sender, an "Always") is not.
func AnswerOnlyDeclines(r proto.Resolution) bool {
	denied := r.Allow != nil && !*r.Allow
	sentBack := r.Approve != nil && !*r.Approve
	declined := r.Action == "decline" || r.Action == "cancel"
	if !(r.Dismiss || r.Cancel || denied || sentBack || declined) {
		return false
	}
	if r.Allow != nil && *r.Allow || r.Approve != nil && *r.Approve || r.Action != "" && !declined || r.Always ||
		len(r.Answers) > 0 || len(r.Content) > 0 || len(r.Keys) > 0 || len(r.PreKeys) > 0 || len(r.Options) > 0 ||
		r.Option != "" || r.Text != "" || r.EditedText != "" || r.SelectedSender != "" || r.Mode != "" && !sentBack {
		return false
	}
	for _, v := range r.Values {
		if strings.TrimSpace(v) != "" {
			return false
		}
	}
	return true
}

// ExtensionAnswerRefused says whether an answer r not the owner's may not settle card ix, and why: the card is
// owner-only and r does more than decline it. OnlyNone means it may.
func ExtensionAnswerRefused(ix proto.Interaction, r proto.Resolution, settingsCard bool, uiConfirmTool string) string {
	if AnswerOnlyDeclines(r) {
		return OnlyNone
	}
	return ClassifyOnly(ix, settingsCard, uiConfirmTool)
}
