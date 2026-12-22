package relayrows

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"sync"
)

// Unlocked writes the rows of convs with mu released over the I/O. The caller
// holds mu, which guards live and persisted, and holds it again on return.
// persisted follows what is being written, and KeepInFlight keeps a concurrent
// whole-state merge from taking the unwritten row for a removal; a row that was
// not written gets its old persisted entries back.
func (b *Book) Unlocked(ctx context.Context, mu sync.Locker, live, persisted any, convs ...string) (err error) {
	if !b.Ready() {
		return ErrNotReady
	}
	convs = slices.Compact(slices.Sorted(slices.Values(convs)))
	convs = slices.DeleteFunc(convs, func(c string) bool { return c == "" })
	before := reflect.New(reflect.TypeOf(persisted).Elem()).Interface()
	for _, conv := range convs {
		if err := copyConversation(before, persisted, conv); err != nil {
			return err
		}
	}
	epoch, version := b.current()
	done := 0
	if b.flying == nil {
		b.flying = map[string]int{}
	}
	for _, conv := range convs {
		b.flying[conv]++
	}
	mu.Unlock()
	defer func() {
		mu.Lock()
		for _, conv := range convs {
			if b.flying[conv]--; b.flying[conv] == 0 {
				delete(b.flying, conv)
			}
		}
		nowEpoch, nowVersion := b.current()
		switch {
		case err == nil:
		case nowEpoch != epoch:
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
			if b.epochNow() != epoch {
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

// KeepInFlight makes fresh, a reread of the stored state, hold what Unlocked is about to store: live's entries
// for each conversation being written. Callers hold the lock they gave Unlocked.
func (b *Book) KeepInFlight(fresh, live any) {
	for conv := range b.flying {
		_ = copyConversation(fresh, live, conv) // live is what a save marshals anyway
	}
}
