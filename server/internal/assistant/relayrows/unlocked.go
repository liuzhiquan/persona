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
// persisted follows what is being written, so a concurrent whole-state merge sees
// later removals; a row that was not written gets its old persisted entries back.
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
	epoch, done := b.Epoch(), 0
	mu.Unlock()
	defer func() {
		mu.Lock()
		if err != nil && b.Epoch() == epoch {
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
			if b.Epoch() != epoch {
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
