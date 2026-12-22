//go:build !assistant_shard || assistant_fleet

package closeout_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/closeout"
	"github.com/nwverse/persona/server/internal/proto"
)

const (
	unblockUser  = "user"
	unblockAgent = "agent"
	unblockOther = "other"
	deliveryNone = "none"
	deliveryPR   = "pr"
)

func TestCloseoutWaitsOnPerson(t *testing.T) {
	for _, c := range []struct {
		co   proto.Closeout
		want bool
	}{
		{proto.Closeout{Status: proto.CloseoutBlocked, Unblock: unblockOther, Waiting: "a reviewer"}, true},
		{proto.Closeout{Status: proto.CloseoutNotDone, Unblock: unblockUser}, true},
		{proto.Closeout{Status: proto.CloseoutDone, Unblock: unblockUser, Waiting: "the owner's OK", Delivery: deliveryNone}, true},
		{proto.Closeout{Status: proto.CloseoutDone, Unblock: unblockUser, Waiting: "the owner merges", Delivery: deliveryPR}, false},
		{proto.Closeout{Status: proto.CloseoutDone, Unblock: unblockUser}, false},
		{proto.Closeout{Status: proto.CloseoutDone, Unblock: unblockOther, Waiting: "deploy window"}, false},
		{proto.Closeout{Status: proto.CloseoutNotDone, Unblock: unblockAgent, Waiting: "the job"}, false},
		{proto.Closeout{Status: proto.CloseoutBlocked, Waiting: "the job"}, false},
	} {
		if got := closeout.WaitsOnPerson(c.co); got != c.want {
			t.Errorf("WaitsOnPerson(%+v) = %v, want %v", c.co, got, c.want)
		}
	}
}
