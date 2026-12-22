package contextbudget

import (
	"context"
	"sync"
	"time"
)

// revisionWait is how long a read waits to be numbered in order. The lock is every conversation's, held while another's
// live part is read from the database: without a bound one slow read held them all.
const revisionWait = 250 * time.Millisecond

// Revisions numbers the snapshots the hub makes, in the order their live parts were read: a node that has already sent
// a newer one can tell an older answer that came late (assistantwire.ContextResult.Revision). The number is a clock
// reading that never goes back, so it also keeps its order across a hub restart. The zero value is ready.
type Revisions struct {
	once sync.Once
	turn chan struct{} // holds one value while a read is being numbered
	last int64
}

// ReadLive runs read and numbers its result in one step: two snapshots are numbered in the order they read. When
// another read holds the turn longer than revisionWait, read runs out of turn and has no number (0): the node takes
// such an answer as it is.
func (c *Revisions) ReadLive(ctx context.Context, read func()) int64 {
	c.once.Do(func() { c.turn = make(chan struct{}, 1) })
	timer := time.NewTimer(revisionWait)
	defer timer.Stop()
	select {
	case c.turn <- struct{}{}:
	case <-timer.C:
		read()
		return 0
	case <-ctx.Done():
		read()
		return 0
	}
	defer func() { <-c.turn }()
	read()
	c.last = max(c.last+1, time.Now().UnixNano())
	return c.last
}
