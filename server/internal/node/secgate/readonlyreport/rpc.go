package readonlyreport

import (
	"context"
	"encoding/json"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/wireids"
)

// RPCRequest is one local read-only reporting socket request.
type RPCRequest struct {
	kind, name, token string
	args, input       json.RawMessage
	guest             bool
	opID              string
}

func NewRPCRequest(kind, name, token string, args, input json.RawMessage, guest bool, opID string) RPCRequest {
	return RPCRequest{kind: kind, name: name, token: token, args: args, input: input, guest: guest, opID: opID}
}

// Host supplies the Node-owned operations of the reporting RPC path.
type Host interface {
	Check(token, kind string) (GrantView, string, string)
	Discover(ctx context.Context, input json.RawMessage, session string, guest bool) (assistantwire.MCPToolsReply, error)
	GuestOf(session string) bool
	AcceptReport(ctx context.Context, session, pane, opID string, args json.RawMessage, guest bool) any
	CallTool(ctx context.Context, name, session string, guest bool, args json.RawMessage) proto.ToolResult
}

// FailureResult builds the socket reply for a refused reporting request.
func FailureResult(kind, msg string) any {
	if kind == "mcp.tools" {
		return assistantwire.MCPLocalToolsReply{MCPToolsReply: assistantwire.MCPToolsReply{Error: assistantwire.MCPDiscoveryFailure(msg)}}
	}
	return proto.ErrorResult(proto.ToolErrorDeclined, msg, 0)
}

// HandleRPC enforces grant presence, discovery filtering, session liveness,
// the eight-tool allowlist and readiness before relaying to the hub.
func HandleRPC(ctx context.Context, req RPCRequest, host Host) any {
	view, status, msg := host.Check(req.token, req.kind)
	if msg != "" {
		return FailureResult(req.kind, msg)
	}
	if req.kind == "mcp.tools" {
		res, err := host.Discover(ctx, req.input, view.Session(), req.guest || host.GuestOf(view.Session()))
		if err != nil {
			res.Error = assistantwire.MCPDiscoveryFailure(err.Error())
		}
		res.Tools = FilterTools(res.Tools)
		res.Folding = false
		res.SOTASurface = false
		res.SOTAScene = ""
		res.SOTALoading = nil
		res.SOTABudgets = nil
		res.ReadHints = nil
		res.ToolVisibility = nil
		return assistantwire.MCPLocalToolsReply{MCPToolsReply: res, Session: wireids.SessionID(view.Session()), HideWorkSearch: true}
	}
	name := compat.MCPToolIdentity(req.name)
	if req.kind != "mcp.call" || !assistantwire.IsReadonlyReportTool(name) {
		return proto.ErrorResult(proto.ToolErrorDeclined, "Read-only report grant does not permit this request", 0)
	}
	if ready := view.Ready(); ready != nil {
		select {
		case <-ctx.Done():
			return proto.ErrorResult(proto.ToolErrorDeclined, "Read-only report session is not ready", 0)
		case <-ready:
		}
		view, status, msg = host.Check(req.token, req.kind)
		if msg != "" {
			return FailureResult(req.kind, msg)
		}
	}
	if status != StatusLive || view.Session() == "" {
		return FailureResult(req.kind, StaleGrantMessage())
	}
	if name == "report_to_supervisor" {
		return host.AcceptReport(ctx, view.Session(), view.Pane(), req.opID, req.args, req.guest)
	}
	return host.CallTool(ctx, name, view.Session(), req.guest || host.GuestOf(view.Session()), req.args)
}
