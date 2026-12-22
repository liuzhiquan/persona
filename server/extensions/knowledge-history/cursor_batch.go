package kbhistory

import (
	"slices"
	"time"

	"github.com/nwverse/persona/sdk/go/history"
)

const (
	// defaultCursorBatchLimit caps how many active conversation cursors are
	// scheduled in one batch before advancing the persisted round-robin anchor.
	defaultCursorBatchLimit = history.MaxCursorBatchLimit
	maxCursorBatchLimit     = history.MaxCursorBatchLimit
)

// cursorBatchLimit returns the effective active cursor cap for src, strictly
// bounded to [1, maxCursorBatchLimit] and defaulting to defaultCursorBatchLimit.
func cursorBatchLimit(src history.KBHistorySource) int {
	if src.CursorBatchLimit <= 0 {
		return defaultCursorBatchLimit
	}
	return min(src.CursorBatchLimit, maxCursorBatchLimit)
}

// cursorBatch bounds the active conversation working set in runSource to at most
// limit (<= 10) cursors at a time and rotates deterministically across all pending
// conversations using a persisted hashed chat ref anchor (keyset rotation) so
// completed chats never cause later chats to be skipped and restarts never starve
// tail conversations.
type cursorBatch struct {
	limit      int
	anchor     string          // last persisted hashed ref rotated past
	nextAnchor string          // anchor to persist when the current batch completes
	refs       []string        // ordered hashed refs selected for the active batch (len <= limit)
	inBatch    map[string]bool // fast membership check for active batch refs
	served     map[string]bool // refs that have completed their turn in the current batch
	multiBatch bool            // whether total pending work exceeded limit when this batch formed
}

func newCursorBatch(limit int, anchor string) *cursorBatch {
	if limit <= 0 || limit > maxCursorBatchLimit {
		limit = defaultCursorBatchLimit
	}
	return &cursorBatch{
		limit:  limit,
		anchor: anchor,
	}
}

func (b *cursorBatch) setLimit(limit int) {
	if limit <= 0 || limit > maxCursorBatchLimit {
		limit = defaultCursorBatchLimit
	}
	b.limit = limit
}

func (b *cursorBatch) active() bool { return len(b.refs) > 0 }

func (b *cursorBatch) reset() {
	b.refs = nil
	b.inBatch = nil
	b.served = nil
	b.nextAnchor = ""
	b.multiBatch = false
}

// selectBatch chooses up to b.limit active cursors from work in deterministic
// hashed-ref round-robin order starting strictly after b.anchor (wrapping around
// to the start). Interrupted chats are included first so an interrupted turn
// still resumes promptly, and run_last chats fill remaining slots only after
// regular chats.
func (b *cursorBatch) selectBatch(work []historyWork, refOf func(historyWork) string, now time.Time, last func(historyWork) bool) {
	b.reset()
	if len(work) == 0 {
		return
	}
	type entry struct {
		ref         string
		interrupted bool
		ready       bool
		runLast     bool
	}
	entries := make([]entry, 0, len(work))
	seen := make(map[string]bool, len(work))
	for _, w := range work {
		ref := refOf(w)
		if ref == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		entries = append(entries, entry{
			ref:         ref,
			interrupted: w.interrupted,
			ready:       !w.retryAt.After(now),
			runLast:     last != nil && last(w),
		})
	}
	slices.SortFunc(entries, func(a, c entry) int {
		switch {
		case a.ref < c.ref:
			return -1
		case a.ref > c.ref:
			return 1
		default:
			return 0
		}
	})

	b.multiBatch = len(entries) > b.limit
	b.inBatch = make(map[string]bool, min(len(entries), b.limit))
	b.served = make(map[string]bool, min(len(entries), b.limit))

	add := func(ref string, advanceAnchor bool) bool {
		if b.inBatch[ref] || len(b.refs) >= b.limit {
			return false
		}
		b.inBatch[ref] = true
		b.refs = append(b.refs, ref)
		if advanceAnchor {
			b.nextAnchor = ref
		}
		return true
	}

	// 1. Always admit ready interrupted chats first (bounded by b.limit).
	for _, e := range entries {
		if e.interrupted && e.ready && !e.runLast {
			add(e.ref, false)
		}
	}

	// Helper to append matching entries in deterministic round-robin order starting after b.anchor.
	appendRotated := func(match func(entry) bool, advanceAnchor bool) {
		if len(b.refs) >= b.limit {
			return
		}
		start := 0
		if b.anchor != "" {
			start = len(entries)
			for i, e := range entries {
				if e.ref > b.anchor {
					start = i
					break
				}
			}
			if start == len(entries) {
				start = 0
			}
		}
		for offset := range entries {
			if len(b.refs) >= b.limit {
				return
			}
			e := entries[(start+offset)%len(entries)]
			if match(e) {
				add(e.ref, advanceAnchor)
			}
		}
	}

	// 2. Ready regular chats in keyset round-robin order after b.anchor.
	appendRotated(func(e entry) bool { return e.ready && !e.runLast }, true)
	// 3. Ready run_last chats only if regular ready slots remain.
	appendRotated(func(e entry) bool { return e.ready && e.runLast }, true)
	// 4. Waiting regular chats (so retry deadlines are observed when nothing is ready).
	appendRotated(func(e entry) bool { return !e.ready && !e.runLast }, true)
	// 5. Waiting run_last chats.
	appendRotated(func(e entry) bool { return !e.ready && e.runLast }, true)

	if b.nextAnchor == "" && len(b.refs) > 0 {
		b.nextAnchor = b.refs[len(b.refs)-1]
	}
}

// indices returns the indices in work that belong to the current active batch
// and have not yet completed a turn in this batch.
func (b *cursorBatch) indices(work []historyWork, refOf func(historyWork) string) []int {
	if len(b.inBatch) == 0 {
		return nil
	}
	out := make([]int, 0, min(len(work), len(b.inBatch)))
	for idx, w := range work {
		ref := refOf(w)
		if b.inBatch[ref] && !b.served[ref] {
			out = append(out, idx)
		}
	}
	return out
}

// hasReadyOutside reports whether any conversation in work outside the current
// unserved batch is ready right now (used so retrying chats in the current batch
// never stall ready chats waiting for the next batch).
func (b *cursorBatch) hasReadyOutside(work []historyWork, refOf func(historyWork) string, now time.Time) bool {
	for _, w := range work {
		ref := refOf(w)
		if !b.inBatch[ref] && !w.retryAt.After(now) {
			return true
		}
	}
	return false
}

// markServed records that ref completed its turn in the current batch.
func (b *cursorBatch) markServed(ref string) {
	if b.served != nil && ref != "" {
		b.served[ref] = true
	}
}

// complete advances the round-robin anchor past the finished batch and clears
// the active working set. persist is true when multi-batch rotation is active
// (or an existing persisted anchor should be updated).
func (b *cursorBatch) complete(hadPersistedAnchor bool) (anchor string, persist bool) {
	if b.nextAnchor != "" {
		b.anchor = b.nextAnchor
	}
	anchor = b.anchor
	persist = (b.multiBatch || hadPersistedAnchor) && anchor != ""
	b.reset()
	return anchor, persist
}
