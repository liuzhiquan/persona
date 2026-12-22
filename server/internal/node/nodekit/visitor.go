package nodekit

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/rpc"
)

// Visitor isolation refusal errors returned by the node on disallowed operations or hooks.
var (
	ErrVisitorMismatch   = &rpc.Error{Code: "visitor_session_mismatch", Message: "Cannot apply visitor isolation to an existing non-visitor session."}
	ErrVisitorWarm       = &rpc.Error{Code: "visitor_unsupported", Message: "Visitor sessions cannot use warm spares."}
	ErrVisitorSecret     = &rpc.Error{Code: "visitor_unsupported", Message: "Visitor sessions cannot use owner secret tickets."}
	ErrVisitorFork       = &rpc.Error{Code: "fork_unsupported", Message: "Visitor sessions cannot be forked."}
	ErrVisitorSwitch     = &rpc.Error{Code: "visitor_session", Message: "Visitor sessions cannot switch launchers or escalate permission modes."}
	ErrVisitorClear      = &rpc.Error{Code: "visitor_session", Message: "Visitor sessions cannot be cleared into a new session."}
	ErrVisitorAside      = &rpc.Error{Code: "aside_unsupported", Message: "Visitor sessions cannot open a side chat."}
	ErrVisitorSegment    = &rpc.Error{Code: "visitor_unsupported", Message: "Visitor sessions cannot prepare a conversation segment."}
	ErrVisitorRewind     = &rpc.Error{Code: "visitor_unsupported", Message: "Visitor sessions cannot be rewound."}
	ErrVisitorCheckpoint = &rpc.Error{Code: "visitor_unsupported", Message: "Visitor sessions cannot restore or fork checkpoints."}
	ErrVisitorTakeover   = errors.New("visitor sessions cannot be taken over")
	ErrVisitorBusy       = errors.New("visitor isolation changed while the previous assistant process is busy")
)

type visitorCtxKey struct{}

// WithVisitor marks ctx as carrying a hub-endorsed visitor session into runtime start/send helpers.
func WithVisitor(ctx context.Context) context.Context {
	return context.WithValue(ctx, visitorCtxKey{}, true)
}

// VisitorFrom reports whether ctx carries a hub-endorsed visitor mark.
func VisitorFrom(ctx context.Context) bool {
	v, _ := ctx.Value(visitorCtxKey{}).(bool)
	return v
}

type guestCtxKey struct{}

type guestStartCtx struct {
	tools   []string
	kind    string
	webRead *bool
}

// WithGuestSpec attaches guest tools, kind, and optional web_read setting to ctx.
func WithGuestSpec(ctx context.Context, tools []string, kind string, webRead *bool) context.Context {
	var wr *bool
	if webRead != nil {
		v := *webRead
		wr = &v
	}
	return context.WithValue(ctx, guestCtxKey{}, guestStartCtx{tools: tools, kind: kind, webRead: wr})
}

// GuestToolsFrom returns the guest tools attached to ctx.
func GuestToolsFrom(ctx context.Context) []string {
	g, _ := ctx.Value(guestCtxKey{}).(guestStartCtx)
	return g.tools
}

// GuestKindFrom returns the guest kind attached to ctx.
func GuestKindFrom(ctx context.Context) string {
	g, _ := ctx.Value(guestCtxKey{}).(guestStartCtx)
	return g.kind
}

// GuestWebReadFrom returns the optional web_read flag attached to ctx.
func GuestWebReadFrom(ctx context.Context) *bool {
	g, _ := ctx.Value(guestCtxKey{}).(guestStartCtx)
	return g.webRead
}

// VisitorUnisolatedLog formats the single-line node log emitted when a visitor session starts on a runtime that
// offers no built-in isolation.
func VisitorUnisolatedLog(sessionID, runtime string) string {
	return fmt.Sprintf("visitor session runs without isolation: runtime %s has none (session %s)",
		cmp.Or(strings.TrimSpace(runtime), "unknown"), cmp.Or(strings.TrimSpace(sessionID), "unknown"))
}

// FilterVisitorRuntimeTools canonicalizes hub-discovered visitor MCP tool names for guest_policy.tools, dropping
// memory tools and any invalid name, and falling back to larkx_guest_reply when the hub catalog is unavailable.
func FilterVisitorRuntimeTools(names []string, valid func(string) bool) []string {
	out := make([]string, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(compat.MCPToolIdentity(raw))
		if name == "" || name == "memory_read" || name == "memory_write" {
			continue
		}
		if valid != nil && !valid(name) {
			continue
		}
		out = append(out, name)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) == 0 {
		return []string{"larkx_guest_reply"}
	}
	return out
}

// VisitorToolDeniedMessage explains why a built-in or non-Persona tool hook call was denied for a visitor session.
const VisitorToolDeniedMessage = "Built-in file, shell, and local memory tools are disabled in visitor sessions; use only the Persona tools exposed to this session."

// VisitorSettingArgs disables all Claude Code user/project/local settings sources so only Persona's explicit
// --settings, --mcp-config, and --plugin-dir flags reach the process.
func VisitorSettingArgs() []string {
	return []string{"--setting-sources", ""}
}

// ApplyGuestIsolation adds claudeMdExcludes and CLAUDE_CODE_DISABLE_AUTO_MEMORY=1 to a Claude --settings map.
func ApplyGuestIsolation(s map[string]any, excludes []string) {
	s["claudeMdExcludes"] = excludes
	env, _ := s["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	env["CLAUDE_CODE_DISABLE_AUTO_MEMORY"] = "1"
	s["env"] = env
}

// ApplyVisitorIsolation removes autoMemoryDirectory, excludes owner CLAUDE.md/rules paths, and disables auto-memory
// and tool search in a visitor Claude --settings map.
func ApplyVisitorIsolation(s map[string]any, excludes []string) {
	delete(s, "autoMemoryDirectory")
	s["claudeMdExcludes"] = excludes
	env, _ := s["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	env["CLAUDE_CODE_DISABLE_AUTO_MEMORY"] = "1"
	env["ENABLE_TOOL_SEARCH"] = "false"
	s["env"] = env
}

// KeepGuestSettings copies allowlisted auth/env/model keys from from into s, merging env by name.
func KeepGuestSettings(s, from map[string]any, keys []string) {
	for _, k := range keys {
		v, ok := from[k]
		if !ok {
			continue
		}
		if env, isEnv := v.(map[string]any); isEnv && k == "env" {
			merged, _ := s["env"].(map[string]any)
			if merged == nil {
				merged = map[string]any{}
			}
			for name, value := range env {
				merged[name] = value
			}
			v = merged
		}
		s[k] = v
	}
}

// AwaitStateChannels waits for hub state load readiness or failure signals without blocking on already-closed channels.
func AwaitStateChannels(ctx context.Context, ready, missed <-chan struct{}) error {
	if ready == nil {
		return nil
	}
	select {
	case <-ready:
		return nil
	default:
	}
	if missed != nil {
		select {
		case <-missed:
			return errors.New("session state unavailable while reloading from hub")
		default:
		}
	}
	select {
	case <-ready:
		return nil
	case <-missed:
		return errors.New("session state unavailable while reloading from hub")
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ParseGuestPrepare validates and extracts an assistant.guest_prepare request payload.
func ParseGuestPrepare(params json.RawMessage, guestMeeting string, validRoomDir func(string) bool) (dir, claudeMD, kind string, err error) {
	var a struct {
		Dir      string `json:"dir"`
		ClaudeMD string `json:"claude_md"`
		Kind     string `json:"kind"`
	}
	if err := json.Unmarshal(params, &a); err != nil || a.Dir == "" || strings.Contains(a.Dir, "..") || strings.HasPrefix(a.Dir, "/") || strings.Contains(a.Dir, ":") {
		return "", "", "", errors.New("bad guest dir")
	}
	switch a.Kind {
	case "":
	case guestMeeting:
		if !validRoomDir(a.Dir) {
			return "", "", "", errors.New("bad guest dir")
		}
	default:
		return "", "", "", errors.New("unknown guest kind " + a.Kind)
	}
	return a.Dir, a.ClaudeMD, a.Kind, nil
}

// WriteGuestInstructions creates dir (0700) and writes CLAUDE.md and AGENTS.md (0600) with claudeMD.
func WriteGuestInstructions(dir, claudeMD string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, name := range []string{"CLAUDE.md", "AGENTS.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(claudeMD), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// GuestPrepareReply builds the assistant.guest_prepare response map.
func GuestPrepareReply(dir, kind, guestMeeting string, maxMeetingTools int) map[string]any {
	if kind == guestMeeting {
		return map[string]any{"cwd": dir, "kind": guestMeeting, "start_ids": true, "max_tools": maxMeetingTools, "web_read": true}
	}
	return map[string]any{"cwd": dir}
}

// ParseGuestDelete parses and validates assistant.guest_delete parameters.
func ParseGuestDelete(params json.RawMessage, validRoomDir, validID, validRuntimeID func(string) bool) (dir, sessionID string, err error) {
	var a struct {
		Dir       string `json:"dir"`
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(params, &a); err != nil || !validRoomDir(a.Dir) || (!validID(a.SessionID) && !validRuntimeID(a.SessionID)) {
		return "", "", errors.New("bad room")
	}
	return a.Dir, a.SessionID, nil
}

// RemoveClaudeTranscriptFiles removes a Claude transcript file, its sibling tool/subagent directory, and session-env folder.
func RemoveClaudeTranscriptFiles(transcript, sessionID string) error {
	if transcript == "" {
		return nil
	}
	if err := os.Remove(transcript); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.RemoveAll(strings.TrimSuffix(transcript, ".jsonl")); err != nil {
		return err
	}
	if projects := filepath.Dir(filepath.Dir(transcript)); filepath.Base(projects) == "projects" {
		if err := os.RemoveAll(filepath.Join(filepath.Dir(projects), "session-env", sessionID)); err != nil {
			return err
		}
	}
	return nil
}

// ApplyGuestPolicyParams attaches guest_policy and guest_token (and optional assistant/mode/env) onto a runtime RPC map.
func ApplyGuestPolicyParams(params map[string]any, token string, policy any, env map[string]string, forceDefaultMode bool) {
	params["guest_token"] = token
	params["guest_policy"] = policy
	if forceDefaultMode {
		params["assistant"] = true
		params["permission_mode"] = "default"
	}
	if env != nil {
		params["env"] = env
	}
}

// ParseGuestAttest decodes and validates session.attest_guest request parameters and peer PID lineage.
func ParseGuestAttest(params json.RawMessage, validRuntimeID func(string) bool, runtimePID int, needPeerPID bool, isDescendant func(child, ancestor int) bool) (sessionID, kind, token string, tools []string, workerPID int, err error) {
	var p struct {
		SessionID  string   `json:"session_id"`
		Kind       string   `json:"kind"`
		Tools      []string `json:"tools"`
		GuestToken string   `json:"guest_token"`
		WorkerPID  int      `json:"worker_pid"`
	}
	if err = json.Unmarshal(params, &p); err != nil {
		return "", "", "", nil, 0, fmt.Errorf("bad session.attest_guest: %w", err)
	}
	sessionID, kind, token, tools, workerPID = strings.TrimSpace(p.SessionID), strings.TrimSpace(p.Kind), strings.TrimSpace(p.GuestToken), p.Tools, p.WorkerPID
	if !validRuntimeID(sessionID) {
		return "", "", "", nil, 0, &rpc.Error{Code: "invalid_session_id", Message: "invalid runtime session_id"}
	}
	if workerPID <= 0 {
		return "", "", "", nil, 0, &rpc.Error{Code: "invalid_worker_pid", Message: "worker_pid must be a positive integer"}
	}
	if runtimePID <= 0 && needPeerPID {
		return "", "", "", nil, 0, &rpc.Error{Code: "invalid_worker_pid", Message: "runtime peer PID is required for guest isolation attestation"}
	}
	if runtimePID > 0 && !isDescendant(workerPID, runtimePID) {
		return "", "", "", nil, 0, &rpc.Error{Code: "invalid_worker_pid", Message: "worker_pid is not a descendant of this runtime"}
	}
	return sessionID, kind, token, tools, workerPID, nil
}

// BuildIsolatedSettings loads user/start/hook settings maps and marshals isolated Claude --settings JSON.
func BuildIsolatedSettings(configDir, settings, hookPath, cwd, home string, keys, excludes []string, visitor bool, read func(path, cwd, home string) (map[string]any, error)) ([]byte, error) {
	var user, start, ours map[string]any
	if configDir != "" {
		user, _ = read(filepath.Join(configDir, "settings.json"), cwd, home)
	}
	if settings != "" {
		var err error
		if start, err = read(settings, cwd, home); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	if hookPath != "" {
		var err error
		if ours, err = read(hookPath, cwd, home); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	return MarshalIsolatedSettings(user, start, ours, keys, excludes, visitor)
}

// ResponsePermissionMode extracts permission_mode from a runtime JSON reply, or "" if absent/invalid.
func ResponsePermissionMode(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var resp struct {
		PermissionMode string `json:"permission_mode"`
	}
	if json.Unmarshal(raw, &resp) != nil {
		return ""
	}
	return resp.PermissionMode
}

// CheckGuestDeleteRoom verifies that a guest_delete target matches the meeting room directory dir.
func CheckGuestDeleteRoom(dir, guestMeeting, transcript, claudeProj string, isRuntime, known, stRoom bool, stCwd string, revokedInfo func() (string, string, bool), listedInfo func() (string, bool, bool), fold func(string) string) (listedMatched bool, listedRowCwd string, revokedMatched bool, err error) {
	fdir := fold(dir)
	switch {
	case known && stRoom && fold(stCwd) == fdir:
		return false, "", false, nil
	case known:
		return false, "", false, errors.New("not this meeting's room")
	case isRuntime:
		if revokedInfo != nil {
			if rk, rcwd, isRev := revokedInfo(); isRev {
				if rk != guestMeeting || rcwd == "" || fold(rcwd) != fdir {
					return false, "", false, errors.New("not this meeting's room")
				}
				return false, "", true, nil
			}
		}
		if listedInfo != nil {
			if rowCwd, hasRow, hasBelongs := listedInfo(); hasRow {
				if fold(rowCwd) != fdir {
					return false, "", false, errors.New("not this meeting's room")
				}
				return true, rowCwd, false, nil
			} else if hasBelongs {
				return false, "", false, errors.New("not this meeting's room")
			}
		}
		return false, "", false, nil
	case !isRuntime && transcript != "" && !strings.EqualFold(filepath.Base(filepath.Dir(transcript)), claudeProj):
		return false, "", false, errors.New("not this meeting's room")
	default:
		return false, "", false, nil
	}
}

// CheckAttestedGuestStart validates a runtime guest/visitor start answer against its attestation and permission mode,
// revoking/closing only sessions that did not already belong to the owner before the start began.
func CheckAttestedGuestStart(attestedID string, attested bool, sessionID, permMode string, abort func() (string, bool), isOwner func(string) bool, revoke, closeSession func(string)) error {
	clean := func(sid string) {
		if sid == "" || isOwner(sid) {
			return
		}
		revoke(sid)
		closeSession(sid)
	}
	if !attested || attestedID == "" || sessionID == "" || sessionID != attestedID {
		if id2, ok2 := abort(); ok2 && attestedID == "" {
			attestedID = id2
		}
		clean(sessionID)
		if attestedID != sessionID {
			clean(attestedID)
		}
		return errors.New("guest session failed isolation attestation")
	}
	if permMode != "" && permMode != "default" {
		clean(sessionID)
		return errors.New("guest session escalated permission mode")
	}
	return nil
}

// MarshalIsolatedSettings merges allowlisted launcher/profile settings, optional Persona hooks, and guest or visitor
// isolation into a JSON settings payload.
func MarshalIsolatedSettings(user, start, ours map[string]any, guestKeys, excludes []string, visitor bool) ([]byte, error) {
	s := map[string]any{}
	if user != nil {
		KeepGuestSettings(s, user, guestKeys)
	}
	if start != nil {
		KeepGuestSettings(s, start, guestKeys)
	}
	if ours != nil && ours["hooks"] != nil {
		s["hooks"] = ours["hooks"]
	}
	if visitor {
		ApplyVisitorIsolation(s, excludes)
	} else {
		ApplyGuestIsolation(s, excludes)
	}
	return json.Marshal(s)
}

// IsolatedSettingsName returns the settings filename for a visitor, meeting room, or guest conversation.
func IsolatedSettingsName(id string, visitor, isMeeting bool) string {
	switch {
	case visitor:
		return "assistant-visitor-" + id + ".json"
	case isMeeting:
		return "assistant-room-" + id + ".json"
	default:
		return "assistant-guest-" + id + ".json"
	}
}

// GuestMCPFlags builds the Claude CLI MCP and tool flags for a guest or meeting-room conversation.
func GuestMCPFlags(bin string, env map[string]string, kind, defaultBuiltins, webReadBuiltins string, tools []string, webRead, isMeeting, legacyMCP bool) []string {
	env["PERSONA_GUEST"] = "1"
	mcp, _ := json.Marshal(map[string]any{"mcpServers": compat.MCPRegistrationServers(map[string]any{"persona": map[string]any{
		"command": bin, "args": []string{"mcp"}, "env": env,
	}}, legacyMCP)})
	allowed := compat.MCPAllowedToolNames(tools, legacyMCP)
	builtins := ""
	if isMeeting {
		if webRead {
			builtins = webReadBuiltins
			allowed = append(allowed, "WebSearch", "WebFetch")
		} else {
			builtins = defaultBuiltins
			allowed = append(allowed, "WebSearch")
		}
	}
	return []string{"--mcp-config", string(mcp), "--strict-mcp-config", "--tools", builtins, "--allowedTools", strings.Join(allowed, ",")}
}

// VisitorMCPFlags builds the Claude CLI MCP and tool flags for a visitor conversation: Persona's MCP server alone,
// --strict-mcp-config, --tools "" (zero built-ins), and --allowedTools restricted to Persona MCP.
func VisitorMCPFlags(bin string, env map[string]string, allowed string, legacyMCP bool) []string {
	mcp, _ := json.Marshal(map[string]any{"mcpServers": compat.MCPRegistrationServers(map[string]any{"persona": map[string]any{
		"command": bin, "args": []string{"mcp"}, "env": env,
	}}, legacyMCP)})
	return []string{"--mcp-config", string(mcp), "--strict-mcp-config", "--tools", "", "--allowedTools", allowed}
}

// VisitorHookAllowsTool reports whether a PreToolUse / PermissionRequest hook tool name belongs to Persona's MCP
// namespace (either canonical mcp__persona__ or legacy alias when negotiated). Every built-in and third-party tool
// returns false so visitor hooks fail closed.
func VisitorHookAllowsTool(toolName string) bool {
	if toolName == "" {
		return false
	}
	for _, prefix := range []string{"mcp__persona__", "mcp__" + compat.MCPServer + "__"} {
		if strings.HasPrefix(toolName, prefix) {
			return true
		}
	}
	return false
}
