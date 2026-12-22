package knowledge

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/kb"
)

func TestKBPressureHysteresisAndRecovery(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	g := &kbPressureGate{}

	p := g.observe(t0, kbResourceSample{ioFull10: 25})
	if !p.pressured || !p.restricted || !p.yieldIndex {
		t.Fatalf("high IO policy = %+v, want restricted and yielding", p)
	}
	if p.heavyLimit != kbHeavyLaneBusy || p.indexEvery != kbIndexEveryBusy {
		t.Fatalf("high IO limits = heavy %d index %s", p.heavyLimit, p.indexEvery)
	}

	// The hold expires, but normal concurrency does not return until the quiet window is complete.
	p = g.observe(t0.Add(kbPressureHold+time.Second), kbResourceSample{})
	if p.pressured || p.interactive || !p.restricted || p.yieldIndex {
		t.Fatalf("just after pressure = %+v, want restricted recovery without an active yield", p)
	}
	if p.heavyLimit != kbHeavyLaneBusy {
		t.Fatalf("heavy limit just after pressure = %d, want %d", p.heavyLimit, kbHeavyLaneBusy)
	}
	p = g.evaluateLocked(t0.Add(kbPressureHold+kbPressureRecoverAfter), time.Time{})
	if !p.restricted {
		t.Fatalf("restricted before the full quiet window ended: %+v", p)
	}
	p = g.evaluateLocked(t0.Add(kbPressureHold+kbPressureRecoverAfter+time.Second), time.Time{})
	if p.restricted || p.heavyLimit != kbHeavyLaneNormal || p.indexEvery != kbIndexEvery {
		t.Fatalf("recovered policy = %+v", p)
	}
}

func TestKBPressureForegroundInteraction(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	g := &kbPressureGate{}
	g.noteInteraction(t0)
	p := g.policy(t0, time.Time{})
	if !p.interactive || !p.restricted || p.heavyLimit != 1 || !p.yieldIndex {
		t.Fatalf("interactive policy = %+v", p)
	}
	// A recent engine search is the same signal even when the RPC did not pass through noteInteraction.
	g2 := &kbPressureGate{}
	p = g2.policy(t0, t0.Add(-time.Minute))
	if !p.interactive || p.heavyLimit != 1 {
		t.Fatalf("recent search policy = %+v", p)
	}
	p = g2.policy(t0.Add(31*time.Second), t0.Add(-time.Minute))
	if p.interactive || p.yieldIndex {
		t.Fatalf("search stayed foreground longer than its quiet window: %+v", p)
	}
}

func TestKBPressureForegroundPoolWaitAndLoad(t *testing.T) {
	for _, tt := range []struct {
		name string
		s    kbResourceSample
		high bool
	}{
		{name: "fg waiter", s: kbResourceSample{fgWaiting: 1, fgMax: 8}, high: true},
		{name: "fg full without waiter", s: kbResourceSample{fgAcquired: 8, fgMax: 8}, high: true},
		{name: "IO some", s: kbResourceSample{ioSome10: kbIOSome10High}, high: true},
		{name: "load", s: kbResourceSample{load1: 9, cores: 4}, high: true},
		{name: "idle", s: kbResourceSample{fgAcquired: 2, fgMax: 8, load1: 1, cores: 4}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.s.high(); got != tt.high {
				t.Fatalf("high() = %v, want %v", got, tt.high)
			}
		})
	}
}

func TestReadKBPSI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "io.pressure")
	raw := "some avg10=12.50 avg60=4.00 avg300=1.00 total=1\nfull avg10=3.25 avg60=1.00 avg300=0.20 total=1\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	some, full := readKBPSI(path)
	if some != 12.5 || full != 3.25 {
		t.Fatalf("readKBPSI = %v, %v", some, full)
	}
	if some, full := readKBPSI(filepath.Join(t.TempDir(), "missing")); some != 0 || full != 0 {
		t.Fatalf("missing PSI = %v, %v", some, full)
	}
}

func TestKBLaneSetMarksTheFiveHeavyLanes(t *testing.T) {
	c := &Component{}
	lanes := c.LaneSet(&Rounds{})
	want := map[string]bool{"archive": true, "topics": true, "organize": true, "titles": true, "minutes": true, "recap": true, "index": false}
	for _, l := range lanes.lanes {
		if expected, ok := want[l.name]; ok && l.heavy != expected {
			t.Errorf("%s heavy = %v, want %v", l.name, l.heavy, expected)
		}
	}
}

func TestKBLaneGlobalCapDoesNotDropDueWork(t *testing.T) {
	const n = 5
	var runs [n]atomic.Int32
	lanes := make([]*Lane, n)
	for i := range n {
		i := i
		lanes[i] = &Lane{name: string(rune('a' + i)), heavy: true, run: func(context.Context, *kb.Engine) {
			runs[i].Add(1)
		}}
	}
	k := newKBLanes(lanes...)
	run := func(l *Lane) { l.run(context.Background(), nil) }
	admit := func(_ *Lane, running int) bool { return running < 2 }
	ready := func() bool { return true }

	// The first round starts exactly two of five; the other three stay due.
	k.startDueAdmitted(ready, admit, run)
	if running := countRunning(k); running != 2 {
		t.Fatalf("first round running = %d, want 2", running)
	}
	waitEnded(t, k)
	waitEnded(t, k)

	for round := 0; round < n; round++ {
		k.startDueAdmitted(ready, admit, run)
		for countRunning(k) > 0 {
			waitEnded(t, k)
		}
	}
	for i := range n {
		if got := runs[i].Load(); got != 1 {
			t.Errorf("lane %d ran %d time(s), want 1", i, got)
		}
		if lanes[i].due || lanes[i].running {
			t.Errorf("lane %d left due=%v running=%v", i, lanes[i].due, lanes[i].running)
		}
	}
}

func countRunning(k *kbLanes) int {
	n := 0
	for _, l := range k.lanes {
		if l.running {
			n++
		}
	}
	return n
}

func TestKBIndexLaneDefersWithoutFailureBackoff(t *testing.T) {
	s := newKBService(t, newFakeHub())
	e := kbEng(t, s)
	// Past the failure retry wait, so the run reaches the foreground-yield gate rather than returning at r.wait.
	r := &kbIndexRuns{failed: 3, wait: kbIndexRetry, last: time.Now().Add(-kbIndexRetry - time.Minute)}
	last := r.last
	e.Store.SearchIndexPurge() // wanted: without the gate this would start at once
	s.kbPressure.noteInteraction(time.Now())
	if s.kbIndexLane(context.Background(), e, r) {
		t.Fatal("a wanted index run started during recent foreground activity")
	}
	if r.failed != 3 || r.wait != kbIndexRetry || !r.last.Equal(last) {
		t.Fatalf("deferred run changed failure bookkeeping: %+v", r)
	}
}

func TestRegisteredKBReadMarksForegroundActivity(t *testing.T) {
	f := newFakeHub()
	c, reg := kernelComponent(t, f)
	_, ok, err := reg.Answer(context.Background(), assistantwire.MethodKBList, json.RawMessage(`{"kind":"people"}`))
	if !ok {
		t.Fatal("the registered kb.list handler did not answer")
	}
	if err != nil {
		t.Fatalf("kb.list: %v", err)
	}
	c.kbPressure.mu.Lock()
	at := c.kbPressure.lastForeground
	c.kbPressure.mu.Unlock()
	if at.IsZero() {
		t.Fatal("the production kb.list handler did not record foreground activity")
	}
}

func TestKBOpenLockWaitHonorsCancellation(t *testing.T) {
	var mu sync.Mutex
	mu.Lock()
	defer mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	if lockKBOpen(ctx, &mu) {
		t.Fatal("acquired a locked open mutex")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("canceled open wait took %s", took)
	}
}

func TestKBOpenPublishesEngineBeforeStartupPasses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "docs", "a.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("needle in a document\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newFakeHub()
	c := kbServiceOn(t, f, nil, dir, nil)
	e := kbEng(t, c)
	if c.kb.passed {
		t.Fatal("one-time startup maintenance ran while opening the engine")
	}
	// Get has published the engine without running the maintenance. Finish the passes with an idle synthetic host
	// sample, then prove the same engine still serves the archive.
	c.kbPressure.sample = func() kbResourceSample { return kbResourceSample{} }
	c.kbStartupPasses(context.Background(), e)
	if !c.kb.passed {
		t.Fatal("startup passes did not mark themselves done")
	}
	hits := e.Search("needle", false, 10)
	if len(hits) != 1 {
		t.Fatalf("search after startup passes returned %+v", hits)
	}
}
