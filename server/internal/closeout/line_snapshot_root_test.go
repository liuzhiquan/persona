//go:build !assistant_shard || assistant_fleet

package closeout_test

import (
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/closeout"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestCloseoutLine(t *testing.T) {
	for name, tc := range map[string]struct {
		c    proto.Closeout
		want string
	}{
		"missing":      {proto.Closeout{Status: proto.CloseoutNotDone, Missing: "the staging key", Did: []string{"x"}}, "Not finished: the staging key"},
		"waiting":      {proto.Closeout{Status: proto.CloseoutBlocked, Waiting: "review"}, "Not finished: review"},
		"did":          {proto.Closeout{Status: proto.CloseoutNotDone, Did: []string{"moved the cache", "y"}}, "Not finished: moved the cache"},
		"nothing":      {proto.Closeout{Status: proto.CloseoutNotDone}, "Not finished"},
		"not merged":   {proto.Closeout{Status: proto.CloseoutDone, Merged: "yes", Deployed: "yes", Checked: &proto.CloseoutChecked{Merged: "no", Deployed: "no"}}, "Says merged, but the pull request is not merged"},
		"not deployed": {proto.Closeout{Status: proto.CloseoutDone, Merged: "yes", Deployed: "yes", Checked: &proto.CloseoutChecked{Merged: "yes", Deployed: "no"}}, "Says deployed, but the running version does not have it"},
		"confirmed":    {proto.Closeout{Status: proto.CloseoutNotDone, Merged: "yes", Missing: "a deploy", Checked: &proto.CloseoutChecked{Merged: "yes"}}, "Not finished: a deploy"},
	} {
		if got := closeout.Line(tc.c, i18n.En); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	long := closeout.Line(proto.Closeout{Status: proto.CloseoutNotDone, Missing: strings.Repeat("字", 200)}, i18n.ZhHans)
	if n := len([]rune(long)); n > 61 { // 60 and the ellipsis, as the other work lines are cut
		t.Errorf("a long line has %d characters", n)
	}
}

func TestSnapshotCloseout(t *testing.T) {
	for name, tc := range map[string]struct {
		c    *proto.Closeout
		want *prompts.SnapshotAgentCloseout
	}{
		"none":         {nil, nil},
		"says neither": {&proto.Closeout{Status: "done"}, nil},
		"claims":       {&proto.Closeout{Merged: "yes", Deployed: "no"}, &prompts.SnapshotAgentCloseout{Merged: "yes", Deployed: "no"}},
		"confirmed":    {&proto.Closeout{Merged: "yes", Checked: &proto.CloseoutChecked{Merged: "yes"}}, &prompts.SnapshotAgentCloseout{Merged: "yes"}},
		"differs": {&proto.Closeout{Merged: "yes", Deployed: "yes", Checked: &proto.CloseoutChecked{Merged: "yes", Deployed: "no"}},
			&prompts.SnapshotAgentCloseout{Merged: "yes", Deployed: "yes", FoundDeployed: "no"}},
		"found, unsaid": {&proto.Closeout{Checked: &proto.CloseoutChecked{Merged: "yes"}}, &prompts.SnapshotAgentCloseout{FoundMerged: "yes"}},
	} {
		got := closeout.Snapshot(&proto.WorkState{Closeout: tc.c})
		if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}
