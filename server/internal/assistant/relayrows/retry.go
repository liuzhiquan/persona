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

// Saver is what a retry needs of the state's owner.
type Saver struct {
	Run context.Context
	Mu  interface {
		TryLock() bool
		Unlock()
	}
	Lease       func() *db.ManagerWriterLease
	Loaded      func() bool
	Start, Done func() // count the goroutine among the writes under way
	Write       func(context.Context) error
	Backoff     time.Duration
}

// Schedule retries after err; bound is the writer lease the failed write ran under. Callers hold the owner's mutex.
func (r *Retry) Schedule(bound *db.ManagerWriterLease, err error, s Saver) {
	var lease *db.ManagerWriterLease
	var fencedAt time.Time
	if errors.Is(err, db.ErrWriterLeaseLost) {
		if bound == nil || !sameLease(bound, s.Lease()) {
			return // no lease, or rebound while this write was out: nothing to retry under
		}
		lease, fencedAt = bound, time.Now()
	} else if !db.IsTransientWriteError(err) {
		return
	}
	if s.Run.Err() != nil || (lease == nil && r.pending != nil && r.pending.Err() == nil) {
		return
	}
	ctx, cancel := context.WithTimeout(s.Run, db.BackgroundWriteTimeout)
	r.pending = ctx
	s.Start()
	go func() {
		defer s.Done()
		defer cancel()
		r.run(ctx, lease, fencedAt, s)
	}()
}

// run saves the live state under the usual lock, so a retry cannot restore an older one.
func (r *Retry) run(ctx context.Context, lease *db.ManagerWriterLease, fencedAt time.Time, s Saver) {
	timer := time.NewTimer(s.Backoff)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if lease != nil {
			cur := s.Lease()
			if !sameLease(cur, lease) {
				return
			}
			if !cur.ExpiresAt.After(fencedAt) { // not reclaimed yet: wait, without spending the one attempt
				timer.Reset(s.Backoff)
				continue
			}
		}
		if s.Mu.TryLock() {
			if !s.Loaded() || r.pending != ctx || ctx.Err() != nil {
				s.Mu.Unlock()
				return
			}
			bound := s.Lease()
			err := s.Write(ctx)
			s.Mu.Unlock()
			if errors.Is(err, db.ErrWriterLeaseLost) && lease == nil {
				if bound == nil || !sameLease(bound, s.Lease()) {
					return
				}
				lease, fencedAt = bound, time.Now()
			} else if !db.IsTransientWriteError(err) {
				return
			}
		}
		timer.Reset(s.Backoff)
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
