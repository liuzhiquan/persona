package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/approval"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// The hub's own settings persona_settings offers (docs/assistant/assistant.md "Current structure", the "Control Persona
// itself" row): the tool is the assistant's (its own settings are its own: "About me", its launcher, …), which lists
// these (app.call settings.list) and hands the actions on them to the hub (app.tool persona_settings). One registry:
// each setting says what it is, how to read it and how a change is made. Reads are free; every change is a card on the
// phone that says what changes (before → after) and is applied only when approved. What the card needs filled in (a
// password) is typed on the phone and never passes through the model. Some things are never here: the hub's and
// devices' tokens, pairing, which machines the hub reaches, permission modes.

// selfSetting is one thing Persona may change. A value setting has set; a list has add / remove.
type selfSetting struct {
	key, title, about string
	value             string // what set / add take as value, for the model
	get               func(ctx context.Context) (string, error)
	set               func(ctx context.Context, v json.RawMessage) (*selfChange, error)
	add               func(ctx context.Context, v json.RawMessage) (*selfChange, error)
	remove            func(ctx context.Context, id string) (*selfChange, error)
}

func (s selfSetting) catalogEntry() assistantwire.Setting {
	return assistantwire.Setting{Key: s.key, Title: s.title, About: s.about, Value: s.value, Actions: s.actions()}
}

// selfCatalog is the hub's own settings as persona_settings lists them.
func (h *Hub) selfCatalog() []assistantwire.Setting {
	list := []assistantwire.Setting{}
	for _, s := range h.selfSettings() {
		list = append(list, s.catalogEntry())
	}
	return list
}

// selfChange is a change waiting for the phone: what the card says, what it asks for, and how it is made.
type selfChange struct {
	summary string
	fields  []proto.Field
	apply   func(ctx context.Context, values map[string]string) (string, error)
}

func (s selfSetting) actions() []string {
	a := []string{"get"}
	if s.set != nil {
		a = append(a, "set")
	}
	if s.add != nil {
		a = append(a, "add")
	}
	if s.remove != nil {
		a = append(a, "remove")
	}
	return a
}

// selfSettings is the registry of the hub's own; the manager's (the inbox's rules, mail, the sources' own rules) are
// listed beside them (managerSettings).
func (h *Hub) selfSettings() []selfSetting {
	var out []selfSetting
	if h.store != nil {
		out = append(out, h.blockedClaudeDirsSetting(), h.blockedCodexDirsSetting())
	}
	if h.push != nil && h.push.store != nil { // the switch lives in hub_settings
		out = append(out, h.pushGradingSelfSetting())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

func (h *Hub) toolPersonaSettings(ctx context.Context, from string, m *Machine, sessionID string, args json.RawMessage,
	report func(proto.MCPWaitKind)) (string, error) {
	var a struct {
		Action string          `json:"action"`
		Key    string          `json:"key"`
		Value  json.RawMessage `json:"value"`
		ID     string          `json:"id"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	all := h.selfSettings() // the list is the assistant's (it adds its own: settings.list)
	var s *selfSetting
	for i := range all {
		if all[i].key == a.Key {
			s = &all[i]
		}
	}
	if s == nil {
		for _, ms := range h.managerSettings(ctx, from) { // the caller's (mail, the sources' own rules): it does the change
			if ms.Key == a.Key {
				return h.managerSettingsTool(ctx, from, a.Action, map[string]any{"machine_id": m.cfg.ID, "session_id": sessionID,
					"arguments": args})
			}
		}
		return "", fmt.Errorf("no setting %q (action list shows them)", a.Key)
	}
	build := func(ctx context.Context) (*selfChange, error) {
		switch {
		case a.Action == "set" && s.set != nil:
			return s.set(ctx, a.Value)
		case a.Action == "add" && s.add != nil:
			return s.add(ctx, a.Value)
		case a.Action == "remove" && s.remove != nil:
			return s.remove(ctx, a.ID)
		default:
			return nil, fmt.Errorf("%s does not take %q (it takes %s)", s.key, a.Action, strings.Join(s.actions(), ", "))
		}
	}
	if a.Action == "get" {
		return s.get(ctx)
	}
	change, err := build(ctx)
	if err != nil {
		return "", err
	}
	if change.apply == nil {
		return change.summary, nil // nothing to change
	}
	sensitive := proto.SecretKey(s.key)
	for _, f := range change.fields {
		if f.Secret {
			sensitive = true
			break
		}
	}
	payload := map[string]any{"setting": s.title, "key": s.key, "action": a.Action}
	if sensitive {
		payload["redacted"] = true
	} else if len(bytes.TrimSpace(a.Value)) > 0 {
		if redacted := proto.RedactArgs(a.Value); redacted != "" {
			payload["value"] = json.RawMessage(redacted)
		}
	} else if a.Action == "remove" && strings.TrimSpace(a.ID) != "" {
		payload["id"] = a.ID
	}
	shown, _ := json.Marshal(payload)
	ix := proto.Interaction{ID: "ix_" + randomHex(6), MachineID: m.cfg.ID, SessionID: sessionID, Kind: proto.IxPermission,
		ToolName: "persona_settings", Summary: change.summary, ToolInput: shown, Fields: change.fields, SessionTitle: "Persona",
		DecisionClass: proto.SettingDecisionClass(s.key, a.Action, len(change.fields) > 0),
		CreatedAt:     time.Now().UTC(), ExpiresAt: time.Now().Add(15 * time.Minute).UTC()}
	original := *change
	out, err := h.waitPreparedSetting(ctx, from, ix, m.cfg.ID+"\x00"+sessionID+"\x00"+s.key,
		func(ctx context.Context, r proto.Resolution) (string, error) {
			// Rebuild from current state and execute only that fresh operation. The
			// closure shown before a question may have captured a stale before/after.
			fresh, err := build(ctx)
			if err != nil || fresh == nil || fresh.apply == nil || fresh.summary != original.summary {
				return "", approval.ErrStale
			}
			for _, f := range fresh.fields {
				if !f.Optional && strings.TrimSpace(r.Values[f.Key]) == "" {
					return "", fmt.Errorf("%s was left empty on the phone: nothing changed", f.Label)
				}
			}
			return fresh.apply(ctx, r.Values)
		}, report)
	return out.Text, err
}

func (m *Machine) settingComputerName() string {
	name := m.name()
	if name == m.cfg.ID {
		return textfmt.Clip(name, 12)
	}
	return name
}

func orNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "（无）"
	}
	return s
}

// managerSettingsTool hands persona_settings on one of manager id's own settings to it (extwire.HubSettingsTool) and
// answers what it says. A change is a card the manager shows, waits for (its own fifteen minutes) and then makes; the
// hub only passes the call on. So it waits as long as its caller does, not callBus's two minutes: those told the
// assistant the change had failed while the card stayed on the phone and was still applied when approved later
// (#5907). When the caller stops waiting, so does the manager, which withdraws its card (serveBus's Cancels). Reading
// (get) shows no card and keeps the two minutes.
func (h *Hub) managerSettingsTool(ctx context.Context, id, action string, params any) (string, error) {
	c := h.managerCaller(id)
	if action != "get" {
		c.call = h.callBusAsIs
	}
	var res struct {
		Text string `json:"text"`
	}
	if err := callExtensionManager(ctx, c, extwire.HubSettingsTool, params, &res); err != nil {
		return "", err
	}
	return res.Text, nil
}

// managerSettings are the manager's persona_settings entries (none while it is away).
func (h *Hub) managerSettings(ctx context.Context, id string) []extwire.Setting {
	if h.busConnOf(id) == nil {
		return nil
	}
	var res struct {
		Settings []extwire.Setting `json:"settings"`
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := h.extCallTo(ctx, id, extwire.HubSettingsList, map[string]any{}, &res); err != nil {
		h.logf("settings: the manager's: %v", err)
	}
	return res.Settings
}

// persona_settings agents.blocked_claude_dirs: the Claude Code config directories kept out of Agents, per machine
// (claudedirs.go). Same as the machine settings page (PUT /api/v1/machines/{mid}/claude-dirs/blocked).

func (h *Hub) blockedClaudeDirsSetting() selfSetting {
	return selfSetting{key: "agents.blocked_claude_dirs", title: i18n.T(h.userLang(), "hub-self_settings_claudedirs.title"),
		about: "per machine, Claude Code config directories (CLAUDE_CONFIG_DIR) whose sessions are kept out of Agents: " +
			"not scanned, not remembered, their sessions not listed (for automations that run claude with a directory of " +
			"their own). get lists each machine's directories and patterns",
		value: `add: {"machine": machine id, "pattern": a path or glob starting with / or ~/ (~ is that machine's home) or, on Windows, ` +
			`with a drive or share (C:\…, \\server\share\…), e.g. "~/.automation/*"}; remove: "<machine id>:<pattern>"`,
		get: h.getBlockedClaudeDirs, add: h.addBlockedClaudeDir, remove: h.removeBlockedClaudeDir}
}

func (h *Hub) getBlockedClaudeDirs(ctx context.Context) (string, error) {
	var b strings.Builder
	for _, m := range h.machinesNow() {
		st := m.claudeDirsState(ctx)
		fmt.Fprintf(&b, "%s (%s): blocked %s\n", m.cfg.ID, m.name(), orNone(strings.Join(st.Blocked, ", ")))
		for _, d := range st.Dirs {
			state := "listed"
			switch {
			case d.Default:
				state = "default, never blocked"
			case d.Blocked:
				state = "blocked"
			}
			fmt.Fprintf(&b, "  - %s (%s; %d sessions, %d running)\n", d.Path, state, d.Sessions, d.Running)
		}
	}
	if b.Len() == 0 {
		return "No machines.", nil
	}
	return b.String(), nil
}

func (h *Hub) addBlockedClaudeDir(ctx context.Context, v json.RawMessage) (*selfChange, error) {
	var a struct {
		Machine string `json:"machine"`
		Pattern string `json:"pattern"`
	}
	if err := json.Unmarshal(v, &a); err != nil {
		return nil, errors.New(`value must be {"machine", "pattern"}`)
	}
	m := h.localMachine(a.Machine)
	if m == nil {
		return nil, fmt.Errorf("no machine %q", a.Machine)
	}
	p := strings.TrimSuffix(strings.TrimSpace(a.Pattern), "/")
	if len(proto.CleanClaudeDirPatterns([]string{p})) == 0 || !proto.ValidClaudeDirPattern(p) {
		return nil, fmt.Errorf("bad pattern %q: a path or glob starting with / or ~/ (on Windows also a drive or share: C:\\…, \\\\server\\share\\…)", a.Pattern)
	}
	now, err := m.readBlockedClaudeDirs(ctx)
	if err != nil {
		return nil, err
	}
	if slices.Contains(now, p) {
		return &selfChange{summary: p + " is already blocked on " + m.cfg.ID + "."}, nil
	}
	return &selfChange{summary: i18n.T(h.userLang(), "hub-self_settings_claudedirs.block", i18n.Args{"machine": m.settingComputerName(), "path": p}),
		apply: func(ctx context.Context, _ map[string]string) (string, error) {
			now, err := m.readBlockedClaudeDirs(ctx)
			if err != nil {
				return "", err
			}
			if !slices.Contains(now, p) {
				now = append(now, p)
			}
			if err := m.setBlockedClaudeDirs(ctx, now); err != nil {
				return "", err
			}
			return "Blocked " + p + " on " + m.cfg.ID + ".", nil
		}}, nil
}

func (h *Hub) removeBlockedClaudeDir(ctx context.Context, id string) (*selfChange, error) {
	mid, p, ok := strings.Cut(id, ":")
	m := h.localMachine(strings.TrimSpace(mid))
	if !ok || m == nil {
		return nil, fmt.Errorf("remove takes \"<machine id>:<pattern>\", got %q", id)
	}
	p = strings.TrimSuffix(strings.TrimSpace(p), "/")
	now, err := m.readBlockedClaudeDirs(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(now, p) {
		return nil, fmt.Errorf("%s is not blocked on %s (get lists the patterns)", p, m.cfg.ID)
	}
	return &selfChange{summary: i18n.T(h.userLang(), "hub-self_settings_claudedirs.unblock", i18n.Args{"machine": m.settingComputerName(), "path": p}),
		apply: func(ctx context.Context, _ map[string]string) (string, error) {
			now, err := m.readBlockedClaudeDirs(ctx)
			if err != nil {
				return "", err
			}
			rest := slices.DeleteFunc(now, func(s string) bool { return s == p })
			if err := m.setBlockedClaudeDirs(ctx, rest); err != nil {
				return "", err
			}
			return "Unblocked " + p + " on " + m.cfg.ID + ".", nil
		}}, nil
}

// persona_settings agents.blocked_codex_dirs: the Codex home directories (CODEX_HOME) kept out of Agents, per
// machine (codex_dirs.go, #24650). Same as PUT /api/v1/machines/{mid}/codex-dirs/blocked.

func (h *Hub) blockedCodexDirsSetting() selfSetting {
	return selfSetting{
		key:   "agents.blocked_codex_dirs",
		title: i18n.T(h.userLang(), "hub-self_settings_codexdirs.title"),
		about: "per machine, Codex home directories (CODEX_HOME) kept out of Agents: " +
			"not discovered, not remembered in codex_inventory, not hooked, not scanned with sqlite3, their sessions not listed " +
			"(for automations that run codex with ephemeral CODEX_HOME directories). get lists each machine's directories and patterns",
		value: `add: {"machine": machine id, "pattern": a path or glob starting with /, ~/ or * (~ is that machine's home) or, on ` +
			`Windows, with a drive or share (C:\…, \\server\share\…), e.g. "~/multica_workspaces_*/**/codex-home"}; remove: "<machine id>:<pattern>"`,
		get: h.getBlockedCodexDirs, add: h.addBlockedCodexDir, remove: h.removeBlockedCodexDir,
	}
}

func (h *Hub) getBlockedCodexDirs(ctx context.Context) (string, error) {
	var b strings.Builder
	for _, m := range h.machinesNow() {
		st := m.codexDirsState(ctx)
		fmt.Fprintf(&b, "%s (%s): blocked %s\n", m.cfg.ID, m.name(), orNone(strings.Join(st.Blocked, ", ")))
		for _, d := range st.Dirs {
			state := "listed"
			switch {
			case d.Default:
				state = "default, never blocked"
			case d.Blocked:
				state = "blocked"
			}
			fmt.Fprintf(&b, "  - %s (%s; %d sessions, %d running)\n", d.Path, state, d.Sessions, d.Running)
		}
	}
	if b.Len() == 0 {
		return "No machines.", nil
	}
	return b.String(), nil
}

func (h *Hub) addBlockedCodexDir(ctx context.Context, v json.RawMessage) (*selfChange, error) {
	var a struct {
		Machine string `json:"machine"`
		Pattern string `json:"pattern"`
	}
	if err := json.Unmarshal(v, &a); err != nil {
		return nil, errors.New(`value must be {"machine", "pattern"}`)
	}
	m := h.localMachine(a.Machine)
	if m == nil {
		return nil, fmt.Errorf("no machine %q", a.Machine)
	}
	p := strings.TrimSuffix(strings.TrimSpace(a.Pattern), "/")
	if len(proto.CleanCodexDirPatterns([]string{p})) == 0 || !proto.ValidCodexDirPattern(p) {
		return nil, fmt.Errorf("bad pattern %q: a path or glob starting with /, ~/ or * (on Windows also a drive or share: C:\\…, \\\\server\\share\\…)", a.Pattern)
	}
	now, err := m.readBlockedCodexDirs(ctx)
	if err != nil {
		return nil, err
	}
	if slices.Contains(now, p) {
		return &selfChange{summary: p + " is already blocked on " + m.cfg.ID + "."}, nil
	}
	return &selfChange{
		summary: i18n.T(h.userLang(), "hub-self_settings_codexdirs.block", i18n.Args{"machine": m.settingComputerName(), "path": p}),
		apply: func(ctx context.Context, _ map[string]string) (string, error) {
			now, err := m.readBlockedCodexDirs(ctx)
			if err != nil {
				return "", err
			}
			if !slices.Contains(now, p) {
				now = append(now, p)
			}
			if err := m.setBlockedCodexDirs(ctx, now); err != nil {
				return "", err
			}
			return "Blocked " + p + " on " + m.cfg.ID + ".", nil
		},
	}, nil
}

func (h *Hub) removeBlockedCodexDir(ctx context.Context, id string) (*selfChange, error) {
	mid, p, ok := strings.Cut(id, ":")
	m := h.localMachine(strings.TrimSpace(mid))
	if !ok || m == nil {
		return nil, fmt.Errorf("remove takes \"<machine id>:<pattern>\", got %q", id)
	}
	p = strings.TrimSuffix(strings.TrimSpace(p), "/")
	now, err := m.readBlockedCodexDirs(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(now, p) {
		return nil, fmt.Errorf("%s is not blocked on %s (get lists the patterns)", p, m.cfg.ID)
	}
	return &selfChange{
		summary: i18n.T(h.userLang(), "hub-self_settings_codexdirs.unblock", i18n.Args{"machine": m.settingComputerName(), "path": p}),
		apply: func(ctx context.Context, _ map[string]string) (string, error) {
			now, err := m.readBlockedCodexDirs(ctx)
			if err != nil {
				return "", err
			}
			rest := slices.DeleteFunc(now, func(s string) bool { return s == p })
			if err := m.setBlockedCodexDirs(ctx, rest); err != nil {
				return "", err
			}
			return "Unblocked " + p + " on " + m.cfg.ID + ".", nil
		},
	}, nil
}
