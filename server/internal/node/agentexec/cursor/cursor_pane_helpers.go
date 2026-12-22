package cursor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// Pure Cursor pane/transcript/assistant-send helpers extracted from internal/node so node root
// keeps only thin wiring against agentexec/cursor.

// FindTranscript locates the JSONL transcript file for a Cursor conversation UUID under home.
func FindTranscript(home, native string) string {
	projects := filepath.Join(cursorRoot(home), "projects")
	for _, project := range cursorDirs(projects) {
		folder := filepath.Join(projects, project, "agent-transcripts")
		for _, p := range []string{
			filepath.Join(folder, native, native+".jsonl"),
			filepath.Join(folder, native+".jsonl"),
		} {
			if st, err := os.Lstat(p); err == nil && st.Mode().IsRegular() && st.Size() <= cursorTranscriptMax {
				return p
			}
		}
	}
	return ""
}

// ReadTranscriptEnded inspects the final JSONL line of path to report whether the last event is turn_ended.
func ReadTranscriptEnded(path string, size int64) (ended, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return false, false
	}
	defer f.Close()
	const tail = 8 << 10
	off := max(size-tail, 0)
	buf := make([]byte, size-off)
	if _, err := f.ReadAt(buf, off); err != nil && err != io.EOF {
		return false, false
	}
	buf = bytes.TrimRight(buf, "\n")
	if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
		buf = buf[i+1:]
	}
	var rec struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(buf, &rec) == nil && rec.Type == "turn_ended", true
}

// ApplyPaneHookEvent transitions a pane's cursorPaneReport for one non-preCompact hook event.
func ApplyPaneHookEvent(prev PaneReport, had bool, h HookInput, transcriptPath string, now time.Time) (next PaneReport, ignore bool) {
	conv := h.Conversation()
	next = prev
	switch h.Event() {
	case "sessionStart":
		next = NewPaneReport(conv)
	case "beforeSubmitPrompt":
		if conv != prev.Conversation() {
			next = NewPaneReport(conv)
		}
		next.SetTurnAt(now)
		next.SetCommand("")
	default:
		// A tool event or a stop of another conversation (a subagent's) does not move the pane's link.
		if had && prev.Conversation() != "" && conv != prev.Conversation() {
			return prev, true
		}
		next.SetConversation(conv)
		switch h.Event() {
		case "beforeShellExecution", "beforeMCPExecution":
			next.SetCommand(h.Command())
			next.SetCommandAt(now)
			if next.TurnAt().IsZero() {
				next.SetTurnAt(now)
			}
		case "postToolUse":
			next.SetCommand("")
			if next.TurnAt().IsZero() {
				next.SetTurnAt(now)
			}
		case "stop", "sessionEnd":
			next.SetTurnAt(time.Time{})
			next.SetCommand("")
		}
	}
	if transcriptPath != "" {
		next.SetPath(transcriptPath)
	}
	next.SetEvent(h.Event())
	next.SetAt(now)
	return next, false
}

// GuessConversation matches a single newly created Cursor conversation in candidateCwds to title.
func GuessConversation(
	home, title string,
	launchAt time.Time,
	candidateCwds []string,
	taken map[string]bool,
	transcriptOf func(string) string,
) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}
	var cwds []string
	for _, d := range candidateCwds {
		if d == "" {
			continue
		}
		for _, cand := range []string{d, filepath.Clean(d)} {
			if cand != "" && !slices.Contains(cwds, cand) {
				cwds = append(cwds, cand)
			}
		}
		if real, err := filepath.EvalSymlinks(d); err == nil {
			if clean := filepath.Clean(real); clean != "" && !slices.Contains(cwds, clean) {
				cwds = append(cwds, clean)
			}
		}
	}
	var hits []string
	for _, cwd := range cwds {
		dir := cursorWorkspaceDir(cursorRoot(home), cwd)
		for _, native := range cursorDirs(dir) {
			lower := strings.ToLower(native)
			if !cursorUUID.MatchString(native) || slices.Contains(hits, lower) {
				continue
			}
			m, ok := readCursorChatMeta(filepath.Join(dir, native, "meta.json"))
			if !ok || m.CreatedAtMs < launchAt.UnixMilli() {
				continue
			}
			chatTitle := strings.TrimSpace(m.Title)
			if chatTitle == "" && transcriptOf != nil {
				if tp := transcriptOf(lower); tp != "" {
					chatTitle = strings.TrimSpace(cursorTranscriptTitle(tp))
				}
			}
			if chatTitle != title {
				continue
			}
			hits = append(hits, lower)
		}
	}
	if len(hits) == 1 && !taken[hits[0]] {
		return hits[0]
	}
	return ""
}

// DecoratePaneSession updates a proto.Session row with rev, updated_at, and last assistant text from snap.
func DecoratePaneSession(s *proto.Session, snap *Snapshot, makeSnippet func(string) string) {
	if s == nil || snap == nil {
		return
	}
	if rev := snap.Size(); rev > s.Rev {
		s.Rev = rev
	}
	if s.UpdatedAt.IsZero() || snap.Mtime().After(s.UpdatedAt) {
		s.UpdatedAt = snap.Mtime().UTC()
	}
	if s.LastText == "" {
		for i := len(snap.Items()) - 1; i >= 0; i-- {
			if it := snap.Items()[i]; it.Role == "assistant" && it.Kind == "text" {
				s.LastText = makeSnippet(it.Text)
				break
			}
		}
	}
}

// ResolvePaneStatus computes a Cursor terminal pane's status from baseStatus, hook state, and transcript tail.
func ResolvePaneStatus(
	baseStatus string,
	r PaneReport,
	hooked bool,
	now time.Time,
	transcriptOf func(string) string,
	transcriptEnded func(string) (bool, time.Time, bool),
	fallbackPath func() string,
) string {
	switch baseStatus {
	case proto.StatusWorking:
		return baseStatus
	case proto.StatusBlocked:
		if hooked && r.TurnAt().IsZero() && (r.Event() == "stop" || r.Event() == "sessionEnd" || r.Event() == "sessionStart") {
			return proto.StatusIdle
		}
		return baseStatus
	}
	if hooked {
		if r.TurnAt().IsZero() || now.Sub(r.At()) > cursorTurnStale {
			return baseStatus
		}
		path := r.Path()
		if path == "" && transcriptOf != nil {
			path = transcriptOf(r.Conversation())
		}
		if path != "" && transcriptEnded != nil {
			if ended, mtime, ok := transcriptEnded(path); ok && ended && mtime.After(r.TurnAt()) {
				return baseStatus
			}
		}
		return proto.StatusWorking
	}
	if fallbackPath != nil && transcriptEnded != nil {
		if path := fallbackPath(); path != "" {
			if ended, mtime, ok := transcriptEnded(path); ok && !ended && now.Sub(mtime) < cursorWriteFresh {
				return proto.StatusWorking
			}
		}
	}
	return baseStatus
}

// WithAssistantCap advertises Assistant=true on the built-in Cursor launcher only when capable.
func WithAssistantCap(ls []proto.Launcher, capable bool) []proto.Launcher {
	if len(ls) == 0 {
		return ls
	}
	var out []proto.Launcher
	for i, l := range ls {
		if l.Agent == "cursor" && !proto.IsExternalLauncher(l.Name) && l.Source != proto.SourceRuntime {
			if l.Assistant != capable {
				if out == nil {
					out = append([]proto.Launcher(nil), ls...)
				}
				out[i].Assistant = capable
			}
		}
	}
	if out != nil {
		return out
	}
	return ls
}

// ValidateAssistantSend checks Cursor ACP assistant pre-flight constraints before starting or sending a turn.
func ValidateAssistantSend(
	ctx context.Context,
	enabled, connected, isInbox, strict, hasConfigDir, hasOrchestrator bool,
	refusal func(code, msg string, retryable bool, reason string) error,
) error {
	if !enabled {
		return refusal(proto.CodeLauncherIncompatible, ErrAssistantDisabled.Error(), false, "cursor_assistant_disabled")
	}
	if !connected {
		return refusal(codeCursorACPUnavailable, "Cursor ACP runtime is not connected.", true, "")
	}
	if isInbox {
		return refusal(
			proto.CodeLauncherIncompatible,
			i18n.T(i18n.From(ctx), "rpc-errors.inbox_launcher_unsupported"),
			false,
			"inbox_launcher_unsupported",
		)
	}
	if strict {
		return refusal(proto.CodeLauncherIncompatible, "Cursor ACP assistant supports Main Chat only.", false, "cursor_assistant_main_only")
	}
	if hasConfigDir {
		return errors.New(assistantwire.ConfigDirClaudeOnly)
	}
	if hasOrchestrator {
		return errors.New("orchestrator settings require an Antigravity runtime")
	}
	return nil
}

// NormalizeAssistantMode normalizes an assistant permission mode or applies defaultMode for new sessions.
func NormalizeAssistantMode(mode string, isNew bool, defaultMode func() string) string {
	if mode != "" {
		mode = normalizeCursorACPMode(mode)
		if !cursorACPPermissionModes.Has(mode) {
			return defaultMode()
		}
		return mode
	}
	if isNew {
		return defaultMode()
	}
	return ""
}

// AssistantSendParams is the typed session.send RPC payload for a Cursor ACP assistant turn.
type AssistantSendParams struct {
	sessionID          string
	text               string
	assistantSessionID string
	liveContext        string
	images             []proto.Image
	permissionMode     string
	model              string
	effort             string
}

// MarshalJSON encodes the Cursor ACP assistant session.send RPC payload.
func (p AssistantSendParams) MarshalJSON() ([]byte, error) {
	type wire struct {
		SessionID          string        `json:"session_id"`
		Text               string        `json:"text"`
		AssistantSessionID string        `json:"assistant_session_id"`
		Context            string        `json:"context,omitempty"`
		Images             []proto.Image `json:"images,omitempty"`
		PermissionMode     string        `json:"permission_mode,omitempty"`
		Model              string        `json:"model,omitempty"`
		Effort             string        `json:"effort,omitempty"`
	}
	return json.Marshal(wire{
		SessionID:          p.sessionID,
		Text:               p.text,
		AssistantSessionID: p.assistantSessionID,
		Context:            p.liveContext,
		Images:             p.images,
		PermissionMode:     p.permissionMode,
		Model:              p.model,
		Effort:             p.effort,
	})
}

// BuildAssistantSendParams builds the typed session.send RPC payload for a Cursor ACP assistant turn.
func BuildAssistantSendParams(id, text, liveContext string, images []proto.Image, callerModeExplicit bool, mode, resolvedModel, effort string) AssistantSendParams {
	p := AssistantSendParams{
		sessionID:          id,
		text:               text,
		assistantSessionID: id,
		liveContext:        liveContext,
		model:              resolvedModel,
		effort:             effort,
	}
	if len(images) > 0 {
		p.images = images
	}
	if callerModeExplicit && mode != "" {
		p.permissionMode = mode
	}
	return p
}
