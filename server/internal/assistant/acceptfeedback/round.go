// Package acceptfeedback holds the deterministic identity and persisted recovery shape of one owner feedback round on
// a user_check task, so same-round retries reuse one pipeline operation, decision record and feed item.
//
//persona:layer library
package acceptfeedback

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/cardanswer"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// Round is the persisted recovery state of one user_check feedback round.
type Round = round

type round struct {
	AskedAt  time.Time `json:"asked_at"`
	At       time.Time `json:"at"`
	Text     string    `json:"text"`
	FeedText string    `json:"feed_text,omitempty"`
	Relay    string    `json:"relay,omitempty"`
	Answer   string    `json:"answer,omitempty"`
}

// Pending returns a copy of the feedback round still awaiting completion, or nil.
func Pending(askedAt, acceptedAt time.Time, round *Round) *Round {
	if round == nil || askedAt.IsZero() || !round.AskedAt.Equal(askedAt) || !acceptedAt.IsZero() {
		return nil
	}
	out := *round
	return &out
}

// Key identifies one owner feedback operation for the same acceptance round.
func Key(id string, askedAt time.Time) string {
	return "accept-feedback:" + id + ":" + askedAt.UTC().Format(time.RFC3339Nano)
}

// FeedID is deterministic for a round so resuming a partially written feedback yields one feed item.
func FeedID(key string) string {
	sum := sha256.Sum256([]byte("feed\x00" + key))
	return "feed_" + hex.EncodeToString(sum[:8])
}

// Body is the routed feed body for the round.
func Body(round Round) map[string]string {
	body := map[string]string{"text": cmp.Or(round.FeedText, round.Text)}
	if round.Relay != "" {
		body["relay"] = round.Relay
		if short := textfmt.ClipRunes(textfmt.OneLine(round.Answer), cardanswer.LineMax); short != "" {
			body["answer"] = short
		}
	}
	return body
}
