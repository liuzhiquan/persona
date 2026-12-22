package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/task/taskapp"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/db"
)

type externalInboxStore interface {
	taskapp.ExternalSweepStore
	ConfiguredExternalRefs(context.Context, []assistantwire.ExternalRef) ([]assistantwire.ExternalRef, error)
	taskapp.ExternalRouteReader
	ClaimExternalWatchHit(context.Context, assistantwire.ExternalWatchID, string, time.Time) (assistantwire.ExternalWatch, bool, error)
	ReleaseExternalWatchHit(context.Context, assistantwire.ExternalWatchID, string, time.Time) error
	SaveExternalInboxItems(context.Context, []db.InboxRow, []assistantwire.ExternalInboxEvent, time.Time) error
	ClaimLegacyExternalInbox(context.Context, []assistantwire.ExternalInboxEvent, string, time.Time) (bool, error)
	LoadExternalInboxItem(context.Context, assistantwire.ExternalInboxItemID) (json.RawMessage, error)
}

func (s *Service) externalInboxDB() externalInboxStore {
	store, _ := s.store().(externalInboxStore)
	return store
}

// externallyRouted reserves this source version for scoped routing. Inbox
// display and owner actions can still operate on it.
func (it *InboxItem) externallyRouted() bool {
	return it.Last != "" && (it.ExternalRouteOf == it.Last || it.externalChecking)
}

func (it *InboxItem) commandFYI() bool {
	return it.Source == "command" && !it.Urgent && (it.Tier == TierFYI || it.Connector != nil && it.Connector.RuleTier == TierFYI)
}

func (b *inboxBook) captureExternalInbox(it *InboxItem, sourceEvent []string) {
	if c := it.Connector; c != nil && c.Oncall != nil && c.Oncall.Severity == connectorwire.OncallSeverityP0 {
		it.Urgent, it.Tier = true, TierAction
		b.explainExternalAction(it)
	}
	if it.commandFYI() {
		return // The command filter has already settled this record.
	}
	if !b.externalCapture || len(it.ExternalPath) == 0 || !it.open() || it.Read || it.Kind == "bot_handoff" {
		return
	}
	if captured := externalInboxEvents(it, inboxExternalUpdate(it), sourceEvent); len(captured) != 0 {
		it.externalMoves = append(it.externalMoves, captured...)
		it.externalChecking = true
	}
}

func (b *inboxBook) captureTerminalExternalInbox(it *InboxItem, ref assistantwire.ExternalRef, state assistantwire.ExternalEntityState, cursor string) bool {
	if !b.externalCapture || it == nil || len(it.ExternalPath) == 0 || !state.IsTerminal() ||
		it.VisibilityExcluded || b.mutedBy(it) != nil || it.Kind == "bot_handoff" {
		return false
	}
	ev := inboxExternalUpdate(it)
	ev.EntityState = state
	ev.WatchOnly = true
	if captured := externalInboxEvents(it, ev, []string{terminalEventID(state, cursor, ref)}); len(captured) != 0 {
		it.externalMoves = append(it.externalMoves, captured...)
		it.externalChecking = true
		return true
	}
	return false
}

func inboxExternalUpdate(it *InboxItem) assistantwire.ExternalInboxEvent {
	event := assistantwire.ExternalInboxEvent{
		Path: it.ExternalPath, InboxID: assistantwire.ExternalInboxItemID(it.ID), Cursor: it.Last,
		Title: cleanExternalText(it.Title, 120), Summary: cleanExternalText(it.Preview, 600), Kind: assistantwire.ExternalEventKind(cleanExternalText(it.Kind, 64)),
		Payload: inboxEventBody(it),
		Senders: []string{cleanExternalText(it.Sender, 256)},
	}
	if it.lastText != "" && it.lastTextOf == it.Last { // never an earlier message's text with a newer one's event
		event.Body = it.lastText
	}
	if len(event.Path) > 0 {
		event.Ref = event.Path[0]
	}
	if _, st, ok := extractItemTerminalState(it); ok {
		event.EntityState = st
	}
	event.URL = taskapp.SourceURL(sourceLink(it).URL)
	if it.Connector != nil {
		if event.URL == "" {
			event.URL = taskapp.SourceURL(it.Connector.OpenURL)
		}
		event.Senders = append(event.Senders, cleanExternalText(inboxExternalTag(it.Connector.Tags, connector.TagSender), 256))
		if refURL := inboxExternalTag(it.Connector.Tags, connector.TagExternalObject); refURL != "" {
			event.URL = taskapp.SourceURL(refURL)
		}
	}
	if it.Mail != nil {
		event.Senders = append(event.Senders, cleanExternalText(it.Mail.From.Email, 256))
	}
	ownerMentioned := it.lastMentioned && it.lastTextOf == it.Last
	if it.Lark != nil {
		event.Senders = append(event.Senders, cleanExternalText(it.Lark.SenderID, 256))
		ownerMentioned = ownerMentioned || it.Lark.AtMe
	}
	event.Mentions = taskapp.ExternalEventMentions(ownerMentioned, it.Lark != nil && it.Lark.AtAll, it.Kind)
	return event
}

// Both forwarding paths claim the same provider event, even when it arrived in
// a different Inbox row or was collected at a new cursor.
func externalInboxEvents(it *InboxItem, event assistantwire.ExternalInboxEvent, ids []string) []assistantwire.ExternalInboxEvent {
	if len(ids) == 0 {
		ids = inboxExternalEventIDs(it)
	}
	return taskapp.BuildExternalInboxEvents(it.ExternalPath, it.Mail != nil, it.Kind, event, ids, namedClientID)
}

func (s *Service) claimLegacyExternalInbox(ctx context.Context, snap InboxItem, todo string) (bool, error) {
	store := s.externalInboxDB()
	if store == nil {
		return true, nil
	}
	s.inbox.backfillExternalPath(&snap)
	events := externalInboxEvents(&snap, assistantwire.ExternalInboxEvent{}, nil)
	if len(events) == 0 {
		return true, nil
	}
	owner := namedClientID("legacy Inbox forward\n" + snap.ID + "\n" + snap.Last + "\n" + todo)
	return store.ClaimLegacyExternalInbox(ctx, events, owner, time.Now().UTC())
}

func (b *inboxBook) backfillExternalPath(snap *InboxItem) {
	// Old Inbox rows predate external_path. Reconstruct it from the same
	// connector metadata used on collection, without interpreting message text.
	if len(snap.ExternalPath) == 0 {
		var thing connector.InboxThing
		if conn := snap.Connector; conn != nil {
			thing = connector.InboxThing{Thread: conn.Thread, URL: conn.URL, OpenURL: conn.OpenURL, Tags: conn.Tags}
		}
		if snap.Group != nil {
			thing.Thread = snap.Group.Thread
		}
		b.setConnectorExternalPath(snap, thing)
	}
}

const inboxLastTextMax = 4000 // InboxThing.LastText's limit in docs/protocol/connector-protocol.md

func cleanExternalText(text string, limit int) string {
	return clip(oneLine(strings.ReplaceAll(text, "\x00", "")), limit)
}

// prepareExternalInbox checks opt-in in bulk before publishing the batch. The source
// snapshot is held out of the old automatic paths while that decision is pending.
func (s *Service) prepareExternalInbox(ctx context.Context, changed []*InboxItem) {
	store := s.externalInboxDB()
	if store == nil {
		return
	}
	b := &s.inbox
	refs := map[assistantwire.ExternalRef]bool{}
	b.mu.Lock()
	for _, it := range changed {
		if it.externalChecking {
			for _, event := range it.externalMoves {
				for _, ref := range event.Path {
					refs[ref] = true
				}
			}
		}
	}
	b.mu.Unlock()
	if len(refs) == 0 {
		return
	}
	routes, err := taskapp.LoadExternalRoutes(ctx, store, refs)
	if err != nil {
		s.logf("inbox: checking external source configuration: %v", err)
	}
	now := time.Now().UTC()
	owner := s.hello(ctx).Owner
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, it := range changed {
		if !it.externalChecking {
			continue
		}
		it.externalMoves = routes.Captured(it.externalMoves)
		it.externalChecking = false
		if len(it.externalMoves) == 0 {
			continue
		}
		if it.VisibilityExcluded || b.mutedBy(it) != nil || isSelfAuthoredInboxItem(it, owner, nil) {
			it.externalMoves = nil
			continue
		}
		if !it.open() {
			it.externalMoves = slices.DeleteFunc(it.externalMoves, func(e assistantwire.ExternalInboxEvent) bool {
				return !e.EntityState.IsTerminal() || !routes.Watched(e.Path)
			})
			for i := range it.externalMoves {
				it.externalMoves[i].WatchOnly = true
			}
			continue
		}
		if routes.Scoped(it.ExternalPath) {
			it.ExternalRouteOf = it.Last
			if err != nil || it.Urgent || it.ownerOK() {
				it.TriagedAt = it.Last
				it.Tier = TierAction
			} else if it.Tier == "" {
				it.Tier = TierFYI
			}
			if it.Tier == TierAction {
				b.explainExternalAction(it)
			}
			b.prepareExternalReview(it, routes, now)
		}
	}
}

// A scoped route owns the only automatic interpretation of the source batch.
// Keep the Inbox grouping structural and leave work classification to that route.
func (s *Service) externalGroupingConfigured(ctx context.Context, source assistantwire.InboxSource, thing connector.InboxThing) bool {
	store := s.externalInboxDB()
	if store == nil {
		return false
	}
	it := inboxVisibilityThingItem(source.ID, thing)
	setInboxExternalPath(it, source.Via, thing)
	if len(it.ExternalPath) == 0 {
		return false
	}
	configured, err := store.ConfiguredExternalRefs(ctx, it.ExternalPath)
	return err == nil && len(configured) > 0
}
