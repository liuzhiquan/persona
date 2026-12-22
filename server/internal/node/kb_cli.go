package node

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/bus"
	"github.com/nwverse/persona/server/internal/rpc"
)

// handleKBCLI serves the three existing read RPCs and the existing owner write over the node's authenticated link.
// The socket is 0600 and local_routes requires localOwner; calls are never spooled or retried.
const kbCLICallTimeout = 5 * time.Minute

type kbCLISockReply struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	Code   string          `json:"code,omitempty"`
}

func (n *Node) handleKBCLI(ctx context.Context, req sockRequest) kbCLISockReply {
	switch req.Kind {
	case assistantwire.MethodKBSearch, assistantwire.MethodKBList, assistantwire.MethodKBGet, assistantwire.MethodKBCLIPutDoc:
	default:
		return kbCLISockReply{OK: false, Code: bus.CodeInvalidParams, Error: "unknown knowledge-base CLI kind"}
	}
	if n.peer == nil {
		return kbCLISockReply{OK: false, Code: "unavailable", Error: "this node is not connected to a hub"}
	}
	callCtx, cancel := context.WithTimeout(ctx, kbCLICallTimeout)
	defer cancel()
	var result json.RawMessage
	if err := n.peer.Call(callCtx, req.Kind, req.Input, &result); err != nil {
		code := "failed"
		if errors.Is(err, rpc.ErrClosed) || errors.Is(err, rpc.ErrNotSent) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			code = "unavailable"
		}
		var rpcErr *rpc.Error
		if errors.As(err, &rpcErr) && rpcErr.Code != "" {
			code = rpcErr.Code
		}
		n.logf("kb cli %s: %v", req.Kind, err)
		return kbCLISockReply{OK: false, Code: code, Error: err.Error()}
	}
	if len(result) == 0 {
		return kbCLISockReply{OK: false, Code: "unavailable", Error: "the hub answered the KB call with no result"}
	}
	return kbCLISockReply{OK: true, Result: result}
}
