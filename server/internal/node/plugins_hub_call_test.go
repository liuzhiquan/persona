package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extension/host"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// A program on a computer reaches the hub only for the allowlisted methods, as the program the node runs now (its
// id and identity revision, never the program's word), and not once it was replaced or its lease ran out.
func TestNodeProgramHubCalls(t *testing.T) {
	type sent struct {
		method string
		call   proto.PluginNodeHubCall
	}
	var got []sent
	ph := &pluginHost{running: map[string]*pluginRun{}, now: time.Now, logf: t.Logf}
	ph.hubCaller = func(_ context.Context, method string, params, out any) error {
		got = append(got, sent{method, params.(proto.PluginNodeHubCall)})
		return json.Unmarshal([]byte(`{"id":"r1"}`), out)
	}
	r := &pluginRun{spec: proto.PluginNodeStart{ID: "example-helper", Revision: 42, Keep: extension.KeepLease},
		leaseUntil: time.Now().Add(time.Hour)}
	ph.running["example-helper"] = r
	handle := ph.programCalls(r)
	out, err := handle(context.Background(), "kb.put_recording", json.RawMessage(`{"id":"x"}`))
	if err != nil || string(out.(json.RawMessage)) != `{"id":"r1"}` {
		t.Fatalf("an allowlisted call: %v %v", out, err)
	}
	if len(got) != 1 || got[0].method != proto.MethodPluginNodeHubCall || got[0].call.ID != "example-helper" ||
		got[0].call.Revision != 42 || got[0].call.Method != "kb.put_recording" || string(got[0].call.Params) != `{"id":"x"}` {
		t.Fatalf("relayed %+v", got)
	}

	for _, method := range []string{"nodes.call", "storage.get", "assistant.messages", "kb.extension_update", "model.complete", "cli.call"} {
		_, err := handle(context.Background(), method, json.RawMessage(`{}`))
		var re *rpc.Error
		if !errors.As(err, &re) || re.Code != extension.CodeUnknownMethod {
			t.Fatalf("%s: %v, want unknown_method", method, err)
		}
	}
	if len(got) != 1 {
		t.Fatalf("a method off the allowlist reached the hub: %+v", got)
	}

	r.expired = true
	if _, err := handle(context.Background(), "kb.get", json.RawMessage(`{}`)); err == nil {
		t.Fatal("a program whose lease ran out reached the hub")
	}
	ph.running["example-helper"] = &pluginRun{spec: r.spec}
	r.expired = false
	if _, err := handle(context.Background(), "kb.get", json.RawMessage(`{}`)); err == nil {
		t.Fatal("a replaced program reached the hub")
	}
	if len(got) != 1 {
		t.Fatalf("calls relayed: %+v", got)
	}
}

// TestPluginExpiryDoesNotWaitForRelayTeardown blocks the runtime relay's upstream dial while a forwarded client
// connection is open. Lease checks must still reject immediately, and the child must be stopped before that blocked
// relay cleanup is allowed to finish.
func TestPluginExpiryDoesNotWaitForRelayTeardown(t *testing.T) {
	n, _ := pluginTestNode(t)
	ph := n.plugins()
	const id = "notes"

	releaseTarget := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseTarget) }) }
	t.Cleanup(release)
	targetEntered := make(chan struct{}, 1)

	prog, pkg := testPackage(t, "1.0.0")
	if err := put(t, n, prog, pkg); err != nil {
		t.Fatal(err)
	}
	// n.plugins reinstalls the node's real target on every RPC, so install the blocking test dial after the upload.
	ph.runtimeRelayTarget = func(string) func(context.Context) (net.Conn, error) {
		return func(context.Context) (net.Conn, error) {
			select {
			case targetEntered <- struct{}{}:
			default:
			}
			<-releaseTarget
			return nil, errors.New("runtime target released")
		}
	}
	start := startParams("1.0.0", "rpc")
	start.AgentRuntimes = true
	if st, err := ph.start(context.Background(), start); err != nil || st.State != host.StateRunning {
		t.Fatalf("start with a runtime relay: %+v %v", st, err)
	}
	ph.mu.Lock()
	r := ph.running[id]
	ph.mu.Unlock()
	if r == nil || r.runtimeRelay == nil {
		t.Fatalf("started run has no runtime relay: %+v", r)
	}
	client, err := net.DialTimeout("unix", r.runtimeRelay.SocketPath(), 5*time.Second)
	if err != nil {
		t.Fatalf("dial the plugin relay: %v", err)
	}
	defer client.Close()
	select {
	case <-targetEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("the relay did not open an upstream connection")
	}

	ph.mu.Lock()
	r.leaseUntil = time.Time{} // already past the deadline without moving the test clock
	ph.mu.Unlock()

	assertFast := func(name string, call func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- call() }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		case <-time.After(5 * time.Second):
			release() // let the blocked old-order cleanup finish before failing, so no goroutine is left behind
			select {
			case <-done:
			case <-time.After(20 * time.Second):
			}
			t.Fatalf("%s waited for relay teardown after the lease expired", name)
		}
	}
	notRunning := func(err error) error {
		var rpcErr *rpc.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != pluginNotRunning {
			return fmt.Errorf("got %v, want %s", err, pluginNotRunning)
		}
		return nil
	}

	assertFast("call", func() error {
		_, err := ph.call(context.Background(), proto.PluginNodeCall{ID: proto.PluginNodeExtensionID(id), Method: "demo.echo"})
		return notRunning(err)
	})

	// The process is killed first even though Relay.Close remains blocked in its upstream dial.
	waitWithin(t, 20*time.Second, "the expired plugin process to stop", func() bool {
		state, _ := r.proc.Status()
		return state == host.StateStopped
	})

	assertFast("leaseCurrent", func() error {
		got, live := ph.leaseCurrent(id, nil)
		if live || got != r {
			return fmt.Errorf("leaseCurrent returned live=%v run=%p, want the expired %p", live, got, r)
		}
		return nil
	})
	assertFast("dial", func() error {
		return notRunning(n.dialPlugin(context.Background(), ph, "stream-1", id))
	})
	assertFast("status", func() error {
		states := ph.status()
		if len(states.Programs) != 1 || states.Programs[0].State != pluginLeaseExpired {
			return fmt.Errorf("status = %+v, want one lease-expired program", states.Programs)
		}
		return nil
	})
	assertFast("renew", func() error {
		ph.renew(proto.PluginNodeRenew{IDs: []proto.PluginNodeExtensionID{id}, LeaseSeconds: 1800})
		ph.mu.Lock()
		expired := r.expired
		ph.mu.Unlock()
		if !expired {
			return errors.New("a late renewal revived the run")
		}
		return nil
	})
	assertFast("hub call", func() error {
		_, err := ph.hubCall(context.Background(), r, proto.PluginNodeHubCall{Method: "kb.get"})
		var rpcErr *rpc.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != extension.CodePermissionDenied {
			return fmt.Errorf("got %v, want permission denied", err)
		}
		return nil
	})

	release()
	closed := make(chan struct{})
	go func() {
		r.stopProgram() // joins the background cleanup's stopOnce
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(20 * time.Second):
		t.Fatal("relay cleanup did not finish after the upstream target was released")
	}
}
