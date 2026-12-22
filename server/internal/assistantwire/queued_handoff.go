package assistantwire

import "github.com/nwverse/persona/server/internal/proto"

// QueuedHandoff is the durable input for an Inbox handoff admitted before delivery.
type QueuedHandoff struct {
	Item             string        `json:"item"`
	Version          string        `json:"version,omitempty"`
	Text             string        `json:"text"`
	Images           []proto.Image `json:"images,omitempty"`
	Main             bool          `json:"main,omitempty"`
	Session          *SessionRef   `json:"session,omitempty"`
	Title            string        `json:"title,omitempty"`
	MarkDone         bool          `json:"mark_done,omitempty"`
	ReviewGeneration *uint64       `json:"review_generation,omitempty"`
}

// WithoutReviewGeneration returns the request form used for operation deduplication.
func (h *QueuedHandoff) WithoutReviewGeneration() *QueuedHandoff {
	if h == nil {
		return nil
	}
	out := *h
	out.ReviewGeneration = nil
	return &out
}
