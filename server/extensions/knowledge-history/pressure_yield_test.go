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
	src := &fakeHistory{
		info: history.ArchiveSource{ID: testSource, History: true, HistoryFill: "local"},
		chats: []history.HistoryChat{
			{ID: "c1", Kind: "group", Estimate: 60},
		},
		convs: map[string][]history.SourceMessage{
			"c1": historyConv("c1", 60, recentStart(60, time.Hour), time.Hour),
		},
		pageCap: 10,
	}

	runWithPressure := func(snap pressureSnapshot) (time.Duration, sourceStatus) {
		s := *src
		s.calls, s.queries, s.pages = nil, nil, 0
		ht := newHistoryTest(t, &s)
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
			return pressureSnapshot{ForegroundActive: 2}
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
			return pressureSnapshot{DBPoolSaturatedDelta: 1}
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
