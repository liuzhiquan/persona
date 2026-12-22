package kbtools

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/botcard"
	"github.com/nwverse/persona/server/internal/kb"
	"github.com/nwverse/persona/server/internal/proto"
)

// GroupChatID extracts the Feishu chat_id from a group guest's "chat_id/conv" key.
func GroupChatID(groupKey string) string {
	chatID, _, _ := strings.Cut(strings.TrimSpace(groupKey), "/")
	return chatID
}

// ResolveGroupKBScope fetches the latest server-side KB scope for groupKey's chat.
// Any transport error, disabled scope or empty allowlist fails closed to an empty Scope.
func ResolveGroupKBScope(
	ctx context.Context,
	groupKey string,
	fetch func(ctx context.Context, chatID string, out *assistantwire.FeishuGroupKBScope) error,
) Scope {
	chatID := GroupChatID(groupKey)
	if chatID == "" || fetch == nil {
		return Scope{}
	}
	var wire assistantwire.FeishuGroupKBScope
	if err := fetch(ctx, chatID, &wire); err != nil || !wire.Active() {
		return Scope{}
	}
	return NewScope(wire.Projects, wire.Topics, wire.Tags)
}

// RunGroupGuestTool executes one non-reply tool call for a bot_group guest: read-only KB tools
// resolve the live group scope server-side and run in scoped outward guest-safe mode; all other
// tools delegate to fallback.
func RunGroupGuestTool(
	ctx context.Context,
	groupKey, name string,
	args json.RawMessage,
	fetch func(ctx context.Context, chatID string, out *assistantwire.FeishuGroupKBScope) error,
	withOutward func(context.Context) context.Context,
	runKB func(context.Context, string, json.RawMessage) (string, error),
	publicURL string,
	fallback func() proto.ToolResult,
) proto.ToolResult {
	if !IsScopedReadTool(name) {
		return fallback()
	}
	var hosts []string
	if publicURL != "" {
		hosts = []string{publicURL}
	}
	return DispatchGroupKB(ctx, name, args, ResolveGroupKBScope(ctx, groupKey, fetch), withOutward, runKB, hosts)
}

// UnmatchedGuestRefusal fails closed when a guest session reaches the fallback MCP call path:
// if guest lookup fails, or if the session is a guest whose kind cannot be read or is non-plain
// (meaning its typed dispatcher did not handle it), the call is refused instead of falling through.
func UnmatchedGuestRefusal(name string, guest, guestHint bool, guestErr error, kind string, kindOK bool) (proto.ToolResult, bool) {
	if guestErr != nil {
		return proto.TextResult("tool unavailable for the moment: "+name, true), true
	}
	if guest || guestHint {
		if !kindOK || kind != "" {
			return proto.TextResult("unknown tool "+name, true), true
		}
	}
	return proto.ToolResult{}, false
}

// GroupStartTools builds the tool allowlist registered for a new bot_group guest session:
// the reply tool(s) from handoff, owner-listed connector tools that still pass checkConnector,
// and the three read-only KB tools if and only if scope.Active() is true. Any kb_* names
// supplied in requested are ignored so only the server-resolved scope grants KB access.
func GroupStartTools(
	handoff []proto.Tool,
	requested []string,
	scope Scope,
	checkConnector func(string) error,
	onDrop func(string, error),
) []string {
	names := make([]string, 0, len(handoff)+len(requested)+len(ScopedReadToolNames))
	seen := make(map[string]bool, len(handoff)+len(requested)+len(ScopedReadToolNames))
	for _, tool := range handoff {
		if tool.Name != "" && !seen[tool.Name] {
			seen[tool.Name] = true
			names = append(names, tool.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	for _, name := range requested {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] || IsScopedReadTool(name) {
			continue
		}
		if err := checkConnector(name); err != nil {
			if onDrop != nil {
				onDrop(name, err)
			}
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	if scope.Active() {
		for _, name := range ScopedReadToolNames {
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	return names
}

// FilterGroupListed returns the MCP tools visible to a bot_group guest session: its reply tool(s),
// currently offered guest connectors in allowed, and (only when scope.Active() is true) the three
// read-only KB tools present in allowed. Private knowledge tools are always excluded.
func FilterGroupListed(
	handoff, connectors []proto.Tool,
	allAssistant func() []proto.Tool,
	allowed []string,
	scope Scope,
	isPrivate func(string) bool,
) []proto.Tool {
	out := make([]proto.Tool, 0, len(allowed))
	seen := make(map[string]bool, len(allowed))
	add := func(t proto.Tool) {
		if t.Name == "" || seen[t.Name] || !slices.Contains(allowed, t.Name) || (isPrivate != nil && isPrivate(t.Name)) {
			return
		}
		seen[t.Name] = true
		out = append(out, t)
	}
	for _, t := range handoff {
		add(t)
	}
	for _, t := range connectors {
		add(t)
	}
	if scope.Active() && allAssistant != nil {
		for _, t := range allAssistant() {
			if IsScopedReadTool(t.Name) {
				add(t)
			}
		}
	}
	return out
}

// DispatchGroupKB runs one scoped read-only KB tool call for a bot_group guest, enforcing the
// server-resolved scope, outward-reader mode, private-profile stripping, and GuestSafeText.
func DispatchGroupKB(
	ctx context.Context,
	name string,
	args json.RawMessage,
	scope Scope,
	withOutward func(context.Context) context.Context,
	runKB func(context.Context, string, json.RawMessage) (string, error),
	privateHosts []string,
) proto.ToolResult {
	if !IsScopedReadTool(name) || !scope.Active() {
		return proto.TextResult("unknown tool "+name, true)
	}
	sctx := WithScope(withOutward(ctx), scope)
	out, err := runKB(sctx, name, args)
	if err != nil {
		return proto.TextResult(botcard.GuestSafeText(kb.WithoutPrivateProfile(err.Error()), privateHosts), true)
	}
	return proto.TextResult(botcard.GuestSafeText(kb.WithoutPrivateProfile(out), privateHosts), false)
}
