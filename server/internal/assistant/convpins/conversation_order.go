package convpins

import (
	"errors"
	"strings"
)

// ConversationOrderMax bounds a manual conversation order.
const ConversationOrderMax = 10000

// NormalizeConversationOrder validates and deduplicates a manual conversation order. A manual order is display
// data, not a conversation roster: valid ids are kept even when the current reader cannot list that conversation, so
// a later client with a wider roster can still show the rows without losing their places.
func NormalizeConversationOrder(in []string, validSessionID func(string) bool) ([]string, error) {
	if len(in) > ConversationOrderMax {
		return nil, errors.New("too many conversations in manual order")
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if !validSessionID(id) {
			return nil, errors.New("invalid conversation id in manual order")
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}
