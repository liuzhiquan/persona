//go:build !assistant_shard || assistant_fleet

package agentdelivery_test

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/agentdelivery"
	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

const recoveryFirstError = "API Error: 529 Overloaded"

// retiredRetry mirrors the root's evidence inputs: the latest turn error and whether it was rate limited.
func retiredRetry(c proto.Session, e db.SessionWork) (db.SessionWork, bool) {
	failure, _ := models.LatestTurnError(c)
	return agentdelivery.RetiredRetry(c, e, failure, models.TransientRateLimited(c))
}

func TestRetiredRetryEvidence(t *testing.T) {
	at := time.Now().UTC()
	wake := at.Add(time.Minute)
	for _, c := range []struct {
		name    string
		on      string
		retries int
		status  string
		last    string
		later   time.Duration
		want    bool
	}{
		{name: "a pending automatic retry recovers", on: proto.WaitTransient, status: proto.StatusDone, later: time.Second, want: true},
		{name: "an exhausted retry recovers", on: proto.WaitUser, retries: 1, status: proto.StatusDone, later: time.Second, want: true},
		{name: "the same failure stays", on: proto.WaitTransient, status: proto.StatusDone, last: recoveryFirstError, later: time.Second},
		{name: "process exit is not recovery", on: proto.WaitTransient, status: proto.StatusOffline, later: time.Second},
		{name: "a running turn is not recovery", on: proto.WaitTransient, status: proto.StatusWorking, later: time.Second},
		{name: "the same row is not newer", on: proto.WaitTransient, status: proto.StatusDone},
		{name: "another user decision is untouched", on: proto.WaitUser, status: proto.StatusDone, later: time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := db.SessionWork{TurnAt: at, WakeAt: &wake, Retries: c.retries, InteractionID: "work_old",
				Work: proto.WorkState{Phase: proto.WorkBlocked, On: c.on, WakeAt: wake, InteractionID: "work_old"}}
			row := proto.Session{Status: c.status, UpdatedAt: at.Add(c.later), LastText: c.last, State: proto.StateUnread}
			got, ok := retiredRetry(row, e)
			if ok != c.want {
				t.Fatalf("recovered = %v, want %v; work %+v", ok, c.want, got)
			}
			if ok && (got.Work.Phase == proto.WorkBlocked || got.WakeAt != nil || got.InteractionID != "" || !got.Work.WakeAt.IsZero() || got.Work.InteractionID != "") {
				t.Fatalf("retry attention survived retirement: %+v", got)
			}
		})
	}
}
