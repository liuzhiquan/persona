package node

import (
	"context"
	"fmt"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func (c *codexConn) loadSpeedModels(ctx context.Context) {
	call, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	models, err := readCodexModels(call, c.call)
	if err != nil {
		c.p.ownerOr(c.n).logf("assistant codex: model/list: %v", err)
		return
	}
	c.mu.Lock()
	c.models = models
	c.mu.Unlock()
}

func (c *codexConn) speedRow(s *proto.Session) {
	var procModel string
	if c.p != nil {
		c.p.mu.Lock()
		procModel = c.p.model.Model
		c.p.mu.Unlock()
	}
	c.mu.Lock()
	mode, uncertain := c.permissions.current.mode(), c.permissions.uncertain
	control := c.permissionControl && mode != "" && !c.closed
	s.ServiceTier = c.serviceTier
	meta, known := c.models[firstNonEmpty(procModel, c.speedModel, s.Model)]
	c.mu.Unlock()
	if control && s.SessionID != "" && c.p != nil && !c.p.guest && c.p.origin != originInbox {
		n := c.p.ownerOr(c.n)
		st, _ := n.state.get(s.SessionID)
		if !st.DispatchReadonly && !st.IsSubagent && st.Guest == nil && st.Origin != originInbox && !codexModeIsReadOnly(st.AppMode) && (!st.IsMain || n.policy.Snapshot().Config().WriteBoundary.IsZero()) {
			if s.Capabilities == nil {
				s.Capabilities = &proto.SessionCapabilities{Read: true, Send: true, Interrupt: true, Approve: true}
			}
			s.PermissionMode = mode
			s.Capabilities.PermissionModes = proto.PermissionModeSetOf(proto.ModeDefault, proto.ModeBypass)
			if uncertain {
				s.PermissionMode = ""
				s.Capabilities.PermissionModes = proto.PermissionModeSetOf(proto.ModeDefault)
			}
		}
	}
	s.ServiceTiers = codexSpeedChoices(meta.tiers)
	if known && meta.levels != nil {
		s.Efforts = meta.levels
		if len(meta.levels) == 0 {
			s.Effort = ""
		}
	}
}

func (c *codexConn) setSpeed(ctx context.Context, tier string) error {
	var procModel, sessionID string
	if c.p != nil {
		c.p.mu.Lock()
		procModel = c.p.model.Model
		sessionID = c.p.id
		c.p.mu.Unlock()
	}
	c.mu.Lock()
	thread, revision := c.threadID, c.serviceTierRevision
	model := firstNonEmpty(procModel, c.speedModel)
	tiers := c.models[model].tiers
	c.mu.Unlock()
	if model == "" && sessionID != "" {
		if owner := c.p.ownerOr(c.n); owner != nil {
			if metaModel := owner.metaOf(sessionID).model; metaModel != "" {
				c.mu.Lock()
				thread, revision = c.threadID, c.serviceTierRevision
				tiers = c.models[metaModel].tiers
				c.mu.Unlock()
			}
		}
	}
	native := codexNativeSpeed(tiers, tier)
	if thread == "" || native == "" {
		return fmt.Errorf("this model does not advertise the requested Codex speed")
	}
	call, cancel := context.WithTimeout(ctx, codexEffortTimeout)
	defer cancel()
	if err := c.call(call, "thread/settings/update", map[string]any{"threadId": thread, "serviceTier": native}, nil); err != nil {
		return fmt.Errorf("couldn't change Codex speed: %w", err)
	}
	c.mu.Lock()
	if c.serviceTierRevision == revision {
		c.serviceTier = tier
		c.serviceTierRevision++
	}
	c.mu.Unlock()
	c.p.ownerOr(c.n).notifyCodex()
	return nil
}
