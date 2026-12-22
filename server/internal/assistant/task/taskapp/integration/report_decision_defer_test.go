package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/botcard"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/larkhost"
	"github.com/nwverse/persona/server/internal/moduleswitch"
	"github.com/nwverse/persona/server/internal/proto"
)

// raiseDecisions runs a manager on real Postgres whose chat posts report cards, raises n decisions on n tasks, one
// after another, and returns their interactions in that order. post answers every feishu.post; status, when not nil,
// sees every feishu.status_get.
func raiseDecisions(t *testing.T, fence *controllableFence, n int, post func(card string) (json.RawMessage, error), status func()) []proto.Interaction {
	t.Helper()
	if !larkhost.InBuild(moduleswitch.Set{}) {
		t.Skip("the lark module is not in this build")
	}
	t.Cleanup(assistant.SetSuperviseTimings(10*time.Millisecond, 50*time.Millisecond, 50*time.Millisecond))
	database := openIsolatedManagerDB(t)
	if err := database.PutSetting(t.Context(), "assistant", map[string]any{"machine_id": "server", "main": "main0001", "done_delay_ms": 1}); err != nil {
		t.Fatal(err)
	}
	ixs := make([]proto.Interaction, n)
	for i := range ixs {
		ixs[i] = proto.Interaction{
			ID: fmt.Sprintf("ix-defer-%02d", i), MachineID: "box", SessionID: fmt.Sprintf("01a27901-defer-%02d", i),
			Kind:      proto.IxQuestion,
			Questions: []proto.Question{{Question: fmt.Sprintf("Decision %02d?", i), Options: []proto.QuestionOption{{Label: "Yes"}}}},
			CreatedAt: time.Now().UTC(),
		}
	}
	hub := newStopGateHub(t)
	hub.hookMu.Lock()
	hub.onAppCall = func(_ context.Context, p assistant.AppCall) (bool, json.RawMessage, error) {
		switch {
		case p.AppID == assistantwire.AppInteractions && p.Method == assistantwire.InteractionsGet:
			var req struct {
				ID string `json:"interaction_id"`
			}
			_ = json.Unmarshal(p.Params, &req)
			i := slices.IndexFunc(ixs, func(ix proto.Interaction) bool { return ix.ID == req.ID })
			if i < 0 {
				return false, nil, nil
			}
			raw, _ := json.Marshal(map[string]any{"ok": true, "interaction": ixs[i]})
			return true, raw, nil
		case p.AppID == assistantwire.AppFeishu && p.Method == assistantwire.FeishuStatusGet:
			if status != nil {
				status()
			}
			// Cards is off, so every decision goes out through sendReports and postReportAsks.
			raw, _ := json.Marshal(assistantwire.FeishuStatus{
				Ready: true, Enabled: true, Owner: "ou_owner", PairedAt: time.Unix(100, 0),
				Features: assistantwire.FeishuFeatures{Main: true, Reports: true, ReportSteps: true},
			})
			return true, raw, nil
		case p.AppID == assistantwire.AppFeishu && p.Method == assistantwire.FeishuPost:
			var m struct {
				Card string `json:"card"`
			}
			_ = json.Unmarshal(p.Params, &m)
			raw, err := post(m.Card)
			return true, raw, err
		}
		return false, nil, nil
	}
	hub.hookMu.Unlock()

	// The report delay is long enough for one batch to hold every decision.
	s := newStopGateService(t, hub, database, &testTaskTimings{ReportDelay: time.Second, ReportRetry: 40 * time.Millisecond}, fence)
	stopMgr, stopped, _ := startBusHubRun(t, s, helloHub(t))
	t.Cleanup(func() {
		stopMgr()
		waitChan(t, "Manager BusHub.Run stop", 8*time.Second, stopped)
		s.Close()
	})
	t0 := time.Now().UTC().Add(-2 * time.Minute)
	hub.setConnectedAt("box", t0)
	idle, blocked := make([]proto.Session, n), make([]proto.Session, n)
	for i, ix := range ixs {
		idle[i] = rr5Codex(ix.SessionID, "box", "Agent", proto.StatusIdle, proto.StateIdle, t0, 10)
		blocked[i] = rr5Codex(ix.SessionID, "box", "Agent", proto.StatusBlocked, proto.StateNeedsYou, time.Now().UTC(), 15)
		blocked[i].PendingInteractions = 1
	}
	hub.setSessions("box", idle...)
	for i, ix := range ixs {
		hub.setItems(ix.SessionID, closedCodexItems(t0, ix.SessionID+"-t0", "Ready.")...)
		if _, err := runToolOn(t, s, "server", "main0001", "agent_send", map[string]any{
			"machine": "box", "session_id": ix.SessionID, "text": "Work",
			"task": map[string]any{"title": fmt.Sprintf("Task %02d", i), "done_when": []string{"done"}},
		}); err != nil {
			t.Fatalf("agent_send %s: %v", ix.SessionID, err)
		}
	}
	for _, ix := range ixs {
		t.Cleanup(registerAskCard(t, s, hub, ix))
	}
	hub.setSessions("box", blocked...)
	rr5NodeSessions(s, "box", blocked...)
	for _, ix := range ixs {
		s.InteractionRaised(t.Context(), assistant.InteractionRaised{Interaction: ix})
	}
	for _, ix := range ixs {
		s.InteractionAnnounced(t.Context(), assistant.InteractionAnnounced{Interaction: ix})
	}
	return ixs
}

// decisionCard: card is ix's own answerable card, not a line of the report card.
func decisionCard(card string, ix proto.Interaction) bool {
	return strings.Contains(card, ix.ID) && strings.Contains(card, `"a":"ix"`)
}

// TestDeferredDecisionCardsKeepTheirOrder: decision cards the send fence refused go back to the pending map; after the
// lease renews they are posted in the order the decisions came up, not in the map's.
func TestDeferredDecisionCardsKeepTheirOrder(t *testing.T) {
	const n = 10 // more than one map group, so that the map's own order is never the insertion order
	fence := newControllableFence()
	var mu sync.Mutex
	var posted []string
	var reports atomic.Int64
	lapsed := make(chan struct{})
	fence.setLapseAfterNext(func() bool {
		if reports.Load() == 0 || !strings.Contains(string(debug.Stack()), "postReportAsks") {
			return false
		}
		close(lapsed)
		return true
	})
	ixs := raiseDecisions(t, fence, n, func(card string) (json.RawMessage, error) {
		if !strings.Contains(card, `"a":"ix"`) {
			reports.Add(1)
			return json.RawMessage(`{"message_id":"om_report"}`), nil
		}
		mu.Lock()
		defer mu.Unlock()
		for i := range n {
			if id := fmt.Sprintf("ix-defer-%02d", i); strings.Contains(card, id) {
				posted = append(posted, id)
			}
		}
		return json.RawMessage(fmt.Sprintf(`{"message_id":"om_ask_%d"}`, len(posted))), nil
	}, nil)
	order := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(posted)
	}

	waitChan(t, "lapse before the first decision card", 15*time.Second, lapsed)
	pollUntil(250*time.Millisecond, func() bool { return false }) // the refused send unwinds and defers the batch
	if got := order(); len(got) != 0 {
		t.Fatalf("decision cards sent while the fence was lapsed: %v", got)
	}
	fence.renew()
	pollUntil(10*time.Second, func() bool { return len(order()) >= n })
	var want []string
	for _, ix := range ixs {
		want = append(want, ix.ID)
	}
	if got := order(); !slices.Equal(got, want) {
		t.Fatalf("deferred decision cards posted as\n%v, want\n%v", got, want)
	}
}

// TestAuditFallbackRefusedBeforeSendIsDeferred: the content audit refuses a decision's card and the fence lapses before
// the content-free fallback card is sent. Nothing reached the chat, so the decision is deferred and its fallback card
// goes out, once, after the lease renews.
func TestAuditFallbackRefusedBeforeSendIsDeferred(t *testing.T) {
	fence := newControllableFence()
	var audited, fallbacks atomic.Int64
	var lapseOnce sync.Once
	lapsed := make(chan struct{})
	raiseDecisions(t, fence, 1, func(card string) (json.RawMessage, error) {
		if decisionCard(card, proto.Interaction{ID: "ix-defer-00"}) {
			audited.Add(1)
			return nil, &botcard.APIError{Op: "send", Code: 230028, Msg: "The messages do NOT pass the audit"}
		}
		for _, l := range []i18n.Lang{i18n.En, i18n.ZhHans, i18n.Ja} {
			if strings.Contains(card, i18n.T(l, "assistant-feishu_cards.sensitive_card_notice")) {
				fallbacks.Add(1)
				break
			}
		}
		return json.RawMessage(`{"message_id":"om_sent"}`), nil
	}, func() {
		// The fallback card's app link reads the status between the refused card and the fallback's own send.
		if audited.Load() > 0 && strings.Contains(string(debug.Stack()), "sensitiveAppLink") {
			lapseOnce.Do(func() { fence.lapse(); close(lapsed) })
		}
	})

	waitChan(t, "lapse between the audited card and its fallback", 15*time.Second, lapsed)
	pollUntil(250*time.Millisecond, func() bool { return false }) // the refused fallback unwinds and is deferred
	if got := fallbacks.Load(); got != 0 {
		t.Fatalf("%d fallback cards sent while the fence was lapsed", got)
	}
	fence.renew()
	if !pollUntil(5*time.Second, func() bool { return fallbacks.Load() > 0 }) {
		t.Fatalf("fallback card refused before send was lost after renewal: audited=%d fallbacks=0", audited.Load())
	}
	if pollUntil(500*time.Millisecond, func() bool { return fallbacks.Load() > 1 }) {
		t.Errorf("fallback card posted %d times, want once", fallbacks.Load())
	}
}
