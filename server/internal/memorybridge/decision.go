package memorybridge

import (
	"strings"
	"time"
)

// Decision is one authoritative resolved topic. NewDecision validates the
// identity and text; the struct's unexported fields keep callers from forging a
// space grant or hub-verified provenance.
type Decision struct {
	grant         SpaceGrant
	topicID       string
	title         string
	resolution    string
	ownerQuote    string
	ownerVerified bool
	recordedAt    time.Time
}

// NewDecision binds a topic resolution to an authorized space grant.
// ownerVerified may be true only when the request was an own full device and
// ownerQuote is the owner's submitted resolution. Delayed/pre-compaction
// batches pass false because no new direct owner turn proves them.
func NewDecision(grant SpaceGrant, topicID, title, resolution, ownerQuote string, ownerVerified bool, recordedAt time.Time) (Decision, error) {
	if !grant.valid || strings.TrimSpace(topicID) == "" || strings.TrimSpace(resolution) == "" || recordedAt.IsZero() {
		return Decision{}, ErrInvalidDecision
	}
	if oneLine(resolution, 240) == "" || oneLine(title, 120) == "" {
		return Decision{}, ErrInvalidDecision
	}
	if ownerVerified && oneLine(ownerQuote, 240) == "" {
		return Decision{}, ErrOwnerQuoteRequired
	}
	return Decision{
		grant:         grant,
		topicID:       strings.TrimSpace(topicID),
		title:         title,
		resolution:    resolution,
		ownerQuote:    ownerQuote,
		ownerVerified: ownerVerified,
		recordedAt:    recordedAt.UTC(),
	}, nil
}

func (d Decision) proposition() string {
	return oneLine(d.resolution, 240)
}

func (d Decision) topic() string {
	return oneLine(d.title, 120)
}

func (d Decision) eventKey() string {
	// The sent proposition is the target: changes beyond the bytes the
	// platform sends do not create a second ledger event for the same decision.
	return "memdec_" + digest(d.grant.conversationID, d.topicID, "confirmed_decision", d.proposition())
}

func (d Decision) sourceRef() string {
	return topicSourceRef(d.topicID)
}
