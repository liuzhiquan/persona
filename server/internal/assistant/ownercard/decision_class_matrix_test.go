package ownercard_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/ownercard"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/screen"
)

func TestScreenDecisionClassMatrix(t *testing.T) {
	t.Run("screenDecisionClass_matrix", func(t *testing.T) {
		cases := []struct {
			name string
			ix   proto.Interaction
			want proto.DecisionClass
		}{
			{
				name: "unparsed_raw_screen",
				ix:   proto.Interaction{Kind: proto.IxScreen, Screen: "Press any key to continue..."},
				want: proto.DecisionInPerson,
			},
			{
				name: "free_text_only_dialog",
				ix: proto.Interaction{
					Kind: proto.IxScreen,
					Dialog: &screen.Dialog{
						Question: "Enter verification code:",
						Options:  []screen.Option{{Key: "1", Label: "Type something", Kind: screen.KindTypeSomething}},
					},
				},
				want: proto.DecisionInPerson,
			},
			{
				name: "empty_question_dialog",
				ix: proto.Interaction{
					Kind: proto.IxScreen,
					Dialog: &screen.Dialog{
						Question: "   ",
						Options:  []screen.Option{{Key: "1", Label: "Yes"}},
					},
				},
				want: proto.DecisionInPerson,
			},
			{
				name: "private_ordinary_dialog",
				ix: proto.Interaction{
					Kind:    proto.IxScreen,
					Private: true,
					Dialog: &screen.Dialog{
						Question: "Select environment?",
						Options:  []screen.Option{{Key: "1", Label: "Staging"}, {Key: "2", Label: "Prod"}},
					},
				},
				want: proto.DecisionInPerson,
			},
			{
				name: "private_delete_dialog_keeps_irreversible",
				ix: proto.Interaction{
					Kind:    proto.IxScreen,
					Private: true,
					Dialog: &screen.Dialog{
						Question: "Delete database?",
						Risk:     screen.RiskDelete,
						Options:  []screen.Option{{Key: "1", Label: "Yes"}, {Key: "2", Label: "No"}},
					},
				},
				want: proto.DecisionIrreversible,
			},
			{
				name: "secret_screen_keeps_agent_secret_form",
				ix:   proto.Interaction{Kind: proto.IxScreen, Secret: true, Screen: "Password:"},
				want: "",
			},
			{
				name: "ordinary_parsed_dialog_stays_routable",
				ix: proto.Interaction{
					Kind: proto.IxScreen,
					Dialog: &screen.Dialog{
						Question: "Make auto mode your default permission mode?",
						Options:  []screen.Option{{Key: "1", Label: "Yes"}, {Key: "2", Label: "No"}},
					},
				},
				want: "",
			},
			{
				name: "non_screen_returns_empty",
				ix:   proto.Interaction{Kind: proto.IxQuestion, Summary: "Which branch?"},
				want: "",
			},
		}
		for _, tc := range cases {
			if got := ownercard.ScreenClass(tc.ix); got != tc.want {
				t.Errorf("%s: ownercard.ScreenClass = %q, want %q", tc.name, got, tc.want)
			}
		}
	})
}
