package inboxreconcile

import (
	"errors"
	"fmt"
	"strings"
	"time"

	w "github.com/nwverse/persona/server/internal/assistantwire"
)

// ReviewTurn binds the supervisor's reply to one grant, including after reopen.
func ReviewTurn(r *w.InboxExternalReview) string {
	return fmt.Sprintf("external:%d:%s", r.Generation, r.EventKey)
}

// MatchesReview validates the current item and the exclusive deadline under the book lock.
func MatchesReview(r *w.InboxExternalReview, event, cursor string, gen uint64, now time.Time) bool {
	return r != nil && event != "" && r.EventKey == event && r.SourceCursor == cursor && r.Generation == gen && now.Before(r.DeadlineAt)
}

// CheckReviewDecision authorizes only the resolved supervisor. An owner's acknowledgement
// establishes intent to follow up and cannot itself discharge a request.
func CheckReviewDecision(r *w.InboxExternalReview, machine, session, turn string, conclude bool, summary, recap, note string, urgent, ownerOK, needsSummary bool) error {
	switch {
	case r == nil || machine == "" || machine != r.MachineID || session == "" || r.SessionID != session:
		return errors.New("only the assigned Inbox supervisor can submit this review")
	case turn != ReviewTurn(r):
		return errors.New("use the processing_turn from the current Inbox review")
	case conclude && urgent:
		return errors.New("an urgent item needs the owner's decision. Submit an actionable suggestion or recap")
	case conclude && ownerOK:
		return errors.New("the owner's OK means they intend to follow up. Leave the item open")
	case strings.TrimSpace(summary) == "" && strings.TrimSpace(recap) == "":
		if conclude && needsSummary {
			return errors.New("summarize how the incoming request was resolved before concluding")
		}
		if strings.TrimSpace(note) == "" {
			return errors.New("explain the review in summary, note or recap")
		}
	}
	return nil
}
