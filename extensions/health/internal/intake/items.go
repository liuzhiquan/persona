package intake

import (
	"context"
	"errors"
	"math"
	"slices"
)

// DefaultItemIDs returns the initial visible order. Integration may supply a
// legacy-aware default through Options.DefaultItems; reading items never
// persists the computed default.
func DefaultItemIDs() []ItemID {
	return []ItemID{ItemWater, ItemProtein, ItemActivity, ItemTrends}
}

// ParseStoredItems splits one ordered stored list into known items and unknown
// IDs from a newer catalog. Known duplicates collapse to their first occurrence;
// unknown IDs and their occurrences are retained for the next save.
func ParseStoredItems(stored []ItemID, revision int64) (ItemState, error) {
	if stored == nil || revision < 1 {
		return ItemState{}, ErrInvalidItems
	}
	state := ItemState{Items: []ItemID{}, Unknown: []ItemID{}, Revision: revision, Saved: true}
	seen := make(map[ItemID]bool, len(stored))
	for _, id := range stored {
		if !KnownItem(id) {
			state.Unknown = append(state.Unknown, id)
			continue
		}
		if !seen[id] {
			state.Items = append(state.Items, id)
			seen[id] = true
		}
	}
	return state, nil
}

func normalizeLoadedItems(state ItemState, defaults []ItemID) (ItemState, error) {
	if !state.Saved {
		if state.Revision != 0 {
			return ItemState{}, ErrInvalidItems
		}
		return ItemState{Items: cloneIDs(defaults)}, nil
	}
	if state.Revision < 1 || state.Items == nil {
		return ItemState{}, ErrInvalidItems
	}
	seen := make(map[ItemID]bool, len(state.Items))
	known := make([]ItemID, 0, len(state.Items))
	for _, id := range state.Items {
		if !KnownItem(id) {
			// A store adapter may return the raw list in Items. Move the value to
			// Unknown rather than dropping it.
			state.Unknown = append(state.Unknown, id)
			continue
		}
		if !seen[id] {
			known = append(known, id)
			seen[id] = true
		}
	}
	state.Items = known
	return state, nil
}

func validateRequestedItems(items []ItemID) error {
	if items == nil || len(items) > len(Catalog) {
		return ErrInvalidItems
	}
	seen := make(map[ItemID]bool, len(items))
	for _, id := range items {
		if seen[id] || !KnownItem(id) {
			return ErrInvalidItems
		}
		seen[id] = true
	}
	return nil
}

// Items returns the ordered configuration without writing a default record.
func (in *Intake) Items(ctx context.Context) (ItemState, error) {
	if in.store == nil {
		return ItemState{}, ErrUnavailable
	}
	state, err := in.store.LoadItems(ctx)
	if err != nil {
		return ItemState{}, err
	}
	return normalizeLoadedItems(state, in.defaultItems)
}

// SaveItems replaces the known order while preserving unknown IDs. The expected
// revision comes from the rendered page or an API caller; a stale save returns
// *RevisionConflict carrying the current configuration.
func (in *Intake) SaveItems(ctx context.Context, expected int64, requested []ItemID) (ItemState, error) {
	if err := validateRequestedItems(requested); err != nil {
		return ItemState{}, err
	}
	if expected < 0 {
		return ItemState{}, ErrInvalidItems
	}
	if in.store == nil {
		return ItemState{}, ErrUnavailable
	}

	in.commandMu.Lock()
	defer in.commandMu.Unlock()
	in.sendMu.Lock()
	defer in.sendMu.Unlock()

	current, err := in.Items(ctx)
	if err != nil {
		return ItemState{}, err
	}
	if current.Revision == math.MaxInt64 {
		return ItemState{}, errors.New("health intake: items revision exhausted")
	}
	if expected != current.Revision {
		return ItemState{}, &RevisionConflict{Current: current}
	}
	next := current
	next.Items = cloneIDs(requested)
	next.Saved = true
	saved, err := in.store.SaveItems(ctx, expected, next)
	if errors.Is(err, ErrRevisionConflict) {
		latest, readErr := in.Items(ctx)
		if readErr != nil {
			return ItemState{}, readErr
		}
		return ItemState{}, &RevisionConflict{Current: latest}
	}
	if err != nil {
		return ItemState{}, err
	}
	saved, err = normalizeLoadedItems(saved, in.defaultItems)
	if err != nil {
		return ItemState{}, err
	}
	if !slices.Contains(saved.Items, ItemWater) {
		if err := in.clearPendingReminder(ctx, ReasonNone); err != nil {
			return ItemState{}, err
		}
	}
	in.wakeScheduler()
	return saved, nil
}

func moveItem(items []ItemID, id ItemID, delta int) []ItemID {
	out := cloneIDs(items)
	i := slices.Index(out, id)
	if i < 0 {
		return out
	}
	j := i + delta
	if j < 0 || j >= len(out) {
		return out
	}
	out[i], out[j] = out[j], out[i]
	return out
}
