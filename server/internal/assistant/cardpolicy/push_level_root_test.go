package cardpolicy_test

import (
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/cardpolicy"
	"github.com/nwverse/persona/server/internal/assistant/ownercard"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/proto"
)

// rootCardPushLevel is the root card_layers.go composition: derive the source without
// Service-owned ask state, then apply the shared push-level rule.
func rootCardPushLevel(ix proto.Interaction) string {
	outbound := slices.Contains(ownercard.OutboundVerbs, connector.WriteVerb(ix.ToolName))
	source := cardpolicy.InputCardSourceWithWhy(ix, outbound, false, "")
	return cardpolicy.PushLevelForSource(source, cardpolicy.CategoryOf(source), ix)
}

func TestCardPushLevel(t *testing.T) {
	ask := func(input string) proto.Interaction {
		return proto.Interaction{ID: "ix_ask", Kind: proto.IxQuestion, ToolName: cardAskUser, ToolInput: []byte(input)}
	}
	cases := []struct {
		name string
		ix   proto.Interaction
		want string
	}{{"agent permission is non-owner", proto.Interaction{ID: "ix_perm", Kind: proto.IxPermission, ToolName: "Bash"}, assistantwire.LevelP1},
		{"agent question is non-owner", proto.Interaction{ID: "ix_question", Kind: proto.IxQuestion, ToolName: "work_card"}, assistantwire.LevelP1}, {"agent plan is non-owner", proto.Interaction{ID: "ix_plan", Kind: proto.IxPlan}, assistantwire.LevelP1},
		{"internal ask_user", ask(`{"decision_scope":"internal"}`), assistantwire.LevelP1}, {"priority ask_user", ask(`{"why_owner":"priority"}`), assistantwire.LevelP1},
		{"acceptance ask_user", ask(`{"why_owner":"acceptance"}`), assistantwire.LevelP0}, {"owner knowledge ask_user", ask(`{"why_owner":"only_owner_knows"}`), assistantwire.LevelP0},
		{"outward ask_user", ask(`{"why_owner":"visible_to_others"}`), assistantwire.LevelP0}, {"irreversible ask_user", ask(`{"why_owner":"irreversible"}`), assistantwire.LevelP0},
		{"personal unlock owner action", ask(`{"owner_action":"personal_unlock"}`), assistantwire.LevelP0},
		{"login owner action", ask(`{"owner_action":"login"}`), assistantwire.LevelP0}, {"second factor owner action", ask(`{"owner_action":"second_factor"}`), assistantwire.LevelP0},
		{"experience check owner action", ask(`{"owner_action":"experience_check"}`), assistantwire.LevelP0}, {"spending owner action", ask(`{"owner_action":"spending"}`), assistantwire.LevelP0},
		{"a secret or form is in person", proto.Interaction{ID: "ix_secret", Kind: proto.IxQuestion, Secret: true}, assistantwire.LevelP0},
		{"an outward write is owner's", proto.Interaction{ID: "ix_out", Kind: proto.IxPermission, OutwardWrite: true}, assistantwire.LevelP0}, {"a trusted direction card", proto.Interaction{ID: "ix_direction", Kind: proto.IxPermission, ToolName: "persona_settings",
			SessionTitle: "Persona", DecisionClass: proto.DecisionDirection}, assistantwire.LevelP0}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := rootCardPushLevel(tc.ix); got != tc.want {
				t.Fatalf("cardPushLevel() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestApprovalWordsAreRisky(t *testing.T) {
	for _, w := range ownercard.ApprovalWords {
		if !slices.Contains(cardpolicy.RiskyWords(), w) {
			t.Errorf("%q is not one of riskyWords", w)
		}
	}
}
