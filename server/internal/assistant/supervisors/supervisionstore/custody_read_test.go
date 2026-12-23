package supervisionstore_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/custody"
	"github.com/nwverse/persona/server/internal/assistant/custody/custodyadapt"
	"github.com/nwverse/persona/server/internal/assistant/supervisors/supervisionstore"
	"github.com/nwverse/persona/server/internal/domainkit/outcome"
)

func TestCustodyReadGateEarlyExitOnCanceledContext(t *testing.T) {
	gate := supervisionstore.NewCustodyReadGate(2)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var reads atomic.Int32
	var logs atomic.Int32
	row, ok := supervisionstore.ReadCustodyRow[string](ctx, gate, "box-1", "sess-1", func(context.Context, string, string) (*string, error) {
		reads.Add(1)
		v := "parent"
		return &v, nil
	}, func(string, ...any) {
		logs.Add(1)
	})
	if ok || row != nil {
		t.Fatalf("canceled context should return (nil, false), got (%v, %v)", row, ok)
	}
	if reads.Load() != 0 {
		t.Fatalf("expected 0 store reads after cancellation, got %d", reads.Load())
	}
	if logs.Load() != 0 {
		t.Fatalf("expected 0 log lines after cancellation, got %d", logs.Load())
	}
}

func TestCustodyReadGateBoundsConcurrencyAndCancelsWaiters(t *testing.T) {
	const limit = 2
	gate := supervisionstore.NewCustodyReadGate(limit)
	release := make(chan struct{})
	started := make(chan struct{}, limit)

	var active, peak atomic.Int32
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = gate.Do(context.Background(), func(context.Context) error {
				cur := active.Add(1)
				for {
					prev := peak.Load()
					if cur <= prev || peak.CompareAndSwap(prev, cur) {
						break
					}
				}
				select {
				case started <- struct{}{}:
				default:
				}
				<-release
				active.Add(-1)
				return nil
			})
		}()
	}

	for range limit {
		<-started
	}

	waitCtx, waitCancel := context.WithCancel(context.Background())
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- gate.Do(waitCtx, func(context.Context) error {
			t.Error("canceled waiter must not execute store read")
			return nil
		})
	}()
	// Cancel immediately while all slots are occupied; waiter must exit without waiting for release.
	waitCancel()
	select {
	case err := <-waitDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waiter error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled waiter blocked while gate was saturated")
	}

	close(release)
	wg.Wait()
	if peak.Load() > limit {
		t.Fatalf("peak concurrent custody reads = %d, want <= %d", peak.Load(), limit)
	}
}

func TestReadCustodyRowLogsRealErrorsAndSilencesCancel(t *testing.T) {
	gate := supervisionstore.NewCustodyReadGate(2)

	var logs atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	row, ok := supervisionstore.ReadCustodyRow[string](ctx, gate, "box-1", "sess-cancel", func(context.Context, string, string) (*string, error) {
		cancel()
		return nil, context.Canceled
	}, func(string, ...any) {
		logs.Add(1)
	})
	if ok || row != nil {
		t.Fatalf("in-flight cancel should return (nil, false), got (%v, %v)", row, ok)
	}
	if logs.Load() != 0 {
		t.Fatalf("expected 0 logs on context.Canceled, got %d", logs.Load())
	}

	row, ok = supervisionstore.ReadCustodyRow[string](context.Background(), gate, "box-1", "sess-err", func(context.Context, string, string) (*string, error) {
		return nil, errors.New("db unavailable")
	}, func(string, ...any) {
		logs.Add(1)
	})
	if !ok || row != nil {
		t.Fatalf("non-cancel error should allow fallback (nil, true), got (%v, %v)", row, ok)
	}
	if logs.Load() != 1 {
		t.Fatalf("expected 1 log on real DB error, got %d", logs.Load())
	}

	// Store-internal DeadlineExceeded while the caller's request ctx is still live must preserve in-memory fallback.
	row, ok = supervisionstore.ReadCustodyRow[string](context.Background(), gate, "box-1", "sess-store-timeout", func(context.Context, string, string) (*string, error) {
		return nil, context.DeadlineExceeded
	}, func(string, ...any) {
		logs.Add(1)
	})
	if !ok || row != nil {
		t.Fatalf("store-internal DeadlineExceeded with live request ctx should allow fallback (nil, true), got (%v, %v)", row, ok)
	}
	if logs.Load() != 2 {
		t.Fatalf("expected 2 total logs after store-internal DeadlineExceeded, got %d", logs.Load())
	}
}

func TestWalkCustodyChainStopsImmediatelyOnCancel(t *testing.T) {
	type link struct {
		isAgent bool
		machine string
		session string
	}
	ctx, cancel := context.WithCancel(context.Background())
	var steps atomic.Int32
	rows, convs := supervisionstore.WalkCustodyChain(ctx, 8, "box-1", "child-0", func(_ context.Context, _ string, sid string) []link {
		n := steps.Add(1)
		if n == 2 {
			cancel()
		}
		return []link{{isAgent: true, machine: "box-1", session: sid + "-parent"}}
	}, func(l link) (bool, string, string) {
		return l.isAgent, l.machine, l.session
	})
	if steps.Load() != 2 {
		t.Fatalf("walk executed %d steps, want 2 (stop immediately after cancel)", steps.Load())
	}
	if len(rows) != 0 || len(convs) != 0 {
		t.Fatalf("canceled walk should return empty facts, got rows=%d convs=%d", len(rows), len(convs))
	}
}

func TestCustodyDescendantSpaceAndIncludeAgent(t *testing.T) {
	agent := func(id string) custodyadapt.Record {
		return custodyadapt.Record{Kind: "agent", Machine: "box-1", Session: id}
	}
	conv := func(id string) custodyadapt.Record {
		return custodyadapt.Record{Kind: "conversation", Session: id}
	}
	var f custodyadapt.Facts
	f.Link(agent("worker"), conv("research"))
	f.Link(agent("helper"), agent("worker"))
	f.Place("research", "trip", false)
	f.Place("lead", "trip", true)

	if !supervisionstore.CustodyIsDescendant(&f, "main", conv("research"), agent("helper")) {
		t.Error("dispatcher should own nested helper")
	}
	if !supervisionstore.CustodyIsDescendant(&f, "main", conv("lead"), agent("helper")) {
		t.Error("space lead should own space member helper")
	}
	if supervisionstore.CustodyIsDescendant(&f, "main", conv("main"), agent("helper")) {
		t.Error("main must not match another conversation's agent as direct descendant")
	}
	spaceOf := func(id string) (string, bool) {
		if id == "research" || id == "lead" {
			return "trip", true
		}
		return "", false
	}
	if got := supervisionstore.CustodySpaceOfAgent(&f, "main", agent("helper"), spaceOf); got != "trip" {
		t.Fatalf("CustodySpaceOfAgent = %q, want trip", got)
	}
	chain, fail := outcome.Unpack(f.Resolve("main", agent("helper")))
	if fail != nil {
		t.Fatalf("Resolve failed: %v", fail)
	}
	if !supervisionstore.CustodyCovers(chain, conv("lead")) {
		t.Error("chain should cover space lead")
	}
	if !supervisionstore.IncludeAgentByCustody(&f, "main", conv("research"), agent("helper"), true, false, false, true, false, false, "mine", "trip", "", spaceOf) {
		t.Error("mine scope should include caller's own descendant")
	}
	if supervisionstore.IncludeAgentByCustody(&f, "main", conv("writing"), agent("helper"), true, false, false, true, false, false, "mine", "trip", "", spaceOf) {
		t.Error("mine scope must exclude sibling conversation's descendant")
	}
	if !supervisionstore.IncludeAgentByCustody(&f, "main", conv("writing"), agent("helper"), true, false, false, true, false, false, "space", "trip", "", spaceOf) {
		t.Error("space scope should include agent whose custody chain belongs to callerSpace")
	}

	// Empty main fallback: direct dispatchers and space leads must still authorize and see cross-space descendants.
	if !supervisionstore.CustodyAuthorize(&f, "", conv("research"), agent("helper"), "", custody.ActionClose()).Allows() {
		t.Error("dispatcher should authorize closing own agent when main is unset")
	}
	if !supervisionstore.CustodyAuthorize(&f, "", conv("lead"), agent("helper"), "trip", custody.ActionClose()).Allows() {
		t.Error("space lead should authorize closing space member agent when main is unset")
	}
	if supervisionstore.CustodyAuthorize(&f, "", conv("stranger"), agent("helper"), "", custody.ActionClose()).Allows() {
		t.Error("unrelated caller must not be allowed to close agent when main is unset")
	}
	if !supervisionstore.IncludeAgentByCustody(&f, "", conv("lead"), agent("helper"), true, true, false, true, false, false, "space", "trip", "other-space", func(string) (string, bool) { return "", false }) {
		t.Error("space lead should include own cross-space agent when main is unset")
	}
}
