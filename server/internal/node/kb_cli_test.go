package node

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/kbwire"
	"github.com/nwverse/persona/server/internal/nodeclient"
	"github.com/nwverse/persona/server/internal/rpc"
)

type kbCLIHub struct {
	method string
	params json.RawMessage
	result any
	rpcErr error
	calls  int
}

func (h *kbCLIHub) onRequest(_ context.Context, method string, params json.RawMessage) (any, error) {
	h.calls++
	h.method = method
	h.params = append(json.RawMessage(nil), params...)
	return h.result, h.rpcErr
}

func newKBCLINode(t *testing.T, h *kbCLIHub) *Node {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	n, _ := testNode(t)
	n.logger = log.New(io.Discard, "", 0)
	n2hR, n2hW := io.Pipe()
	h2nR, h2nW := io.Pipe()
	n.peer = rpc.New("n", n2hW)
	hub := rpc.New("h", h2nW)
	hub.OnRequest = h.onRequest
	go func() { _ = hub.Serve(ctx, n2hR) }()
	go func() { _ = n.peer.Serve(ctx, h2nR) }()
	t.Cleanup(func() { _ = n2hW.Close(); _ = h2nW.Close() })
	return n
}

func TestKBCLIForwardsReadAndOwnerWrite(t *testing.T) {
	cases := []struct {
		kind, input string
		result      any
	}{
		{nodeclient.KBPutDocKind, `{"id":"d1","title":"T","body":"B","category":"finance"}`, kbwire.DocWriteResult{ID: "d1", Revision: 1, Created: true, Sensitive: true, Category: "finance"}},
		{assistantwire.MethodKBSearch, `{"query":"orchard","limit":1}`, assistantwire.KBSearchResult{Hits: []kbwire.Hit{{Path: "docs/d1.md", Line: "orchard"}}}},
		{assistantwire.MethodKBList, `{"kind":"docs","limit":1}`, assistantwire.KBListResult{Items: []kbwire.Entry{}, Tags: []string{}}},
		{assistantwire.MethodKBGet, `{"kind":"docs","id":"d1"}`, assistantwire.KBGetResult{Detail: &kbwire.Detail{Kind: "docs", ID: "d1"}}},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			h := &kbCLIHub{result: tc.result}
			n := newKBCLINode(t, h)
			rep := n.handleKBCLI(t.Context(), sockRequest{Kind: tc.kind, Input: json.RawMessage(tc.input)})
			want, _ := json.Marshal(tc.result)
			if !rep.OK || string(rep.Result) != string(want) || h.calls != 1 || h.method != tc.kind || string(h.params) != tc.input {
				t.Fatalf("reply=%+v calls=%d method=%q params=%s want=%s", rep, h.calls, h.method, h.params, want)
			}
		})
	}
}

func TestKBCLIRejectsOtherMethods(t *testing.T) {
	for _, kind := range []string{assistantwire.MethodKBPutDoc, assistantwire.MethodKBExtensionPutDoc, assistantwire.MethodKBUpdate, assistantwire.MethodKBExtensionUpdate, "kb.delete", "kb.import"} {
		t.Run(strings.ReplaceAll(kind, ".", "_"), func(t *testing.T) {
			h := &kbCLIHub{}
			n := newKBCLINode(t, h)
			rep := n.handleKBCLI(t.Context(), sockRequest{Kind: kind, Input: json.RawMessage(`{"kind":"docs","id":"d1"}`)})
			if rep.OK || rep.Code != "invalid_params" || h.calls != 0 {
				t.Fatalf("reply=%+v calls=%d", rep, h.calls)
			}
		})
	}
}

func TestKBCLIErrors(t *testing.T) {
	n := &Node{}
	rep := n.handleKBCLI(t.Context(), sockRequest{Kind: assistantwire.MethodKBList})
	if rep.OK || rep.Code != "unavailable" || !strings.Contains(rep.Error, "not connected to a hub") {
		t.Fatalf("no peer reply=%+v", rep)
	}
	for _, tc := range []struct {
		kind, code, message string
	}{
		{nodeclient.KBPutDocKind, assistantwire.CodeKBNotWriter, "not the caller's own"},
		{assistantwire.MethodKBSearch, assistantwire.CodeKBUnavailable, "knowledge base is not open yet"},
	} {
		h := &kbCLIHub{rpcErr: &rpc.Error{Code: tc.code, Message: tc.message}}
		n := newKBCLINode(t, h)
		rep := n.handleKBCLI(t.Context(), sockRequest{Kind: tc.kind})
		if rep.OK || rep.Code != tc.code || !strings.Contains(rep.Error, tc.message) {
			t.Fatalf("%s reply=%+v", tc.kind, rep)
		}
	}
	n = newKBCLINode(t, &kbCLIHub{})
	n.peer.Close(rpc.ErrClosed)
	rep = n.handleKBCLI(t.Context(), sockRequest{Kind: assistantwire.MethodKBGet})
	if rep.OK || rep.Code != "unavailable" {
		t.Fatalf("closed link reply=%+v", rep)
	}
}

func kbCLISocket(t *testing.T, n *Node) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "kbcli-sock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "node.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go n.serveSock(context.Background(), c)
		}
	}()
	return path
}

func TestKBCLISocketRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		kind, input string
		result      any
	}{
		{nodeclient.KBPutDocKind, `{"id":"d1","title":"T","body":"B"}`, kbwire.DocWriteResult{ID: "d1", Revision: 1, Created: true}},
		{assistantwire.MethodKBSearch, `{"query":"orchard"}`, assistantwire.KBSearchResult{Hits: []kbwire.Hit{}}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			h := &kbCLIHub{result: tc.result}
			n := newKBCLINode(t, h)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			line, err := nodeclient.DialAt(ctx, kbCLISocket(t, n), nodeclient.Request{Kind: tc.kind, Input: json.RawMessage(tc.input)})
			if err != nil {
				t.Fatal(err)
			}
			var rep kbCLISockReply
			want, _ := json.Marshal(tc.result)
			if json.Unmarshal(line, &rep) != nil || !rep.OK || string(rep.Result) != string(want) || h.calls != 1 || h.method != tc.kind {
				t.Fatalf("reply=%+v calls=%d method=%q", rep, h.calls, h.method)
			}
		})
	}
}
