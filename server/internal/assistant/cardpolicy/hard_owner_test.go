package cardpolicy

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/screen"
)

func TestHardOwnerOnlyDirectMatrix(t *testing.T) {
	no := false
	yes := true
	cases := []struct {
		name         string
		ix           proto.Interaction
		screenReason string
		want         bool
	}{
		{"secret_handoff", proto.Interaction{Kind: proto.IxPermission, ToolName: proto.SecretHandoffTool}, "", true},
		{"secret_run", proto.Interaction{Kind: proto.IxPermission, ToolName: proto.SecretRunTool}, "", true},
		{"secret_flag", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", Secret: true}, "", true},
		{"form_fields", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", Fields: []proto.Field{{Key: "k", Label: "Key"}}}, "", true},
		{"elicitation", proto.Interaction{Kind: proto.IxElicitation}, "", true},
		{"auth_link_question", proto.Interaction{Kind: proto.IxQuestion, Questions: []proto.Question{{Question: "Open https://auth.example.com/oauth/authorize?state=1"}}}, "", true},
		{"orca_owner_item", proto.Interaction{ID: "orcaitem_1", Kind: proto.IxQuestion}, "", true},
		{"owner_proposal", proto.Interaction{Kind: proto.IxPermission, ToolName: "agent_send", OwnerProposal: true}, "", true},
		{"approval_batch", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", ApprovalBatchID: "batch_1"}, "", true},
		{"outward_write", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", OutwardWrite: true}, "", true},
		{"irreversible_flag", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", Reversible: &no}, "", true},
		{"decision_money", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", DecisionClass: proto.DecisionMoney}, "", true},
		{"decision_irreversible", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", DecisionClass: proto.DecisionIrreversible}, "", true},
		{"decision_in_person", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", DecisionClass: proto.DecisionInPerson}, "", true},
		{"decision_outward", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", DecisionClass: proto.DecisionOutward}, "", true},
		{"unapprovable_permission_outward", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", ToolInput: json.RawMessage(`{"command":"gh pr comment 12 --body done"}`)}, "", true},
		{"unapprovable_permission_delete", proto.Interaction{Kind: proto.IxPermission, ToolName: "records_delete"}, "", true},
		{"unapprovable_device_control_keychain", proto.Interaction{Kind: proto.IxPermission, ToolName: "computer_run", ToolInput: json.RawMessage(`{"app":"1Password"}`)}, "", true},
		{"untrusted_screen_with_reason", proto.Interaction{Kind: proto.IxScreen, Dialog: &screen.Dialog{Question: "Trust folder?"}}, "authorizes the agent's access", true},
		// Ordinary delegable cards stay false.
		{"ordinary_permission", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", ToolInput: json.RawMessage(`{"command":"go test ./..."}`), Reversible: &yes}, "", false},
		{"ordinary_write_permission", proto.Interaction{Kind: proto.IxPermission, ToolName: "Write", ToolInput: json.RawMessage(`{"file_path":"/tmp/a.txt"}`)}, "", false},
		{"ordinary_device_control", proto.Interaction{Kind: proto.IxPermission, ToolName: "computer_run", ToolInput: json.RawMessage(`{"app":"Terminal"}`)}, "", false},
		{"ordinary_plan", proto.Interaction{Kind: proto.IxPlan, ToolName: "ExitPlanMode", Plan: "Run unit tests."}, "", false},
		{"ordinary_question", proto.Interaction{Kind: proto.IxQuestion, ToolName: "AskUserQuestion", Questions: []proto.Question{{Question: "Which branch?"}}}, "", false},
		{"trusted_or_ordinary_screen", proto.Interaction{Kind: proto.IxScreen, Dialog: &screen.Dialog{Question: "Run command?", Options: []screen.Option{{Label: "Yes"}}}}, "", false},
		{"decision_direction_not_hard_direct", proto.Interaction{Kind: proto.IxQuestion, ToolName: "ask_user", DecisionClass: proto.DecisionDirection}, "", false},
		{"decision_owner_knows_not_hard_direct", proto.Interaction{Kind: proto.IxQuestion, ToolName: "ask_user", DecisionClass: proto.DecisionOwnerKnows}, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HardOwnerOnlyDirect(tc.ix, tc.screenReason); got != tc.want {
				t.Fatalf("HardOwnerOnlyDirect = %v, want %v", got, tc.want)
			}
			if tc.want && !OwnersOwnCard(tc.ix, tc.screenReason) {
				t.Fatal("HardOwnerOnlyDirect card must also satisfy OwnersOwnCard")
			}
			if tc.want && tc.ix.Kind != proto.IxScreen && Routable(tc.ix, true) {
				t.Fatal("non-screen HardOwnerOnlyDirect card must not be Routable")
			}
		})
	}
}

func TestInputCardSourceHardOwnerClassification(t *testing.T) {
	no := false
	for _, tc := range []struct {
		name string
		ix   proto.Interaction
		want string
	}{
		{"secret_handoff", proto.Interaction{Kind: proto.IxPermission, ToolName: proto.SecretHandoffTool}, "agent_secret_form"},
		{"secret_run", proto.Interaction{Kind: proto.IxPermission, ToolName: proto.SecretRunTool}, "agent_secret_form"},
		{"irreversible_flag", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", Reversible: &no}, "owner_irreversible"},
		{"owner_proposal", proto.Interaction{Kind: proto.IxPermission, ToolName: "agent_send", OwnerProposal: true}, "owner_in_person"},
		{"approval_batch", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", ApprovalBatchID: "b1"}, "owner_in_person"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := InputCardSourceWithWhy(tc.ix, false, false, "")
			if got != tc.want {
				t.Fatalf("InputCardSourceWithWhy = %q, want %q", got, tc.want)
			}
			if lvl := PushLevelForSource(got, CategoryOf(got), tc.ix); lvl != "P0" {
				t.Fatalf("PushLevelForSource(%q) = %q, want P0", got, lvl)
			}
		})
	}
	if got := OwnCardSource(proto.Interaction{Kind: proto.IxPermission, ToolName: proto.SecretHandoffTool}, false); got != "secret_form" {
		t.Fatalf("OwnCardSource(secret_handoff) = %q, want secret_form", got)
	}
	if got := OwnCardSource(proto.Interaction{Kind: proto.IxPermission, ToolName: proto.SecretRunTool}, false); got != "secret_form" {
		t.Fatalf("OwnCardSource(secret_run) = %q, want secret_form", got)
	}
}

func TestHardOwnerDecisionClassAlwaysP0(t *testing.T) {
	no := false
	for _, tc := range []struct {
		name         string
		ix           proto.Interaction
		screenReason string
		want         proto.DecisionClass
	}{
		{"preserves existing", proto.Interaction{Kind: proto.IxPermission, DecisionClass: proto.DecisionMoney}, "", proto.DecisionMoney},
		{"secret_handoff", proto.Interaction{Kind: proto.IxPermission, ToolName: proto.SecretHandoffTool}, "", proto.DecisionInPerson},
		{"outward_write", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", OutwardWrite: true}, "", proto.DecisionOutward},
		{"irreversible_flag", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", Reversible: &no}, "", proto.DecisionIrreversible},
		{"gh_pr_comment", proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", ToolInput: []byte(`{"command":"gh pr comment 1 --body ok"}`)}, "", proto.DecisionOutward},
		{"untrusted_delete_screen", proto.Interaction{Kind: proto.IxScreen, Dialog: &screen.Dialog{Risk: screen.RiskDelete}}, "delete", proto.DecisionIrreversible},
		{"ordinary_question", proto.Interaction{Kind: proto.IxQuestion}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := HardOwnerDecisionClass(tc.ix, tc.screenReason)
			if got != tc.want {
				t.Fatalf("HardOwnerDecisionClass = %q, want %q", got, tc.want)
			}
			if tc.want != "" {
				ix := tc.ix
				ix.DecisionClass = got
				src := InputCardSourceWithWhy(ix, false, false, "")
				if lvl := PushLevelForSource(src, CategoryOf(src), ix); lvl != "P0" {
					t.Fatalf("PushLevelForSource(%q) = %q, want P0", src, lvl)
				}
			}
		})
	}
}
