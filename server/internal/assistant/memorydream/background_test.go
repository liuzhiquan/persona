package memorydream

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
)

type backgroundSwitchHost struct {
	*fakeHost
	dreaming atomic.Bool
	reads    chan struct{}
}

func (h *backgroundSwitchHost) Binding(ctx context.Context) Binding {
	b := h.fakeHost.Binding(ctx)
	b.dreaming = h.dreaming.Load()
	h.reads <- struct{}{}
	return b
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
	base := platformtest.NewBase(t)
	h := &backgroundSwitchHost{fakeHost: &fakeHost{FakeBase: base}, reads: make(chan struct{}, 16)}
	c := New(h)
	b := c.Background()
	b.interval = time.Hour
	loop := &backgroundTestLoop{
		host:         h,
		base:         base,
		comp:         c,
		done:         make(chan struct{}),
		timerCreated: make(chan struct{}, 1),
		recovered:    make(chan struct{}, 1),
	}
	b.newTimer = func(d time.Duration) *time.Timer {
		loop.timers.Add(1)
		loop.timerCreated <- struct{}{}
		return time.NewTimer(d)
	}
	b.recover = func(context.Context) {
		loop.recover.Add(1)
		loop.recovered <- struct{}{}
	}
	b.tick = func(context.Context) { loop.ticks.Add(1) }
	ctx, cancel := context.WithCancel(t.Context())
	loop.cancel = cancel
	go func() {
		defer close(loop.done)
		b.Loop(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-loop.done
	})
	return loop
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

func (l *backgroundTestLoop) stop(t *testing.T) {
	t.Helper()
	l.cancel()
	waitBackgroundSignal(t, l.done, "background loop exit")
}

func TestBackgroundOffHasNoTimerTickRecoveryOrWrite(t *testing.T) {
	l := newBackgroundTestLoop(t)
	before := l.base.MemStore().Puts()
	l.waitRead(t)
	l.comp.Background().Wake()
	l.waitRead(t)
	l.stop(t)
	if got := l.timers.Load(); got != 0 {
		t.Fatalf("off loop created %d timers, want 0", got)
	}
	if got := l.recover.Load(); got != 0 {
		t.Fatalf("off loop recovered %d times, want 0", got)
	}
	if got := l.ticks.Load(); got != 0 {
		t.Fatalf("off loop ticked %d times, want 0", got)
	}
	if got := l.base.MemStore().Puts(); got != before {
		t.Fatalf("off loop made %d settings writes, want 0", got-before)
	}
}

func TestBackgroundWakeStartsEnabledLoopOnce(t *testing.T) {
	l := newBackgroundTestLoop(t)
	l.waitRead(t)
	l.host.dreaming.Store(true)
	l.comp.Background().Wake()
	l.waitRead(t)
	waitBackgroundSignal(t, l.recovered, "startup recovery")
	waitBackgroundSignal(t, l.timerCreated, "enabled timer")
	l.stop(t)
	if got := l.recover.Load(); got != 1 {
		t.Fatalf("enabled wake ran recovery %d times, want 1", got)
	}
	if got := l.timers.Load(); got != 1 {
		t.Fatalf("enabled wake created %d timers, want 1", got)
	}
	if got := l.ticks.Load(); got != 0 {
		t.Fatalf("one-hour test timer fired %d times", got)
	}
}
