package turnread

import (
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

// SelectBriefInput finds the transcript item that started the work behind a task brief.
// It skips automatic continuations, then accepts an unqueued wake as their origin if
// no newer input started the work. It returns the index, source, and context-stripped
// owner text. The index is -1 when no item qualifies.
func SelectBriefInput(items []proto.Item, stripContext func(string) string) (int, *proto.MessageSource, string) {
	skippedContinuation := false
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		resumedWake := skippedContinuation && it.Wake && !it.Queued
		if !resumedWake && (it.Role != "user" || it.Kind != proto.KindText || it.Task != nil && !it.Wake) {
			continue // a tool result, a picture, a background task's notice inside the turn
		}
		source := prompts.ItemSource(it)
		if source != nil && source.Kind == proto.SourceAutoContinue && !it.Wake {
			skippedContinuation = true
			continue
		}
		if source == nil && it.From == "" && !it.Wake {
			words := stripContext(it.Text)
			if words == "" {
				continue // only context: not what led to anything
			}
			return i, nil, words
		}
		return i, source, ""
	}
	return -1, nil, ""
}
