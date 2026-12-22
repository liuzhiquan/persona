package integration_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/bus"
	"github.com/nwverse/persona/server/internal/rpc"
)

type hubDelivery struct {
	method       string
	title        string
	unverifiedP0 bool
}

// scriptedOldHub models a rolling-upgrade connection: a first handshake from a capable Hub, then a reconnect to an
// older Hub that does not advertise UnverifiedP0Held, in either manager.outbox batch mode or legacy per-item mode.
type scriptedOldHub struct {
	srv *httptest.Server

	mu     sync.Mutex
	mode   string // new, down, old-batch, old-legacy
	conn   *websocket.Conn
	events []hubDelivery
}

func newScriptedOldHub(t *testing.T) *scriptedOldHub {
	t.Helper()
	h := &scriptedOldHub{mode: "new"}
	h.srv = httptest.NewServer(http.HandlerFunc(h.serveHTTP))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *scriptedOldHub) setMode(mode string) {
	h.mu.Lock()
	h.mode = mode
	conn := h.conn
	if mode == "down" {
		h.conn = nil
	}
	h.mu.Unlock()
	if mode == "down" && conn != nil {
		_ = conn.CloseNow()
	}
}

func (h *scriptedOldHub) recordLocked(method string, n *assistantwire.Notification) {
	if n == nil {
		return
	}
	h.events = append(h.events, hubDelivery{method: method, title: n.Title, unverifiedP0: n.UnverifiedP0})
}

func (h *scriptedOldHub) recorded() []hubDelivery {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]hubDelivery(nil), h.events...)
}

func (h *scriptedOldHub) serveHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	mode := h.mode
	h.mu.Unlock()
	if mode == "down" {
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
		case assistantwire.MethodHello:
			h.mu.Lock()
			capable := h.mode == "new"
			h.mu.Unlock()
			grading := assistantwire.DefaultPushGradingEffective()
			grading.Actions.P1 = assistantwire.PushGradingActionPush
			return map[string]any{
				"owner": "owner", "locale": "en", "timezone": "UTC",
				"assistant":          map[string]any{"machine_id": "m1"},
				"unverified_p0_held": capable,
				"push_grading":       assistantwire.PushGradingSnapshot{Effective: grading, Base: grading},
			}, nil
		case assistantwire.MethodSnapshot:
			return map[string]any{}, nil
		case assistantwire.MethodOutbox:
			var o assistantwire.Outbox
			if err := json.Unmarshal(params, &o); err != nil {
				return nil, &rpc.Error{Code: bus.CodeInvalidParams, Message: err.Error()}
			}
			h.mu.Lock()
			legacy := h.mode == "old-legacy"
			if !legacy {
				for i := range o.Items {
					h.recordLocked("outbox", o.Items[i].Notification)
				}
			}
			h.mu.Unlock()
			if legacy {
				return nil, &rpc.Error{Code: bus.CodeUnknownMethod, Message: "unknown method"}
			}
			res := assistantwire.OutboxResult{Done: []string{}}
			one := 1
			for _, it := range o.Items {
				res.Done = append(res.Done, it.ID)
				if it.Notification != nil {
					res.Notifications = append(res.Notifications, assistantwire.OutboxNotificationResult{
						ID: assistantwire.NotificationID(it.Notification.ID), Result: assistantwire.NotifyResult{OK: true, Devices: &one},
					})
				}
			}
			return res, nil
		case assistantwire.MethodNotify:
			var p assistantwire.NotifyRequest
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, &rpc.Error{Code: bus.CodeInvalidParams, Message: err.Error()}
			}
			h.mu.Lock()
			h.recordLocked("notify", &p.Notification)
			h.mu.Unlock()
			one := 1
			return assistantwire.NotifyResult{OK: true, Devices: &one}, nil
		}
		return map[string]any{}, nil
	}
	_ = p.Serve(r.Context(), conn)
}

func TestOldHubOutboxReplayHoldsUnverifiedP0Locally(t *testing.T) {
	for _, tc := range []struct {
		name        string
		oldMode     string
		wantSubVia  string
		wantNotifyN int
	}{
		{name: "batch outbox replay", oldMode: "old-batch", wantSubVia: "outbox"},
		{name: "legacy per-item replay", oldMode: "old-legacy", wantSubVia: "notify", wantNotifyN: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			stub := newScriptedOldHub(t)
			st := boundaryStore(t)
			outbox := &ledgerOutbox{}
			b := assistant.NewBusHub(assistant.BusOptions{
				Hub: stub.srv.URL, Token: "jb_x", Logf: t.Logf, Backoff: 20 * time.Millisecond, Outbox: outbox,
			})
			svc := assistant.New(assistant.Options{Hub: b, Store: func() assistant.Store { return st }, Logf: t.Logf})
			runCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = b.Serve(runCtx, svc)
			}()
			t.Cleanup(func() {
				cancel()
				<-done
			})
			waitCtx, waitCancel := context.WithTimeout(ctx, 15*time.Second)
			defer waitCancel()
			if err := b.WaitConnected(waitCtx); err != nil {
				t.Fatalf("manager did not connect to the capable hub: %v", err)
			}

			stub.setMode("down")
			waitForCondition(t, "manager sees the hub away", func() bool { return !b.Connected() })

			p0Raw, _ := json.Marshal(map[string]any{"title": "Unverified P0", "body": "Model claims urgency", "push_level": "P0"})
			if res := svc.Tool(ctx, assistant.ToolCall{Name: "notify_user", Arguments: p0Raw, MachineID: "m1", SessionID: "conv-main"}); res.IsError {
				t.Fatalf("queued unverified P0 failed: %+v", res)
			}
			subRaw, _ := json.Marshal(map[string]any{"title": "Sub notice", "body": "details for Sub notice"})
			if res := svc.Tool(ctx, assistant.ToolCall{Name: "notify_user", Arguments: subRaw, MachineID: "m1", SessionID: "sub-conv"}); res.IsError {
				t.Fatalf("queued subscribed notice failed: %+v", res)
			}
			outbox.mu.Lock()
			queued := slices.Clone(outbox.items)
			outbox.mu.Unlock()
			pushes := 0
			for _, it := range queued {
				if it.Kind == "push" {
					pushes++
				}
			}
			if pushes != 2 {
				t.Fatalf("queued outbox pushes = %d (items %+v), want 2", pushes, queued)
			}

			stub.setMode(tc.oldMode)
			waitForCondition(t, "outbox replay drains against the older hub", func() bool {
				ledger := boundaryLedger(t, st)
				return outbox.len() == 0 &&
					ledger["notify_user"].Held == 1 && ledger["notify_user"].N == 0 &&
					ledger["notify_scheduled"].N == 1 && ledger["notify_scheduled"].Held == 0
			})
			ledger := boundaryLedger(t, st)
			if got := ledger["notify_user"]; got.Category != 0 || got.N != 0 || got.Held != 1 {
				t.Fatalf("notify_user ledger = %+v, want category 0 N=0 Held=1", got)
			}
			if got := ledger["notify_scheduled"]; got.Category != 7 || got.N != 1 || got.Held != 0 {
				t.Fatalf("notify_scheduled ledger = %+v, want category 7 N=1", got)
			}
			events := stub.recorded()
			for _, ev := range events {
				if ev.unverifiedP0 || ev.title == "Unverified P0" {
					t.Fatalf("older hub received the unverified P0 via %s: %+v", ev.method, ev)
				}
			}
			subVia, subCount, notifyCount := "", 0, 0
			for _, ev := range events {
				if ev.method == "notify" {
					notifyCount++
				}
				if ev.title == "Sub notice" {
					subVia = ev.method
					subCount++
				}
			}
			if subCount != 1 || subVia != tc.wantSubVia || notifyCount != tc.wantNotifyN {
				t.Fatalf("subscribed delivery events = %+v, want once via %s (notify calls %d)", events, tc.wantSubVia, tc.wantNotifyN)
			}
		})
	}
}
