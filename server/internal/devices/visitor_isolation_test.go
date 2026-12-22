package devices

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"testing"

	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

func TestDevicesVisitorIsolationCapabilityGate(t *testing.T) {
	// nodeHas fails closed for pre-handshake and older nodes, and allows nodes announcing VisitorIsolation.
	without := proto.NodeInfo{
		Protocol:     nodeproto.Version,
		ProtocolMin:  nodeproto.MinManagerVersion,
		Capabilities: []string{nodeproto.Sessions, nodeproto.StartSessionID},
	}
	if nodeHas(without, nodeproto.VisitorIsolation) {
		t.Fatalf("node omitting %s unexpectedly reported true", nodeproto.VisitorIsolation)
	}
	for _, legacy := range []proto.NodeInfo{{Version: "v0.1"}, {}} {
		if nodeHas(legacy, nodeproto.VisitorIsolation) {
			t.Fatalf("pre-handshake node %+v unexpectedly reported %s", legacy, nodeproto.VisitorIsolation)
		}
	}
	with := without
	with.Capabilities = append(append([]string(nil), without.Capabilities...), nodeproto.VisitorIsolation)
	if !nodeHas(with, nodeproto.VisitorIsolation) {
		t.Fatalf("node announcing %s reported false", nodeproto.VisitorIsolation)
	}

	// Transport-level callOnce gate: older node refuses every visitor-marked RPC before sending anything;
	// owner RPCs still succeed on the older node; capable node receives visitor-marked RPCs intact.
	cHub, cNode := net.Pipe()
	t.Cleanup(func() { _ = cHub.Close(); _ = cNode.Close() })

	var mu sync.Mutex
	var gotMethods []string
	var gotVisitor []bool
	nodePeer := rpc.New("node", cNode)
	nodePeer.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		var fields struct {
			Visitor bool `json:"visitor"`
		}
		_ = json.Unmarshal(raw, &fields)
		mu.Lock()
		gotMethods = append(gotMethods, method)
		gotVisitor = append(gotVisitor, fields.Visitor)
		mu.Unlock()
		return map[string]any{"ok": true}, nil
	}
	hubPeer := rpc.New("hub", cHub)
	go func() { _ = nodePeer.Serve(context.Background(), cNode) }()
	go func() { _ = hubPeer.Serve(context.Background(), cHub) }()

	d := newTestDevices(t)
	m := newMachine(d, MachineConfig{ID: "box", Name: "box"})
	m.mu.Lock()
	m.peer = hubPeer
	m.info = without
	m.mu.Unlock()
	d.addEntry(m)

	for _, method := range []string{"assistant.send", "session.start", "session.send"} {
		err := m.callOnce(context.Background(), method, map[string]any{"session_id": "s1", "visitor": true}, nil, nil)
		var re *rpc.Error
		if !errors.As(err, &re) || re.Code != proto.CodeNodeOutdated {
			t.Fatalf("older node %s(visitor=true) err = %v, want %s", method, err, proto.CodeNodeOutdated)
		}
	}
	mu.Lock()
	if len(gotMethods) != 0 {
		t.Fatalf("older node peer received calls on refused visitor RPCs: %v", gotMethods)
	}
	mu.Unlock()

	// Owner call on the older node still succeeds.
	if err := m.callOnce(context.Background(), "session.send", map[string]any{"session_id": "owner-1", "text": "hi"}, nil, nil); err != nil {
		t.Fatalf("older node owner session.send failed: %v", err)
	}

	// Upgrade node info to announce VisitorIsolation -> visitor calls succeed and carry visitor: true.
	m.mu.Lock()
	m.info = with
	m.mu.Unlock()
	for _, method := range []string{"assistant.send", "session.start", "session.send"} {
		if err := m.callOnce(context.Background(), method, map[string]any{"session_id": "s1", "visitor": true}, nil, nil); err != nil {
			t.Fatalf("capable node %s(visitor=true) failed: %v", method, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(gotMethods) != 4 || gotVisitor[0] || !gotVisitor[1] || !gotVisitor[2] || !gotVisitor[3] {
		t.Fatalf("unexpected peer call sequence: methods=%v visitor=%v", gotMethods, gotVisitor)
	}
}
