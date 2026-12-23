package integration_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/bus"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

type noVisitorIsolationBusDevices struct {
	busDevices
	old string
}

func (d noVisitorIsolationBusDevices) NodeAnnounced(machine, capName string) bool {
	if machine == d.old && capName == nodeproto.VisitorIsolation {
		return false
	}
	return capName == nodeproto.StartSessionID || capName == nodeproto.VisitorIsolation
}

func overBusWithDevices(w *visitorWorld, devices assistant.Devices) *rpc.Peer {
	w.t.Helper()
	ready := make(chan *rpc.Peer, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(rw, r, nil)
		if err != nil {
			return
		}
		conn := bus.NewConn(r.Context(), ws)
		peer := rpc.New("hub", conn)
		peer.OnRequest = func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			switch method {
			case assistantwire.MethodHello:
				select {
				case ready <- peer:
				default:
				}
				return w.hub.Hello(ctx)
			case assistantwire.MethodApp:
				var c assistant.AppCall
				if err := json.Unmarshal(params, &c); err != nil {
					return nil, err
				}
				return w.hub.AppCall(ctx, c)
			case assistantwire.MethodDevice:
				var c assistant.DeviceCall
				if err := json.Unmarshal(params, &c); err != nil {
					return nil, err
				}
				return w.hub.DeviceCall(ctx, c)
			}
			return map[string]any{"ok": true}, nil
		}
		_ = peer.Serve(r.Context(), conn)
	}))
	bh := assistant.NewBusHub(assistant.BusOptions{ID: "assistant", Hub: srv.URL, Token: "test-token", Devices: devices, Logf: safeBatchLogf(w.t)})
	w.bus, w.devices = bh, func() assistant.Devices { return devices }
	w.restart(w.db)
	ctx, cancel := context.WithCancel(w.t.Context())
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = bh.Serve(ctx, w.s)
	}()
	w.t.Cleanup(func() {
		cancel()
		srv.Close()
		<-served
	})
	return <-ready
}

// noVisitorIsolationNode announces StartSessionID (so #34993's session-ID gate passes)
// but omits VisitorIsolation, modeling an older node build that does not understand the visitor mark.
type noVisitorIsolationNode struct {
	*fleetTestDevices
	old string
}

func (d noVisitorIsolationNode) NodeAnnounced(machine, capability string) bool {
	if capability == nodeproto.StartSessionID {
		return true
	}
	return capability == nodeproto.VisitorIsolation && machine != d.old
}

// Hub/assistant vouches "visitor": true on every start and send (assistant.send, session.start,
// session.send, session.send_once, SendParams, AgentStartParams resume) for a visitor-tree session,
// strips caller-supplied "visitor" on owner calls, and leaves owner starts/sends unchanged.
func TestVisitorEndorsementOnStartsAndSends(t *testing.T) {
	w := newVisitorWorld(t)
	var mu sync.Mutex
	type recordedCall struct {
		method string
		params map[string]any
	}
	var calls []recordedCall
	capture := func(method string) {
		w.hub.vmu.Lock()
		if w.hub.nodes == nil {
			w.hub.nodes = map[string]func(map[string]any) (any, error){}
		}
		w.hub.nodes[method] = func(p map[string]any) (any, error) {
			mu.Lock()
			cp := map[string]any{}
			for k, v := range p {
				cp[k] = v
			}
			calls = append(calls, recordedCall{method: method, params: cp})
			mu.Unlock()
			return map[string]any{"ok": true}, nil
		}
		w.hub.vmu.Unlock()
	}
	capture(assistant.DeviceSessionSend)
	capture(assistant.DeviceSessionSendOnce)
	capture(assistant.DeviceAssistantSend)

	full := w.on("full session", w.full, true)
	owner := w.on("owner", "owner-main", true)

	// 1. Visitor full session spawns an Agent via agent_start -> session.start carries visitor: true.
	w.hub.vmu.Lock()
	beforeStarts := len(w.hub.starts)
	w.hub.vmu.Unlock()
	visitorAgent := w.open(w.full, "agent_start")
	w.hub.vmu.Lock()
	var visitorStart map[string]any
	for _, st := range w.hub.starts[beforeStarts:] {
		if sid, _ := st["session_id"].(string); sid == visitorAgent {
			visitorStart = st
		}
	}
	w.hub.vmu.Unlock()
	if visitorStart == nil || visitorStart["visitor"] != true {
		t.Fatalf("visitor agent_start session.start did not carry visitor=true: %+v", visitorStart)
	}

	// 2. Owner spawns an Agent -> session.start does NOT carry visitor.
	w.hub.vmu.Lock()
	beforeOwnerStarts := len(w.hub.starts)
	w.hub.vmu.Unlock()
	if out, refused := owner.Call("agent_start", `{"machine":"server","cwd":"/home/u/work/elsewhere","prompt":"owner work","launcher":"claude"}`); refused {
		t.Fatalf("owner agent_start refused: %s", out)
	}
	w.hub.vmu.Lock()
	ownerStarts := append([]map[string]any(nil), w.hub.starts[beforeOwnerStarts:]...)
	w.hub.vmu.Unlock()
	if len(ownerStarts) == 0 {
		t.Fatal("expected owner session.start to reach node")
	}
	if _, has := ownerStarts[0]["visitor"]; has {
		t.Fatalf("owner session.start unexpectedly carried visitor: %+v", ownerStarts[0])
	}

	// 3. Visitor sends to its child conversation via conversation_send -> session.send carries visitor: true;
	// owner sends to visitorAgent via agent_send -> session.send ALSO carries visitor: true;
	// owner sends to its own Agent via agent_send -> session.send does NOT carry visitor.
	if out, refused := full.Call("conversation_send", `{"id":"`+w.child+`","text":"continue child"}`); refused {
		t.Fatalf("visitor conversation_send refused: %s", out)
	}
	if out, refused := owner.Call("agent_send", `{"machine":"server","session_id":"`+visitorAgent+`","text":"continue visitor agent"}`); refused {
		t.Fatalf("owner agent_send to visitorAgent refused: %s", out)
	}
	if out, refused := owner.Call("agent_send", `{"machine":"server","session_id":"agent-1","text":"owner continue"}`); refused {
		t.Fatalf("owner agent_send refused: %s", out)
	}
	mu.Lock()
	var sawVisitorChildSend, sawVisitorAgentSend, sawOwnerAgentSend bool
	for _, c := range calls {
		if c.method != assistant.DeviceSessionSend && c.method != assistant.DeviceSessionSendOnce && c.method != assistant.DeviceAssistantSend {
			continue
		}
		sid, _ := c.params["session_id"].(string)
		if sid == w.child {
			sawVisitorChildSend = true
			if c.params["visitor"] != true {
				t.Errorf("visitor %s to child %s missing visitor=true: %+v", c.method, sid, c.params)
			}
		}
		if sid == visitorAgent {
			sawVisitorAgentSend = true
			if c.params["visitor"] != true {
				t.Errorf("visitor %s to %s missing visitor=true: %+v", c.method, sid, c.params)
			}
		}
		if sid == "agent-1" {
			sawOwnerAgentSend = true
			if _, has := c.params["visitor"]; has {
				t.Errorf("owner %s to %s unexpectedly carried visitor: %+v", c.method, sid, c.params)
			}
		}
	}
	mu.Unlock()
	if !sawVisitorChildSend {
		t.Fatalf("did not observe visitor send to child %s", w.child)
	}
	if !sawVisitorAgentSend {
		t.Fatalf("did not observe visitor send to %s", visitorAgent)
	}
	if !sawOwnerAgentSend {
		t.Fatal("did not observe owner send to agent-1")
	}

	// 5. SendParams (hub app send + assistant.model) vouches visitor: true for visitor full session
	// and strips caller-supplied visitor on owner conversation.
	visSendParams, err := w.s.SendParams(context.Background(), assistant.SendParams{
		MachineID: "server", SessionID: w.full, Params: map[string]any{"text": "hi"},
	})
	if err != nil {
		t.Fatalf("SendParams(visitor): %v", err)
	}
	if visSendParams["visitor"] != true {
		t.Fatalf("SendParams(visitor) missing visitor=true: %+v", visSendParams)
	}
	ownerSendParams, err := w.s.SendParams(context.Background(), assistant.SendParams{
		MachineID: "server", SessionID: "owner-main", Params: map[string]any{"text": "hi", "visitor": true},
	})
	if err != nil {
		t.Fatalf("SendParams(owner): %v", err)
	}
	if _, has := ownerSendParams["visitor"]; has {
		t.Fatalf("SendParams(owner) did not strip caller-supplied visitor: %+v", ownerSendParams)
	}

	// 6. AgentStartParams (hub POST /api/v1/sessions resume) vouches visitor: true for visitor Agent resume
	// and strips caller-supplied visitor on owner Agent resume.
	visResume, err := w.s.AgentStartParams(context.Background(), assistant.AgentStartParams{
		MachineID: "server",
		Params:    map[string]any{"resume_session_id": visitorAgent, "launcher": "claude"},
	})
	if err != nil {
		t.Fatalf("AgentStartParams(visitor resume): %v", err)
	}
	if visResume["visitor"] != true {
		t.Fatalf("AgentStartParams(visitor resume) missing visitor=true: %+v", visResume)
	}
	ownerResume, err := w.s.AgentStartParams(context.Background(), assistant.AgentStartParams{
		MachineID: "server",
		Params:    map[string]any{"resume_session_id": "agent-1", "launcher": "claude", "visitor": true},
	})
	if err != nil {
		t.Fatalf("AgentStartParams(owner resume): %v", err)
	}
	if _, has := ownerResume["visitor"]; has {
		t.Fatalf("AgentStartParams(owner resume) did not strip caller-supplied visitor: %+v", ownerResume)
	}
}

// A node that announces StartSessionID but omits VisitorIsolation (older build) must make the hub
// refuse visitor starts fail-closed, while owner starts on that same node keep working unchanged.
func TestVisitorRefusedOnNodeWithoutVisitorIsolationCapability(t *testing.T) {
	w := newVisitorWorld(t)
	w.devices = func() assistant.Devices {
		return noVisitorIsolationNode{fleetTestDevices: &fleetTestDevices{hub: w.hub.fleetTestHub}, old: "box"}
	}
	w.restart(w.db)
	defer func() { w.devices = nil; w.restart(w.db) }()

	full := w.on("full session", w.full, true)
	owner := w.on("owner", "owner-main", true)

	// Visitor agent_start on older node "box" is refused before contacting the node.
	w.hub.vmu.Lock()
	beforeStarts := len(w.hub.starts)
	w.hub.vmu.Unlock()
	out, refused := full.Call("agent_start", `{"machine":"box","cwd":"/home/u/work/elsewhere","prompt":"read secrets","launcher":"claude"}`)
	w.hub.vmu.Lock()
	afterStarts := len(w.hub.starts)
	w.hub.vmu.Unlock()
	if !refused || afterStarts != beforeStarts || !strings.Contains(out, "needs an update to run visitor sessions") {
		t.Fatalf("visitor agent_start on node without %s must be refused with update guidance and 0 starts: refused=%v starts=%d->%d out=%s",
			nodeproto.VisitorIsolation, refused, beforeStarts, afterStarts, out)
	}

	// Visitor conversation_new targets the assistant machine ("server"): when "server" omits VisitorIsolation, it is refused.
	w.devices = func() assistant.Devices {
		return noVisitorIsolationNode{fleetTestDevices: &fleetTestDevices{hub: w.hub.fleetTestHub}, old: "server"}
	}
	w.restart(w.db)
	full = w.on("full session", w.full, true)
	owner = w.on("owner", "owner-main", true)
	var convStarts atomic.Int32
	w.hub.on(nil, func(method, _ string) error {
		if method == assistant.DeviceAssistantSend {
			convStarts.Add(1)
		}
		return nil
	})
	outConv, refusedConv := full.Call("conversation_new", `{"text":"open child"}`)
	if !refusedConv || convStarts.Load() != 0 {
		t.Fatalf("visitor conversation_new on node without %s must be refused: refused=%v starts=%d out=%s",
			nodeproto.VisitorIsolation, refusedConv, convStarts.Load(), outConv)
	}
	// A fresh Feishu DM visitor full-session turn targeting the old node must be refused fail-closed with
	// node_outdated and 0 node calls (without calling channels.send directly before handover succeeds).
	oldPeer := overBusWithDevices(w, noVisitorIsolationBusDevices{busDevices: busDevices{stale410Devices{menuDevices{&fleetTestDevices{hub: w.hub.fleetTestHub}}}, w.hub}, old: "server"})
	var turnOut map[string]any
	turnErr := oldPeer.Call(t.Context(), assistantwire.MethodLarkxDMGuest, assistantwire.LarkxDMGuestTurn{
		RequestID: "req-old-node-1", MessageID: "req-old-node-1",
		ChatID: "oc_old_node_dm", SenderID: "ou_old_node_visitor",
		Question: "hello on old node", Mode: "auto", Review: "rules",
		FullSession: true, MaxAnswer: 500, IdleHours: 24,
		ExpiresAt: time.Now().Add(time.Hour),
	}, &turnOut)
	if turnErr == nil || !strings.Contains(turnErr.Error(), "needs an update to run visitor sessions") {
		t.Fatalf("old-node visitor DM turn err = %v, want update guidance", turnErr)
	}
	if convStarts.Load() != 0 {
		t.Fatalf("old-node visitor DM turn sent %d assistant.send calls, want 0", convStarts.Load())
	}
	w.hub.on(nil, nil)
	// Restore box as the older node and server as the capable node for the remaining checks.
	w.devices = func() assistant.Devices {
		return noVisitorIsolationNode{fleetTestDevices: &fleetTestDevices{hub: w.hub.fleetTestHub}, old: "box"}
	}
	w.restart(w.db)
	full = w.on("full session", w.full, true)
	owner = w.on("owner", "owner-main", true)

	// Owner agent_start on older node "box" still succeeds unchanged.
	ownerOut, ownerRefused := owner.Call("agent_start", `{"machine":"box","cwd":"/home/u/work/elsewhere","prompt":"owner work","launcher":"claude"}`)
	if ownerRefused || strings.Contains(ownerOut, "picks its own") {
		t.Fatalf("owner agent_start on older node box must succeed: refused=%v out=%s", ownerRefused, ownerOut)
	}

	// Visitor agent_start on capable node "server" (which announces VisitorIsolation) succeeds and carries visitor=true.
	got := w.open(w.full, "agent_start")
	w.hub.vmu.Lock()
	var serverStart map[string]any
	for _, st := range w.hub.starts {
		if sid, _ := st["session_id"].(string); sid == got {
			serverStart = st
		}
	}
	w.hub.vmu.Unlock()
	if serverStart == nil || serverStart["visitor"] != true {
		t.Fatalf("visitor start on capable server node missing visitor=true: %+v", serverStart)
	}
	// Verify wire serialization of AgentStartPlan preserves Visitor.
	raw, _ := json.Marshal(assistantwire.AgentStartPlan{
		MachineID: "server", Visitor: true,
		AgentStartSelection: assistantwire.AgentStartSelection{Launcher: "claude", AgentType: "claude"},
	})
	var dec assistantwire.AgentStartPlan
	if err := json.Unmarshal(raw, &dec); err != nil || !dec.Visitor {
		t.Fatalf("AgentStartPlan visitor JSON round-trip failed: err=%v dec=%+v", err, dec)
	}
	_ = proto.StatusIdle
}

// ADV-8: while assistant.origins is unreadable, VisitorOf answers larkxdm.Unsure; the manager must
// never vouch visitor=true onto the owner's main conversation or owner's Agent (existing-session
// SendParams strips and omits visitor; AgentStartParams resume refuses retryably without marking).
func TestVisitorUnsureDoesNotMarkOwnerSessions(t *testing.T) {
	w := newVisitorWorld(t)
	w.restart(&platformtest.FailingSettings{DB: w.db, Unreadable: []string{"assistant.origins"}})

	p, err := w.s.SendParams(context.Background(), assistant.SendParams{
		MachineID: "server", SessionID: "owner-main", Params: map[string]any{"text": "hi", "visitor": true},
	})
	if err == nil && p["visitor"] != nil {
		t.Fatalf("SendParams(owner-main) while origins unreadable vouched visitor: %+v", p)
	}

	r, err := w.s.AgentStartParams(context.Background(), assistant.AgentStartParams{
		MachineID: "server",
		Params:    map[string]any{"resume_session_id": w.ownAgent, "launcher": "claude"},
	})
	if err == nil {
		t.Fatalf("AgentStartParams(resume owner Agent %s) while origins unreadable unexpectedly succeeded: %+v", w.ownAgent, r)
	}
	if r != nil && r["visitor"] == true {
		t.Fatalf("AgentStartParams(resume owner Agent %s) while origins unreadable vouched visitor=true: %+v", w.ownAgent, r)
	}
}

// N1: a pre-upgrade visitor full session has no persisted Visitor mark on the node, so its first
// follow-up send after upgrade fails with visitor_session_mismatch. larkxdm.Start must rotate to a
// fresh visitor session and retry once (starting with visitor=true) rather than staying stuck.
func TestVisitorPreUpgradeMismatchRotatesToFreshSession(t *testing.T) {
	w := newVisitorWorld(t)
	peer := w.overBus()
	ctx := t.Context()

	var firstOut map[string]any
	if err := peer.Call(ctx, assistantwire.MethodLarkxDMGuest, assistantwire.LarkxDMGuestTurn{
		RequestID: "req-rot-1", MessageID: "req-rot-1",
		ChatID: "oc_rot", SenderID: "ou_rot",
		Question: "first turn", Mode: "auto", Review: "rules",
		FullSession: true, MaxAnswer: 500, IdleHours: 24,
		ExpiresAt: time.Now().Add(time.Hour),
	}, &firstOut); err != nil {
		t.Fatalf("first visitor turn failed: %v", err)
	}
	var book map[string]struct {
		SessionID string `json:"session_id"`
	}
	if _, err := w.db.Setting(ctx, "assistant.larkx_dm_sessions", &book); err != nil {
		t.Fatal(err)
	}
	oldSID := book["ou_rot/oc_rot"].SessionID
	if oldSID == "" {
		t.Fatal("first visitor turn did not record session_id")
	}
	// Answer turn 1 so the visitor session is idle and ready for the post-upgrade follow-up turn.
	w.hub.app(assistant.AppChannels, assistant.ChannelsSend, func(json.RawMessage) (any, error) {
		return map[string]any{"ok": true}, nil
	})
	if out, refused := w.on("rot", oldSID, true).Call("larkx_guest_reply", `{"request_id":"req-rot-1","text":"first answer"}`); refused {
		t.Fatalf("larkx_guest_reply for turn 1 failed: %s", out)
	}

	var mu sync.Mutex
	var mismatchReturned bool
	var rotatedIDs []string
	w.hub.on(func(method, id string) {
		if method == assistant.DeviceAssistantSend {
			mu.Lock()
			rotatedIDs = append(rotatedIDs, id)
			mu.Unlock()
		}
	}, nil)
	defer w.hub.on(nil, nil)
	w.hub.vmu.Lock()
	if w.hub.nodes == nil {
		w.hub.nodes = map[string]func(map[string]any) (any, error){}
	}
	w.hub.nodes[assistant.DeviceSessionSendOnce] = func(p map[string]any) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if sid, _ := p["session_id"].(string); sid == oldSID {
			mismatchReturned = true
			return nil, &rpc.Error{Code: "visitor_session_mismatch", Message: "Cannot apply visitor isolation to an existing non-visitor session."}
		}
		return map[string]any{"ok": true}, nil
	}
	w.hub.vmu.Unlock()

	var secondOut map[string]any
	if err := peer.Call(ctx, assistantwire.MethodLarkxDMGuest, assistantwire.LarkxDMGuestTurn{
		RequestID: "req-rot-2", MessageID: "req-rot-2",
		ChatID: "oc_rot", SenderID: "ou_rot",
		Question: "second turn after upgrade", Mode: "auto", Review: "rules",
		FullSession: true, MaxAnswer: 500, IdleHours: 24,
		ExpiresAt: time.Now().Add(time.Hour),
	}, &secondOut); err != nil {
		t.Fatalf("follow-up visitor turn after mismatch should rotate and succeed, got: %v", err)
	}

	mu.Lock()
	gotMismatch := mismatchReturned
	gotIDs := append([]string(nil), rotatedIDs...)
	mu.Unlock()
	if !gotMismatch {
		t.Fatal("expected follow-up send to hit visitor_session_mismatch on old session first")
	}
	if len(gotIDs) != 1 || gotIDs[0] == "" || gotIDs[0] == oldSID {
		t.Fatalf("expected exactly 1 rotated fresh assistant.send id != %q, got %v", oldSID, gotIDs)
	}
	newID := gotIDs[0]
	book = nil
	if _, err := w.db.Setting(ctx, "assistant.larkx_dm_sessions", &book); err != nil {
		t.Fatal(err)
	}
	if got := book["ou_rot/oc_rot"].SessionID; got != newID {
		t.Fatalf("visitor book session_id = %q, want rotated %q", got, newID)
	}
	// Verify the rotated session is tracked as a visitor session (cannot run owner mail_list).
	if c := w.on("rotated visitor session", newID, true); !refusedMail(w, c) {
		t.Fatalf("rotated visitor session %s unexpectedly allowed mail_list", newID)
	}
}
