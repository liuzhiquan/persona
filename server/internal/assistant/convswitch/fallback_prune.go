package convswitch

import (
	"slices"
	"time"
)

// LimitFallbackKeep is how long a finished fallback and its restore stay in the switch state.
const LimitFallbackKeep = 7 * 24 * time.Hour

// PruneLimitFallbacks forgets finished fallbacks older than LimitFallbackKeep, with their restores once those
// settled. A batch someone asked for is never pruned here.
func PruneLimitFallbacks(state *ConversationSwitchState, now time.Time) bool {
	old := map[string]bool{}
	for _, b := range state.Batches {
		if b.Fallback != nil && b.Fallback.Done && now.Sub(b.CreatedAt) > LimitFallbackKeep {
			old[b.ID] = true
		}
	}
	if len(old) == 0 {
		return false
	}
	settled := func(b ConversationSwitchBatch) bool {
		for _, item := range b.Items {
			if item.Outcome != Switched && item.Outcome != Refused {
				return false
			}
		}
		return true
	}
	before := len(state.Batches)
	state.Batches = slices.DeleteFunc(state.Batches, func(b ConversationSwitchBatch) bool {
		if b.RestoreOf != "" && old[b.RestoreOf] {
			return settled(b)
		}
		return old[b.ID] && !restorePending(*state, b.ID, settled)
	})
	return len(state.Batches) != before
}

// restorePending reports whether the batch restoring id is still under way; it is kept, and so is the fallback it
// restores.
func restorePending(state ConversationSwitchState, id string, settled func(ConversationSwitchBatch) bool) bool {
	for _, b := range state.Batches {
		if b.RestoreOf == id && !settled(b) {
			return true
		}
	}
	return false
}
