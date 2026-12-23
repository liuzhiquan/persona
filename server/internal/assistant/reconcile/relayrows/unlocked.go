package relayrows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"sync"

	"github.com/nwverse/persona/server/internal/db"
)

type inFlight struct {
	count  int
	before json.RawMessage
}

// IsUncertainWriteError reports whether a failed persistence write may have committed on the database
// despite returning an error (for example a network disconnect or deadline timeout).
func IsUncertainWriteError(err error) bool {
	if err == nil ||
		errors.Is(err, ErrNotReady) ||
		errors.Is(err, ErrReloaded) ||
		errors.Is(err, ErrConflict) ||
		errors.Is(err, db.ErrWriterLeaseLost) ||
		errors.Is(err, db.ErrSettingRevisionConflict) {
		return false
	}
	if _, rolledBack := errors.AsType[*db.SettingsRollbackError](err); rolledBack {
		return false
	}
	return true
}

// Unlocked writes the rows of convs with mu released over the I/O. The caller
// holds mu, which guards live, persisted, and loaded, and holds it again on return.
// persisted follows what is being written, and KeepInFlight merges the
// (before -> live) delta onto a conflicting reread; a row that was not written
// gets its old persisted entries back.
func (b *Book) Unlocked(ctx context.Context, mu sync.Locker, live, persisted any, loaded *bool, convs ...string) (err error) {
	if !b.Ready() {
		return ErrNotReady
	}
	if loaded != nil && !*loaded {
		return ErrReloaded
	}
	convs = slices.Compact(slices.Sorted(slices.Values(convs)))
	convs = slices.DeleteFunc(convs, func(c string) bool { return c == "" })
	if len(convs) == 0 {
		return nil
	}
	before := reflect.New(reflect.TypeOf(persisted).Elem()).Interface()
	beforeRaw := make(map[string]json.RawMessage, len(convs))
	for _, conv := range convs {
		if err := copyConversation(before, persisted, conv); err != nil {
			return err
		}
		raw, err := section(persisted, conv)
		if err != nil {
			return err
		}
		beforeRaw[conv] = raw
	}
	epoch, version := b.current()
	done := 0
	if b.flying == nil {
		b.flying = map[string]*inFlight{}
	}
	for _, conv := range convs {
		if f := b.flying[conv]; f != nil {
			f.count++
		} else {
			b.flying[conv] = &inFlight{count: 1, before: beforeRaw[conv]}
		}
	}
	mu.Unlock()
	defer func() {
		mu.Lock()
		for _, conv := range convs {
			if f := b.flying[conv]; f != nil {
				if f.count--; f.count == 0 {
					delete(b.flying, conv)
				}
			}
		}
		nowEpoch, nowVersion := b.current()
		switch {
		case err == nil:
		case nowEpoch != epoch || (loaded != nil && !*loaded):
			err = ErrReloaded
		case nowVersion == version: // no whole-state save has replaced persisted since
			for _, conv := range convs[done:] {
				_ = copyConversation(persisted, before, conv) // it round-tripped above
			}
		}
	}()
	for _, conv := range convs {
		var copyErr error
		err = b.Flush(ctx, conv, func() (json.RawMessage, bool) {
			mu.Lock()
			defer mu.Unlock()
			if b.epochNow() != epoch || (loaded != nil && !*loaded) {
				return nil, false
			}
			raw, serr := section(live, conv)
			if serr == nil {
				serr = copyConversation(persisted, live, conv)
			}
			copyErr = serr
			return raw, serr == nil
		})
		if copyErr != nil {
			return copyErr
		}
		if err != nil {
			return err
		}
		done++
	}
	return nil
}

func (b *Book) epochNow() int64 {
	epoch, _ := b.current()
	return epoch
}

// SyncInFlight refreshes the recorded before-snapshot of any in-flight Unlocked
// writes after a whole-state save commits and replaces persisted. Callers hold
// the lock they gave Unlocked.
func (b *Book) SyncInFlight(persisted any) {
	for conv, f := range b.flying {
		if raw, err := section(persisted, conv); err == nil {
			f.before = raw
		}
	}
}

// KeepInFlight replays only the per-conversation (before -> live) deltas currently
// being written by Unlocked onto fresh using merge, preserving concurrent database
// writes to the same conversation in fresh. Callers hold the lock they gave Unlocked.
func KeepInFlight[S any](b *Book, fresh, live S, merge func(base, target, cur S) S) S {
	if len(b.flying) == 0 {
		return fresh
	}
	var base, target S
	for conv, f := range b.flying {
		_ = applySection(&base, conv, f.before)
		_ = copyConversation(&target, &live, conv)
	}
	return merge(base, target, fresh)
}

// AdmitUnlocked stages and commits one conversation's mutation directly to the store
// before publishing it into live, releasing mu over the I/O while holding the
// conversation's stripe lock. Caller holds mu on entry and holds mu again on return.
//
// Because live is untouched until the compare-and-set write and writer lease fence
// succeed, concurrent drainers cannot observe an uncommitted message, and definite
// failures leave live unchanged. On an uncertain write error (when durable is true),
// *loaded is cleared under mu before releasing the stripe lock so the caller forces
// a reload from the store. If rows are not ready and fallback is non-nil, fallback
// runs under mu and applies the same uncertain-write rule. If an out-of-band
// Invalidate occurred while the primary commit was in flight, AdmitUnlocked preserves
// the post-Invalidate persisted baseline and performs a best-effort follow-up flush
// after publishing the committed mutation; retryable follow-up failures are passed to
// onPostCommitErr (if non-nil), whereas reload or non-retryable failures reread the
// row and return ErrReloaded unless the committed mutation is still stored.
func AdmitUnlocked[S any](
	ctx context.Context,
	b *Book,
	mu sync.Locker,
	live, persisted *S,
	loaded *bool,
	conv string,
	durable bool,
	clone func(S) S,
	apply func(*S),
	merge func(base, target, cur S) S,
	fallback func(context.Context) error,
	onPostCommitErr func(error),
) error {
	runFallback := func() error {
		if fallback == nil {
			return ErrNotReady
		}
		err := fallback(ctx)
		if err != nil && durable && IsUncertainWriteError(err) {
			*loaded = false
		}
		return err
	}
	if !b.Ready() {
		return runFallback()
	}
	if !*loaded {
		return ErrReloaded
	}
	b.mu.Lock()
	epoch := b.epoch
	key := b.head + rowInfix + conv
	b.mu.Unlock()
	lock := b.lockFor(key)
	mu.Unlock()
	lock.Lock()
	muHeld := false
	lockHeld := true
	defer func() {
		if !muHeld {
			mu.Lock()
		}
		if lockHeld {
			lock.Unlock()
		}
	}()
	for range attempts {
		mu.Lock()
		muHeld = true
		if !*loaded || b.epochNow() != epoch {
			return ErrReloaded
		}
		stageBase, cand := clone(*live), clone(*live)
		apply(&cand)
		candRaw, serr := section(&cand, conv)
		if serr != nil {
			return serr
		}
		candVal := canonical(candRaw)
		b.mu.Lock()
		s := b.store
		old := b.rows[key]
		ready := s != nil && b.split && b.migrated
		ioEpoch, ioInvGen := b.epoch, b.invalidateGen
		b.mu.Unlock()
		if !ready {
			lock.Unlock()
			lockHeld = false
			return runFallback()
		}
		if ioEpoch != epoch {
			return ErrReloaded
		}
		mu.Unlock()
		muHeld = false

		nextRev, saved, err := s.CompareSettingRevision(ctx, key, old.rev, json.RawMessage(candVal))
		if err != nil {
			if durable && IsUncertainWriteError(err) {
				mu.Lock()
				muHeld = true
				*loaded = false
			}
			return err
		}
		if !saved {
			var cur json.RawMessage
			freshRev, _, rerr := s.SettingWithRevision(ctx, key, &cur)
			if rerr != nil {
				return rerr
			}
			curVal := canonical(cur)
			mu.Lock()
			muHeld = true
			b.mu.Lock()
			nowEpoch, nowInvGen := b.epoch, b.invalidateGen
			prevRev := b.rows[key].rev
			if nowEpoch == ioEpoch {
				switch {
				case freshRev == 0:
					if b.rows[key].rev == old.rev {
						delete(b.rows, key)
					}
				case nowInvGen == ioInvGen:
					b.keepFresh(key, row{rev: freshRev, val: curVal})
				case freshRev > prevRev:
					b.rows[key] = row{rev: freshRev}
				}
			}
			b.mu.Unlock()
			if nowEpoch != epoch || !*loaded {
				return ErrReloaded
			}
			if freshRev > prevRev {
				var freshBase, localBase, localTarget S
				_ = copyConversation(&localBase, persisted, conv)
				_ = copyConversation(&localTarget, live, conv)
				_ = applySection(&freshBase, conv, curVal)
				merged := merge(localBase, localTarget, freshBase)
				_ = copyConversation(live, &merged, conv)
				_ = applySection(persisted, conv, curVal)
			}
			mu.Unlock()
			muHeld = false
			continue
		}

		mu.Lock()
		muHeld = true
		b.mu.Lock()
		nowEpoch, nowInvGen := b.epoch, b.invalidateGen
		existing := b.rows[key]
		if nowEpoch == ioEpoch && nowInvGen == ioInvGen {
			b.keepFresh(key, row{rev: nextRev, val: candVal})
		}
		b.mu.Unlock()
		if nowEpoch != epoch || !*loaded {
			if existing.rev < nextRev {
				*loaded = false
			}
			if verifyCommittedRow(ctx, s, mu, &muHeld, key, conv, nextRev, candVal, stageBase, cand, merge) {
				return nil
			}
			return ErrReloaded
		}
		if nowInvGen == ioInvGen && existing.rev >= nextRev {
			return nil
		}
		beforeFollowUp := clone(*persisted)
		*live = merge(stageBase, cand, *live)
		if nowInvGen == ioInvGen {
			_ = copyConversation(persisted, &cand, conv)
			return nil
		}
		beforeRaw, berr := section(&beforeFollowUp, conv)
		if berr == nil {
			if b.flying == nil {
				b.flying = map[string]*inFlight{}
			}
			if f := b.flying[conv]; f != nil {
				f.count++
			} else {
				b.flying[conv] = &inFlight{count: 1, before: beforeRaw}
			}
		}
		_, verBefore := b.current()
		mu.Unlock()
		muHeld = false
		ferr := b.flushLocked(ctx, key, func() (json.RawMessage, bool) {
			mu.Lock()
			defer mu.Unlock()
			if !*loaded || b.epochNow() != epoch {
				return nil, false
			}
			raw, rerr := section(live, conv)
			if rerr == nil {
				_ = copyConversation(persisted, live, conv)
			}
			return raw, rerr == nil
		})
		mu.Lock()
		muHeld = true
		if berr == nil {
			if f := b.flying[conv]; f != nil {
				if f.count--; f.count == 0 {
					delete(b.flying, conv)
				}
			}
		}
		if ferr != nil {
			curEpoch, curVer := b.current()
			if curEpoch == epoch && curVer == verBefore {
				_ = copyConversation(persisted, &beforeFollowUp, conv)
			}
			retryable := db.IsTransientWriteError(ferr) || errors.Is(ferr, db.ErrWriterLeaseLost)
			if !*loaded || curEpoch != epoch || !retryable {
				if verifyCommittedRow(ctx, s, mu, &muHeld, key, conv, nextRev, candVal, stageBase, cand, merge) {
					return nil
				}
				if curEpoch == epoch && *loaded {
					*loaded = false
				}
				return ErrReloaded
			}
			if onPostCommitErr != nil {
				onPostCommitErr(ferr)
			}
		}
		return nil
	}
	return ErrConflict
}

// verifyCommittedRow rereads key from s without holding mu and verifies under mu that
// the stored row still contains the committed (stageBase -> cand) delta for conv.
func verifyCommittedRow[S any](
	ctx context.Context,
	s Store,
	mu sync.Locker,
	muHeld *bool,
	key, conv string,
	nextRev int64,
	candVal []byte,
	stageBase, cand S,
	merge func(base, target, cur S) S,
) bool {
	if *muHeld {
		mu.Unlock()
		*muHeld = false
	}
	var cur json.RawMessage
	freshRev, ok, rerr := s.SettingWithRevision(ctx, key, &cur)
	mu.Lock()
	*muHeld = true
	if rerr != nil {
		return false
	}
	curVal := canonical(cur)
	if ok && freshRev == nextRev && bytes.Equal(curVal, candVal) {
		return true
	}
	if !ok || freshRev == 0 {
		return string(candVal) == empty
	}
	var freshDoc, convBase, convCand S
	if err := applySection(&freshDoc, conv, curVal); err != nil {
		return false
	}
	if err := copyConversation(&convBase, &stageBase, conv); err != nil {
		return false
	}
	if err := copyConversation(&convCand, &cand, conv); err != nil {
		return false
	}
	freshRaw, ferr := section(&freshDoc, conv)
	if ferr != nil {
		return false
	}
	merged := merge(convBase, convCand, freshDoc)
	mergedRaw, merr := section(&merged, conv)
	if merr != nil {
		return false
	}
	return bytes.Equal(canonical(mergedRaw), canonical(freshRaw))
}
