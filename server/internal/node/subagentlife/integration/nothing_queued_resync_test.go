package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

type runtimeQueueHarness struct {
	t       *testing.T
	node    *node.Node
	hubPeer *rpc.Peer
	rtPeer  *rpc.Peer
	rtConn  net.Conn

	mu             sync.Mutex
	sessions       map[string]proto.Session
	sessionUpdated chan struct{}
	rtAnswer       func(method string, params json.RawMessage) (any, error)
}

func newRuntimeQueueHarness(t *testing.T) *runtimeQueueHarness {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX unix domain socket runtime fixture")
	}
	home, err := os.MkdirTemp("", "nq")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	dataDir := filepath.Join(home, ".persona")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	runtimeSock := filepath.Join(dataDir, "runtime.sock")
	hookSock := filepath.Join(dataDir, "hook.sock")
	attachSock := filepath.Join(dataDir, "attach.sock")

	n, err := node.New("0.15.0-test")
	if err != nil {
		t.Fatalf("node.New: %v", err)
	}
	cNode, cHub := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- node.ServeStandalone(ctx, n, node.LocalConfig{
			DataDir:     dataDir,
			AttachPath:  attachSock,
			HookPath:    hookSock,
			RuntimePath: runtimeSock,
		}, cNode, cNode)
	}()

	h := &runtimeQueueHarness{
		t:              t,
		node:           n,
		hubPeer:        rpc.New("hub", cHub),
		sessions:       map[string]proto.Session{},
		sessionUpdated: make(chan struct{}),
	}
	h.hubPeer.OnRequest = func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return map[string]any{"ok": true}, nil
	}
	h.hubPeer.OnEvent = func(method string, params json.RawMessage) {
		if method != "sessions.changed" {
			return
		}
		var payload struct {
			Sessions []proto.Session `json:"sessions"`
		}
		if json.Unmarshal(params, &payload) != nil {
			return
		}
		h.mu.Lock()
		next := make(map[string]proto.Session, len(payload.Sessions))
		for _, s := range payload.Sessions {
			next[s.SessionID] = s
		}
		h.sessions = next
		close(h.sessionUpdated)
		h.sessionUpdated = make(chan struct{})
		h.mu.Unlock()
	}

	hubDone := make(chan struct{})
	go func() {
		defer close(hubDone)
		_ = h.hubPeer.Serve(ctx, cHub)
	}()

	// Configure the node and perform the initial sessions.list so the publish gate opens.
	if err := h.hubPeer.Call(ctx, "node.configure", map[string]any{"engine": "none"}, nil); err != nil {
		cancel()
		t.Fatalf("node.configure: %v", err)
	}
	if err := h.hubPeer.Call(ctx, "sessions.list", map[string]any{}, nil); err != nil {
		cancel()
		t.Fatalf("initial sessions.list: %v", err)
	}

	// Wait for the runtime socket to open and dial it as a fake runtime.
	var rtConn net.Conn
	dialTimer := time.NewTimer(5 * time.Second)
	dialTick := time.NewTicker(15 * time.Millisecond)
	defer dialTimer.Stop()
	defer dialTick.Stop()
	for rtConn == nil {
		rtConn, err = net.Dial("unix", runtimeSock)
		if err == nil {
			break
		}
		select {
		case <-dialTick.C:
		case <-dialTimer.C:
			cancel()
			t.Fatalf("dial runtime socket %s: %v", runtimeSock, err)
		}
	}
	h.rtConn = rtConn
	h.rtPeer = rpc.New("rt", rtConn)
	h.rtPeer.OnRequest = func(_ context.Context, method string, params json.RawMessage) (any, error) {
		h.mu.Lock()
		fn := h.rtAnswer
		h.mu.Unlock()
		if fn != nil {
			return fn(method, params)
		}
		return nil, fmt.Errorf("unexpected runtime method %s", method)
	}
	rtDone := make(chan struct{})
	go func() {
		defer close(rtDone)
		_ = h.rtPeer.Serve(ctx, rtConn)
	}()

	t.Cleanup(func() {
		_ = rtConn.Close()
		cancel()
		_ = cHub.Close()
		_ = cNode.Close()
		<-rtDone
		<-hubDone
		<-serveErr
	})

	hello := map[string]any{
		"runtime":  "fake-rt",
		"name":     "Fake Runtime",
		"agent":    "agy",
		"launcher": "agy",
		"caps": map[string]any{
			"send":           true,
			"read":           true,
			"queue_edit":     true,
			"queue_send_now": true,
		},
	}
	if err := h.rtPeer.Call(ctx, "runtime.hello", hello, nil); err != nil {
		t.Fatalf("runtime.hello: %v", err)
	}
	return h
}

func (h *runtimeQueueHarness) waitSession(label string, pred func(proto.Session, bool) bool) proto.Session {
	h.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		h.mu.Lock()
		row, ok := h.sessions["rt-sess-1"]
		ch := h.sessionUpdated
		h.mu.Unlock()
		if pred(row, ok) {
			return row
		}
		select {
		case <-ch:
		case <-deadline:
			h.t.Fatalf("timed out waiting for %s; last row=%+v ok=%v", label, row, ok)
		}
	}
}

func rpcErrCode(err error) string {
	var re *rpc.Error
	if errors.As(err, &re) {
		return re.Code
	}
	return ""
}

func TestRuntimeNothingQueuedClearsStaleQueueAndPreservesNewerSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method string
		params map[string]any
	}{
		{"send_now", "session.queue.send_now", map[string]any{"session_id": "rt-sess-1"}},
		{"edit", "session.queue.edit", map[string]any{"session_id": "rt-sess-1", "keep": []int{}}},
	} {
		t.Run(tc.name+"_clears_stale_queue_on_nothing_queued", func(t *testing.T) {
			h := newRuntimeQueueHarness(t)
			h.mu.Lock()
			h.rtAnswer = func(method string, _ json.RawMessage) (any, error) {
				if method == tc.method {
					return nil, &rpc.Error{Code: "nothing_queued", Message: "Nothing is queued for the conversation"}
				}
				return nil, fmt.Errorf("unexpected %s", method)
			}
			h.mu.Unlock()
			if err := h.rtPeer.Notify("runtime.sessions", map[string]any{"sessions": []proto.Session{{
				SessionID:     "rt-sess-1",
				Status:        proto.StatusIdle,
				Queued:        []string{"phantom"},
				QueuedRelayed: 1,
				Hierarchy:     &proto.SessionHierarchy{QueuedUnconfirmed: []int{0}},
			}}}); err != nil {
				t.Fatal(err)
			}
			h.waitSession("stale queue published to hub", func(row proto.Session, ok bool) bool {
				return ok && len(row.Queued) == 1 && row.QueuedRelayed == 1 && row.Hierarchy != nil && slices.Equal(row.Hierarchy.QueuedUnconfirmed, []int{0})
			})

			err := h.hubPeer.Call(t.Context(), tc.method, tc.params, nil)
			if rpcErrCode(err) != "nothing_queued" {
				t.Fatalf("%s err = %v, want nothing_queued", tc.method, err)
			}
			h.waitSession("reconciled empty queue published to hub", func(row proto.Session, ok bool) bool {
				return ok && len(row.Queued) == 0 && row.QueuedRelayed == 0 && (row.Hierarchy == nil || len(row.Hierarchy.QueuedUnconfirmed) == 0)
			})
		})
	}

	t.Run("newer_runtime_snapshot_wins_over_inflight_nothing_queued", func(t *testing.T) {
		h := newRuntimeQueueHarness(t)
		inCall := make(chan struct{})
		releaseCall := make(chan struct{})
		h.mu.Lock()
		h.rtAnswer = func(method string, _ json.RawMessage) (any, error) {
			if method == "session.queue.send_now" {
				close(inCall)
				<-releaseCall
				return nil, &rpc.Error{Code: "nothing_queued", Message: "Nothing is queued for the conversation"}
			}
			return nil, fmt.Errorf("unexpected %s", method)
		}
		h.mu.Unlock()

		if err := h.rtPeer.Notify("runtime.sessions", map[string]any{"sessions": []proto.Session{{
			SessionID: "rt-sess-1",
			Status:    proto.StatusWorking,
			Queued:    []string{"older"},
		}}}); err != nil {
			t.Fatal(err)
		}
		h.waitSession("initial queue", func(row proto.Session, ok bool) bool {
			return ok && slices.Equal(row.Queued, []string{"older"})
		})

		errCh := make(chan error, 1)
		go func() {
			errCh <- h.hubPeer.Call(t.Context(), "session.queue.send_now", map[string]any{"session_id": "rt-sess-1"}, nil)
		}()
		<-inCall

		if err := h.rtPeer.Notify("runtime.sessions", map[string]any{"sessions": []proto.Session{{
			SessionID: "rt-sess-1",
			Status:    proto.StatusWorking,
			Queued:    []string{"newer-while-inflight"},
		}}}); err != nil {
			t.Fatal(err)
		}
		h.waitSession("newer queue published while send_now in flight", func(row proto.Session, ok bool) bool {
			return ok && slices.Equal(row.Queued, []string{"newer-while-inflight"})
		})
		close(releaseCall)
		if err := <-errCh; rpcErrCode(err) != "nothing_queued" {
			t.Fatalf("send_now err = %v, want nothing_queued", err)
		}
		// Verify via sessions.list that the node kept the newer queue snapshot.
		var listed struct {
			Sessions []proto.Session `json:"sessions"`
		}
		if err := h.hubPeer.Call(t.Context(), "sessions.list", map[string]any{}, &listed); err != nil {
			t.Fatalf("sessions.list: %v", err)
		}
		var got []string
		for _, s := range listed.Sessions {
			if s.SessionID == "rt-sess-1" {
				got = s.Queued
			}
		}
		if !slices.Equal(got, []string{"newer-while-inflight"}) {
			t.Fatalf("stale nothing_queued wiped newer queue snapshot: got %v", got)
		}
	})
}
