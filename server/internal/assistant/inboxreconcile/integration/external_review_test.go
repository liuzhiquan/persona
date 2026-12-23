package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/inboxreconcile"
	w "github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

func externalReviewItem() assistant.InboxItem {
	now := time.Now().UTC()
	return assistant.InboxItem{
		ID: "request", Source: "push", Kind: assistant.KindDM, Last: "one", UpdatedAt: now, StartedAt: now,
		Tier: assistant.TierFYI, TriagedAt: "one", ExternalRouteOf: "one", ExternalAsked: "event", ExternalReviewGen: 7,
		Handling: &assistant.InboxHandling{Owner: assistant.HandlingOwner, State: assistant.HandlingLooking, Since: &now},
		ExternalReview: &w.InboxExternalReview{SessionRef: w.SessionRef{SessionID: "work", MachineID: "server"},
			SourceCursor: "one", EventKey: "event", Generation: 7, DeadlineAt: now.Add(time.Minute)},
	}
}

func reviewService(t *testing.T, it assistant.InboxItem) (*assistant.Service, *failingReconcileStore) {
	t.Helper()
	raw, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	st := &failingReconcileStore{items: map[string][]byte{it.ID: raw}}
	return slotService(t, slotHub(1), st), st
}

func submitReview(t *testing.T, s *assistant.Service, session string, args map[string]any) error {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	res := s.Tool(t.Context(), assistant.ToolCall{SessionID: session, MachineID: "server", Name: "inbox_suggest", Arguments: raw})
	if res.IsError {
		return errors.New(policyResultText(res))
	}
	return nil
}

func TestExternalSupervisorDecisions(t *testing.T) {
	for _, action := range []string{"done", "fyi", "reply", "todo", "follow", "recap", "handback", "failed save"} {
		t.Run(action, func(t *testing.T) {
			it := externalReviewItem()
			if action == "handback" {
				it.Source, it.Title, it.AccountName = "command", "command:123456", "Build alerts"
			}
			s, st := reviewService(t, it)
			if raw, ok := s.InboxItemJSON(t.Context(), it.ID); !ok || bytes.Contains(raw, []byte("external_review")) {
				t.Fatalf("server review leaked or item missing: %s", raw)
			}
			args := map[string]any{"item": it.ID, "processing_turn": inboxreconcile.ReviewTurn(it.ExternalReview), "summary": "The requested change shipped."}
			wantTier := assistant.TierAction
			switch action {
			case "done", "fyi", "handback", "failed save":
				args["kind"], args["outcome"], args["text"] = "conclusion", "done", "Resolved"
				wantTier = assistant.TierFYI
				if action == "fyi" {
					args["outcome"] = "fyi"
				}
				if action == "handback" {
					args["handback"] = true
					wantTier = assistant.TierAction
				}
			case "reply", "todo":
				args["kind"], args["text"] = action, "Check the release"
			case "follow":
				args["follow"] = map[string]string{"who": "Reviewer", "next": "Confirm the release"}
			case "recap":
				args["recap"] = "Check the release"
			}
			if action == "failed save" {
				st.failPut = errors.New("offline")
				if err := submitReview(t, s, "work", args); err == nil {
					t.Fatal("accepted unsaved review")
				}
				st.failPut = nil
			}
			if err := submitReview(t, s, "work", args); err != nil {
				t.Fatal(err)
			}
			got := readStoredInboxItem(t, st, it.ID)
			wantClosed := action == "done" || action == "failed save"
			if (got.DoneAt != nil) != wantClosed || got.ExternalReview != nil || got.ExternalReviewGen != 8 || got.Tier != wantTier || got.Reason == "" || got.Summary != args["summary"] || got.Recap == "" {
				t.Fatalf("closed=%t tier=%q gen=%d review=%+v recap=%q reason=%q", got.DoneAt != nil, got.Tier, got.ExternalReviewGen, got.ExternalReview, got.Recap, got.Reason)
			}
			if action == "follow" {
				if got.Handling == nil || got.Handling.State != assistant.HandlingWaiting {
					t.Fatalf("lost follow: %+v", got.Handling)
				}
			} else if got.Handling != nil {
				t.Fatalf("retained handling: %+v", got.Handling)
			}
			if action == "handback" && got.Title != "Build alerts" {
				t.Fatalf("raw command title %q", got.Title)
			}
			if err := submitReview(t, s, "work", args); err == nil {
				t.Fatal("grant was reusable")
			}
		})
	}
}

func TestExternalSupervisorRejectsWithoutMutation(t *testing.T) {
	for _, problem := range []string{"machine", "session", "unassigned", "cursor", "event", "generation", "deadline", "urgent", "OK", "OK-fyi", "missing explanation", "unanswered", "reopened", "takeover", "missing turn"} {
		t.Run(problem, func(t *testing.T) {
			it := externalReviewItem()
			session := "work"
			args := map[string]any{"item": it.ID, "processing_turn": inboxreconcile.ReviewTurn(it.ExternalReview), "kind": "conclusion", "outcome": "done", "text": "Resolved", "summary": "Checked the release"}
			switch problem {
			case "machine":
				it.ExternalReview.MachineID = "elsewhere"
			case "session":
				session = "other"
				it.Handoffs = []assistant.InboxHandoff{{SessionID: session, MachineID: "server"}}
			case "unassigned":
				it.ExternalReview.SessionID = ""
			case "cursor":
				it.Last = "two"
				it.ExternalRouteOf = it.Last
			case "event":
				it.ExternalAsked = "new-event"
			case "generation":
				it.ExternalReviewGen++
			case "deadline":
				it.ExternalReview.DeadlineAt = time.Now().Add(-time.Second)
			case "urgent":
				it.Urgent = true
			case "OK", "OK-fyi":
				it.OwnerResponse = &connectorwire.OwnerResponse{Kind: connectorwire.OwnerResponseReaction, Reaction: " ok ", Position: "reaction"}
				if strings.HasSuffix(problem, "fyi") {
					args["outcome"] = "fyi"
				}
			case "missing explanation":
				delete(args, "summary")
			case "unanswered":
				delete(args, "summary")
				args["note"] = "Read"
			case "reopened":
				it.ExternalReviewGen += 2
				it.ExternalReview.Generation = it.ExternalReviewGen
			case "takeover":
				it.Handling.SessionID = "other"
			case "missing turn":
				delete(args, "processing_turn")
			}
			s, st := reviewService(t, it)
			before, ok := s.InboxItemJSON(t.Context(), it.ID)
			if !ok {
				t.Fatal("missing item")
			}
			if err := submitReview(t, s, session, args); err == nil {
				t.Fatal("accepted stale or unsafe decision")
			}
			after, _ := s.InboxItemJSON(t.Context(), it.ID)
			if !bytes.Equal(before, after) || readStoredInboxItem(t, st, it.ID).ExternalReview == nil {
				t.Fatal("rejected decision changed the item")
			}
		})
	}
}

func TestExternalReconcileRejectsBothActions(t *testing.T) {
	for _, open := range []bool{true, false} {
		snap := inboxreconcile.NewItemSnapshot(open, false, false, true, false, "version", time.Now(), "manager")
		for _, guard := range []func(inboxreconcile.ParsedRequest, inboxreconcile.ItemSnapshot) error{inboxreconcile.EvaluateDoneGuard, inboxreconcile.EvaluateUndoGuard} {
			if err := guard(inboxreconcile.ParsedRequest{}, snap); err == nil || !strings.Contains(err.Error(), "externally routed") {
				t.Fatalf("external guard: %v", err)
			}
		}
	}
}

func TestExternalReviewFilingAndRetry(t *testing.T) {
	for _, failed := range []bool{false, true} {
		it := externalReviewItem()
		s, st := reviewService(t, it)
		args := map[string]any{"item": it.ID, "processing_turn": inboxreconcile.ReviewTurn(it.ExternalReview), "recap": "Review this request"}
		if failed {
			st.failPut = errors.New("offline")
			if rec := slotPost(s, it.ID+"/done", `{"done":true}`); rec.Code == 200 {
				t.Fatal("filing survived storage outage")
			}
			st.failPut = nil
			if err := submitReview(t, s, "work", args); err != nil {
				t.Fatalf("failed filing lost active review: %v", err)
			}
			continue
		}
		slotRequest(t, s, it.ID+"/done", `{"done":true}`)
		slotRequest(t, s, it.ID+"/done", `{"done":false}`)
		got := readStoredInboxItem(t, st, it.ID)
		if got.DoneAt != nil || got.ExternalReview != nil || got.ExternalReviewGen != it.ExternalReviewGen+2 {
			t.Fatalf("reopen kept review or lost generation: %+v gen=%d", got.ExternalReview, got.ExternalReviewGen)
		}
		if err := submitReview(t, s, "work", args); err == nil {
			t.Fatal("accepted the pre-filing turn")
		}
	}
}

func TestExternalReviewOnlyOneConcurrentDecisionWins(t *testing.T) {
	it := externalReviewItem()
	s, st := reviewService(t, it)
	results := make(chan error, 2)
	for _, summary := range []string{"First", "Second"} {
		go func() {
			results <- submitReview(t, s, "work", map[string]any{"item": it.ID, "processing_turn": inboxreconcile.ReviewTurn(it.ExternalReview), "recap": summary})
		}()
	}
	a, b := <-results, <-results
	if (a == nil) == (b == nil) {
		t.Fatalf("expected exactly one accepted decision: %v, %v", a, b)
	}
	got := readStoredInboxItem(t, st, it.ID)
	if got.ExternalReview != nil || got.ExternalReviewGen != it.ExternalReviewGen+1 || got.Recap != "First" && got.Recap != "Second" {
		t.Fatalf("invalid final decision: %+v gen=%d recap=%q", got.ExternalReview, got.ExternalReviewGen, got.Recap)
	}
}

func TestExternalReviewDoesNotFileOnSourceRead(t *testing.T) {
	for _, mode := range []string{"read", "done-read", "OK", "next"} {
		t.Run(mode, func(t *testing.T) {
			it := externalReviewItem()
			it.Connector = &assistant.InboxConnector{Thread: "chat"}
			s, st := reviewService(t, it)
			move := connectorwire.InboxThing{Thread: "chat", Last: it.Last, Kind: it.Kind, At: time.Now(), Read: true, Tier: connectorwire.TierFYI}
			switch mode {
			case "done-read":
				move.Done = connectorwire.DoneRead
			case "OK":
				move.OwnerResponse = &connectorwire.OwnerResponse{Kind: connectorwire.OwnerResponseReaction, Reaction: "OK", Position: "ack"}
			case "next":
				move.Last, move.Read, move.Tier = "two", false, connectorwire.TierAction
			}
			if err := s.InboxCollected(t.Context(), w.InboxRound{Sources: []w.InboxSource{{ID: it.Source, Things: []connectorwire.InboxThing{move}}}}); err != nil {
				t.Fatal(err)
			}
			got := readStoredInboxItem(t, st, it.ID)
			if got.DoneAt != nil || (got.ExternalReview == nil) != (mode == "next") || (mode == "next" && got.ExternalReviewGen != it.ExternalReviewGen+1) {
				t.Fatalf("unexpected read or cursor transition: closed=%v review=%+v gen=%d", got.DoneAt, got.ExternalReview, got.ExternalReviewGen)
			}
			if mode == "OK" && (got.OwnerResponse == nil || got.Reason == "" || got.Tier != assistant.TierAction) {
				t.Fatalf("owner reaction lost: %+v tier=%q reason=%q", got.OwnerResponse, got.Tier, got.Reason)
			}
		})
	}
}

func TestExternalHandoffCannotConcludeProtectedReviewAfterTimeout(t *testing.T) {
	for _, urgent := range []bool{false, true} {
		it := externalReviewItem()
		it.ExternalReview, it.Handling = nil, nil
		it.Tier, it.Urgent = assistant.TierAction, urgent
		if !urgent {
			it.OwnerResponse = &connectorwire.OwnerResponse{Kind: connectorwire.OwnerResponseReaction, Reaction: "OK", Position: "ack"}
		}
		it.Handoffs = []assistant.InboxHandoff{{SessionID: "work", MachineID: "server"}}
		s, st := reviewService(t, it)
		args := map[string]any{"item": it.ID, "kind": "conclusion", "outcome": "done", "text": "Resolved", "summary": "Already read"}
		if err := submitReview(t, s, "work", args); err == nil || readStoredInboxItem(t, st, it.ID).DoneAt != nil {
			t.Fatal("a handoff closed a protected item")
		}
	}
}

func TestExternalReviewRejectsHistoricalHandoff(t *testing.T) {
	for _, end := range []string{"timeout", "handback"} {
		for _, outcome := range []string{"done", "fyi"} {
			t.Run(end+"-"+outcome, func(t *testing.T) {
				it := externalReviewItem()
				it.Handoffs = []assistant.InboxHandoff{{SessionID: "work", MachineID: "server"}}
				if end == "timeout" {
					it.ExternalReview, it.Handling, it.Tier = nil, nil, assistant.TierAction
					it.ExternalReviewGen++
				}
				s, st := reviewService(t, it)
				if end == "handback" {
					if err := submitReview(t, s, "work", map[string]any{"item": it.ID, "kind": "conclusion", "text": "Check with owner", "outcome": "done",
						"processing_turn": inboxreconcile.ReviewTurn(it.ExternalReview), "handback": true, "summary": "Needs confirmation"}); err != nil {
						t.Fatal(err)
					}
				}
				args := map[string]any{"item": it.ID, "kind": "conclusion", "outcome": outcome, "text": "Old conclusion", "summary": "Already resolved"}
				if err := submitReview(t, s, "work", args); err == nil {
					t.Fatal("a historical handoff bypassed the review")
				}
				got := readStoredInboxItem(t, st, it.ID)
				if got.DoneAt != nil || got.Tier != assistant.TierAction || got.Summary == args["summary"] {
					t.Fatalf("stale decision changed the item: %+v", got)
				}
			})
		}
	}
}

func TestExternalReviewOwnerTakesOver(t *testing.T) {
	for _, action := range []string{"instruct", "merge", "undo"} {
		t.Run(action, func(t *testing.T) {
			it := externalReviewItem()
			other := externalReviewItem()
			other.ID, other.UpdatedAt = "other", it.UpdatedAt.Add(-time.Second)
			if action == "undo" {
				it.MergedFrom = []assistant.InboxMergeRef{{ID: other.ID}}
				other.MergedInto = it.ID
			}
			s, st := reviewService(t, it)
			raw, _ := json.Marshal(other)
			st.items[other.ID] = raw
			items := []assistant.InboxItem{it, other}
			switch action {
			case "merge":
				slotRequest(t, s, "merge", `{"items":[{"id":"request"},{"id":"other"}]}`)
			case "undo":
				slotRequest(t, s, "merge/undo", `{"id":"request"}`)
			default:
				items = items[:1]
				slotRequest(t, s, it.ID+"/suggestion", `{"action":"instruct","text":"Let me decide"}`)
			}
			for _, before := range items {
				got := readStoredInboxItem(t, st, before.ID)
				if got.ExternalReview != nil || got.ExternalReviewGen <= before.ExternalReviewGen || action == "instruct" && got.ReplyInstruction == nil {
					t.Fatalf("%s still holds a review or lost the instruction: %+v", before.ID, got)
				}
				args := map[string]any{"item": before.ID, "processing_turn": inboxreconcile.ReviewTurn(before.ExternalReview), "kind": "conclusion", "outcome": "done", "text": "Resolved", "summary": "Resolved"}
				if err := submitReview(t, s, "work", args); err == nil {
					t.Fatal("accepted a stale review after the owner took control")
				}
			}
		})
	}
}

func TestExternalReviewFollowReclaimedAfterRestart(t *testing.T) {
	for _, urgent := range []bool{false, true} {
		it := externalReviewItem()
		it.Urgent = urgent
		s, st := reviewService(t, it)
		if err := submitReview(t, s, "work", map[string]any{"item": it.ID, "processing_turn": inboxreconcile.ReviewTurn(it.ExternalReview),
			"follow": map[string]string{"who": "Reviewer", "next": "Check the release"}, "summary": "Waiting for approval"}); err != nil {
			t.Fatal(err)
		}
		got := readStoredInboxItem(t, st, it.ID)
		if got.Agent != nil || got.Follow == nil || got.Follow.CheckAt == nil || got.Handling.State != assistant.HandlingWaiting || got.Urgent != urgent {
			t.Fatalf("unexpected waiting item: %+v", got)
		}
		due := time.Now().Add(-time.Second)
		got.Follow.CheckAt = &due
		raw, _ := json.Marshal(got)
		st.mu.Lock()
		st.items[it.ID] = raw
		st.mu.Unlock()
		h := slotHub(1)
		h.cfg.Agent.Enabled = !urgent
		restarted := slotService(t, h, st)
		triggerInboxPass(t, t.Context(), restarted, 1)
		waitUntil(t, 4*time.Second, "owner follow-up due", func() bool {
			row := readStoredInboxItem(t, st, it.ID)
			return row.Follow != nil && row.Follow.CheckAt == nil && row.Follow.Due && row.Handling != nil &&
				row.Handling.State == assistant.HandlingDone && row.Tier == assistant.TierAction && row.DoneAt == nil
		})
	}
}

func TestExternalReviewFailedOwnerTakeoverKeepsGrant(t *testing.T) {
	it := externalReviewItem()
	s, st := reviewService(t, it)
	st.failPut = errors.New("offline")
	if rec := slotPost(s, it.ID+"/suggestion", `{"action":"instruct","text":"Let me decide"}`); rec.Code == 200 {
		t.Fatal("acknowledged an uncommitted owner instruction")
	}
	st.failPut = nil
	if err := submitReview(t, s, "work", map[string]any{"item": it.ID, "processing_turn": inboxreconcile.ReviewTurn(it.ExternalReview), "recap": "Needs review"}); err != nil {
		t.Fatalf("failed takeover lost the review: %v", err)
	}
}

func TestExternalReviewNewHandoffAfterScreening(t *testing.T) {
	const record = `{"session":{"machine_id":"server","session_id":"work"},"kind":"conversation","client_id":"10000000-0000-4000-8000-000000000032"}`
	const oldOp = "10000000-0000-4000-8000-000000000031"
	for _, event := range []string{"handback", "timeout", "offer", "urgent", "acknowledged", "later review"} {
		t.Run(event, func(t *testing.T) {
			it := externalReviewItem()
			it.Handoffs = []assistant.InboxHandoff{{MachineID: "server", SessionID: "work", Op: oldOp, At: it.StartedAt.Add(-time.Minute)}}
			if event != "handback" {
				it.ExternalReview, it.Handling, it.Tier = nil, nil, assistant.TierAction
				it.ExternalReviewGen++
			}
			switch event {
			case "later review":
				it.Handoffs[0].ReviewGeneration = it.ExternalReviewGen - 1
			case "offer":
				// An external task offer also sets ExternalAsked but grants no review.
				it.ExternalReviewGen = 0
			case "urgent":
				it.Urgent = true
			case "acknowledged":
				it.OwnerResponse = &connectorwire.OwnerResponse{Kind: connectorwire.OwnerResponseReaction, Reaction: "OK", Position: "ack"}
			}
			s, st := reviewService(t, it)
			if event == "handback" {
				if err := submitReview(t, s, "work", map[string]any{"item": it.ID, "processing_turn": inboxreconcile.ReviewTurn(it.ExternalReview),
					"kind": "conclusion", "text": "Ask the owner", "outcome": "done", "handback": true, "summary": "Needs confirmation"}); err != nil {
					t.Fatal(err)
				}
			}
			route := it.ID + "/handoff"
			args := map[string]any{"item": it.ID, "kind": "conclusion", "outcome": "done", "text": "Verified"}
			slotRequest(t, s, route, strings.Replace(record, "000032", "000031", 1))
			err := submitReview(t, s, "work", map[string]any{"item": it.ID, "recap": "Prior receipt"})
			if (err == nil) != (event == "offer") {
				t.Fatalf("unexpected authority after replay of an old operation: %v", err)
			}
			slotRequest(t, s, route, record)
			slotRequest(t, s, route, record)
			s = slotService(t, slotHub(1), st)
			got := readStoredInboxItem(t, st, it.ID)
			if len(got.Handoffs) != 2 || got.ExternalAsked != it.ExternalAsked || got.Handoffs[1].ReviewGeneration != got.ExternalReviewGen {
				t.Fatalf("lost review history or duplicated receipt: %+v", got.Handoffs)
			}
			raw, ok := s.InboxItemJSON(t.Context(), it.ID)
			if !ok || bytes.Contains(raw, []byte("review_generation")) || !bytes.Contains(raw, []byte(oldOp)) {
				t.Fatal("detail projection leaked the grant or dropped existing operation history")
			}
			if err := submitReview(t, s, "work", map[string]any{"item": it.ID, "kind": "todo", "text": "Unauthorized task"}); err == nil {
				t.Fatal("a handoff gained the supervisor's task permissions")
			}
			if event == "timeout" {
				if err := submitReview(t, s, "work", map[string]any{"item": it.ID, "kind": "reply", "text": "Checking now"}); err != nil {
					t.Fatalf("fresh handoff could not suggest a reply: %v", err)
				}
				if g := readStoredInboxItem(t, st, it.ID).Suggestion; g == nil || g.Kind != assistant.SuggestReply || g.Conversation == nil || g.Conversation.SessionID != "work" {
					t.Fatalf("missing reply owner: %+v", g)
				}
				slotRequest(t, s, it.ID+"/suggestion", `{"action":"instruct","version":1,"text":"Ask for a time"}`)
				s = slotService(t, slotHub(1), st)
				if err := submitReview(t, s, "work", map[string]any{"item": it.ID, "kind": "reply", "text": "What time works?"}); err != nil {
					t.Fatalf("handoff could not follow the owner's instruction: %v", err)
				}
			}
			if err := submitReview(t, s, "work", map[string]any{"item": it.ID, "recap": "Checked again"}); err != nil {
				t.Fatalf("new handoff could not write back after reload: %v", err)
			}
			err = submitReview(t, s, "work", args)
			protected := event == "urgent" || event == "acknowledged"
			if (err != nil) != protected || (readStoredInboxItem(t, st, it.ID).DoneAt == nil) != protected {
				t.Fatalf("unexpected conclusion after new handoff: %v", err)
			}
		})
	}
}

func TestExternalReviewHandoffReuseAndHistory(t *testing.T) {
	hs := []w.InboxHandoff{
		{MachineID: "server", SessionID: "prior", Op: "old", PendingSuggestion: true, SourceOf: "message", ReviewGeneration: 2},
		{MachineID: "server", SessionID: "current", Op: "new", PendingSuggestion: true, SourceOf: "message", ReviewGeneration: 3},
	}
	current := inboxreconcile.CurrentHandoffs(hs, true, 3)
	if len(current) != 1 || current[0].SessionID != "current" || inboxreconcile.HandoffTo(current, "prior") != nil {
		t.Fatalf("invalid current receipts: %+v", current)
	}
	if _, ok := inboxreconcile.ReusePendingTarget(false, "", "message", nil, false, "", "", inboxreconcile.CurrentHandoffs(hs, true, 4)); ok {
		t.Fatal("a new review reused a stale pending receipt")
	}
	listed := inboxreconcile.ListedHandoffs(hs)
	if len(listed) != 2 || listed[1].ReviewGeneration != 0 || hs[1].ReviewGeneration != 3 || inboxreconcile.HandoffByOp(hs, "old") == nil || hs[0].SessionID != "prior" {
		t.Fatalf("projection or filtering modified the handoff ledger: %+v", hs)
	}
}

func TestExternalReviewQueuedHandoffRetryKeepsGeneration(t *testing.T) {
	it := externalReviewItem()
	it.ExternalReview, it.Handling = nil, nil
	it.Tier = assistant.TierAction
	raw, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	st := &failingReconcileStore{items: map[string][]byte{it.ID: raw}, failPut: errors.New("offline")}
	h := slotHub(1)
	h.mu.Lock()
	h.sessions["server"] = append(h.sessions["server"], proto.Session{MachineID: "server", SessionID: "side-chat", Assistant: true, Status: proto.StatusIdle})
	h.mu.Unlock()
	s := slotService(t, h, st)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()

	const op = "10000000-0000-4000-8000-000000000041"
	body := `{"text":"Check the dates","client_id":"` + op + `","session":{"machine_id":"server","session_id":"side-chat"}}`
	if rec := slotPost(s, it.ID+"/handoff/queue", body); rec.Code != http.StatusAccepted {
		t.Fatalf("queue admission: %d %s", rec.Code, rec.Body.String())
	}
	waitUntil(t, 5*time.Second, "queued receipt recording", func() bool {
		row, _ := st.AssistantTurn(t.Context(), op)
		h.mu.Lock()
		sent := len(h.sentSessions)
		h.mu.Unlock()
		return row != nil && row.State == "recording" && sent == 1
	})
	queued, _ := st.AssistantTurn(t.Context(), op)
	var input struct {
		Handoff struct {
			ReviewGeneration *uint64 `json:"review_generation"`
		} `json:"handoff"`
	}
	if err := json.Unmarshal(queued.Input, &input); err != nil || input.Handoff.ReviewGeneration == nil || *input.Handoff.ReviewGeneration != it.ExternalReviewGen {
		t.Fatalf("queued generation was not persisted: %s, %v", queued.Input, err)
	}
	cancel()
	<-done

	updated := readStoredInboxItem(t, st, it.ID)
	updated.ExternalReviewGen++
	raw, err = json.Marshal(updated)
	if err != nil {
		t.Fatal(err)
	}
	st.failPut = nil
	if err := st.PutInboxItem(t.Context(), it.ID, raw, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	st.turnMu.Lock()
	st.turn.UpdatedAt = time.Time{}
	st.turnMu.Unlock()

	retryStarted := time.Now().UTC()
	restarted := slotService(t, h, st)
	rctx, rcancel := context.WithCancel(t.Context())
	rdone := make(chan struct{})
	go func() { restarted.Run(rctx); close(rdone) }()
	defer func() { rcancel(); <-rdone }()
	waitUntil(t, 5*time.Second, "stale receipt retry", func() bool {
		row, _ := st.AssistantTurn(t.Context(), op)
		return row != nil && row.State == "failed" && row.UpdatedAt.After(retryStarted)
	})
	res := restarted.Tool(t.Context(), assistant.ToolCall{MachineID: "server", SessionID: "side-chat", Name: "inbox_suggest", Arguments: json.RawMessage(`{"item":"request","kind":"reply","text":"Must remain stale"}`)})
	if !res.IsError {
		t.Fatal("a lost pre-review queued handoff regained write-back after restart")
	}
}

func TestExternalReviewLegacyQueuedHandoffFailsClosed(t *testing.T) {
	it := externalReviewItem()
	it.ExternalReview, it.Handling = nil, nil
	raw, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	const op = "10000000-0000-4000-8000-000000000043"
	st := &failingReconcileStore{
		items: map[string][]byte{it.ID: raw},
		turn: &db.AssistantTurn{
			ID:        op,
			State:     "recording",
			Input:     json.RawMessage(`{"handoff":{"item":"request","main":true}}`),
			Result:    json.RawMessage(`{"session":{"machine_id":"server","session_id":"side-chat"}}`),
			UpdatedAt: time.Time{},
		},
	}
	h := slotHub(1)
	s := slotService(t, h, st)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	waitUntil(t, 5*time.Second, "legacy queued receipt rejection", func() bool {
		row, _ := st.AssistantTurn(t.Context(), op)
		return row != nil && row.State == "failed" && !row.UpdatedAt.IsZero()
	})
	row, _ := st.AssistantTurn(t.Context(), op)
	if len(row.Result) == 0 || !bytes.Contains(row.Result, []byte("superseded")) {
		t.Fatalf("legacy queued receipt failure did not retain a stale-turn result: %s", row.Result)
	}
	got := readStoredInboxItem(t, st, it.ID)
	if len(got.Handoffs) != 0 {
		t.Fatalf("legacy queued receipt regained write-back authority: %+v", got.Handoffs)
	}
}

func TestExternalReviewSuggestHandoffConfirmationAllowsWriteBack(t *testing.T) {
	it := externalReviewItem()
	it.ExternalReview, it.Handling = nil, &assistant.InboxHandling{Owner: assistant.HandlingOwner, State: assistant.HandlingLooking}
	it.ExternalReviewGen = 7
	it.Handoffs = []assistant.InboxHandoff{{MachineID: "server", SessionID: "work", At: time.Now().Add(-time.Minute), ReviewGeneration: 6}}
	it.Agent = &assistant.InboxAgent{State: assistant.AgentRunning, MachineID: "server", SessionID: "processing", ProcessingTurn: "turn"}
	raw, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	st := &failingReconcileStore{items: map[string][]byte{it.ID: raw}}
	if err := st.PutSetting(t.Context(), "assistant", assistant.Settings{MachineID: "server", Main: "work"}); err != nil {
		t.Fatal(err)
	}
	h := slotHub(1)
	h.mu.Lock()
	h.sessions["server"] = append(h.sessions["server"], proto.Session{MachineID: "server", SessionID: "processing", Assistant: true, Status: proto.StatusWorking})
	h.mu.Unlock()
	s := slotService(t, h, st)
	call := assistant.ToolCall{MachineID: "server", SessionID: "processing", Name: "inbox_suggest", Arguments: json.RawMessage(`{"kind":"handoff","machine":"server","session":"work","text":"Continue after screening","recap":"The review is complete","processing_turn":"turn"}`)}
	if res := s.Tool(t.Context(), call); res.IsError {
		t.Fatalf("suggest handoff after external review: %+v", res)
	}
	if rec := slotPost(s, it.ID+"/suggestion", `{"version":1,"action":"confirm","client_id":"10000000-0000-4000-8000-000000000042"}`); rec.Code != http.StatusOK {
		t.Fatalf("confirm handoff after external review: %d %s", rec.Code, rec.Body.String())
	}
	res := s.Tool(t.Context(), assistant.ToolCall{MachineID: "server", SessionID: "work", Name: "inbox_suggest", Arguments: json.RawMessage(`{"item":"request","kind":"reply","text":"The follow-up is ready."}`)})
	if res.IsError {
		t.Fatalf("new confirmed handoff could not write back: %+v", res)
	}
}
