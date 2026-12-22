package node

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/agentexec/codex"
	"github.com/nwverse/persona/server/internal/proto"
)

// Thinking effort of a Codex thread Persona drives through its app-server (docs/integrations/codex.md "Thinking effort"): a session listed
// from an app-server (source_kind codex_app_server) or a herdr pane joined on one (codex_daemon.go). The phone's
// messages are turn/start / turn/steer there, so the effort is the thread's own setting, not keys typed into a TUI:
//
//   - Shown: what the app-server says the thread is configured with (thread/read's reasoningEffort, every refresh, and
//     thread/settings/updated), else what its rollout last ran with, then its model's default from model/list; the
//     choices are what the thread's model takes (model/list's supportedReasoningEfforts), Codex's whole list when the
//     model is not listed.
//   - Set: thread/settings/update, which applies from the next turn whoever starts it (the TUI's too). Only an
//     app-server that answers it with -32601 (method not found: it is experimental in 0.163) gets the choice kept for
//     later (codexPending): it goes with the phone's next turn/start (turn/steer takes none) and is shown as pending
//     until then. Any other failure (the connection gone, no answer in time, Codex refusing it) is
//     the phone's error, and nothing is kept for a later turn to carry.
//
// Only joined threads with a restorable native policy can change permissions (codex_capability.go). A pane on the
// terminal route takes its model and effort as Codex's own /model typed into its box (codex_terminal_modes.go);
// subagents and a compatible CLI keep refusing both (modes.go), and the Codex App's own chats go through the App.

// codexEffortLevels are Codex's reasoning efforts, weakest first: the Codex settings page's choices (codexconfig.go)
// and what a thread offers when its app-server's model/list does not name its model. The canonical list lives in
// agentexec/codex; this alias keeps the node call sites and integrated tests unchanged.
var codexEffortLevels = codex.EffortLevels

// codexModelEfforts is what model/list says about a model's efforts.
type codexModelEfforts struct {
	levels []string            // weakest first; empty: it takes none
	def    string              // what it runs with when the thread sets none
	tiers  []proto.ServiceTier // native model/list speed choices
}

// codexEffortThread is the app-server thread of a Codex session the phone drives through the protocol (sendCodex): a
// session an app-server lists (joined when the phone first writes to it) or a herdr pane already joined. Not a pane on
// the terminal route (its messages are typed), not a subagent (its parent drives it).
func (n *Node) codexEffortThread(id string) (*codexRemote, remoteThread, bool) {
	return n.codexEffortThreadCtx(context.Background(), id)
}

func (n *Node) codexEffortThreadCtx(ctx context.Context, id string) (*codexRemote, remoteThread, bool) {
	c, t, err := n.codexOwnerCtx(ctx, id)
	if err != nil || t.parent != "" {
		return nil, remoteThread{}, false
	}
	if route, ok := sessionRouteFrom(ctx); !ok || route.Kind != proto.SessionRouteAppServer {
		if a, live := n.agent(id); live && a.Agent == "codex" && !t.joined {
			return nil, remoteThread{}, false
		}
	}
	return c, t, true
}

// efforts are the levels a thread on this app-server may be set to: its model's, from model/list; Codex's whole list
// when the model is unknown or not listed (or the list could not be read). Empty: the model takes no effort.
func (c *codexRemote) efforts(model string) []string {
	c.mu.Lock()
	e, ok := c.models[model]
	c.mu.Unlock()
	if model != "" && ok && e.levels != nil {
		return e.levels
	}
	return codexEffortLevels
}

// defaultEffort is what a model runs with when its thread sets no effort; "" unknown.
func (c *codexRemote) defaultEffort(model string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.models[model].def
}

// loadModels reads model/list once per connection (hidden models too: a thread may run one) for the efforts each model
// takes. Best effort: without it every thread offers codexEffortLevels.
func (c *codexRemote) loadModels() {
	ctx, cancel := context.WithTimeout(c.ctx, 20*time.Second)
	defer cancel()
	models, err := readCodexModels(ctx, c.wire.call)
	if err != nil {
		c.n.logf("codex %s: model/list: %v; threads offer every effort level", c.spec.ID, err)
		return
	}
	c.mu.Lock()
	c.models = models
	c.mu.Unlock()
	c.n.notifyCodex()
}

// Both external and Persona-owned app-servers advertise the same model metadata.
// The parsing and typed model/list payload live in agentexec/codex; this adapter
// maps the shared typed result onto the connection's unexported model record.
func readCodexModels(ctx context.Context, call func(context.Context, string, any, any) error) (map[string]codexModelEfforts, error) {
	parsed, err := codex.ReadModels(ctx, call)
	if err != nil {
		return nil, err
	}
	models := make(map[string]codexModelEfforts, len(parsed))
	for id, m := range parsed {
		models[id] = codexModelEfforts{levels: m.Levels(), def: m.Default(), tiers: m.Tiers()}
	}
	return models, nil
}

// The configured value never includes a pick still waiting for a Persona turn.
func (n *Node) codexModelNow(id string, c *codexRemote, t remoteThread, rollout string) string {
	return firstNonEmpty(t.model, rollout)
}

func (n *Node) codexEffortNow(id string, c *codexRemote, t remoteThread, rollout string) string {
	if t.effort != "" {
		return t.effort
	}
	if rollout != "" {
		return rollout
	}
	if m := n.codexModelNow(id, c, t, ""); m != "" { // an app-server that reports the thread's settings, and it sets no effort
		if d := c.defaultEffort(m); d != "" {
			return d
		}
	}
	return rollout
}

// Project these only after common row decoration, which replaces pending_model
// with the terminal queue. Native picks belong to a single live connection.
func (n *Node) codexPendingRows(rows []proto.Session) {
	for i := range rows {
		s := &rows[i]
		if s.Agent != "codex" || s.Assistant || s.IsSubagent || s.PendingSwitchValue() != nil || s.PendingModelValue() != nil {
			continue
		}
		n.mu.Lock()
		pending := n.modes[s.SessionID].Codex
		var pick codexPending
		if pending != nil {
			pick = *pending
		}
		n.mu.Unlock()
		if pending == nil {
			continue
		}
		c, t, ok := n.codexEffortThread(s.SessionID)
		if !ok {
			continue
		}
		if pick.thread != t.id || pick.conn != c.generation {
			n.dropCodexPending(s.SessionID, pick.conn, pick.thread)
			continue
		}
		if pick.model != "" {
			s.SetPendingChanges(nil, &proto.QueuedModel{Model: pick.model, Effort: pick.effort, At: pick.at})
		}
		if pick.effort != "" {
			s.PendingEffort = &pick.effort
		}
	}
}

// codexPending is the phone's choice of model and/or effort for a thread whose app-server answered
// thread/settings/update with -32601: the phone's next turn/start on it carries the choice. It holds only for the
// connection (conn: its generation) and thread it was made on.
type codexPending struct {
	model, effort, conn, thread string
	clearEffort                 bool
	at                          time.Time
}

func (n *Node) codexPendingTurn(id string, c *codexRemote, t remoteThread) (model, effort string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	m, ok := n.modes[id]
	if !ok || m.Codex == nil {
		return "", ""
	}
	if p := m.Codex; p.conn == c.generation && p.thread == t.id {
		return p.model, p.effort
	}
	m.Codex = nil
	n.modes[id] = m
	return "", ""
}

// codexPendingEffort is the phone's choice still waiting for a turn/start on thread t of connection c; "" none. A
// choice made on another connection or thread is stale and dropped here.
func (n *Node) codexPendingEffort(id string, c *codexRemote, t remoteThread) string {
	_, effort := n.codexPendingTurn(id, c, t)
	return effort
}

// setCodexPending keeps (p) or drops (nil) the phone's choice waiting for a turn/start.
func (n *Node) setCodexPending(id string, p *codexPending) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.modes == nil && p != nil {
		n.modes = map[string]sessionModes{}
	}
	m, ok := n.modes[id]
	if !ok && p == nil {
		return
	}
	m.Codex = p
	n.modes[id] = m
}

func (n *Node) mergeCodexPending(id, conn, thread, model, effort string, clearEffort bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.modes == nil {
		n.modes = map[string]sessionModes{}
	}
	m := n.modes[id]
	var next codexPending
	if m.Codex != nil && m.Codex.conn == conn && m.Codex.thread == thread {
		next = *m.Codex
	} else {
		next = codexPending{conn: conn, thread: thread}
	}
	next.at = time.Now().UTC()
	if model != "" {
		next.model = model
		next.clearEffort = false
	}
	if clearEffort {
		next.effort = ""
		next.clearEffort = true
	} else if effort != "" {
		next.effort = effort
		next.clearEffort = false
	}
	if next.model == "" && next.effort == "" {
		m.Codex = nil
	} else {
		m.Codex = &next
	}
	n.modes[id] = m
}

// dropCodexPending drops a choice waiting on thread of connection conn (its app-server no longer has the thread
// loaded: the session ended there).
func (n *Node) dropCodexPending(id, conn, thread string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if m, ok := n.modes[id]; ok && m.Codex != nil && m.Codex.conn == conn && m.Codex.thread == thread {
		m.Codex = nil
		n.modes[id] = m
	}
}

// codexEffortRow fills in a Codex session's effort and the levels the phone may pick, when the phone drives it through
// its app-server; m is its rollout's meta (zero without one).
func (n *Node) codexEffortRow(id string, efforts *[]string, effort *string, m quickMeta) {
	// Readback is independent of control support: a terminal-only session still records its actual effort.
	*effort = m.effort
	c, t, ok := n.codexEffortThread(id)
	if !ok {
		return
	}
	model := n.codexModelNow(id, c, t, m.model)
	*efforts = c.efforts(model)
	if len(*efforts) > 0 {
		*effort = n.codexEffortNow(id, c, t, m.effort)
	} else {
		*effort = ""
	}
}

// Serialize picks with the next turn/start on this connection, not with
// approvals. Re-read after waiting: another pick may have changed the model.
func (n *Node) setCodexSettings(ctx context.Context, id string, c *codexRemote, t remoteThread, model, mode, effort string) (queued bool, err error) {
	model, effort = strings.TrimSpace(model), strings.TrimSpace(effort)
	if model == "" && mode == "" && effort == "" {
		return false, nil
	}
	if err := n.awaitStateLoaded(ctx); err != nil {
		return false, err
	}
	release, err := c.settings.Enter(ctx, t.id)
	if err != nil {
		return false, err
	}
	defer release()
	owner, live, ok := n.codexEffortThreadCtx(ctx, id)
	if !ok || owner != c || live.id != t.id {
		return false, codexPermissionUnavailable(ctx)
	}
	t = live
	if err := n.switchingRefusal(id); err != nil {
		return false, err
	}
	if model != "" && !proto.ValidModelID(model) {
		return false, fmt.Errorf("invalid model %q", model)
	}
	metaRollout := n.metaOf(id)
	curModel := n.codexModelNow(id, c, t, metaRollout.model)
	pendingModel, pendingEffort := n.codexPendingTurn(id, c, t)
	targetModel := cmp.Or(model, pendingModel, curModel)

	sendEffort := effort
	clearEffort := false
	if effort != "" {
		levels := codexEffortLevels
		if meta, ok := c.startEffortModels(ctx)[targetModel]; ok && meta.levels != nil {
			levels = meta.levels
		}
		if err := codexEffortRefusal(levels, effort); err != nil {
			return false, err
		}
	} else if model != "" {
		meta, known := c.startEffortModels(ctx)[model]
		if known && meta.levels != nil {
			if len(meta.levels) == 0 {
				clearEffort = true
			} else if curEffort := cmp.Or(pendingEffort, n.codexEffortNow(id, c, t, metaRollout.effort)); curEffort != "" && !slices.Contains(meta.levels, curEffort) {
				sendEffort = reconcileCodexEffort(meta)
			}
		}
	}

	params := map[string]any{"threadId": t.id}
	if model != "" {
		params["model"] = model
	}
	if sendEffort != "" {
		params["effort"] = sendEffort
	}

	what := "思考强度"
	if model != "" {
		what = "模型"
	}
	call, cancel := context.WithTimeout(ctx, codexEffortTimeout)
	defer cancel()
	if mode != "" {
		if err := n.changeCodexPermission(call, id, c, t, mode, params, clearEffort); err != nil {
			return false, err
		}
		if model != "" {
			n.noteModel(id, model, curModel)
		}
		return false, nil
	}
	err = c.wire.call(call, "thread/settings/update", params, nil)
	var re *codexError
	isCodex := errors.As(err, &re)
	switch {
	case err == nil:
		n.setCodexPending(id, nil)
		if err := c.confirmModelSettings(call, t.id, model, sendEffort, clearEffort); err != nil {
			n.notifyCodex()
			return false, err
		}
		if model != "" {
			n.noteModel(id, model, curModel)
		}
	case isCodex && re.Code == -32601:
		c.mu.Lock()
		c.settingsUnsupported = true
		c.unmanaged = false
		c.mu.Unlock()
		// An app-server without the method: the phone's next turn/start on this thread carries the choice.
		n.logf("codex %s: thread/settings/update: %v; settings go with the next message from the phone", id, err)
		n.mergeCodexPending(id, c.generation, t.id, model, sendEffort, clearEffort)
		queued = true
	default:
		// Not set: an earlier choice still waiting is dropped too, so no later turn/start carries what the phone was
		// just told did not take. What the thread runs with stays what the session shows (its next read).
		n.logf("codex %s: thread/settings/update: %v", id, err)
		n.setCodexPending(id, nil)
		n.notifyCodex()
		switch {
		case isCodex && re.Code == -32602:
			return false, refusal("codex_refused", "Codex 没有接受这个"+what+"："+re.Message, nil)
		case isCodex:
			return false, refusal("codex_refused", what+"没有改成：Codex 回复「"+re.Message+"」", nil)
		case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
			return false, fmt.Errorf("%s可能没有改成：Codex app-server 没有及时回应，会话里显示的是它现在的设置", what)
		default:
			return false, fmt.Errorf("%s没有改成：和这个会话的 Codex app-server 断开了，稍后再试", what)
		}
	}
	n.notifyCodex()
	return queued, nil
}

// codexEffortRefusal is why effort is not a level a model taking levels can be set to (empty: it takes none), nil when
// it is one. The app-server route and the terminal route (codex_terminal_modes.go) hold a pick to the same rule. The
// rule lives in agentexec/codex so the standalone adapter tests cover it.
func codexEffortRefusal(levels []string, effort string) error {
	return codex.EffortRefusal(levels, effort)
}

// codexEffortTimeout bounds thread/settings/update: a settings change answers at once, and the phone waits for it.
const codexEffortTimeout = 15 * time.Second

// metaOf is a session's transcript (rollout) meta, zero without one.
func (n *Node) metaOf(id string) quickMeta {
	if p := n.transcriptPath(id); p != "" {
		if st, err := os.Stat(p); err == nil {
			return n.meta(p, st)
		}
	}
	return quickMeta{}
}

// codexTurnSettingsTaken: a turn/start carried the pending model and/or effort; the thread runs with them from now on.
func (n *Node) codexTurnSettingsTaken(id string, c *codexRemote, thread, model, effort string) {
	clearEffort := false
	n.mu.Lock()
	if m, ok := n.modes[id]; ok && m.Codex != nil {
		if model != "" && m.Codex.model == model {
			clearEffort = m.Codex.clearEffort
			m.Codex.model = ""
			m.Codex.clearEffort = false
		}
		if effort != "" && m.Codex.effort == effort {
			m.Codex.effort = ""
		}
		if m.Codex.model == "" && m.Codex.effort == "" {
			m.Codex = nil
		}
		n.modes[id] = m
	}
	n.mu.Unlock()
	if !clearEffort && model != "" && effort == "" && len(c.efforts(model)) == 0 {
		clearEffort = true
	}
	c.noteThreadSettings(thread, model, effort, effort != "" || clearEffort)
}

// codexEffortTaken: a turn/start carried the pending effort; the thread runs with it from now on.
func (n *Node) codexEffortTaken(id string, c *codexRemote, thread, effort string) {
	n.codexTurnSettingsTaken(id, c, thread, "", effort)
}

// noteThreadSettings records a thread's configured model and/or effort as this connection last learned them.
func (c *codexRemote) noteThreadSettings(thread, model, effort string, setEffort bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.threads[thread]
	if !ok {
		return
	}
	changed := false
	if model != "" && t.model != model {
		t.model = model
		changed = true
	}
	if setEffort && t.effort != effort {
		t.effort = effort
		changed = true
	}
	if changed {
		t.revision++
		c.threads[thread] = t
	}
}

// noteEffort records a thread's configured effort as this connection last learned it.
func (c *codexRemote) noteEffort(thread, effort string) {
	c.noteThreadSettings(thread, "", effort, true)
}

// The settings response is empty and can arrive before the update. Confirm
// against the live thread, not a previous turn's rollout or the local pick.
func (c *codexRemote) confirmModelSettings(ctx context.Context, thread, model, effort string, clear bool) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for {
		var reply struct{ Thread remoteThreadData }
		err := c.wire.call(ctx, "thread/read", map[string]any{"threadId": thread, "includeTurns": false}, &reply)
		got := reply.Thread
		if err != nil || got.ID != thread {
			return codexSettingsUnknown(ctx)
		}
		if (model == "" || model == got.Model) && (effort == "" || effort == got.Effort) && (!clear || got.Effort == "") {
			c.noteThreadSettings(thread, got.Model, got.Effort, true)
			return nil
		}
		select {
		case <-ctx.Done():
			return codexSettingsUnknown(ctx)
		case <-time.After(75 * time.Millisecond):
		}
	}
}
