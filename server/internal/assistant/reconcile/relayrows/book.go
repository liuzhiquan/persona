// Package relayrows keeps the assistant's relay state as one settings row per
// conversation, with the cross-conversation sections left in the original row.
//
//persona:layer library
package relayrows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/nwverse/persona/server/internal/assistant/reconcile"
)

const (
	rowInfix    = ".conv:"
	attempts    = 16
	empty       = "{}"
	lockStripes = 256
)

var (
	// ErrNotReady: the state is not stored per conversation (or was reloaded), so the caller saves the whole state.
	ErrNotReady = errors.New("conversation relay rows are not in use")
	// ErrReloaded: the state was reloaded while its rows were being written, so the change may be gone from it.
	ErrReloaded = errors.New("conversation relay state was reloaded during a write")
	// ErrConflict: repeated compare-and-set attempts conflicted on a conversation row.
	ErrConflict = errors.New("conversation relay row kept conflicting")
)

// WritesEnabled is the explicit cutover acknowledgement, as for the manager maps
// (docs/operations/n1-compatibility.md): enable only after every serving, draining
// and rollback binary reads rows. Reading either shape and folding back never require it.
func WritesEnabled() bool { return os.Getenv("PERSONA_RELAY_ROW_WRITES") == "1" }

// Store is what row storage needs of the manager's settings.
type Store interface {
	SettingsPrefix(context.Context, string) (map[string]json.RawMessage, error)
	SettingsWithRevisions(context.Context, map[string]any) (map[string]int64, error)
	SettingWithRevision(context.Context, string, any) (int64, bool, error)
	CompareSettingRevision(context.Context, string, int64, any) (int64, bool, error)
	CompareSettingsRevisions(context.Context, map[string]int64, map[string]any) (map[string]int64, bool, error)
	DeleteSetting(context.Context, string) error
}

type row struct {
	rev int64
	val []byte // canonical JSON as last read or written
}

// Book is the row-level view of one relay document. The zero Book is not engaged:
// its owner reads and writes the single settings row itself.
type Book struct {
	mu            sync.Mutex // guards the fields below; never held over I/O
	store         Store
	head          string
	split         bool // rows are written; false folds them back into head
	migrated      bool // head holds no per-conversation section
	version       int64
	epoch         int64
	invalidateGen int64
	rows          map[string]row // by settings key, head included
	locks         [lockStripes]sync.Mutex
	pruned        bool
	flying        map[string]*inFlight // conversations Unlocked is writing; guarded by its caller's lock
}

func (b *Book) lockFor(key string) *sync.Mutex {
	var h uint32 = 2166136261
	for i := range len(key) {
		h ^= uint32(key[i])
		h *= 16777619
	}
	return &b.locks[h%lockStripes]
}

// Open loads the document into out. engaged false means st holds no rows and none
// are to be written, so the caller reads head itself. With writes off, rows are
// folded back into head here when the store accepts the write.
func (b *Book) Open(ctx context.Context, st any, head string, out any) (rev int64, engaged bool, err error) {
	b.disengage()
	s, ok := st.(Store)
	if !ok {
		return 0, false, nil
	}
	found, err := s.SettingsPrefix(ctx, head+rowInfix)
	if err != nil {
		return 0, false, err
	}
	split := WritesEnabled()
	live := false
	b.mu.Lock()
	prune := !b.pruned
	b.pruned = true
	b.mu.Unlock()
	for key, raw := range found {
		if string(canonical(raw)) != empty {
			live = true
		} else if prune { // tombstones are only removed before the first flush of this process can exist
			_ = s.DeleteSetting(ctx, key) // best effort: a manager in probation may not write yet
		}
	}
	if !split && !live {
		return 0, false, nil
	}
	b.mu.Lock()
	b.store, b.head, b.split = s, head, split
	b.mu.Unlock()
	rev, _, err = b.SettingWithRevision(ctx, head, out)
	if err != nil {
		b.disengage()
		return 0, false, err
	}
	if !split {
		if folded, saved, ferr := b.CompareSettingRevision(ctx, head, rev, out); ferr == nil && saved {
			rev = folded
		}
	}
	return rev, true, nil
}

// Load is Open, falling back to reading the single row when the Book is not engaged.
func (b *Book) Load(ctx context.Context, st any, head string, out any) (rev int64, err error) {
	rev, engaged, err := b.Open(ctx, st, head, out)
	if err != nil || engaged {
		return rev, err
	}
	switch s := st.(type) {
	case reconcile.SettingCASStore:
		rev, _, err = s.SettingWithRevision(ctx, head, out)
	case interface {
		Setting(context.Context, string, any) (bool, error)
	}:
		_, err = s.Setting(ctx, head, out)
	}
	return rev, err
}

func (b *Book) disengage() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.store, b.rows, b.migrated = nil, nil, false
	b.epoch++
}

// Engaged reports whether whole-state reads and writes go through the Book.
func (b *Book) Engaged() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.store != nil
}

// Ready reports whether single conversations may be written on their own.
func (b *Book) Ready() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.store != nil && b.split && b.migrated
}

// Invalidate forgets the cached rows' values after rows were written around the Book, so the next write of
// each compares revisions instead of taking it for unchanged.
func (b *Book) Invalidate() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.version++
	b.invalidateGen++
	for key, r := range b.rows {
		b.rows[key] = row{rev: r.rev}
	}
}

func (b *Book) current() (epoch, version int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.epoch, b.version
}

// SettingWithRevision reads head and every row in one statement snapshot. The
// revision is the Book's own version of that snapshot.
func (b *Book) SettingWithRevision(ctx context.Context, head string, out any) (int64, bool, error) {
	b.mu.Lock()
	s := b.store
	ioEpoch, ioInvGen := b.epoch, b.invalidateGen
	knownBefore := make(map[string]int64, len(b.rows))
	for key, r := range b.rows {
		knownBefore[key] = r.rev
	}
	b.mu.Unlock()
	if s == nil {
		return 0, false, ErrNotReady
	}
	listed, err := s.SettingsPrefix(ctx, head+rowInfix)
	if err != nil {
		return 0, false, err
	}
	raws := map[string]*json.RawMessage{head: new(json.RawMessage)}
	for key := range listed {
		raws[key] = new(json.RawMessage)
	}
	dest := make(map[string]any, len(raws))
	for key, raw := range raws {
		dest[key] = raw
	}
	revs, err := s.SettingsWithRevisions(ctx, dest)
	if err != nil {
		return 0, false, err
	}
	rows := make(map[string]row, len(raws))
	convs := map[string]json.RawMessage{}
	for key, raw := range raws {
		if revs[key] == 0 {
			continue
		}
		rows[key] = row{rev: revs[key], val: canonical(*raw)}
		if conv, ok := strings.CutPrefix(key, head+rowInfix); ok {
			convs[conv] = *raw
		}
	}
	doc, legacy, err := join(rows[head].val, convs)
	if err != nil {
		return 0, false, err
	}
	b.mu.Lock()
	if b.epoch == ioEpoch {
		if b.rows == nil {
			b.rows = make(map[string]row, len(rows))
		}
		for key, r := range rows {
			if b.invalidateGen == ioInvGen {
				b.keep(key, r)
			} else if existing, ok := b.rows[key]; !ok || r.rev > existing.rev {
				b.rows[key] = row{rev: r.rev}
			}
		}
		for key, prevRev := range knownBefore {
			if _, inDB := rows[key]; !inDB {
				if cur, still := b.rows[key]; still && cur.rev == prevRev {
					delete(b.rows, key)
				}
			}
		}
		b.migrated = !legacy
	}
	b.version++
	version := b.version
	b.mu.Unlock()
	if len(rows) == 0 {
		return version, false, nil
	}
	return version, true, json.Unmarshal(doc, out)
}

// plan lists the rows value changes, with the revisions they must still have. Callers hold b.mu.
func (b *Book) plan(value any) (map[string]int64, map[string]any, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, nil, err
	}
	head, convs := canonical(raw), map[string]json.RawMessage{}
	if b.split {
		if head, convs, err = split(head); err != nil {
			return nil, nil, err
		}
	}
	want := map[string][]byte{b.head: head}
	for conv, v := range convs {
		want[b.head+rowInfix+conv] = v
	}
	for key := range b.rows {
		if _, ok := want[key]; !ok {
			want[key] = []byte(empty) // a tombstone, so a late insert cannot revive the row
		}
	}
	expected, values := map[string]int64{}, map[string]any{}
	for key, v := range want {
		if old, ok := b.rows[key]; ok && bytes.Equal(old.val, v) {
			continue
		}
		expected[key], values[key] = b.rows[key].rev, json.RawMessage(v)
	}
	if len(values) == 0 { // still write head: the store's writer fence must see every save
		expected[b.head], values[b.head] = b.rows[b.head].rev, json.RawMessage(head)
	}
	return expected, values, nil
}

// applied records a committed plan and returns the revision the caller holds now.
func (b *Book) applied(revs map[string]int64, values map[string]any) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	for key, v := range values {
		b.keep(key, row{rev: revs[key], val: v.(json.RawMessage)})
	}
	b.version++
	if !b.split { // folded: head alone is the document again
		rev := b.rows[b.head].rev
		b.store, b.rows = nil, nil
		return rev
	}
	b.migrated = true
	return b.version
}

func (b *Book) keep(key string, r row) {
	if b.rows == nil {
		b.rows = map[string]row{}
	}
	existing, ok := b.rows[key]
	if !ok || r.rev > existing.rev || (r.rev == existing.rev && existing.val != nil) {
		b.rows[key] = r
	}
}

// Changes is the multi-row compare-and-set that stores value, for a caller whose
// transaction also writes other tables. done installs the committed revisions.
// ok false means rev is stale.
func (b *Book) Changes(head string, rev int64, value any) (expected map[string]int64, values map[string]any, done func(map[string]int64) int64, ok bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return map[string]int64{head: rev}, map[string]any{head: value},
			func(revs map[string]int64) int64 { return revs[head] }, true, nil
	}
	if rev != b.version {
		return nil, nil, nil, false, nil
	}
	if expected, values, err = b.plan(value); err != nil {
		return nil, nil, nil, false, err
	}
	return expected, values, func(revs map[string]int64) int64 { return b.applied(revs, values) }, true, nil
}

// Values is Changes for an unconditional write by the single writer; Invalidate follows it.
// The rows are remembered, so a later save that leaves one out empties it.
func (b *Book) Values(head string, value any) (map[string]any, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return map[string]any{head: value}, nil
	}
	_, values, err := b.plan(value)
	for key := range values {
		if _, ok := b.rows[key]; !ok {
			b.keep(key, row{})
		}
	}
	return values, err
}

// CompareSettingRevision writes the rows value changes, atomically.
func (b *Book) CompareSettingRevision(ctx context.Context, head string, rev int64, value any) (int64, bool, error) {
	b.mu.Lock()
	s := b.store
	b.mu.Unlock()
	if s == nil {
		return 0, false, ErrNotReady
	}
	expected, values, done, ok, err := b.Changes(head, rev, value)
	if err != nil || !ok {
		return 0, false, err
	}
	var revs map[string]int64
	var saved bool
	if len(values) == 1 {
		for _, key := range slices.Collect(maps.Keys(values)) {
			var next int64
			next, saved, err = s.CompareSettingRevision(ctx, key, expected[key], values[key])
			revs = map[string]int64{key: next}
		}
	} else {
		revs, saved, err = s.CompareSettingsRevisions(ctx, expected, values)
	}
	if err != nil || !saved {
		return 0, false, err
	}
	return done(revs), true, nil
}

// Flush writes one conversation's row without blocking any other conversation.
// snapshot returns the current in-memory section; it is read again after the write
// until the row matches it, so a slower write never leaves an older row behind.
func (b *Book) Flush(ctx context.Context, conv string, snapshot func() (json.RawMessage, bool)) error {
	b.mu.Lock()
	key := b.head + rowInfix + conv
	b.mu.Unlock()
	lock := b.lockFor(key)
	lock.Lock()
	defer lock.Unlock()
	return b.flushLocked(ctx, key, snapshot)
}

func (b *Book) flushLocked(ctx context.Context, key string, snapshot func() (json.RawMessage, bool)) error {
	for range attempts {
		raw, ok := snapshot()
		if !ok {
			return ErrNotReady
		}
		val := canonical(raw)
		b.mu.Lock()
		s := b.store
		old, found := b.rows[key]
		ready := s != nil && b.split && b.migrated
		ioEpoch, ioInvGen := b.epoch, b.invalidateGen
		b.mu.Unlock()
		if !ready {
			return ErrNotReady
		}
		if found && old.val != nil && bytes.Equal(old.val, val) || !found && string(val) == empty {
			return nil
		}
		next, saved, err := s.CompareSettingRevision(ctx, key, old.rev, json.RawMessage(val))
		if err != nil {
			return err
		}
		if !saved {
			var cur json.RawMessage
			if next, _, err = s.SettingWithRevision(ctx, key, &cur); err != nil {
				return err
			}
			val = canonical(cur)
		}
		b.mu.Lock()
		if b.epoch == ioEpoch && b.invalidateGen == ioInvGen {
			if !saved && next == 0 {
				if b.rows[key].rev == old.rev {
					delete(b.rows, key)
				}
			} else {
				b.keep(key, row{rev: next, val: val})
			}
		}
		b.mu.Unlock()
	}
	return ErrConflict
}
