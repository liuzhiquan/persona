package assistant

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/assistant/autonomy"
	dc "github.com/nwverse/persona/server/internal/assistant/dispatch/dispatchcontrol"
	"github.com/nwverse/persona/server/internal/assistant/relayfold"
	"github.com/nwverse/persona/server/internal/assistant/urgentcall"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

// The owner's words across a relay (#3822, docs/assistant/unified-entry.md "Briefs"). A brief records the owner's
// message verbatim only when they spoke in the conversation that hands the work out. When the main conversation passes
// their request on to a leader, the leader's brief would only say a conversation started it. conversation_send and
// conversation_new can therefore carry one of the owner's messages (quote): the hub reads it from the sending
// conversation's own transcript, checks the owner wrote it there (or that the sender received it as a verified quote
// itself, so it passes on), and keeps what it verified. The receiver gets the text in a block after the relay context
// (prompts.RelayQuote); when it hands out work right after, briefOrigin takes the request from what the hub kept, by
// the sender and the id in that block, never from the text a model wrote.
const (
	quoteLatest    = "latest" // quote: the one owner request in the current turn
	quoteTurns     = 10       // turns of the sender's transcript read for it
	relayQuotesKey = relayfold.RelayQuotesKey
	quoteMemory    = relayfold.QuoteMemory
	quotesKept     = relayfold.QuotesKept
)

// relayRequest carries the brief fields and the identifier the receiver can pass on. A part's reference
// covers its complete source text, even when the quote kept or queued for delivery is clipped.
type relayRequest struct {
	BriefRequest
	PartRef string `json:"part_ref,omitempty"`
}

func (q *relayRequest) reference() string {
	if q.Part {
		return q.PartRef
	}
	return q.MessageID
}

// relayQuote is the persisted verified-quote record; its wire shape lives in relayfold.
type relayQuote = relayfold.QuoteRecord[BriefRequest]

// quoteBook keeps the verified quotes by sender and id.
type quoteBook = relayfold.QuoteBook[BriefRequest]

func quoteRef(from, id string) string { return relayfold.QuoteRef(from, id) }

// ownerRequest is the owner's message as a brief keeps it: the text verbatim, cut at briefRequestMax.
func ownerRequest(text string, at time.Time, conversation, id string) *BriefRequest {
	req := &BriefRequest{Text: text, At: at.UTC(), Conversation: conversation, MessageID: id}
	req.limitText()
	return req
}

func (req *BriefRequest) limitText() {
	if utf8.RuneCountInString(req.Text) > briefRequestMax {
		req.Text, req.Truncated = string([]rune(req.Text)[:briefRequestMax]), true
	}
}

// verifiedQuote reads only what the manager kept for this sender and block reference.
func (s *Service) verifiedQuote(ctx context.Context, from, id string) *relayRequest {
	req, ok := s.quotes.Verified(ctx, from, id, func(q BriefRequest) BriefRequest {
		q.Via = slices.Clone(q.Via)
		return q
	})
	if !ok {
		return nil
	}
	out := &relayRequest{BriefRequest: req}
	if out.Part {
		out.PartRef = id
	}
	return out
}

// keepQuote saves a quote conversation from is sending, before it goes: a receiver that plans at once finds it.
func (s *Service) keepQuote(ctx context.Context, from string, req relayRequest) {
	s.quotes.Keep(ctx, from, req.reference(), req.BriefRequest)
}

// supersedeQuotes marks cached quotes pointing at messages truncated by a rewind or in-place edit
// so subsequent relays cannot pass replaced text downstream, without mutating existing task briefs
// or to-do decisions (#18238).
func (s *Service) supersedeQuotes(ctx context.Context, conversation string, truncatedIDs []string) {
	if conversation == "" || len(truncatedIDs) == 0 {
		return
	}
	cut := make(map[string]bool, len(truncatedIDs))
	for _, id := range truncatedIDs {
		if id != "" {
			cut[id] = true
			if _, raw, prefixed := proto.ParseSegmentItemID(id); prefixed && raw != "" {
				cut[raw] = true
			}
		}
	}
	if len(cut) == 0 {
		return
	}
	s.quotes.Supersede(ctx, func(q BriefRequest) bool {
		return q.Conversation == conversation && cut[q.MessageID]
	})
}

// receivedQuote is the verified quote a relay item in a conversation carries: the sender (its source) and the id in
// its quote block (prompts.ParseRelayQuoteID) name what the hub kept. nil for any other item.
func (s *Service) receivedQuote(ctx context.Context, it proto.Item, src *proto.MessageSource) *relayRequest {
	if src == nil || src.Kind != proto.SourceConversation {
		return nil
	}
	return s.verifiedQuote(ctx, src.ConversationID, prompts.ParseRelayQuoteID(it.Text))
}

// resolveQuote verifies a turn-relative choice, a message id or the owner's exact words before relay admission.
func (s *Service) resolveQuote(ctx context.Context, self, quote string) (*relayRequest, error) {
	quote = strings.TrimSpace(quote)
	if quote == "" {
		return nil, nil
	}
	machine := s.settings(ctx).MachineID
	if s.justMeNow(machine, self) {
		return nil, relayfold.ErrPrivateQuote
	}
	var res struct {
		Items []proto.Item `json:"items"`
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if quote == quoteLatest {
		// Codex pages give a steered message the same shape as an opening message. An explicit
		// selection works even when the start of the turn is outside the page.
		row, known := s.session(cctx, machine, self)
		if !known || row.Agent == "codex" {
			return nil, errors.New("not sent: this transcript does not identify the start of the current turn. Use the message id or the user's exact words in quote, or send without quote")
		}
	}
	if err := s.call(cctx, machine, DeviceSessionItems,
		map[string]any{"session_id": self, "turns": quoteTurns, "lazy_images": true}, &res); err != nil {
		return nil, fmt.Errorf("not sent: this conversation could not be read to find the user's message to quote (%v). Send it again without quote", err)
	}
	// The node read may have been in flight when the current turn became private.
	if s.justMeNow(machine, self) {
		return nil, relayfold.ErrPrivateQuote
	}
	var req *relayRequest
	var err error
	if quote == quoteLatest {
		req, err = s.quoteInTurn(ctx, self, res.Items)
	} else {
		req, err = s.quoteByIDOrWords(ctx, self, res.Items, quote)
	}
	if err != nil {
		return nil, err
	}
	req.limitText()
	if !slices.Contains(req.Via, self) {
		req.Via = append(req.Via, self)
	}
	return req, nil
}

func (s *Service) quoteCandidate(ctx context.Context, self string, it proto.Item) *relayRequest {
	if it.Role != "user" || it.Kind != proto.KindText || it.Task != nil || it.Wake {
		return nil
	}
	if words := dc.OwnerMessageText(it, stripContext); words != "" {
		// Keep the full text available for selection. Only the selected words are clipped for the brief.
		return &relayRequest{BriefRequest: BriefRequest{Text: words, At: it.TS.UTC(), Conversation: self, MessageID: it.ID}}
	}
	return s.receivedQuote(ctx, it, prompts.ItemSource(it))
}

// quoteSelector adapts the brief request to the pure transcript selection rules.
func (s *Service) quoteSelector() *relayfold.QuoteSelector[*relayRequest] {
	return relayfold.NewQuoteSelector[*relayRequest](
		func(ctx context.Context, self string, it proto.Item) (*relayRequest, bool) {
			q := s.quoteCandidate(ctx, self, it)
			return q, q != nil
		},
		func(q *relayRequest) string { return q.reference() },
		func(q *relayRequest) string { return q.Text },
		func(q *relayRequest) bool { return q.Truncated },
		func(q *relayRequest) bool { return q.Part },
		func(q *relayRequest) string { return q.MessageID },
		func(q *relayRequest) string { return q.Conversation },
		func(q *relayRequest, excerpt, partRef string) {
			q.Part, q.Truncated = true, false
			q.PartRef = partRef
			q.Text = excerpt
		},
		func(it proto.Item) string { return dc.OwnerMessageText(it, stripContext) },
		func(text string) string { return clip(oneLine(text), 60) },
		justMeMsgPrefix, urgentcall.QuoteMin,
	)
}

func (s *Service) quoteInTurn(ctx context.Context, self string, items []proto.Item) (*relayRequest, error) {
	return s.quoteSelector().InTurn(ctx, self, items)
}

func (s *Service) quoteByIDOrWords(ctx context.Context, self string, items []proto.Item, selector string) (*relayRequest, error) {
	return s.quoteSelector().ByIDOrWords(ctx, self, items, selector)
}

// quoteExcerpt keeps the task-decision call sites short; the rule lives in relayfold.
func quoteExcerpt(text, words string) string { return relayfold.QuoteExcerpt(text, words) }

// quoteWords is what a relayed quote needs to say where and when the owner wrote it without an id: the title book,
// which conversation is the main one, the owner's zone and their language. Whoever reads the receiving chat reads
// that line (the card audit's P6, the owner 2026-12-06). The zero value names no conversation and reads UTC in
// Chinese.
type quoteWords struct {
	titles  map[string]shownTitle
	main    string
	zone    *time.Location
	lang    string // answerLanguage: "" Chinese, "English", "日本語"
	maxHops int    // the relay hop limit the receiver is told (autonomy.RelayMaxHops); 0: relayMaxHops
}

// quoteWords is how a relay carrying quote says its where and when; without one there is nothing to say.
func (s *Service) quoteWords(ctx context.Context, quote *relayRequest) quoteWords {
	if quote == nil {
		return quoteWords{maxHops: autonomy.RelayMaxHops(s.settings(ctx).OrchestrationPolicy, relayMaxHops)}
	}
	titles, _ := s.conversationTitles()
	return quoteWords{titles: titles, main: s.settings(ctx).Main, zone: s.location(ctx),
		lang: answerLanguage(s.hello(ctx).Locale), maxHops: autonomy.RelayMaxHops(s.settings(ctx).OrchestrationPolicy, relayMaxHops)}
}

// said is where the owner wrote it: the main conversation, which each language names itself, else the conversation's
// own name. Neither, and the line leaves the place out, because an id tells whoever reads the chat nothing.
// The pure naming rule lives in relayfold.QuotePlaceName (#34788, Lane C); this is the root forwarder.
func (w quoteWords) said(id string) (name string, main bool) {
	return relayfold.QuotePlaceName(id, w.main, w.titles[id].title)
}

// when is the moment the owner wrote it on their own clock; the template writes it out in their language.
// The zone conversion rule lives in relayfold.QuoteTime (#34788, Lane C).
func (w quoteWords) when(at time.Time) time.Time {
	return relayfold.QuoteTime(at, w.zone)
}

// relayQuoteOf is the quote as the receiver reads it (assistant/relay.md).
func relayQuoteOf(req *relayRequest, w quoteWords) *prompts.RelayQuote {
	if req == nil {
		return nil
	}
	name, main := w.said(req.Conversation)
	return &prompts.RelayQuote{ID: req.reference(), Part: req.Part, At: w.when(req.At),
		Conversation: name, Main: main, Text: req.Text}
}
