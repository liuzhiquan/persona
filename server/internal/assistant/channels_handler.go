package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/nwverse/persona/server/internal/assistant/channelpace"
	"github.com/nwverse/persona/server/internal/assistant/channelroute"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"time"
)

// handlerHost is the thin root adapter for channelpace's handler flows: each
// method is a one-line delegation or the narrow book/hub boundary.
type handlerHost struct{ s *Service }
type channelInteractions struct {
	Interactions []proto.Interaction `json:"interactions"`
}

func (h handlerHost) FetchInteractions(ctx context.Context) ([]proto.Interaction, error) {
	var r channelInteractions
	err := h.s.call(ctx, DeviceAll, DeviceInteractionsList, map[string]any{}, &r)
	return r.Interactions, err
}
func (h handlerHost) LogWaiting(err error) { h.s.logf("channels: the cards waiting now: %v", err) }
func (h handlerHost) CatchUpReconcile(ixs []proto.Interaction) channelpace.CatchUpResult {
	c := &h.s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mem.CatchUp(ixs, channelpace.AsksWhenLoaded(c.stLoaded, c.st.Asks))
}
func (h handlerHost) TodoReport(ctx context.Context) *TodoReport { return h.s.todoReport(ctx) }
func (h handlerHost) Reannounce(ctx context.Context, ix proto.Interaction) {
	h.s.InteractionAnnounced(ctx, InteractionAnnounced{Interaction: ix})
}
func (h handlerHost) CloseInteraction(ix proto.Interaction) {
	h.s.channelInteractionEnded(ix, false)
}
func (h handlerHost) AsksCatchUp(ctx context.Context, p map[string]proto.Interaction) {
	h.s.larkModule().AsksCatchUp(ctx, p)
}
func (h handlerHost) AskFollow(ctx context.Context, m, se string) { h.s.askFollow(ctx, m, se) }
func (h handlerHost) ForgetChannelList()                          { h.s.forgetChannelList() }
func (h handlerHost) ForgetStatus()                               { h.s.larkModule().ForgetStatus() }
func (h handlerHost) ChatStatus(ctx context.Context) error {
	_, err := h.s.chat().Status(ctx)
	return err
}
func (h handlerHost) Logf(format string, args ...any)       { h.s.logf(format, args...) }
func (h handlerHost) RecoverAdmissions(ctx context.Context) { h.s.recoverChannelAdmissions(ctx) }
func (h handlerHost) BackgroundLang() i18n.Lang             { return h.s.botLang(context.Background()) }
func (h handlerHost) ResolutionHow(l i18n.Lang, ix proto.Interaction, r proto.Resolution) string {
	return resolutionText(l, ix, r)
}
func (h handlerHost) EndedLark(ix proto.Interaction, how string, inChat bool) {
	h.s.larkModule().AskEnded(ix, how, inChat)
}
func (h handlerHost) EndedChannel(ix proto.Interaction, inChat bool) {
	h.s.channelInteractionEnded(ix, inChat)
}
func (h handlerHost) BoardChanged() { h.s.boardChanged() }

func (s *Service) ChannelUnbound(_ context.Context, p ChannelUnbound) error {
	if p.Channel == "" {
		return badRequest(errors.New("a channel without an id"))
	}
	return s.forgetChannelTurns(p.Channel)
}
func (s *Service) ChannelReceive(ctx context.Context, p ChannelReceive) error {
	m, err := channelpace.ReceiveMessage(p.Message)
	if err != nil {
		if errors.Is(err, channelpace.ErrMessageNotOwner) {
			return badRequest(errors.New(i18n.T(s.botLang(ctx), "assistant-channels_plugin.mention_owner_required")))
		}
		return badRequest(err)
	}
	admission, err := s.admitChannelMessage(ctx, p.Channel, m, p.Action)
	if err != nil {
		return &rpc.Error{Code: CodeTryAgain, Message: err.Error()}
	}
	if admission == nil {
		return nil
	}
	go admission.run(s)
	return nil
}
func (s *Service) ChannelNoted(_ context.Context, p ChannelNoted) {
	s.noteChannelConversation(p.Channel, p.MachineID, p.SessionID)
	s.channelsChanged()
}
func (s *Service) channelAnchors(ctx context.Context) (channelroute.Anchors, error) {
	s.chans.mu.Lock()
	defer s.chans.mu.Unlock()
	s.loadChannelStateLocked(ctx)
	if !s.chans.stLoaded {
		return nil, errChannelsUnread
	}
	return s.chans.st.ChannelAnchor, nil
}
func (s *Service) channelReplyTools(ctx context.Context, machine, session string) ([]proto.Tool, error) {
	if channelpace.ReplyToolsHidden(machine, session, ctx.Value(asideCallerKey{}) != nil) {
		return nil, nil
	}
	anchors, err := s.channelAnchors(ctx)
	if !channelpace.AnchorPresent(anchors, s.canonical(machine), session) {
		return nil, err
	}
	return localizedMCPTools(toolsNamed([]string{channelroute.ReplyTool}), s.toolLanguage(ctx)), nil
}
func (s *Service) toolChannelReply(ctx context.Context, machine, session string, args json.RawMessage) (string, error) {
	if ctx.Value(asideCallerKey{}) != nil {
		session = ""
	}
	anchors, err := s.channelAnchors(ctx)
	if err != nil {
		return "", err
	}
	machine = s.canonical(machine)
	return anchors.SendReply(machine, session, args, func(original assistantwire.ChannelAnchor, id string, reply channel.SendParams) error {
		current := func() bool {
			s.chans.mu.Lock()
			defer s.chans.mu.Unlock()
			anchor, ok := s.chans.st.ChannelAnchor.Resolve(machine, session, id)
			return s.chans.stLoaded && ok && anchor == original
		}
		return s.channelSendFrom(ctx, original.Contribution, reply, "", proto.ToneCardRef{}, current)
	})
}
func (s *Service) InteractionAnnounced(_ context.Context, p InteractionAnnounced) {
	c := &s.chans
	c.mu.Lock()
	accept := c.mem.AcceptAnnouncement(p.Interaction)
	c.mu.Unlock()
	if !accept {
		return
	}
	go s.larkModule().AskAnnounced(p.Interaction)
	go s.channelInteraction(p.Interaction)
	go s.taskAsks(p.Interaction)
	s.boardChanged()
}
func (s *Service) heldAnnounced(id string) {
	s.chans.mu.Lock()
	s.chans.mem.HoldAnnounced(id)
	s.chans.mu.Unlock()
	s.boardChanged()
}
func (s *Service) InteractionEnded(_ context.Context, p InteractionEnded) {
	c := &s.chans
	c.mu.Lock()
	c.mem.ApplyEnded(p.Interaction, time.Now())
	c.mu.Unlock()
	channelpace.EndedDispatch(handlerHost{s}, p.Interaction, p.Resolution)
}
func (s *Service) channelsPushed(machine, session, title, body string) {
	go s.feishuPush(machine, session, title, body)
	go s.channelPush(machine, session, title, body)
}
func (s *Service) markPushed(ch, machine, session string) {
	s.chans.mu.Lock()
	s.chans.mem.MarkPushed(ch, machine, session, s.chans.clock())
	s.chans.mu.Unlock()
}
func (s *Service) interactionEnded(id string) bool {
	s.chans.mu.Lock()
	defer s.chans.mu.Unlock()
	return s.chans.mem.Ended(id)
}
func (s *Service) interactionEndedFor(ix proto.Interaction) bool {
	s.chans.mu.Lock()
	defer s.chans.mu.Unlock()
	return s.chans.mem.EndedFor(ix)
}
func (s *Service) interactionEndedForLocked(ix proto.Interaction) bool {
	return s.chans.mem.EndedFor(ix)
}
func (s *Service) pushedLately(ch, machine, session string) bool {
	s.chans.mu.Lock()
	defer s.chans.mu.Unlock()
	return s.chans.mem.PushedLately(ch, machine, session, s.chans.clock())
}
func (s *Service) channelsReconnected(ctx context.Context) {
	s.chans.mu.Lock()
	keys := s.chans.mem.FollowKeys()
	s.chans.mu.Unlock()
	channelpace.ReconnectedFollowups(ctx, handlerHost{s}, keys)
	go s.sweepChannelRuns()
	s.channelsCatchUp(ctx)
}
func (s *Service) channelsCatchUp(ctx context.Context) { channelpace.CatchUpFlow(ctx, handlerHost{s}) }
