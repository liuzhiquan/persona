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
// The owner's dreaming switch stops model generation, never the settlement of work a restart left half done. While the
// switch is off (or the manager is on standby, or no store exists) Loop waits on Wake without creating a timer. An
// entry into an active manager (startup, takeover or a hello that clears standby) settles interrupted runs and pending
// undos once even while dreaming is off; a settings change that switches dreaming on settles them before the first
// generated proposal. A hello or settings change calls Wake. Disabling it stops the timer before any new pass starts.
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

// Wake asks Loop to re-read the owner's switch and the manager's standby state after a settings or hello change. It
// never blocks and never starts a pass by itself; an enabled loop keeps its existing schedule.
func (b *Background) Wake() {
	if b == nil {
		return
	}
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// Loop runs the idle generator until ctx ends. Dreaming off starts no timer and no model pass; an active manager
// still settles interrupted runs once per startup, takeover or standby release, and switching dreaming on settles
// them again before the first generated proposal.
func (b *Background) Loop(ctx context.Context) {
	if b == nil {
		return
	}
	interval := b.interval
	if interval <= 0 {
		interval = backgroundInterval
	}
	var next time.Time
	var recoveredOnActive, wasEnabled bool
	for {
		active, enabled := b.c.backgroundState(ctx)
		if !active {
			next = time.Time{}
			recoveredOnActive, wasEnabled = false, false
			select {
			case <-ctx.Done():
				return
			case <-b.wake:
				continue
			}
		}
		if !recoveredOnActive || enabled && !wasEnabled {
			// Startup, takeover, standby release or switching dreaming on: settle runs and undos left by the previous
			// process. This reads durable state and applies or undoes those existing intents; it never asks a model
			// for a new proposal.
			b.recover(ctx)
		}
		recoveredOnActive, wasEnabled = true, enabled
		if !enabled {
			next = time.Time{}
			select {
			case <-ctx.Done():
				return
			case <-b.wake:
				continue
			}
		}
		if next.IsZero() {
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

// backgroundState separates "this manager may settle durable work" from "the owner allows new model proposals".
func (c *Component) backgroundState(ctx context.Context) (active, enabled bool) {
	if c.host.Store() == nil || c.host.Hello(ctx).Assistant.Standby {
		return false, false
	}
	return true, c.host.Binding(ctx).dreaming
}

func (c *Component) backgroundEnabled(ctx context.Context) bool {
	_, enabled := c.backgroundState(ctx)
	return enabled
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
