package relayrows

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/reconcile"
	"github.com/nwverse/persona/server/internal/db"
)

// Retry saves the live state again in the background after a best-effort save
// failed in a way a later write can fix. Its owner's mutex guards it.
type Retry struct{ pending context.Context }

// Clear drops a pending retry: the state was saved or reloaded.
func (r *Retry) Clear() { r.pending = nil }

type locker interface {
	TryLock() bool
	Unlock()
}

// saver is what one retry needs of the state's owner.
type saver struct {
	mu      locker
	lease   func() *db.ManagerWriterLease
	loaded  func() bool
	write   func(context.Context) error
	backoff time.Duration
}

// Schedule retries write after err, under the owner's mutex, which the caller holds; bound is the writer lease the
// failed write ran under, and start and done count the goroutine among the writes under way.
func (r *Retry) Schedule(run context.Context, bound *db.ManagerWriterLease, err error, backoff time.Duration, mu locker,
	current func() *db.ManagerWriterLease, loaded func() bool, start, done func(), write func(context.Context) error) {
	var lease *db.ManagerWriterLease
	var fencedAt time.Time
	if errors.Is(err, db.ErrWriterLeaseLost) {
		if bound == nil || !sameLease(bound, current()) {
			return // no lease, or rebound while this write was out: nothing to retry under
		}
		lease, fencedAt = bound, time.Now()
	} else if !db.IsTransientWriteError(err) {
		return
	}
	if run.Err() != nil || (lease == nil && r.pending != nil && r.pending.Err() == nil) {
		return
	}
	ctx, cancel := context.WithTimeout(run, db.BackgroundWriteTimeout)
	r.pending = ctx
	start()
	s := saver{mu: mu, lease: current, loaded: loaded, write: write, backoff: backoff}
	go func() {
		defer done()
		defer cancel()
		r.run(ctx, lease, fencedAt, s)
	}()
}

// run saves the live state under the usual lock, so a retry cannot restore an older one.
func (r *Retry) run(ctx context.Context, lease *db.ManagerWriterLease, fencedAt time.Time, s saver) {
	timer := time.NewTimer(s.backoff)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if lease != nil {
			cur := s.lease()
			if !sameLease(cur, lease) {
				return
			}
			if !cur.ExpiresAt.After(fencedAt) { // not reclaimed yet: wait, without spending the one attempt
				timer.Reset(s.backoff)
				continue
			}
		}
		if s.mu.TryLock() {
			if !s.loaded() || r.pending != ctx || ctx.Err() != nil {
				s.mu.Unlock()
				return
			}
			bound := s.lease()
			err := s.write(ctx)
			s.mu.Unlock()
			if errors.Is(err, db.ErrWriterLeaseLost) && lease == nil {
				if bound == nil || !sameLease(bound, s.lease()) {
					return
				}
				lease, fencedAt = bound, time.Now()
			} else if !db.IsTransientWriteError(err) {
				return
			}
		}
		timer.Reset(s.backoff)
	}
}

func sameLease(a, b *db.ManagerWriterLease) bool {
	return a != nil && b != nil && a.Holder == b.Holder && a.Token == b.Token && a.Epoch == b.Epoch
}

// Refused reports that the queue still holds what an admission added or rewrote
// as it left it: only then may the send be taken back.
func Refused[M any](before, after, now []M) bool {
	in := func(q []M, m M) bool {
		return slices.ContainsFunc(q, func(o M) bool { return reconcile.SettingJSONEqual(m, o) })
	}
	mine := slices.IndexFunc(after, func(m M) bool { return !in(before, m) })
	return mine >= 0 && in(now, after[mine])
}
