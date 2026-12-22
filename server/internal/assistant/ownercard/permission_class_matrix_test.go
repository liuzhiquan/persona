package ownercard

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

// The decision class of an Agent's tool approval by what it says; moved from the assistant root, which only forwards
// to PermissionClass (#38697).
func TestPermissionClassMatrix(t *testing.T) {
	cases := []struct {
		name string
		ix   proto.Interaction
		want proto.DecisionClass
	}{
		{
			name: "bash_delete_word",
			ix:   proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", Summary: "delete user records permanently"},
			want: proto.DecisionIrreversible,
		},
		{
			name: "bash_outward_word",
			ix:   proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", ToolInput: json.RawMessage(`{"command":"gh pr comment 12 --body ok"}`)},
			want: proto.DecisionOutward,
		},
		{
			name: "bash_money_word",
			ix:   proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", Summary: "购买云主机套餐"}, // i18n-ignore: synthetic owner-decision test payload
			want: proto.DecisionMoney,
		},
		{
			name: "tool_verb_delete",
			ix:   proto.Interaction{Kind: proto.IxPermission, ToolName: "records_delete"},
			want: proto.DecisionIrreversible,
		},
		{
			name: "tool_verb_buy",
			ix:   proto.Interaction{Kind: proto.IxPermission, ToolName: "plan_purchase"},
			want: proto.DecisionMoney,
		},
		{
			name: "tool_verb_send",
			ix:   proto.Interaction{Kind: proto.IxPermission, ToolName: "chat_send"},
			want: proto.DecisionOutward,
		},
		{
			name: "ordinary_bash_stays_untagged",
			ix:   proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", ToolInput: json.RawMessage(`{"command":"set -euo pipefail\nNAS_HOST=example.local\nssh $NAS_HOST uptime"}`)},
			want: "",
		},
		{
			name: "skill_load_stays_untagged",
			ix:   proto.Interaction{Kind: proto.IxPermission, ToolName: "Skill", ToolInput: json.RawMessage(`{"skill":"check","args":"不发送邮件"}`)}, // i18n-ignore: synthetic skill payload
			want: "",
		},
		{
			name: "local_file_edit_stays_untagged",
			ix:   proto.Interaction{Kind: proto.IxPermission, ToolName: "Write", ToolInput: json.RawMessage(`{"content":"delete old comment"}`)},
			want: "",
		},
		{
			name: "secret_permission_keeps_secret_form",
			ix:   proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", Summary: "delete", Secret: true},
			want: "",
		},
		{
			name: "outward_write_keeps_outbound_write",
			ix:   proto.Interaction{Kind: proto.IxPermission, ToolName: "Feishu", OutwardWrite: true, Summary: "delete"},
			want: "",
		},
	}
	for _, tc := range cases {
		if got := PermissionClass(tc.ix); got != tc.want {
			t.Errorf("%s: PermissionClass = %q, want %q", tc.name, got, tc.want)
		}
	}
}
