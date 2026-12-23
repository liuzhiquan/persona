package kbhistory

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/history"
)

func TestPressureControllerDebounceHysteresisAndRecovery(t *testing.T) {
	pol := defaultPressurePolicy()
	ctrl := newPressureController(pol)
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	// Single isolated gradual spike must not enter L1 or L2.
	if lvl, _, changed := ctrl.Observe(now, pressureSnapshot{IOFullAvg10: 8.0}); lvl != pressureL0 || changed {
		t.Fatalf("single IO spike escalated: level=%v changed=%v", lvl, changed)
	}
	// Back to normal clears streak.
	if lvl, _, changed := ctrl.Observe(now.Add(time.Second), pressureSnapshot{}); lvl != pressureL0 || changed {
		t.Fatalf("recovery after single spike: level=%v changed=%v", lvl, changed)
	}
	if lvl, _, changed := ctrl.Observe(now.Add(2*time.Second), pressureSnapshot{IOFullAvg10: 8.0}); lvl != pressureL0 || changed {
		t.Fatalf("non-consecutive spike escalated: level=%v changed=%v", lvl, changed)
	}

	// Second consecutive elevated sample enters L1.
	if lvl, metric, changed := ctrl.Observe(now.Add(3*time.Second), pressureSnapshot{IOFullAvg10: 8.0}); lvl != pressureL1 || metric != "io_psi" || !changed {
		t.Fatalf("two consecutive L1 samples: level=%v metric=%q changed=%v", lvl, metric, changed)
	}

	// Hysteresis band keeps L1 while hovering at 4.0 (below enter=5.0, above clear=3.0).
	if lvl, _, changed := ctrl.Observe(now.Add(20*time.Second), pressureSnapshot{IOFullAvg10: 4.0}); lvl != pressureL1 || changed {
		t.Fatalf("hysteresis band dropped L1 early: level=%v changed=%v", lvl, changed)
	}

	// Minimum dwell time holds L1 even when signal drops to zero.
	ctrl2 := newPressureController(pol)
	ctrl2.Observe(now, pressureSnapshot{LoadPerCPU: 1.0})
	ctrl2.Observe(now.Add(time.Second), pressureSnapshot{LoadPerCPU: 1.0})
	if ctrl2.level != pressureL1 {
		t.Fatalf("expected L1, got %v", ctrl2.level)
	}
	if lvl, _, _ := ctrl2.Observe(now.Add(5*time.Second), pressureSnapshot{}); lvl != pressureL1 {
		t.Fatalf("dropped L1 during minHold: level=%v", lvl)
	}
	// After minHold, two consecutive cool samples recover to L0.
	if lvl, _, changed := ctrl2.Observe(now.Add(12*time.Second), pressureSnapshot{}); lvl != pressureL1 || changed {
		t.Fatalf("first cool sample should not drop yet: level=%v changed=%v", lvl, changed)
	}
	if lvl, _, changed := ctrl2.Observe(now.Add(14*time.Second), pressureSnapshot{}); lvl != pressureL0 || !changed {
		t.Fatalf("second cool sample did not recover to L0: level=%v changed=%v", lvl, changed)
	}

	// Immediate hard foreground DB contention enters L2 on the first sample.
	if lvl, metric, changed := ctrl2.Observe(now.Add(15*time.Second), pressureSnapshot{DBForegroundWaiting: 2}); lvl != pressureL2 || metric != "db_fg_wait" || !changed {
		t.Fatalf("db_fg_wait did not immediately enter L2: level=%v metric=%q changed=%v", lvl, metric, changed)
	}
	// After minHoldL2 and two consecutive cool samples, L2 recovers cleanly to L0.
	if lvl, _, _ := ctrl2.Observe(now.Add(21*time.Second), pressureSnapshot{}); lvl != pressureL2 {
		t.Fatalf("first cool sample from L2 dropped too early: %v", lvl)
	}
	if lvl, _, changed := ctrl2.Observe(now.Add(23*time.Second), pressureSnapshot{}); lvl != pressureL0 || !changed {
		t.Fatalf("second cool sample from L2 did not recover: level=%v changed=%v", lvl, changed)
	}
}

func TestProbeSystemPressureParsersAndDegradation(t *testing.T) {
	dir := t.TempDir()
	ioPath := filepath.Join(dir, "io")
	cpuPath := filepath.Join(dir, "cpu")
	loadPath := filepath.Join(dir, "loadavg")

	if err := os.WriteFile(ioPath, []byte("some avg10=18.50 avg60=9.00 avg300=3.00 total=100\nfull avg10=6.25 avg60=2.00 avg300=1.00 total=50\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cpuPath, []byte("some avg10=24.00 avg60=12.00 avg300=4.00 total=200\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(loadPath, []byte("6.00 4.50 3.00 2/300 9999\n"), 0600); err != nil {
		t.Fatal(err)
	}

	snap := probeSystemPressureFiles(ioPath, cpuPath, loadPath, 4)
	if snap.IOSomeAvg10 != 18.5 || snap.IOFullAvg10 != 6.25 || snap.CPUSomeAvg10 != 24.0 || snap.LoadPerCPU != 1.5 {
		t.Fatalf("parsed snapshot = %+v", snap)
	}

	// Missing or malformed files degrade safely to zero (L0).
	missing := probeSystemPressureFiles(filepath.Join(dir, "missing-io"), filepath.Join(dir, "missing-cpu"), filepath.Join(dir, "missing-load"), 4)
	if missing != (pressureSnapshot{}) {
		t.Fatalf("missing procfs did not degrade to zero: %+v", missing)
	}
	if err := os.WriteFile(loadPath, []byte("not-a-number\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, ok := parseLoadAvg1([]byte("not-a-number\n")); ok || got != 0 {
		t.Fatalf("malformed loadavg = (%v, %v)", got, ok)
	}
}

func TestPressureSingleSlowRequestNeverTriggersInfrastructureYield(t *testing.T) {
	src := &fakeHistory{
		took: 3 * time.Second, // slow relative to standard 2s slow floor, but zero infrastructure pressure
		chats: []history.HistoryChat{
			{ID: "c1", Kind: "group", Estimate: 25},
		},
		convs: map[string][]history.SourceMessage{
			"c1": historyConv("c1", 25, recentStart(25, time.Hour), time.Hour),
		},
	}
	ht := newHistoryTest(t, src)
	ht.plan(true, map[string]string{"c1": "full"})
	ht.run()

	if ht.d.pressureCtrl().level != pressureL0 {
		t.Fatalf("slow request alone changed pressure level to %v", ht.d.pressureCtrl().level)
	}
	st := ht.d.status(testSource)
	if st.PressureLevel != "" || st.PressureReason != "" {
		t.Fatalf("slow request recorded infrastructure pressure: %+v", st)
	}
	if _, stopped := readStop(ht.e); stopped {
		t.Fatal("single slow calls wrote STOP")
	}
}

func TestPressureL1StretchesIntervalAndRecovers(t *testing.T) {
	runWithPressure := func(snap pressureSnapshot) (time.Duration, sourceStatus) {
		s := &fakeHistory{
			info: history.ArchiveSource{ID: testSource, History: true, HistoryFill: "local"},
			chats: []history.HistoryChat{
				{ID: "c1", Kind: "group", Estimate: 140},
			},
			convs: map[string][]history.SourceMessage{
				"c1": historyConv("c1", 140, recentStart(140, time.Hour), time.Hour),
			},
			pageCap: 10,
		}
		ht := newHistoryTest(t, s)
		ht.cfg.Sources[0].Profile = historyProfileLocal
		ht.pressureFn = func(context.Context) pressureSnapshot { return snap }
		ht.plan(true, map[string]string{"c1": "full"})
		start := ht.clock.Now()
		ht.run()
		return ht.clock.Now().Sub(start), ht.d.status(testSource)
	}

	baseDur, baseSt := runWithPressure(pressureSnapshot{})
	l1Dur, l1St := runWithPressure(pressureSnapshot{DBForegroundUtilization: 70})

	if l1Dur <= baseDur+time.Second {
		t.Fatalf("L1 pressure did not stretch pacing: base=%v l1=%v", baseDur, l1Dur)
	}
	if baseSt.PressureLevel != "" {
		t.Fatalf("L0 should omit pressure_level, got %q", baseSt.PressureLevel)
	}
	if l1St.PressureLevel != "L1" || l1St.PressureReason != "db_fg_util" {
		t.Fatalf("L1 status = (%q, %q), want (L1, db_fg_util)", l1St.PressureLevel, l1St.PressureReason)
	}
	if l1St.State != "done" {
		t.Fatalf("L1 did not complete import: state=%q", l1St.State)
	}
}

func TestPressureL2YieldsInBoundedStepsNeverStopsAndAutoResumes(t *testing.T) {
	src := &fakeHistory{
		chats: []history.HistoryChat{
			{ID: "c1", Kind: "dm", Estimate: 30},
		},
		convs: map[string][]history.SourceMessage{
			"c1": historyConv("c1", 30, recentStart(30, time.Hour), time.Hour),
		},
	}
	ht := newHistoryTest(t, src)
	ht.plan(true, nil)

	// Simulate prolonged L2 pressure exceeding historyPauseMost (2h) to prove
	// infrastructure yielding NEVER triggers STOP or pause_too_long, then cools
	// down and completes automatically.
	var probes atomic.Int64
	start := ht.clock.Now()
	highUntil := start.Add(historyPauseMost + 10*time.Minute)
	ht.pressureFn = func(context.Context) pressureSnapshot {
		probes.Add(1)
		if ht.clock.Now().Before(highUntil) {
			return pressureSnapshot{DBForegroundWaiting: 3}
		}
		return pressureSnapshot{}
	}

	var maxYieldStep time.Duration
	ht.d.sleep = func(ctx context.Context, d time.Duration) error {
		if ht.d.pressureCtrl().level == pressureL2 && d > maxYieldStep {
			maxYieldStep = d
		}
		return ht.clock.Sleep(ctx, d)
	}

	ht.run()

	if _, stopped := readStop(ht.e); stopped {
		t.Fatal("prolonged L2 pressure wrote STOP; pressure must yield only and never stop")
	}
	if len(ht.notices) != 0 {
		t.Fatalf("prolonged L2 pressure sent stop notices: %v", ht.notices)
	}
	if got := ht.state("c1").State; got != history.HistoryDone {
		t.Fatalf("chat did not resume and finish after L2 recovery: state=%q", got)
	}
	if maxYieldStep == 0 || maxYieldStep > defaultPressurePolicy().l2Step {
		t.Fatalf("L2 yield step = %v, want (0, %v]", maxYieldStep, defaultPressurePolicy().l2Step)
	}
	if probes.Load() < 10 {
		t.Fatalf("expected repeated bounded L2 probes, got %d", probes.Load())
	}
	st := ht.d.status(testSource)
	if st.State != "done" || st.PressureLevel != "" {
		t.Fatalf("after recovery status = (state=%q pressure=%q), want (done, empty)", st.State, st.PressureLevel)
	}
}

func TestPressureL2YieldCancelsPromptlyOnContextCancelAndStop(t *testing.T) {
	t.Run("context cancel", func(t *testing.T) {
		src := &fakeHistory{
			chats: []history.HistoryChat{{ID: "c1", Kind: "dm", Estimate: 20}},
			convs: map[string][]history.SourceMessage{"c1": historyConv("c1", 20, recentStart(20, time.Hour), time.Hour)},
		}
		ht := newHistoryTest(t, src)
		ht.plan(true, nil)
		ctx, cancel := context.WithCancel(context.Background())
		var steps atomic.Int32
		ht.pressureFn = func(context.Context) pressureSnapshot {
			return pressureSnapshot{DBForegroundWaiting: 2}
		}
		ht.d.sleep = func(ctx context.Context, d time.Duration) error {
			if steps.Add(1) == 2 {
				cancel()
			}
			return ht.clock.Sleep(ctx, d)
		}
		err := ht.d.runOnce(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if src.count("page") != 0 {
			t.Fatalf("expected 0 pages while yielding under L2, got %d", src.count("page"))
		}
	})

	t.Run("STOP file honored during L2 yield", func(t *testing.T) {
		src := &fakeHistory{
			chats: []history.HistoryChat{{ID: "c1", Kind: "dm", Estimate: 20}},
			convs: map[string][]history.SourceMessage{"c1": historyConv("c1", 20, recentStart(20, time.Hour), time.Hour)},
		}
		ht := newHistoryTest(t, src)
		ht.plan(true, nil)
		var steps atomic.Int32
		ht.pressureFn = func(context.Context) pressureSnapshot {
			return pressureSnapshot{DBForegroundWaiting: 1}
		}
		ht.d.sleep = func(ctx context.Context, d time.Duration) error {
			if steps.Add(1) == 2 {
				_ = writeStop(ht.e, stopRecord{At: ht.clock.Now(), historyReason: NewReason("asked"), By: "tool"})
			}
			return ht.clock.Sleep(ctx, d)
		}
		ht.run()
		if src.count("page") != 0 {
			t.Fatalf("STOP file did not halt L2 yield before reading pages: %d", src.count("page"))
		}
	})
}

func TestPressureYieldPreservesRateLimitAndResumeReset(t *testing.T) {
	src := &fakeHistory{
		chats: []history.HistoryChat{{ID: "c1", Kind: "dm", Estimate: 30}},
		convs: map[string][]history.SourceMessage{"c1": historyConv("c1", 30, recentStart(30, time.Hour), time.Hour)},
	}
	ht := newHistoryTest(t, src)
	ht.plan(true, nil)
	ht.d.source = testSource

	// A 429 retry_after pause is preserved even when pressure is L0 or L1.
	var calls int
	src.hook = func(n int, _ history.HistoryQuery) (history.HistoryPage, error, bool) {
		calls++
		if calls == 1 {
			return history.HistoryPage{Pace: &history.Pace{RetryAfterMS: 120_000}}, nil, true
		}
		return history.HistoryPage{}, nil, false
	}
	ht.pressureFn = func(context.Context) pressureSnapshot {
		return pressureSnapshot{IOFullAvg10: 6.0} // L1 mild pressure
	}
	start := ht.clock.Now()
	ht.run()
	if ht.clock.Now().Sub(start) < 2*time.Minute {
		t.Fatalf("429 retry_after pause was shortened: elapsed=%v", ht.clock.Now().Sub(start))
	}
	if got := ht.state("c1").State; got != history.HistoryDone {
		t.Fatalf("chat state = %q, want done", got)
	}
}

func TestPressureAndCursorBatchStatusJSONBackwardCompatibility(t *testing.T) {
	// N-1 reader ignores optional pressure_level, pressure_reason, cursor_batch_anchor, backoff_reset_id.
	st := sourceStatus{
		State:               "running",
		BackoffResetVersion: 2,
		BackoffResetID:      "tok-123",
		CursorBatchAnchor:   "aabbccddeeff",
		PressureLevel:       "L1",
		PressureReason:      "io_psi",
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var legacy struct {
		State string `json:"state,omitempty"`
	}
	if err := json.Unmarshal(raw, &legacy); err != nil || legacy.State != "running" {
		t.Fatalf("N-1 decode failed: %+v err=%v", legacy, err)
	}

	// Zero optional fields are omitted cleanly.
	minimal, err := json.Marshal(sourceStatus{State: "idle"})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"pressure_level", "pressure_reason", "cursor_batch_anchor", "backoff_reset_id"} {
		if strings.Contains(string(minimal), field) {
			t.Fatalf("zero %s was serialized: %s", field, minimal)
		}
	}
}

func TestStandaloneDriverWithoutPressureProviderDegradesSafely(t *testing.T) {
	type minimalHost struct {
		Host
	}
	// Embedding testHost inside a struct that does NOT expose PressureProvider via
	// an explicit wrapper tests the fallback wiring in NewDriver.newRun.
	d := NewDriver(minimalHost{}, "standalone")
	r := d.newRun(t.TempDir())
	if r.pressureProbe == nil {
		t.Fatal("standalone driver should install local OS fallback probe")
	}
	if r.cursorBatchLimit != defaultCursorBatchLimit {
		t.Fatalf("default cursorBatchLimit = %d, want %d", r.cursorBatchLimit, defaultCursorBatchLimit)
	}
}

func TestPressureL2YieldClearsLastOKSoNotReadyPausesInsteadOfStop(t *testing.T) {
	notReady := &testWireError{Code: "NOT_READY"}
	src := &fakeHistory{
		chats:   []history.HistoryChat{{ID: "c1", Kind: "dm", Estimate: 40}},
		convs:   map[string][]history.SourceMessage{"c1": historyConv("c1", 40, recentStart(40, time.Hour), time.Hour)},
		pageCap: 10,
	}
	ht := newHistoryTest(t, src)
	ht.plan(true, nil)

	// Page 1 succeeds (setting d.lastOK = true), then an L2 yield runs before page 2,
	// and page 2 returns NOT_READY. Because the L2 yield cleared d.lastOK, NOT_READY
	// must pause and resume rather than writing STOP(not_ready_after_call).
	var yieldUntil time.Time
	var injectedNotReady bool
	src.hook = func(k int, _ history.HistoryQuery) (history.HistoryPage, error, bool) {
		switch k {
		case 1:
			yieldUntil = ht.clock.Now().Add(15 * time.Second)
			return history.HistoryPage{}, nil, false
		case 2:
			if !injectedNotReady {
				injectedNotReady = true
				return history.HistoryPage{}, notReady, true
			}
		}
		return history.HistoryPage{}, nil, false
	}
	var yielded bool
	ht.pressureFn = func(context.Context) pressureSnapshot {
		if !yieldUntil.IsZero() && ht.clock.Now().Before(yieldUntil) {
			yielded = true
			return pressureSnapshot{DBForegroundWaiting: 2}
		}
		return pressureSnapshot{}
	}

	ht.run()

	if !yielded || !injectedNotReady {
		t.Fatalf("test did not exercise both L2 yield (%v) and NOT_READY (%v)", yielded, injectedNotReady)
	}
	if stop, stopped := readStop(ht.e); stopped {
		t.Fatalf("NOT_READY after L2 yield wrote STOP: %+v", stop)
	}
	if st := ht.d.status(testSource); st.LastPause == nil || st.LastPause.Args["code"] != "not_ready" {
		t.Fatalf("expected transient not_ready pause after L2 yield, got %+v", st.LastPause)
	}
	if got := ht.state("c1").State; got != history.HistoryDone {
		t.Fatalf("chat state = %q, want done", got)
	}
}

func TestPressureL2YieldExcludedFromPauseTooLongBudget(t *testing.T) {
	busy := &testWireError{Code: "BUSY"}
	src := &fakeHistory{
		chats:   []history.HistoryChat{{ID: "c1", Kind: "dm", Estimate: 30}},
		convs:   map[string][]history.SourceMessage{"c1": historyConv("c1", 30, recentStart(30, time.Hour), time.Hour)},
		pageCap: 10,
	}
	ht := newHistoryTest(t, src)
	ht.plan(true, nil)

	// Sequence: transient pause #1 (sets d.pausedSince) -> L2 yield lasting > 2h
	// (historyPauseMost + 15m) -> transient pause #2 -> success.
	// L2 yield time must NOT count toward the 2h pause_too_long budget.
	var yieldUntil time.Time
	var busyCount int
	var yielded bool
	src.hook = func(_ int, _ history.HistoryQuery) (history.HistoryPage, error, bool) {
		if busyCount == 0 {
			busyCount++
			// Schedule L2 pressure right after transient pause #1 finishes (30s).
			yieldUntil = ht.clock.Now().Add(time.Minute + historyPauseMost + 15*time.Minute)
			return history.HistoryPage{}, busy, true
		}
		if busyCount == 1 {
			busyCount++
			return history.HistoryPage{}, busy, true
		}
		return history.HistoryPage{}, nil, false
	}
	ht.pressureFn = func(context.Context) pressureSnapshot {
		if busyCount == 1 && !yieldUntil.IsZero() && ht.clock.Now().Before(yieldUntil) {
			yielded = true
			return pressureSnapshot{DBForegroundWaiting: 2}
		}
		return pressureSnapshot{}
	}

	ht.run()

	if !yielded || busyCount != 2 {
		t.Fatalf("test did not exercise transient-pause -> >2h L2 yield (%v) -> transient-pause (%d)", yielded, busyCount)
	}
	if stop, stopped := readStop(ht.e); stopped {
		t.Fatalf("L2 yield time tripped pause_too_long STOP: %+v", stop)
	}
	if got := ht.state("c1").State; got != history.HistoryDone {
		t.Fatalf("chat state = %q, want done", got)
	}
}

func TestPressureOverlappingRequestsBackToBackAndNonForegroundIsolation(t *testing.T) {
	t.Run("overlapping foreground requests cap at debounced L1 and never enter L2", func(t *testing.T) {
		ctrl := newPressureController(defaultPressurePolicy())
		now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

		// First sample with 5 overlapping foreground requests: still L0 (debounced).
		if lvl, _, changed := ctrl.Observe(now, pressureSnapshot{ForegroundActive: 5}); lvl != pressureL0 || changed {
			t.Fatalf("first fg_active sample escalated: level=%v changed=%v", lvl, changed)
		}
		// Spaced consecutive samples reach L1, never L2.
		for i := 1; i <= 10; i++ {
			lvl, metric, _ := ctrl.Observe(now.Add(time.Duration(i)*2*time.Second), pressureSnapshot{ForegroundActive: 8})
			if lvl != pressureL1 || metric != "fg_active" {
				t.Fatalf("step %d with overlapping fg_active: level=%v metric=%q, want L1/fg_active", i, lvl, metric)
			}
		}
	})

	t.Run("back-to-back samples within minSampleGap never bypass debounce", func(t *testing.T) {
		ctrl := newPressureController(defaultPressurePolicy())
		now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

		// Rapid back-to-back samples (0ms, 10ms, 200ms, 900ms) represent the same sampling window
		// (e.g., source.go loop probe immediately followed by call.go paced probe) and must NOT escalate.
		for _, delta := range []time.Duration{0, 10 * time.Millisecond, 200 * time.Millisecond, 900 * time.Millisecond} {
			if lvl, _, changed := ctrl.Observe(now.Add(delta), pressureSnapshot{IOFullAvg10: 25.0}); lvl != pressureL0 || changed {
				t.Fatalf("back-to-back sample at +%v bypassed debounce: level=%v changed=%v", delta, lvl, changed)
			}
		}
		// Once >= minSampleGap (1s) elapses, the next sustained sample escalates cleanly.
		if lvl, metric, changed := ctrl.Observe(now.Add(time.Second), pressureSnapshot{IOFullAvg10: 25.0}); lvl != pressureL2 || metric != "io_psi" || !changed {
			t.Fatalf("spaced sample after minSampleGap: level=%v metric=%q changed=%v, want L2/io_psi/true", lvl, metric, changed)
		}
	})

	t.Run("non-foreground pool saturation and routine 55P03 lock refusals never enter L2", func(t *testing.T) {
		ctrl := newPressureController(defaultPressurePolicy())
		now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

		// Process-wide saturation or routine 55P03 lock refusals with low foreground DB utilization
		// must stay L0 and never stall into L2.
		for i := range 6 {
			snap := pressureSnapshot{
				DBForegroundWaiting:     0,
				DBForegroundUtilization: 25,
				DBPoolSaturatedDelta:    4,
				DBLockContentionDelta:   10,
			}
			if lvl, _, _ := ctrl.Observe(now.Add(time.Duration(i)*2*time.Second), snap); lvl != pressureL0 {
				t.Fatalf("step %d non-foreground saturation/55P03 escalated to %v, want L0", i, lvl)
			}
		}

		// Even with moderate foreground DB utilization (65%), routine 55P03 caps at L1 and never enters L2.
		for i := range 6 {
			snap := pressureSnapshot{
				DBForegroundWaiting:     0,
				DBForegroundUtilization: 65,
				DBLockContentionDelta:   10,
			}
			if lvl, _, _ := ctrl.Observe(now.Add(time.Duration(20+i*2)*time.Second), snap); lvl > pressureL1 {
				t.Fatalf("step %d routine 55P03 at moderate fg util escalated to L2", i)
			}
		}
	})
}
