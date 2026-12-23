package parkwatch

import (
	"slices"
	"testing"
	"time"
)

func never() bool { return false }

// Requests during a sweep are one more sweep, not one each and not none.
func TestSweepGateCoalescesRequestsDuringASweep(t *testing.T) {
	var g SweepGate
	if !g.Request() || !g.Next(never) {
		t.Fatal("an idle gate did not run the requested sweep")
	}
	for range 3 {
		if g.Request() {
			t.Fatal("a request during a sweep started a second one beside it")
		}
	}
	if !g.Next(never) {
		t.Fatal("requests during the sweep were dropped")
	}
	if g.Next(never) {
		t.Fatal("three requests during one sweep ran more than one more sweep")
	}
	if !g.Request() {
		t.Fatal("the gate was not let go after the last sweep")
	}
}

// Nothing goes round again while stopping, and the gate is let go for the drain.
func TestSweepGateRunsNothingMoreWhileStopping(t *testing.T) {
	var g SweepGate
	if !g.Request() || !g.Next(never) {
		t.Fatal("an idle gate did not run the requested sweep")
	}
	g.Request()
	if g.Next(func() bool { return true }) {
		t.Fatal("a sweep went round again while stopping")
	}
	g.Wait() // returns: the gate was let go
	if !g.Request() || g.Next(func() bool { return true }) {
		t.Fatal("a sweep started while stopping")
	}
}

// A request that comes just as the holder lets the gate go is run by exactly one of them.
func TestSweepGateTakesARequestThatComesAtTheRelease(t *testing.T) {
	var g SweepGate
	if !g.Request() || !g.Next(never) {
		t.Fatal("an idle gate did not run the requested sweep")
	}
	calls, requester := 0, false
	held := g.Next(func() bool {
		calls++
		if calls == 2 { // after the holder found nothing pending and let go
			requester = g.Request()
		}
		return false
	})
	if held == requester {
		t.Fatalf("holder kept the gate %t, requester got it %t: the request must be run once", held, requester)
	}
	if !g.Next(never) {
		t.Fatal("the new holder did not run the request")
	}
	if g.Next(never) {
		t.Fatal("the request ran twice")
	}
}

// Wait holds the shutdown drain until the running sweep ends.
func TestSweepGateWaitWaitsForTheRunningSweep(t *testing.T) {
	var g SweepGate
	g.Wait() // idle: returns at once
	if !g.Request() || !g.Next(never) {
		t.Fatal("an idle gate did not run the requested sweep")
	}
	done := make(chan struct{})
	go func() { g.Wait(); close(done) }()
	select {
	case <-done:
		t.Fatal("Wait returned while a sweep ran")
	default:
	}
	if g.Next(never) {
		t.Fatal("a sweep went round with nothing requested")
	}
	<-done
}

// Each pass reads the clock only after taking the requests it serves, so a request that came before the first pass
// (after Request won the gate) or while a pass read the clock is served by a pass at its time or later.
func TestSweepGateRunsEachPassAfterTheRequestsItTook(t *testing.T) {
	var g SweepGate
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	tick := func() time.Time { now = now.Add(time.Second); return now }
	var requests, passes []time.Time
	request := func() bool { requests = append(requests, tick()); return g.Request() }
	if !request() {
		t.Fatal("an idle gate did not run the requested sweep")
	}
	// A request after the first caller won the gate, before its first pass took the flag.
	if request() {
		t.Fatal("a request beside a held gate started a second sweep")
	}
	reads := 0
	clock := func() time.Time {
		reads++
		at := tick()
		if reads == 1 { // a request while the first pass reads the clock
			request()
		}
		return at
	}
	g.Run(never, requests[0], clock, func(at time.Time) { passes = append(passes, at) })
	for _, r := range requests {
		if !slices.ContainsFunc(passes, func(p time.Time) bool { return !p.Before(r) }) {
			t.Errorf("the request at %s has no pass at or after it: passes %v", r.Format(time.TimeOnly), passes)
		}
	}
	if len(passes) != 2 {
		t.Fatalf("passes %v, want 2: one for the first two requests, one for the request after its flag was taken", passes)
	}
}

// A pass never runs earlier than the time the first caller gave.
func TestSweepGateRunsNoEarlierThanTheTimeAsked(t *testing.T) {
	var g SweepGate
	asked := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	if !g.Request() {
		t.Fatal("an idle gate did not run the requested sweep")
	}
	var passes []time.Time
	g.Run(never, asked, func() time.Time { return asked.Add(-time.Hour) }, func(at time.Time) { passes = append(passes, at) })
	if len(passes) != 1 || !passes[0].Equal(asked) {
		t.Fatalf("passes %v, want one at %s", passes, asked)
	}
}
