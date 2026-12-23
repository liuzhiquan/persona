package cardpolicy_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/cardpolicy"
	"github.com/nwverse/persona/server/internal/assistant/platform"
)

// Source constants used by the six-kind matrix; the reflection test below reads the full declaration block.
const (
	cardAgentCardsToOwner        = "agent_cards_to_owner"
	cardAgentDone                = "agent_done"
	cardAgentPermission          = "agent_permission"
	cardAgentPlan                = "agent_plan"
	cardAgentQuestion            = "agent_question"
	cardAgentSecretForm          = "agent_secret_form"
	cardAskEscalated             = "ask_escalated"
	cardAskEscalatedDirection    = "ask_escalated_direction"
	cardAskEscalatedIrreversible = "ask_escalated_irreversible"
	cardAskEscalatedOutward      = "ask_escalated_outward"
	cardAskEscalatedOwnerKnows   = "ask_escalated_owner_knows"
	cardAskUser                  = "ask_user"
	cardBriefFallback            = "brief_fallback"
	cardConfirmOutbound          = "confirm_outbound"
	cardDayRecap                 = "day_recap"
	cardDecision                 = "decision"
	cardDecisionDirection        = "decision_direction"
	cardDecisionIrreversible     = "decision_irreversible"
	cardDecisionOutward          = "decision_outward"
	cardDecisionOwnerKnows       = "decision_owner_knows"
	cardExternalReceipt          = "external_receipt"
	cardExternalWatch            = "external_watch"
	cardHealthWater              = "health_water"
	cardLarkUndelivered          = "lark_undelivered"
	cardLeaderNeedsUser          = "leader_needs_user"
	cardManagerQuestion          = "manager_question"
	cardMinutesReady             = "minutes_ready"
	cardOutboundWrite            = "outbound_write"
	cardOwnerTurnQuestion        = "owner_turn_question"
	cardPageAlert                = "page_alert"
	cardPlanIrreversible         = "plan_irreversible"
	cardPlanMoney                = "plan_money"
	cardPlanOutward              = "plan_outward"
	cardPlanWaiting              = "plan_waiting"
	cardSecretForm               = "secret_form"
	cardSettingsChange           = "settings_change"
	cardTaskFailed               = "task_failed"
	cardTodoRemind               = "todo_remind"
	cardToolPermission           = "tool_permission"
	cardUntagged                 = "untagged"
)

// cardSourceConsts are the card ledger source constants of card_layers.go (the const block that holds cardSecretForm).
func cardSourceConsts(t *testing.T) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "card_layers.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		out, holds := map[string]string{}, false
		for _, sp := range g.Specs {
			vs := sp.(*ast.ValueSpec)
			for i, n := range vs.Names {
				holds = holds || n.Name == "cardSecretForm"
				if i >= len(vs.Values) {
					continue
				}
				if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					out[n.Name], _ = strconv.Unquote(lit.Value)
				} else if sel, ok := vs.Values[i].(*ast.SelectorExpr); ok {
					if v, ok := map[string]string{"CardSourceSpendingCap": platform.CardSourceSpendingCap, "CardSourceTerminalCooldown": platform.CardSourceTerminalCooldown, "CardSourceMemoryMerge": platform.CardSourceMemoryMerge}[sel.Sel.Name]; ok {
						out[n.Name] = v
					}
				}
			}
		}
		if holds {
			return out
		}
	}
	t.Fatal("card_layers.go has no const block with cardSecretForm")
	return nil
}

// Every source constant has a cardpolicy.CategoryTable kind in 0-7 (none missing-key 0), and the table names no source that is not a constant.
func TestCardCategoriesCoverEverySource(t *testing.T) {
	consts := cardSourceConsts(t)
	if len(consts) < 30 {
		t.Fatalf("read only %d source constants: %v", len(consts), consts)
	}
	values := map[string]string{}
	for name, v := range consts {
		if other, dup := values[v]; dup {
			t.Errorf("%s and %s are both %q", name, other, v)
		}
		values[v] = name
		cat, ok := cardpolicy.CategoryTable[v]
		if !ok {
			t.Errorf("source %s (%q) has no kind in cardpolicy.CategoryTable", name, v)
		}
		if cat < cardpolicy.LedgerCatNone || cat > cardpolicy.LedgerCatSubscribed {
			t.Errorf("source %s has kind %d, want 0-%d", name, cat, cardpolicy.LedgerCatSubscribed)
		}
	}
	for src := range cardpolicy.CategoryTable {
		if _, ok := values[src]; !ok {
			t.Errorf("cardpolicy.CategoryTable names %q, which is no source constant", src)
		}
	}
}

// The kinds the decision-rights design gives the sources.
func TestCardCategoriesOfTheSixKinds(t *testing.T) {
	for src, want := range map[string]int{
		cardSecretForm: cardpolicy.LedgerCatInPerson, cardAgentSecretForm: cardpolicy.LedgerCatInPerson,
		cardOutboundWrite: cardpolicy.LedgerCatOutward,
		cardPlanMoney:     cardpolicy.LedgerCatMoney, cardPlanOutward: cardpolicy.LedgerCatOutward, cardPlanIrreversible: cardpolicy.LedgerCatIrrevers,
		cardLeaderNeedsUser: cardpolicy.LedgerCatDirection, cardDecision: cardpolicy.LedgerCatDirection, cardAskEscalated: cardpolicy.LedgerCatDirection,
		cardDecisionDirection: cardpolicy.LedgerCatDirection, cardDecisionOwnerKnows: cardpolicy.LedgerCatOwnerKnows,
		cardOwnerTurnQuestion: cardpolicy.LedgerCatOwnerKnows,
		cardDecisionOutward:   cardpolicy.LedgerCatOutward, cardDecisionIrreversible: cardpolicy.LedgerCatIrrevers,
		cardAskEscalatedDirection: cardpolicy.LedgerCatDirection, cardAskEscalatedOwnerKnows: cardpolicy.LedgerCatOwnerKnows,
		cardAskEscalatedOutward: cardpolicy.LedgerCatOutward, cardAskEscalatedIrreversible: cardpolicy.LedgerCatIrrevers,
		cardTodoRemind: cardpolicy.LedgerCatSubscribed, cardHealthWater: cardpolicy.LedgerCatSubscribed, cardPageAlert: cardpolicy.LedgerCatSubscribed, cardExternalWatch: cardpolicy.LedgerCatSubscribed, cardExternalReceipt: cardpolicy.LedgerCatSubscribed, cardLarkUndelivered: cardpolicy.LedgerCatSubscribed, cardMinutesReady: cardpolicy.LedgerCatSubscribed,
		cardDayRecap: cardpolicy.LedgerCatSubscribed, cardBriefFallback: cardpolicy.LedgerCatSubscribed, cardAgentDone: cardpolicy.LedgerCatSubscribed, cardAgentCardsToOwner: cardpolicy.LedgerCatSubscribed,
		cardConfirmOutbound: cardpolicy.LedgerCatNone, cardSettingsChange: cardpolicy.LedgerCatNone, cardAgentPermission: cardpolicy.LedgerCatNone,
		cardAgentPlan: cardpolicy.LedgerCatNone, cardAgentQuestion: cardpolicy.LedgerCatNone, cardPlanWaiting: cardpolicy.LedgerCatNone, cardAskUser: cardpolicy.LedgerCatNone,
		cardToolPermission: cardpolicy.LedgerCatNone, cardManagerQuestion: cardpolicy.LedgerCatNone, cardTaskFailed: cardpolicy.LedgerCatNone,
		cardUntagged: cardpolicy.LedgerCatNone, "a source nobody named": cardpolicy.LedgerCatNone,
	} {
		if got := cardpolicy.CategoryOf(src); got != want {
			t.Errorf("%s: kind %d, want %d", src, got, want)
		}
	}
}
