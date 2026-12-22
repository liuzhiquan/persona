package memorydream

import (
	"context"
	"time"
)

// backgroundInterval is how often an enabled loop settles interrupted runs and runs the idle passes.
const backgroundInterval = 5 * time.Minute

// Background is the optional idle proposal generator. It is separate from the journal, proposal reads, review
// routes, approvals, undo and provenance: constructing Component or calling Routes never starts it, and a
// composition root that does not call Loop has no scheduler and no background writes.
//
// The owner's dreaming switch is the runtime exit boundary. While it is off (or the manager is on standby, or no
// store exists) Loop waits on Wake without creating a timer. A settings change calls Wake; enabling it settles
// interrupted work once and then schedules the next tick. Disabling it stops the timer before any new pass starts.
type Background struct {
	c        *Component
	wake     chan struct{}
	interval time.Duration
	newTimer func(time.Duration) *time.Timer
	recover  func(context.Context)
	tick     func(context.Context)
}

func newBackground(c *Component) *Background {
	return &Background{
		c:        c,
		wake:     make(chan struct{}, 1),
		interval: backgroundInterval,
		newTimer: time.NewTimer,
		recover:  c.recoverMemoryDreamRuns,
		tick:     c.memoryDreamTick,
	}
}

// Background returns the component's optional idle generator.
func (c *Component) Background() *Background { return c.background }

// Wake asks Loop to re-read the owner's switch after a settings change. It never blocks and never starts a pass by
// itself; an enabled loop keeps its existing schedule.
func (b *Background) Wake() {
	if b == nil {
		return
	}
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// Loop runs the idle generator until ctx ends. It performs no work at all while dreaming is off.
func (b *Background) Loop(ctx context.Context) {
	if b == nil {
		return
	}
	interval := b.interval
	if interval <= 0 {
		interval = backgroundInterval
	}
	var next time.Time
	for {
		if !b.c.backgroundEnabled(ctx) {
			next = time.Time{}
			select {
			case <-ctx.Done():
				return
			case <-b.wake:
				continue
			}
		}
		if next.IsZero() {
			// Starting or switching on: settle runs left by a restart before the first generated proposal.
			b.recover(ctx)
			next = time.Now().Add(interval)
		}
		wait := time.Until(next)
		if wait < 0 {
			wait = 0
		}
		timer := b.newTimer(wait)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return
		case <-b.wake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			// Re-evaluate the switch while preserving next when it stays on.
			continue
		case <-timer.C:
			b.tick(ctx)
			next = time.Now().Add(interval)
		}
	}
}

func (c *Component) backgroundEnabled(ctx context.Context) bool {
	if c.host.Store() == nil || c.host.Hello(ctx).Assistant.Standby {
		return false
	}
	return c.host.Binding(ctx).dreaming
}

func (c *Component) memoryDreamTick(ctx context.Context) {
	if !c.backgroundEnabled(ctx) {
		return
	}
	c.recoverMemoryDreamRuns(ctx)
	run, cancel := context.WithTimeout(ctx, 90*time.Second)
	c.memoryDream(run)
	cancel()
	if ctx.Err() == nil {
		styleRun, styleCancel := context.WithTimeout(ctx, memoryDreamStyleTimeout)
		defer styleCancel()
		c.memoryDreamStyle(styleRun)
	}
}
