// Selection of the owner's message a relay quote names: the current turn, a
// message or passage id, or the owner's exact words. The transcript items and
// errors are shared; the root supplies only how its brief request is read and
// modified and how a candidate is extracted from an item.
//
//persona:layer library
package relayfold

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/proto"
)

// ErrPrivateQuote refuses to copy words spoken in a private meeting.
var ErrPrivateQuote = errors.New("not sent: the user asked privately during a meeting. Their words stay in this conversation. Do not copy them into text either")

// quoteOps are the root's request and candidate projections. Fields are unexported so the generic adapter adds no
// exported-field record; NewQuoteSelector fills them.
type quoteOps[R any] struct {
	candidate     func(ctx context.Context, self string, it proto.Item) (R, bool)
	reference     func(R) string
	text          func(R) string
	truncated     func(R) bool
	part          func(R) bool
	messageID     func(R) string
	conversation  func(R) string
	setExcerpt    func(R, string, string)
	privateWords  func(proto.Item) string
	preview       func(string) string
	privatePrefix string
	minWords      int
}

// QuoteSelector performs the three quote selection modes over transcript items.
type QuoteSelector[R any] = quoteOps[R]

// NewQuoteSelector builds the selection adapter for one brief request type.
func NewQuoteSelector[R any](
	candidate func(context.Context, string, proto.Item) (R, bool),
	reference, text func(R) string, truncated, part func(R) bool, messageID, conversation func(R) string,
	setExcerpt func(R, string, string), privateWords func(proto.Item) string,
	preview func(string) string, privatePrefix string, minWords int,
) *QuoteSelector[R] {
	return &quoteOps[R]{candidate: candidate, reference: reference, text: text, truncated: truncated, part: part,
		messageID: messageID, conversation: conversation, setExcerpt: setExcerpt, privateWords: privateWords,
		preview: preview, privatePrefix: privatePrefix, minWords: minWords}
}

// InTurn selects the one user message or received quote in the current turn.
func (q *quoteOps[R]) InTurn(ctx context.Context, self string, items []proto.Item) (R, error) {
	var zero R
	// A wake resumes the preceding turn. If its actual start fell outside the page, queued inputs alone prove nothing.
	start := len(items)
	for i, it := range slices.Backward(items) {
		if it.Role == "user" && it.Kind == proto.KindText && !it.Queued && it.Task == nil && !it.Wake {
			start = i
			break
		}
	}
	if start == len(items) {
		return zero, errors.New("not sent: the start of this turn is outside the transcript page. Put the user's exact words in quote, or send without quote")
	}
	var choices []R
	var private bool
	for _, it := range items[start:] {
		if strings.HasPrefix(it.ClientMsgID, q.privatePrefix) {
			private = true
			continue
		}
		if candidate, ok := q.candidate(ctx, self, it); ok {
			choices = append(choices, candidate)
		}
	}
	switch len(choices) {
	case 0:
		if private {
			return zero, ErrPrivateQuote
		}
		return zero, errors.New("not sent: the user wrote nothing in this turn to quote. To pass on an earlier request, put the user's exact words in quote, or send without quote")
	case 1:
		return choices[0], nil
	default:
		var msg strings.Builder
		msg.WriteString("not sent: more than one user message or received quote in this turn. To select one, copy the id on the left into quote. The text on the right is a preview:")
		for _, choice := range choices {
			fmt.Fprintf(&msg, "\n%s: %s", q.reference(choice), q.preview(q.text(choice)))
		}
		return zero, errors.New(msg.String())
	}
}

// ByIDOrWords resolves every kind of id first, then an exact-words passage match.
func (q *quoteOps[R]) ByIDOrWords(ctx context.Context, self string, items []proto.Item, selector string) (R, error) {
	var zero R
	var candidates []R
	var private []string
	var passageSource bool
	for _, it := range slices.Backward(items) {
		if strings.HasPrefix(it.ClientMsgID, q.privatePrefix) {
			if it.ID == selector {
				return zero, ErrPrivateQuote
			}
			private = append(private, q.privateWords(it))
			continue
		}
		candidate, ok := q.candidate(ctx, self, it)
		if it.ID == selector && !ok {
			return zero, errors.New("not sent: that item is neither a message the user wrote nor a verified quote this conversation received. Use the user's exact words, or send without quote")
		}
		if ok {
			if q.reference(candidate) == selector || (!q.part(candidate) && it.ID == selector) {
				return candidate, nil
			}
			if q.part(candidate) && (q.messageID(candidate) == selector || it.ID == selector) {
				passageSource = true // keep looking for the whole message, even behind a newer passage
			}
			candidates = append(candidates, candidate)
		}
	}
	if passageSource {
		return zero, errors.New("not sent: this conversation received a passage. Select its own quote reference or the exact words of the passage, or send without quote")
	}
	words := foldWords(selector)
	if utf8.RuneCountInString(words) >= q.minWords {
		for _, candidate := range candidates {
			if excerpt := QuoteExcerpt(q.text(candidate), words); excerpt != "" {
				if excerpt != q.text(candidate) || q.truncated(candidate) {
					partRef := fmt.Sprintf("%s.part-%x", q.messageID(candidate),
						sha256.Sum256([]byte(q.conversation(candidate)+"\x00"+excerpt)))
					q.setExcerpt(candidate, excerpt, partRef)
				}
				return candidate, nil
			}
		}
		for _, text := range private {
			if QuoteExcerpt(text, words) != "" {
				return zero, ErrPrivateQuote
			}
		}
	}
	return zero, errors.New("not sent: no matching user message or verified quote in the last ten turns. Use its id or at least four characters of the user's exact words, or send without quote")
}

func foldWords(s string) string { return strings.Join(strings.Fields(s), " ") }
