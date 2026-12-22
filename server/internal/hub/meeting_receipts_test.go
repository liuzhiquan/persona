package hub

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/hub/clientop/clientoptest"
)

// reclaimingStore is clientOpsStore that takes back an unknown operation (db.DB.ReclaimClientOp).
type reclaimingStore struct{ *clientOpsStore }

func (s reclaimingStore) ReclaimClientOp(_ context.Context, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, ok := s.ops[id]
	if !ok || op.State != "unknown" {
		return false, nil
	}
	op.State = "pending"
	s.ops[id] = op
	return true, nil
}

// Just me and the follow-up keep a receipt derived from the body's id. The shared client-op check covers replay,
// conflicting bodies, passthrough and reclaim through the real Hub store.
func TestMeetingBodyIDReceipts(t *testing.T) {
	store := reclaimingStore{&clientOpsStore{ops: map[string]db.ClientOp{}}}
	h := &Hub{store: store}
	clientoptest.CheckBodyIDReceipts(t, h.withBodyIDReceipt, meetingJustMeOp, meetingFollowupOp, func() {
		store.mu.Lock()
		defer store.mu.Unlock()
		for id, op := range store.ops {
			if op.Kind == meetingFollowupOp {
				op.State, op.Result = "unknown", nil
				store.ops[id] = op
			}
		}
	})
}

// Extension delegation keeps the receipt on the manager selected by route ownership: a replay cannot fall back to
// the default manager or run the same id on a second manager.
func TestExtensionMeetingReceiptsStayWithSelectedManager(t *testing.T) {
	h, _, mux := newReceiptHub(t)
	h.bus.idents = &memIdents{}
	busMux := http.NewServeMux()
	h.busRoutes(busMux)
	srv := httptest.NewServer(busMux)
	t.Cleanup(srv.Close)
	assistant := connectFakeManager(t, h, srv, assistantwire.AssistantID)
	const otherID = "m-c5bmeeting"
	other := connectFakeManager(t, h, srv, otherID)
	t.Cleanup(func() {
		for _, c := range h.stopBus() {
			_ = c.ws.CloseNow()
		}
	})
	report := &extwire.Report{APIs: []extwire.APIPrefix{{Prefix: "recordings", Routes: []string{"POST /{id}/just-me"}}}}
	h.keepExtReport(assistantwire.AssistantID, report)
	h.keepExtReport(otherID, report)
	path := "/api/v1/recordings/0f8fad5b-d9cb-469f-a165-70867728950e/just-me"
	type answer struct{ Who, Code string }
	send := func(manager, body string, viaHeader ...bool) (int, answer) {
		return clientoptest.PostManagerJSON[answer](t, mux, h.cfg.Token, path, body, manager, len(viaHeader) > 0 && viaHeader[0])
	}
	bodyA := `{"id":"a0000000-0000-4000-8000-000000000011","text":"hello"}`
	if code, out := send("", bodyA); code != http.StatusOK || out.Who != assistantwire.AssistantID || assistant.accepts.Load() != 1 {
		t.Fatalf("assistant first: %d %v, calls=%d", code, out, assistant.accepts.Load())
	}
	if code, _ := send("", bodyA); code != http.StatusOK || assistant.accepts.Load() != 1 {
		t.Fatalf("assistant retry: %d, calls=%d", code, assistant.accepts.Load())
	}
	if code, out := send("", `{"id":"a0000000-0000-4000-8000-000000000011","text":"changed"}`); code != http.StatusConflict || out.Code != "op_id_reused" || assistant.accepts.Load() != 1 {
		t.Fatalf("assistant conflicting body: %d %v, calls=%d", code, out, assistant.accepts.Load())
	}
	for _, viaHeader := range []bool{true, false} {
		if code, out := send(otherID, bodyA, viaHeader); code != http.StatusConflict || out.Code != "op_id_reused" {
			t.Fatalf("same body id on another manager (header=%v): %d %v", viaHeader, code, out)
		}
	}
	if other.accepts.Load() != 0 || assistant.accepts.Load() != 1 {
		t.Fatalf("cross-manager replay ran a manager: assistant=%d other=%d", assistant.accepts.Load(), other.accepts.Load())
	}
	bodyB := `{"id":"b0000000-0000-4000-8000-000000000011","text":"hello"}`
	if code, out := send(otherID, bodyB); code != http.StatusOK || out.Who != otherID || other.accepts.Load() != 1 {
		t.Fatalf("other first: %d %v, calls=%d", code, out, other.accepts.Load())
	}
	if code, _ := send(otherID, bodyB); code != http.StatusOK || other.accepts.Load() != 1 || assistant.accepts.Load() != 1 {
		t.Fatalf("other retry crossed managers: assistant=%d other=%d", assistant.accepts.Load(), other.accepts.Load())
	}
}

// Native meeting routes resolve the manager before claiming a body-derived receipt. The receipt target, its digest
// and the relay therefore all name the same manager, whether selection came from a header or the query.
func TestNativeMeetingReceiptsBindResolvedManager(t *testing.T) {
	h, _, mux := newReceiptHub(t)
	h.bus.idents = &memIdents{}
	busMux := http.NewServeMux()
	h.busRoutes(busMux)
	srv := httptest.NewServer(busMux)
	t.Cleanup(srv.Close)
	assistant := connectFakeManager(t, h, srv, assistantwire.AssistantID)
	const otherID = "m-c5cnativemeeting"
	other := connectFakeManager(t, h, srv, otherID)
	t.Cleanup(func() {
		for _, c := range h.stopBus() {
			_ = c.ws.CloseNow()
		}
	})

	type answer struct {
		Who  string `json:"who"`
		Code string `json:"code"`
	}
	send := func(t *testing.T, route, body, manager string, viaHeader bool) (int, answer) {
		t.Helper()
		return clientoptest.PostManagerJSON[answer](t, mux, h.cfg.Token, route, body, manager, viaHeader)
	}
	httpCalls := func(f *fakeManager) (n int) {
		for {
			select {
			case <-f.got:
				n++
			default:
				return n
			}
		}
	}

	for i, tc := range []struct {
		kind  string
		route string
	}{
		{meetingJustMeOp, "/api/v1/recordings/0f8fad5b-d9cb-469f-a165-70867728950e/just-me"},
		{meetingFollowupOp, "/api/v1/recordings/0f8fad5b-d9cb-469f-a165-70867728950e/followup"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			opID := fmt.Sprintf("c0000000-0000-4000-8000-%012d", i+1)
			body := `{"id":"` + opID + `","text":"hello"}`

			// An unknown target is rejected before a receipt is claimed, so the same operation id remains usable on
			// the manager the caller actually selects next.
			if code, out := send(t, tc.route, body, "m-not-a-manager", true); code != http.StatusNotFound || out.Code != "no_manager" {
				t.Fatalf("invalid target: %d %+v", code, out)
			}
			if n := httpCalls(other); n != 0 {
				t.Fatalf("invalid target reached the second manager %d times", n)
			}

			if code, out := send(t, tc.route, body, assistantwire.AssistantID, true); code != http.StatusOK || out.Who != assistantwire.AssistantID {
				t.Fatalf("first: %d %+v", code, out)
			}
			if n := httpCalls(assistant); n != 1 {
				t.Fatalf("first reached assistant %d times", n)
			}
			// The same effective target selected through the other transport replays locally.
			if code, out := send(t, tc.route, body, assistantwire.AssistantID, false); code != http.StatusOK || out.Who != assistantwire.AssistantID {
				t.Fatalf("same-target replay: %d %+v", code, out)
			}
			if n := httpCalls(assistant); n != 0 {
				t.Fatalf("replay reached assistant again: %d", n)
			}
			for _, viaHeader := range []bool{true, false} {
				if code, out := send(t, tc.route, body, otherID, viaHeader); code != http.StatusConflict || out.Code != "op_id_reused" {
					t.Fatalf("changed target (header=%v): %d %+v", viaHeader, code, out)
				}
			}
			if n := httpCalls(other); n != 0 {
				t.Fatalf("changed target reached second manager %d times", n)
			}
			if n := httpCalls(assistant); n != 0 {
				t.Fatalf("changed target replayed assistant %d times", n)
			}
		})
	}
}

// A Just me call the manager refused for sure keeps its definite answer for a later retry.
func TestMeetingJustMeReceiptReplaysFailures(t *testing.T) {
	clientoptest.CheckBodyIDFailureReplays(t, meetingJustMeOp, func() clientoptest.BodyIDFailureHarness {
		store := reclaimingStore{&clientOpsStore{ops: map[string]db.ClientOp{}}}
		h := &Hub{store: store}
		return clientoptest.BodyIDFailureHarness{Wrap: h.withBodyIDReceipt, Calls: &atomic.Int32{}}
	})
}
