package assistant

import (
	"context"
	"encoding/json"

	"github.com/nwverse/persona/server/internal/assistant/exttools"
	"github.com/nwverse/persona/server/internal/assistant/kbtools"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/larkhost"
	"github.com/nwverse/persona/server/internal/proto"
)

// StartGroupGuest starts the guest answering one chat/thread, registered before the node starts it.
func (s *Service) StartGroupGuest(ctx context.Context, group, text, launcher string, tools []string) (string, string, error) {
	names := kbtools.GroupStartTools(s.larkModule().HandoffTools(), tools, kbtools.ResolveGroupKBScope(ctx, group, s.fetchGroupKBScope),
		func(name string) error { return s.checkGuest(ctx, &GuestSpec{Tools: []string{name}}) },
		func(name string, err error) { s.logf("assistant: group guest drops %s: %v", name, err) })
	if len(names) == 0 {
		return "", "", larkhost.ErrNoChannel
	}
	id, machine := newGuestSessionID(), s.settings(ctx).MachineID
	if err := s.guestSetGroup(ctx, machine, id, group, names); err != nil {
		return "", "", err
	}
	sess, err := s.Start(ctx, StartParams{Text: text, Launcher: launcher, GuestTools: names, GuestGroup: group,
		NewSessionID: id, Origin: OriginChannel, OriginRef: channel.Feishu})
	if err != nil {
		_ = s.guestDrop(context.WithoutCancel(ctx), id)
		return "", "", err
	}
	return sess.MachineID, sess.SessionID, nil
}

// SendGroupGuest sends one later question into the conversation that already answers group.
func (s *Service) SendGroupGuest(ctx context.Context, machine, session, turn, text string) error {
	err := s.sendOnce(ctx, machine, map[string]any{"session_id": session, "text": text, "client_msg_id": "bg:" + turn})
	if err != nil && sessionNotFound(err) {
		return larkhost.ErrGuestGone
	}
	return err
}

func (s *Service) fetchGroupKBScope(ctx context.Context, chatID string, out *assistantwire.FeishuGroupKBScope) error {
	return s.appCall(ctx, AppFeishu, assistantwire.FeishuGroupKBScopeGet, map[string]any{"chat_id": chatID}, out)
}
func (s *Service) groupGuestListed(ctx context.Context, key string, allowed []string) []proto.Tool {
	return kbtools.FilterGroupListed(s.larkModule().HandoffTools(), exttools.GuestConnectors(ctx, s.ext),
		func() []proto.Tool { return s.mcpTools(ctx, true) }, allowed, kbtools.ResolveGroupKBScope(ctx, key, s.fetchGroupKBScope), isPrivateKnowledgeTool)
}
func (s *Service) unmatchedGuestRefusal(ctx context.Context, machine, session, name string, guestHint bool) (proto.ToolResult, bool) {
	_, guest, err := s.guestOf(ctx, machine, session)
	kind, ok := s.guestKindOf(ctx, machine, session)
	return kbtools.UnmatchedGuestRefusal(name, guest, guestHint, err, kind, ok)
}
func (s *Service) groupGuestToolCall(ctx context.Context, machine, session, key, name string, args json.RawMessage, origin string) proto.ToolResult {
	lark := s.larkModule()
	if res, own := lark.GuestToolCall(ctx, key, session, name, args); own {
		return res
	}
	done := lark.GuestToolStep(ctx, key, name)
	res := kbtools.RunGroupGuestTool(ctx, key, name, args, s.fetchGroupKBScope, withOutwardReader, s.toolKB, s.hello(ctx).PublicURL, func() proto.ToolResult {
		return s.mcpCallWithOrigin(ctx, machine, session, name, args, false, origin)
	})
	done(res.IsError)
	return res
}
