//go:build !assistant_shard || assistant_fleet

package turnrecovery_test

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistant/turnrecovery"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

func carryCounts(e *db.SessionWork, last db.SessionWork, c proto.Session) {
	e.Retries, e.Wakes, e.RateLimitRetries, e.RateLimitLauncher = turnrecovery.CarryCounts(
		e.Work, last.Work, c.TurnErrorAfterWork, models.UpstreamInvalidArgument(c), models.RuntimeStepDesync(c), models.TransientRateLimited(c),
		c.Launcher, last.RateLimitLauncher, last.Retries, last.Wakes, last.RateLimitRetries)
}

// A usage limit's count is its own: an ordinary wait's never carries into it, nor the other way round.
func TestUsageLimitCountIsItsOwn(t *testing.T) {
	reset := time.Now()
	limit := proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, ResetsAt: reset}
	wait := proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, Wait: "CI 跑完"}
	next := reset.Add(5 * time.Hour)
	later := proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, ResetsAt: next}
	refused := proto.Session{}
	for _, tc := range []struct {
		name          string
		last, now     proto.WorkState
		c             proto.Session
		retries, wake int
	}{
		{"limit after limit", limit, limit, refused, 2, 0},
		{"limit after a productive turn", limit, limit, proto.Session{TurnErrorAfterWork: true}, 0, 0},
		{"limit with a later reset", limit, later, refused, 0, 0},
		{"limit after a wait", wait, limit, refused, 0, 0},
		{"wait after a limit", limit, wait, refused, 0, 0},
		{"wait after a wait", wait, wait, refused, 2, 3},
	} {
		e := db.SessionWork{Work: tc.now}
		carryCounts(&e, db.SessionWork{Work: tc.last, Retries: 2, Wakes: 3}, tc.c)
		if e.Retries != tc.retries || e.Wakes != tc.wake {
			t.Errorf("%s: retries %d wakes %d", tc.name, e.Retries, e.Wakes)
		}
	}
}
