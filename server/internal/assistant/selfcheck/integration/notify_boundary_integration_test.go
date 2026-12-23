package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistant/schedule"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/bus"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/rpc"
)

// durableNotifyHub is a bus Hub stub that models a current Hub's durable handover result cache: each notification ID
// is delivered once, its final receipt survives a Hub restart, and duplicates replay that receipt. The memory cache
// models the old process's cache, cleared on restart, while durable keeps the persisted result.
type durableNotifyHub struct {
	srv *httptest.Server

	mu        sync.Mutex
	up        bool
	memory    map[string]assistantwire.NotifyResult
	durable   map[string]assistantwire.NotifyResult
	delivered map[string]int
	results   func(assistantwire.Notification) assistantwire.NotifyResult
	conn      *websocket.Conn
}

func newDurableNotifyHub(t *testing.T, results func(assistantwire.Notification) assistantwire.NotifyResult) *durableNotifyHub {
	t.Helper()
	h := &durableNotifyHub{
		up:        false,
		memory:    map[string]assistantwire.NotifyResult{},
		durable:   map[string]assistantwire.NotifyResult{},
		delivered: map[string]int{},
		results:   results,
	}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		up := h.up
		h.mu.Unlock()
		if !up {
			http.Error(w, "away", http.StatusServiceUnavailable)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		h.mu.Lock()
		h.conn = ws
		h.mu.Unlock()
		conn := bus.NewConn(r.Context(), ws)
		p := rpc.New("h", conn)
		p.OnRequest = func(_ context.Context, method string, params json.RawMessage) (any, error) {
			switch method {
			case assistantwire.MethodHello, assistantwire.MethodSnapshot:
				return map[string]any{}, nil
			case assistantwire.MethodOutbox:
				var o assistantwire.Outbox
				if err := json.Unmarshal(params, &o); err != nil {
					return nil, &rpc.Error{Code: bus.CodeInvalidParams, Message: err.Error()}
				}
				res := assistantwire.OutboxResult{Done: []string{}}
				for _, it := range o.Items {
					res.Done = append(res.Done, it.ID)
					if it.Notification != nil {
						out := h.deliver(*it.Notification)
						res.Notifications = append(res.Notifications, assistantwire.OutboxNotificationResult{
							ID: assistantwire.NotificationID(it.Notification.ID), Result: out,
						})
					}
				}
				return res, nil
			case assistantwire.MethodNotify:
				var p assistantwire.NotifyRequest
				if err := json.Unmarshal(params, &p); err != nil {
					return nil, &rpc.Error{Code: bus.CodeInvalidParams, Message: err.Error()}
				}
				return h.deliver(p.Notification), nil
			}
			return nil, &rpc.Error{Code: "not_found", Message: method}
		}
		_ = p.Serve(r.Context(), conn)
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *durableNotifyHub) deliver(n assistantwire.Notification) assistantwire.NotifyResult {
	h.mu.Lock()
	defer h.mu.Unlock()
	if res, ok := h.memory[n.ID]; ok {
		return res
	}
	if res, ok := h.durable[n.ID]; ok {
		h.memory[n.ID] = res
		return res
	}
	h.delivered[n.ID]++
	res := assistantwire.NotifyResult{OK: true, Devices: ptrInt(1)}
	if h.results != nil {
		res = h.results(n)
	}
	h.memory[n.ID] = res
	h.durable[n.ID] = res
	return res
}

func (h *durableNotifyHub) restart() {
	h.mu.Lock()
	c := h.conn
	h.memory = map[string]assistantwire.NotifyResult{}
	h.mu.Unlock()
	if c != nil {
		_ = c.CloseNow()
	}
}

func (h *durableNotifyHub) setUp(up bool) {
	h.mu.Lock()
	h.up = up
	h.mu.Unlock()
}

func (h *durableNotifyHub) deliveries(id string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.delivered[id]
}

func ptrInt(n int) *int { return &n }

// cardFailStore lets one test fail card-ledger settlement atomically without affecting the other manager settings.
type cardFailStore struct {
	*integrationStore
	mu        sync.Mutex
	failCards bool
}

func (s *cardFailStore) PutSettings(ctx context.Context, values map[string]any) error {
	s.mu.Lock()
	fail := s.failCards
	s.mu.Unlock()
	if fail {
		if _, ok := values["assistant.card_ledger"]; ok {
			return errors.New("injected card ledger settlement write failure")
		}
	}
	return s.integrationStore.PutSettings(ctx, values)
}

func (s *cardFailStore) setFailCard(fail bool) {
	s.mu.Lock()
	s.failCards = fail
	s.mu.Unlock()
}

func boundaryStore(t *testing.T) *integrationStore {
	t.Helper()
	ctx := context.Background()
	st := &integrationStore{MemStore: &platformtest.MemStore{}}
	if err := st.PutSetting(ctx, "assistant", map[string]any{"machine_id": "m1", "main": "conv-main", "timezone": "UTC"}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSetting(ctx, "assistant.tasks", []schedule.Task{{
		ID: "rt_sub", Title: "Build watch", Prompt: "Watch the build", Repeat: schedule.RepeatInterval, EveryMinutes: 15,
		Enabled: true, Push: assistantwire.PushAsked, RunMachineID: "m1", RunSessionID: "sub-conv",
	}}); err != nil {
		t.Fatal(err)
	}
	return st
}

type boundaryManager struct {
	svc  *assistant.Service
	stop context.CancelFunc
	done chan struct{}
}

func startBoundaryManager(t *testing.T, hubURL string, store assistant.Store, outbox assistant.OutboxStore) *boundaryManager {
	t.Helper()
	b := assistant.NewBusHub(assistant.BusOptions{Hub: hubURL, Token: "jb_x", Logf: t.Logf, Backoff: 20 * time.Millisecond, Outbox: outbox})
	svc := assistant.New(assistant.Options{Hub: b, Store: func() assistant.Store { return store }, Logf: t.Logf})
	ctx, cancel := context.WithCancel(context.Background())
	m := &boundaryManager{svc: svc, stop: cancel, done: make(chan struct{})}
	go func() {
		defer close(m.done)
		_ = b.Serve(ctx, svc)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-m.done:
		default:
			<-m.done
		}
	})
	return m
}

func (m *boundaryManager) close() {
	m.stop()
	<-m.done
}

func boundaryLedger(t *testing.T, st assistant.Store) map[string]assistantwire.CardLedgerCount {
	t.Helper()
	var ledger map[string][]assistantwire.CardLedgerCount
	found, err := st.Setting(context.Background(), "assistant.card_ledger", &ledger)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]assistantwire.CardLedgerCount{}
	if !found {
		return out
	}
	for _, rows := range ledger {
		for _, r := range rows {
			cur := out[r.Source]
			cur.Source, cur.Category = r.Source, r.Category
			cur.N += r.N
			cur.Held += r.Held
			out[r.Source] = cur
		}
	}
	return out
}

// Combined boundary regression: a queued notification is dispatched once, card-ledger settlement fails, the hub
// restarts without its in-memory receipt cache, and the retry settles from the durable receipt. A duplicate replay
// after settlement counts nothing more.
func TestLedgerWriteFailureThenHubRestartSettlesOnce(t *testing.T) {
	ctx := context.Background()
	st := boundaryStore(t)
	faulty := &cardFailStore{integrationStore: st}
	hub := newDurableNotifyHub(t, func(assistantwire.Notification) assistantwire.NotifyResult {
		return assistantwire.NotifyResult{OK: true, Devices: ptrInt(1)}
	})
	outbox := &ledgerOutbox{}
	manager := startBoundaryManager(t, hub.srv.URL, faulty, outbox)

	raw, _ := json.Marshal(map[string]any{"title": "Queued settlement", "body": "Must settle once"})
	res := manager.svc.Tool(ctx, assistant.ToolCall{Name: "notify_user", Arguments: raw, MachineID: "m1", SessionID: "sub-conv"})
	if res.IsError {
		t.Fatalf("queued notify_user failed: %+v", res)
	}
	outbox.mu.Lock()
	if len(outbox.items) == 0 || outbox.items[0].ID == "" || outbox.items[0].CardSource != "notify_scheduled" {
		outbox.mu.Unlock()
		t.Fatalf("queued outbox = %+v, want durable card metadata", outbox.items)
	}
	noticeID := outbox.items[0].ID
	noticeBody := append([]byte(nil), outbox.items[0].Body...)
	outbox.mu.Unlock()

	faulty.setFailCard(true)
	hub.setUp(true)
	manager.close()
	manager = startBoundaryManager(t, hub.srv.URL, faulty, outbox)
	waitForCondition(t, "hub dispatch with failing ledger write", func() bool {
		return hub.deliveries(noticeID) == 1 && outbox.len() > 0 && boundaryLedger(t, st)["notify_scheduled"].N == 0
	})

	// Hub restarts and loses its in-memory cache, keeping the durable receipt; the manager retries settlement.
	hub.restart()
	faulty.setFailCard(false)
	manager.close()
	manager = startBoundaryManager(t, hub.srv.URL, faulty, outbox)
	waitForCondition(t, "outbox settles from durable receipt after hub restart", func() bool {
		return outbox.len() == 0 && boundaryLedger(t, st)["notify_scheduled"].N == 1
	})
	if got := hub.deliveries(noticeID); got != 1 {
		t.Fatalf("hub dispatched %d times, want 1", got)
	}
	if got := boundaryLedger(t, st)["notify_scheduled"]; got.N != 1 || got.Category != 7 {
		t.Fatalf("ledger = %+v, want category 7 N=1", got)
	}

	// A duplicate replay of the same ID after settlement is a no-op.
	outbox.seedItem(db.OutboxItem{ID: noticeID, Kind: "push", Body: noticeBody, CardSource: "notify_scheduled", CardOwner: "sub-conv"})
	manager.close()
	manager = startBoundaryManager(t, hub.srv.URL, faulty, outbox)
	waitForCondition(t, "duplicate replay drained", func() bool { return outbox.len() == 0 })
	if got := boundaryLedger(t, st)["notify_scheduled"]; got.N != 1 {
		t.Fatalf("ledger after duplicate replay = %+v, want N=1", got)
	}
	if got := hub.deliveries(noticeID); got != 1 {
		t.Fatalf("duplicate replay dispatched %d times, want 1", got)
	}
}

func (m *ledgerOutbox) seedItem(it db.OutboxItem) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	it.Seq = m.seq
	if it.CreatedAt.IsZero() {
		it.CreatedAt = time.Now()
	}
	m.items = append(m.items, it)
}

// Full outbox capacity write failure: when the 1,001st push cannot be enqueued, the existing 1,000 items keep their
// durable card metadata and all settle once.
func TestFullOutboxWriteFailurePreservesCardMetadata(t *testing.T) {
	ctx := context.Background()
	st := boundaryStore(t)
	hub := newDurableNotifyHub(t, func(assistantwire.Notification) assistantwire.NotifyResult {
		return assistantwire.NotifyResult{OK: true, Devices: ptrInt(1)}
	})
	outbox := &failableOutbox{ledgerOutbox: &ledgerOutbox{}}
	for i := range 1000 {
		id := fmt.Sprintf("ntf_seed_%04d", i)
		body := []byte(fmt.Sprintf(`{"id":%q,"kind":"assistant","title":"seed"}`, id))
		outbox.seedItem(db.OutboxItem{ID: id, Kind: "push", Body: body, CardSource: "notify_scheduled", CardOwner: "sub-conv"})
	}
	outbox.setFailAdd(true)
	raw, _ := json.Marshal(map[string]any{"title": "Overflow", "body": "Must not evict metadata"})
	b := assistant.NewBusHub(assistant.BusOptions{Hub: hub.srv.URL, Token: "jb_x", Logf: t.Logf, Backoff: 20 * time.Millisecond, Outbox: outbox})
	svc := assistant.New(assistant.Options{Hub: b, Store: func() assistant.Store { return st }, Logf: t.Logf})
	_ = svc.Tool(ctx, assistant.ToolCall{Name: "notify_user", Arguments: raw, MachineID: "m1", SessionID: "sub-conv"})
	outbox.mu.Lock()
	count, first := len(outbox.items), outbox.items[0]
	outbox.mu.Unlock()
	if count != 1000 || first.CardSource != "notify_scheduled" || first.CardOwner != "sub-conv" {
		t.Fatalf("outbox after failed full enqueue: count=%d first=%+v, want 1000 with preserved metadata", count, first)
	}

	outbox.setFailAdd(false)
	hub.setUp(true)
	manager := startBoundaryManager(t, hub.srv.URL, st, outbox)
	defer manager.close()
	waitForCondition(t, "all queued cards settle once", func() bool {
		return outbox.len() == 0 && boundaryLedger(t, st)["notify_scheduled"].N == 1000
	})
	if got := boundaryLedger(t, st)["notify_scheduled"]; got.N != 1000 || got.Held != 0 || got.Category != 7 {
		t.Fatalf("ledger = %+v, want category 7 N=1000", got)
	}
}

type failableOutbox struct {
	*ledgerOutbox
	mu      sync.Mutex
	failAdd bool
}

// Reply and decision pushes replayed with explicit zero-device receipts settle neither pushed nor held, and their
// tombstones keep a duplicate replay from ever counting them.
func TestOutboxReplayZeroDeviceReplyAndDecideSettlesNothing(t *testing.T) {
	st := boundaryStore(t)
	hub := newDurableNotifyHub(t, func(n assistantwire.Notification) assistantwire.NotifyResult {
		return assistantwire.NotifyResult{OK: true, Devices: ptrInt(0), Reason: "no_device"}
	})
	outbox := &ledgerOutbox{}
	now := time.Now().UTC()
	for _, it := range []db.OutboxItem{
		{ID: "ntf_reply_zero", Kind: "push", CardSource: "agent_reply", CardOwner: "side-conv",
			Body: []byte(`{"id":"ntf_reply_zero","kind":"reply","title":"Agent","body":"Which branch?","device_id":"m1","session_id":"side-conv"}`)},
		{ID: "ntf_decide_zero", Kind: "push", CardSource: "decision_direction", CardOwner: "conv-main",
			Body: []byte(`{"id":"ntf_decide_zero","kind":"decide","title":"Decision","body":"Pick","device_id":"m1","session_id":"conv-main","todo":{"id":"td_zero","asked_at":"2026-12-22T10:00:00Z","recommend":"A"}}`)},
	} {
		it.CreatedAt = now
		outbox.seedItem(it)
	}
	hub.setUp(true)
	manager := startBoundaryManager(t, hub.srv.URL, st, outbox)
	defer manager.close()
	waitForCondition(t, "zero-device reply and decide settle", func() bool {
		var pending map[string]json.RawMessage
		_, _ = st.Setting(context.Background(), "assistant.card_ledger_pending", &pending)
		var settled map[string]time.Time
		_, _ = st.Setting(context.Background(), "assistant.card_ledger_settled", &settled)
		return outbox.len() == 0 && len(pending) == 0 && len(settled) == 2
	})
	ledger := boundaryLedger(t, st)
	if r := ledger["agent_reply"]; r.N != 0 || r.Held != 0 {
		t.Fatalf("zero-device agent_reply ledger = %+v, want no count", r)
	}
	if r := ledger["decision_direction"]; r.N != 0 || r.Held != 0 {
		t.Fatalf("zero-device decision_direction ledger = %+v, want no count", r)
	}
	var settled map[string]time.Time
	if found, err := st.Setting(context.Background(), "assistant.card_ledger_settled", &settled); err != nil || !found || len(settled) != 2 {
		t.Fatalf("settled tombstones found=%v len=%d err=%v, want two", found, len(settled), err)
	}
	// Duplicate replay must not revive them.
	outbox.seedItem(db.OutboxItem{ID: "ntf_reply_zero", Kind: "push", CardSource: "agent_reply", CardOwner: "side-conv",
		Body: []byte(`{"id":"ntf_reply_zero","kind":"reply","title":"Agent","body":"Which branch?","device_id":"m1","session_id":"side-conv"}`)})
	manager.close()
	manager = startBoundaryManager(t, hub.srv.URL, st, outbox)
	waitForCondition(t, "duplicate zero-device replay drained", func() bool { return outbox.len() == 0 })
	if r := boundaryLedger(t, st)["agent_reply"]; r.N != 0 || r.Held != 0 {
		t.Fatalf("after duplicate replay agent_reply ledger = %+v, want no count", r)
	}
}

func (o *failableOutbox) setFailAdd(fail bool) {
	o.mu.Lock()
	o.failAdd = fail
	o.mu.Unlock()
}

func (o *failableOutbox) OutboxAdd(ctx context.Context, it db.OutboxItem, keep int, staleBefore time.Time) error {
	o.mu.Lock()
	fail := o.failAdd
	o.mu.Unlock()
	if fail {
		return errors.New("injected outbox write failure")
	}
	return o.ledgerOutbox.OutboxAdd(ctx, it, keep, staleBefore)
}
