package memorydream

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

type backgroundSwitchHost struct {
	*fakeHost
	dreaming atomic.Bool
	reads    chan struct{}
	hellos   chan struct{}
}

func (h *backgroundSwitchHost) Binding(ctx context.Context) Binding {
	b := h.fakeHost.Binding(ctx)
	b.dreaming = h.dreaming.Load()
	h.reads <- struct{}{}
	return b
}

// Hello reports each loop evaluation before the standby decision, so a test can wait until the loop is parked on
// standby before releasing it.
func (h *backgroundSwitchHost) Hello(ctx context.Context) assistantwire.Hello {
	hello := h.fakeHost.Hello(ctx)
	select {
	case h.hellos <- struct{}{}:
	default:
	}
	return hello
}

type backgroundTestLoop struct {
	host         *backgroundSwitchHost
	base         *platformtest.FakeBase
	comp         *Component
	done         chan struct{}
	cancel       context.CancelFunc
	timerCreated chan struct{}
	recovered    chan struct{}
	timers       atomic.Int32
	recover      atomic.Int32
	ticks        atomic.Int32
}

func newBackgroundTestLoop(t *testing.T) *backgroundTestLoop {
	t.Helper()
	l := newBackgroundTestHarness(t)
	l.start(t)
	return l
}

func newBackgroundTestHarness(t *testing.T) *backgroundTestLoop {
	t.Helper()
	base := platformtest.NewBase(t)
	h := &backgroundSwitchHost{fakeHost: &fakeHost{FakeBase: base}, reads: make(chan struct{}, 16), hellos: make(chan struct{}, 16)}
	c := New(h)
	b := c.Background()
	b.interval = time.Hour
	loop := &backgroundTestLoop{
		host:         h,
		base:         base,
		comp:         c,
		done:         make(chan struct{}),
		timerCreated: make(chan struct{}, 4),
		recovered:    make(chan struct{}, 4),
	}
	b.newTimer = func(d time.Duration) *time.Timer {
		loop.timers.Add(1)
		select {
		case loop.timerCreated <- struct{}{}:
		default:
		}
		return time.NewTimer(d)
	}
	b.recover = func(context.Context) {
		loop.recover.Add(1)
		loop.recovered <- struct{}{}
	}
	b.tick = func(context.Context) { loop.ticks.Add(1) }
	return loop
}

// useRealRecovery keeps the journal/proposal recovery instead of the counting stub and reports when it finished.
func (l *backgroundTestLoop) useRealRecovery() {
	l.comp.Background().recover = func(ctx context.Context) {
		l.comp.recoverMemoryDreamRuns(ctx)
		l.recover.Add(1)
		l.recovered <- struct{}{}
	}
}

func (l *backgroundTestLoop) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	l.cancel = cancel
	go func() {
		defer close(l.done)
		l.comp.Background().Loop(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-l.done
	})
}

func waitBackgroundSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func (l *backgroundTestLoop) waitRead(t *testing.T) {
	t.Helper()
	waitBackgroundSignal(t, l.host.reads, "a background binding read")
}

// waitRead waits for one Binding read. Standby evaluations return before Binding, so a test that starts on standby
// observes its first pass through the recovery signal after the release wake.

func (l *backgroundTestLoop) stop(t *testing.T) {
	t.Helper()
	l.cancel()
	waitBackgroundSignal(t, l.done, "background loop exit")
}

func (l *backgroundTestLoop) setStandby(standby bool) {
	hello := l.base.Hello(context.Background())
	hello.Assistant.Standby = standby
	l.base.SetHello(hello)
}

func TestBackgroundOffHasNoTimerTickRecoveryOrWrite(t *testing.T) {
	l := newBackgroundTestHarness(t)
	l.useRealRecovery()
	before := l.base.MemStore().Puts()
	l.start(t)
	l.waitRead(t)
	waitBackgroundSignal(t, l.recovered, "startup settlement scan")
	l.comp.Background().Wake()
	l.waitRead(t)
	l.stop(t)
	if got := l.timers.Load(); got != 0 {
		t.Fatalf("off loop created %d timers, want 0", got)
	}
	if got := l.recover.Load(); got != 1 {
		// One scan settles runs left by a restart; with an empty journal it only reads, and a repeated wake does not
		// scan again. "No recovery" here means no model generation, not skipping durable crash settlement.
		t.Fatalf("off loop ran %d recovery scans across a repeated wake, want 1", got)
	}
	if got := l.ticks.Load(); got != 0 {
		t.Fatalf("off loop ticked %d times, want 0", got)
	}
	if got := l.base.MemStore().Puts(); got != before {
		t.Fatalf("recovery with no interrupted work made %d store writes, want 0", got-before)
	}
}

// seedInterruptedApproval is a proposal whose apply was claimed and whose journal run was prepared before the
// manager restarted. The new Component has no in-flight operation, exactly the crash boundary recovery owns.
func seedInterruptedApproval(t *testing.T, l *backgroundTestLoop, now time.Time) assistantwire.MemoryDreamProposalID {
	t.Helper()
	ctx := t.Context()
	st := l.base.MemStore()
	ps := ProposalsAt(st)
	rec := assistantwire.MemoryDreamProposalRecord{MemoryDreamProposal: assistantwire.MemoryDreamProposal{
		ID: "prop-interrupted", Scope: assistantwire.MemoryDreamProposalScopeGlobalBoundary,
		Status: assistantwire.MemoryDreamProposalStatusPending, After: "answer briefly",
		Pairs:   []assistantwire.MemoryDreamFewShotPair{{Before: "old", After: "new"}},
		Summary: "interrupted approval", CreatedAt: now.Format(time.RFC3339),
	}}
	if _, changed, err := ps.UpsertPending(ctx, rec); err != nil || !changed {
		t.Fatalf("UpsertPending = (%v, %v)", changed, err)
	}
	runID := NewOperationID(now.Add(-time.Hour), "crash-run")
	if _, err := ps.ClaimApplying(ctx, rec.ID, runID); err != nil {
		t.Fatalf("ClaimApplying: %v", err)
	}
	run, err := At(st).BeginWithID(ctx, assistantwire.MemoryDreamKindPreferences, runID, now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("BeginWithID: %v", err)
	}
	if err := At(st).Prepare(ctx, run, Change{
		ProposalID: rec.ID, Before: "old rule", After: "new rule", Summary: "interrupted",
		Cwd: "/home/me", Progress: &Progress{Machine: "server", Session: "main"},
	}); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	return rec.ID
}

func TestBackgroundOffSettlesInterruptedApprovalWithoutGenerating(t *testing.T) {
	for _, releaseFromStandby := range []bool{false, true} {
		name := "startup"
		if releaseFromStandby {
			name = "standby release"
		}
		t.Run(name, func(t *testing.T) {
			l := newBackgroundTestHarness(t)
			l.useRealRecovery()
			if releaseFromStandby {
				l.setStandby(true)
			}
			now := time.Now().UTC()
			proposalID := seedInterruptedApproval(t, l, now)
			if _, err := RejectProposal(t.Context(), l.base.MemStore(), memoryDreamStyleKey, proposalID, now); !errors.Is(err, ErrProposalConflict) {
				t.Fatalf("reject while the stale claim is held = %v, want ErrProposalConflict", err)
			}
			l.base.HandleCalls(func(_ context.Context, _, method string, _ any) (any, error) {
				if method != assistantwire.DeviceAssistantMemory {
					t.Errorf("unexpected device method %s", method)
				}
				return WriteResult{State: Missing}, nil // the node never accepted the delayed apply
			})
			l.start(t)
			if releaseFromStandby {
				waitBackgroundSignal(t, l.host.hellos, "startup standby evaluation")
				l.setStandby(false)
				l.comp.Background().Wake()
			}
			l.waitRead(t)
			waitBackgroundSignal(t, l.recovered, "interrupted run recovery")
			l.stop(t)

			active, err := At(l.base.MemStore()).Active(t.Context())
			if err != nil || active != nil {
				t.Fatalf("recovery left active run %+v, err=%v", active, err)
			}
			rec, ok, err := ProposalsAt(l.base.MemStore()).Get(t.Context(), proposalID)
			if err != nil || !ok || rec.ApplyingRunID != "" {
				t.Fatalf("recovered proposal = (%+v, ok=%v, err=%v), want no applying claim", rec, ok, err)
			}
			if _, err := l.comp.rejectMemoryDreamProposal(t.Context(), proposalID); err != nil {
				t.Fatalf("reject through the review route after recovery: %v", err)
			}
			if got := l.timers.Load(); got != 0 {
				t.Fatalf("off recovery created %d timers, want 0", got)
			}
			if got := l.ticks.Load(); got != 0 {
				t.Fatalf("off recovery ran %d model ticks, want 0", got)
			}
			pending, err := ProposalsAt(l.base.MemStore()).ListPending(t.Context())
			if err != nil || len(pending) != 0 {
				t.Fatalf("proposals after rejection = %+v, err=%v", pending, err)
			}
		})
	}
}

func TestBackgroundOffFinishesPendingUndo(t *testing.T) {
	l := newBackgroundTestHarness(t)
	l.useRealRecovery()
	ctx := t.Context()
	entry := Entry{
		MemoryDreamRunIntent: Run{
			ID: "run-pending-undo", Kind: assistantwire.MemoryDreamKindPreferences,
			Change: &Change{
				Before: "old rule", After: "new rule", Cwd: "/home/example",
				Progress: &Progress{Machine: "server", Session: "main"},
			},
		},
		State: assistantwire.MemoryDreamStateChanged,
		Undo:  assistantwire.MemoryDreamUndoPending,
	}
	if err := l.base.MemStore().PutSetting(ctx, settingKey, book{History: []Entry{entry}}); err != nil {
		t.Fatal(err)
	}
	l.base.HandleCalls(func(_ context.Context, _, _ string, _ any) (any, error) {
		return WriteResult{State: Undone}, nil
	})
	l.start(t)
	l.waitRead(t)
	waitBackgroundSignal(t, l.recovered, "pending undo recovery")
	l.stop(t)
	pending, err := At(l.base.MemStore()).PendingUndos(ctx)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending undos after recovery = %d, err=%v", len(pending), err)
	}
	if got := l.timers.Load(); got != 0 {
		t.Fatalf("off undo recovery created %d timers, want 0", got)
	}
	if got := l.ticks.Load(); got != 0 {
		t.Fatalf("off undo recovery ran %d model ticks, want 0", got)
	}
}

func TestBackgroundWakeAfterStandbyReleaseRecoversAndSchedules(t *testing.T) {
	for _, dreaming := range []bool{false, true} {
		t.Run(map[bool]string{false: "off", true: "dreaming on"}[dreaming], func(t *testing.T) {
			l := newBackgroundTestHarness(t)
			l.useRealRecovery()
			l.setStandby(true)
			l.host.dreaming.Store(dreaming)
			before := l.base.MemStore().Puts()
			l.start(t)
			waitBackgroundSignal(t, l.host.hellos, "startup standby evaluation")
			// No settings write and no settingsChanged: the hello merge that clears standby is the wake source.
			l.setStandby(false)
			l.comp.Background().Wake()
			l.waitRead(t)
			waitBackgroundSignal(t, l.recovered, "standby release recovery")
			if dreaming {
				waitBackgroundSignal(t, l.timerCreated, "enabled timer after standby release")
			}
			l.stop(t)
			if got := l.recover.Load(); got != 1 {
				t.Fatalf("standby release ran recovery %d times, want 1", got)
			}
			wantTimers := int32(0)
			if dreaming {
				wantTimers = 1
			}
			if got := l.timers.Load(); got != wantTimers {
				t.Fatalf("standby release created %d timers, want %d", got, wantTimers)
			}
			if got := l.ticks.Load(); got != 0 {
				t.Fatalf("standby release ticked %d times, want 0", got)
			}
			if got := l.base.MemStore().Puts(); got != before {
				t.Fatalf("standby release without pending work made %d store writes, want 0", got-before)
			}
		})
	}
}

func TestBackgroundWakeStartsEnabledLoopOnce(t *testing.T) {
	l := newBackgroundTestLoop(t)
	l.waitRead(t)
	waitBackgroundSignal(t, l.recovered, "startup recovery") // active manager settles even while off
	l.host.dreaming.Store(true)
	l.comp.Background().Wake()
	l.waitRead(t)
	waitBackgroundSignal(t, l.recovered, "enable recovery")
	waitBackgroundSignal(t, l.timerCreated, "enabled timer")
	l.stop(t)
	if got := l.recover.Load(); got != 2 {
		t.Fatalf("startup and enabling ran recovery %d times, want 2", got)
	}
	if got := l.timers.Load(); got != 1 {
		t.Fatalf("enabled wake created %d timers, want 1", got)
	}
	if got := l.ticks.Load(); got != 0 {
		t.Fatalf("one-hour test timer fired %d times", got)
	}
}

func TestBackgroundEnabledWakeAfterStartupDoesNotRecoverTwice(t *testing.T) {
	l := newBackgroundTestLoop(t)
	l.waitRead(t) // active but dreaming off: the one startup recovery already ran
	waitBackgroundSignal(t, l.recovered, "startup recovery")
	l.host.dreaming.Store(true)
	l.comp.Background().Wake()
	l.waitRead(t)
	waitBackgroundSignal(t, l.recovered, "enable recovery")
	waitBackgroundSignal(t, l.timerCreated, "enabled timer")
	l.comp.Background().Wake()
	l.waitRead(t)
	l.stop(t)
	if got := l.recover.Load(); got != 2 {
		t.Fatalf("off startup plus enabling ran recovery %d times, want 2", got)
	}
	if got := l.ticks.Load(); got != 0 {
		t.Fatalf("repeated enabled wake ticked %d times, want 0", got)
	}
}
