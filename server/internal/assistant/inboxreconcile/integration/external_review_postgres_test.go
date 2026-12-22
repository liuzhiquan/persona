package integration_test

import (
	"context"
	"encoding/json"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/inboxreconcile"
	"github.com/nwverse/persona/server/internal/assistant/inboxrun"
	"github.com/nwverse/persona/server/internal/assistant/repositorystore"
	w "github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
)

func reviewStore(t *testing.T) *repositorystore.Store {
	t.Helper()
	base := os.Getenv(dbtest.Env)
	if base == "" {
		t.Skip(dbtest.Env + " not set")
	}
	own, drop, err := dbtest.Own(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(drop)
	database, err := db.Open(t.Context(), own, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	return repositorystore.New(database)
}

type countingReviewHub struct {
	*reopenGroupTestHub
	sends atomic.Int32
}

func (h *countingReviewHub) AppCall(ctx context.Context, call assistant.AppCall) (json.RawMessage, error) {
	switch call.Method {
	case w.InboxReply, w.InboxReplyMail:
		h.sends.Add(1)
		return json.Marshal(w.InboxSent{})
	}
	return h.reopenGroupTestHub.AppCall(ctx, call)
}

func saveReviewItem(t *testing.T, st *repositorystore.Store, it assistant.InboxItem) {
	t.Helper()
	raw, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PutInboxItem(t.Context(), it.ID, raw, it.UpdatedAt, it.DoneAt); err != nil {
		t.Fatal(err)
	}
}

func storedReview(t *testing.T, st *repositorystore.Store, id string) assistant.InboxItem {
	t.Helper()
	var it assistant.InboxItem
	raw, err := st.LoadExternalInboxItem(t.Context(), w.ExternalInboxItemID(id))
	if err != nil || json.Unmarshal(raw, &it) != nil || it.ID != id {
		t.Fatalf("missing stored item %q: %v", id, err)
	}
	return it
}

func TestExternalReviewConfirmTodoNeverSendsReply(t *testing.T) {
	for _, source := range []string{"lark", "mail"} {
		for _, legacy := range []bool{false, true} {
			name := source
			if legacy {
				name += "-old-card"
			}
			t.Run(name, func(t *testing.T) {
				st := reviewStore(t)
				h := &countingReviewHub{reopenGroupTestHub: slotHub(1)}
				it := externalReviewItem()
				it.Source = source
				if source == "mail" {
					it.Mail = &assistant.InboxMail{AccountID: "account", Mailbox: "INBOX", UIDs: []uint32{1}}
				} else {
					it.Lark = &assistant.InboxLark{FeedID: "chat", ReplyTo: "chat"}
				}
				saveReviewItem(t, st, it)
				s := slotService(t, h, st)
				const title = "Check the release"
				if err := submitReview(t, s, "work", map[string]any{"item": it.ID, "processing_turn": inboxreconcile.ReviewTurn(it.ExternalReview),
					"kind": "todo", "text": title, "summary": "The release needs checking"}); err != nil {
					t.Fatal(err)
				}
				got := storedReview(t, st, it.ID)
				g := got.Suggestion
				if g == nil || g.Kind != assistant.SuggestTodo || g.Owner == nil || g.Owner.SessionID != "work" || g.Conversation != nil || g.SourceOf != it.ExternalAsked {
					t.Fatalf("invalid task provenance: %+v", g)
				}
				if legacy {
					g.Conversation, g.SourceOf = g.Owner, "old-reply-target"
					saveReviewItem(t, st, got)
					s = slotService(t, h, st)
				}
				const request = `{"version":1,"action":"confirm"}`
				slotRequest(t, s, it.ID+"/suggestion", request)
				if rec := slotPost(s, it.ID+"/suggestion", request); rec.Code == 200 {
					t.Fatal("confirmed a consumed suggestion twice")
				}
				rows, err := st.ListTodos(t.Context())
				if err != nil || len(rows) != 1 || rows[0].Title != title || rows[0].ItemType != db.ItemTypePersonal ||
					rows[0].InboxItem != it.ID || storedReview(t, st, it.ID).DoneAt == nil || h.sends.Load() != 0 {
					t.Fatalf("tasks=%+v outbound calls=%d err=%v", rows, h.sends.Load(), err)
				}
			})
		}
	}
}

func bindReview(t *testing.T, st *repositorystore.Store, ref w.ExternalRef) {
	t.Helper()
	_, err := st.CreateExternalBinding(t.Context(), w.ExternalBindingInput{ExternalRef: ref, TargetKind: "direction", TargetID: "dir_source",
		Policy: w.ExternalPolicy{Mode: new(w.ExternalForwardMode("realtime")), ActionRole: new(w.ExternalActionRole("owner")), DeliveryRoute: new(w.ExternalDeliverySupervisorFirst)}})
	if err != nil {
		t.Fatal(err)
	}
}

type blockedRouteStore struct {
	*repositorystore.Store
	entered, resume chan struct{}
}

func (b *blockedRouteStore) ExternalInboxCaptureRefs(ctx context.Context, refs []w.ExternalRef) ([]w.ExternalRef, []w.ExternalRef, error) {
	close(b.entered)
	select {
	case <-b.resume:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	return b.Store.ExternalInboxCaptureRefs(ctx, refs)
}

func TestExternalReviewFirstPublication(t *testing.T) {
	st := &blockedRouteStore{reviewStore(t), make(chan struct{}), make(chan struct{})}
	bindReview(t, st.Store, w.ExternalRef{Provider: "push", Container: w.ExternalRefNode{Kind: "source", ID: "push"}})
	s := slotService(t, slotHub(1), st)
	dm := connectorwire.InboxThing{Thread: "ordinary", Kind: assistant.KindDM, Title: "Request", Preview: "Please check", Last: "one", At: time.Now().UTC(), Tier: connectorwire.TierAction}
	urgent := dm
	urgent.Thread = "incident"
	urgent.Oncall = &connectorwire.OncallSignal{Severity: connectorwire.OncallSeverityP0}
	done := make(chan error, 1)
	go func() {
		done <- s.InboxCollected(t.Context(), w.InboxRound{Sources: []w.InboxSource{{ID: "push", Things: []connectorwire.InboxThing{dm, urgent}}}})
	}()
	select {
	case <-st.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("route lookup did not start")
	}
	id := inboxrun.ConnectorItemID("push", dm.Thread, dm.Last)
	_, leaked := s.InboxItemJSON(t.Context(), id)
	raw, visible := s.InboxItemJSON(t.Context(), inboxrun.ConnectorItemID("push", urgent.Thread, urgent.Last))
	close(st.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var signal assistant.InboxItem
	if leaked || !visible || json.Unmarshal(raw, &signal) != nil || !signal.Urgent || signal.Tier != assistant.TierAction || signal.Reason == "" {
		t.Fatalf("ordinary visible=%t urgent visible=%t signal=%+v", leaked, visible, signal)
	}
	if got := storedReview(t, st.Store, id); got.ExternalReview == nil || got.Handling == nil || got.Handling.State != assistant.HandlingLooking {
		t.Fatalf("first committed row bypassed screening: %+v", got)
	}
}

func TestExternalReviewReadThenNewCursor(t *testing.T) {
	for _, migrated := range []bool{false, true} {
		st := reviewStore(t)
		ref := w.ExternalRef{Provider: "push", Container: w.ExternalRefNode{Kind: "source", ID: "push"}}
		move := connectorwire.InboxThing{Thread: "chat", Kind: assistant.KindDM, Last: "1", At: time.Now().UTC(), Preview: "First"}
		source := w.InboxSource{ID: "push", Migrated: migrated}
		id := inboxrun.ConnectorItemID(source.ID, move.Thread, move.Last)
		if migrated {
			source.ID, move.Thread, id = "lark", "chat:10", "lark:10:1"
			move.Extra = &connectorwire.ThingExtra{LegacyID: id, Source: "lark", Account: "feishu", Count: 1, Lark: json.RawMessage(`{"feed_id":"10","account_id":1}`)}
			ref = w.ExternalRef{Provider: "lark", Container: w.ExternalRefNode{Kind: "chat", ID: "10"}}
		}
		bindReview(t, st, ref)
		s := slotService(t, slotHub(1), st)
		collect := func() assistant.InboxItem {
			source.Things = []connectorwire.InboxThing{move}
			if err := s.InboxCollected(t.Context(), w.InboxRound{Sources: []w.InboxSource{source}}); err != nil {
				t.Fatal(err)
			}
			return storedReview(t, st, id)
		}
		first := collect()
		move.Read = true
		read := collect()
		if first.ExternalReview == nil || read.ExternalReview == nil || !read.Read || read.DoneAt != nil {
			t.Fatalf("migrated=%v read lost the review: %+v", migrated, read)
		}
		move.Read, move.Last, move.Preview, move.At = false, "2", "Next", time.Now().UTC()
		next := collect()
		if next.Read || next.ExternalRouteOf != "2" || next.ExternalReview == nil || next.ExternalReview.SourceCursor != "2" ||
			next.ExternalReview.EventKey == first.ExternalReview.EventKey || next.ExternalReviewGen <= first.ExternalReviewGen {
			t.Fatalf("migrated=%v next cursor was not routed: %+v", migrated, next)
		}
	}
}

func TestExternalReviewConcurrentManagers(t *testing.T) {
	st := reviewStore(t)
	it := externalReviewItem()
	saveReviewItem(t, st, it)
	first, second := slotService(t, slotHub(1), st), slotService(t, slotHub(1), st)
	for _, svc := range []*assistant.Service{first, second} {
		if _, ok := svc.InboxItemJSON(t.Context(), it.ID); !ok {
			t.Fatal("review not loaded")
		}
	}
	args := map[string]any{"item": it.ID, "processing_turn": inboxreconcile.ReviewTurn(it.ExternalReview), "kind": "conclusion", "outcome": "done", "text": "Resolved", "summary": "Verified"}
	if err := submitReview(t, first, "work", args); err != nil {
		t.Fatal(err)
	}
	args["outcome"] = "fyi"
	if err := submitReview(t, second, "work", args); err == nil || storedReview(t, st, it.ID).DoneAt == nil {
		t.Fatal("stale second manager replaced a committed conclusion")
	}
}
