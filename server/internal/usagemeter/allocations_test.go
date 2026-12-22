package usagemeter

import (
	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/proto"
	"testing"
	"time"
)

func TestAllocateConservesCounts(t *testing.T) {
	owner := devicewire.UsageOwner{DirectionID: "a", Role: devicewire.UsageWorker}
	lookup := func(machine, id string, minute int64) devicewire.UsageOwner { return owner }
	b := directionBucket(time.Now(), "~/repo", map[string]int64{"worker1": 1, "worker2": 2})
	got := Allocate("box", b.UsageBucket, b.Sessions, lookup)
	if len(got) != 1 || got[0].UsageOwner != owner || got[0].UsageTokens != directionCounts(3) {
		t.Fatalf("same owner or missing identity: %+v", got)
	}
	for _, change := range []func(*proto.UsageCounts){
		func(c *proto.UsageCounts) { c.Input++ },
		func(c *proto.UsageCounts) { c.Output-- },
		func(c *proto.UsageCounts) { c.Requests-- },
		func(c *proto.UsageCounts) { c.CacheRead = -1 },
		func(c *proto.UsageCounts) { c.CacheWrite = 1<<63 - 1 },
	} {
		bad := proto.UsageCounts(directionCounts(1))
		change(&bad)
		b.Sessions["worker1"] = bad
		if parts := Allocate("box", b.UsageBucket, b.Sessions, lookup); parts != nil {
			t.Fatalf("accepted malformed counts: %+v", parts)
		}
	}
	b = directionBucket(time.Now(), "~/repo", map[string]int64{"worker1": 1, "worker2": 2})
	b.Sessions[""] = b.Sessions["worker1"]
	delete(b.Sessions, "worker1")
	if got := Allocate("box", b.UsageBucket, b.Sessions, lookup); got != nil {
		t.Fatalf("accepted nonzero counts without a session: %+v", got)
	}
}

func directionCounts(n int64) devicewire.UsageTokens {
	return devicewire.UsageTokens{Input: n, Output: 2 * n, CacheRead: 3 * n, CacheWrite: 4 * n, Requests: int(n)}
}

func directionBucket(at time.Time, dir string, sessions map[string]int64) proto.UsageReportBucket {
	b := proto.UsageReportBucket{UsageBucket: proto.UsageBucket{Minute: at.Unix(), Dir: dir, Model: "gateway/model-20261001", Launcher: "fast", Agent: "claude"}, Sessions: map[string]proto.UsageCounts{}}
	for id, n := range sessions {
		c := directionCounts(n)
		b.Input += c.Input
		b.Output += c.Output
		b.CacheRead += c.CacheRead
		b.CacheWrite += c.CacheWrite
		b.Requests += c.Requests
		b.Sessions[id] = proto.UsageCounts(c)
	}
	return b
}
