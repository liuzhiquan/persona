package nodeclient

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

// CursorFlag marks the entries Persona puts in the Cursor CLI's user hooks file (node/cursorhooks.go):
// `<binary> hook --cursor <event>`. The hook only reports which conversation a pane runs and where its turn is; it
// answers `{}` at once, so Cursor's own approvals and allowlist decide as before.
const CursorFlag = "--cursor"

// CursorHookKind is the node socket request that carries one report (node/cursor_pane.go).
const CursorHookKind = "cursor.hook"

// CursorEventPreCompact is Cursor's native hooks.json event key for context compaction.
// Cursor's Claude-Code compatibility layer also maps "PreCompact" to this step; Persona
// writes "preCompact" in hooks.json (matching all other camelCase keys) and accepts both
// spellings when parsing hook inputs.
const CursorEventPreCompact = "preCompact"

// CursorEvents are the Cursor hook events Persona listens to: the conversation a pane runs (sessionStart,
// beforeSubmitPrompt), the turn (beforeSubmitPrompt, stop, sessionEnd), the exact command an approval asks about
// (beforeShellExecution, beforeMCPExecution; postToolUse says the tool call is over), and context compaction
// (preCompact, which also reports pane-less ACP sessions by conversation_id).
var CursorEvents = []string{"sessionStart", "beforeSubmitPrompt", "beforeShellExecution", "beforeMCPExecution",
	"postToolUse", "stop", "sessionEnd", CursorEventPreCompact}

// CanonicalCursorEvent normalizes a Cursor hook event name to Persona's canonical camelCase key.
// It accepts all CursorEvents as-is and maps "PreCompact" (Claude-Code compatibility spelling) to "preCompact".
func CanonicalCursorEvent(event string) (string, bool) {
	if event == "PreCompact" {
		return CursorEventPreCompact, true
	}
	for _, e := range CursorEvents {
		if e == event {
			return e, true
		}
	}
	return "", false
}

// cursorReport is what one Cursor hook tells the node about the pane or ACP session it runs in (its wire shape,
// read by node/cursor_pane_wire.go).
type cursorReport struct {
	Event          string `json:"event"`
	Conversation   string `json:"conversation"`
	TranscriptPath string `json:"transcript_path,omitempty"`
	// Command is the shell command (or MCP tool) a beforeShellExecution (beforeMCPExecution) is about, clipped.
	Command   string `json:"command,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
	ToolUseID string `json:"tool_use_id,omitempty"`
	// Status is a stop's status (completed, aborted, error).
	Status string `json:"status,omitempty"`
	// PreCompact fields (only populated for preCompact reports).
	Trigger             string   `json:"trigger,omitempty"`
	ContextUsagePercent *float64 `json:"context_usage_percent,omitempty"`
	ContextTokens       int      `json:"context_tokens,omitempty"`
	ContextWindowSize   int      `json:"context_window_size,omitempty"`
	MessageCount        int      `json:"message_count,omitempty"`
	MessagesToCompact   int      `json:"messages_to_compact,omitempty"`
	IsFirstCompaction   *bool    `json:"is_first_compaction,omitempty"`
}

// cursorInputLimit bounds what the hook reads from Cursor: the fields it needs are a few kilobytes at most.
const cursorInputLimit = 1 << 20

// cursorCommandMax bounds the command a report carries; a card shows a few lines of it.
const cursorCommandMax = 4 << 10

// cursorHookWait bounds the whole hook: Cursor waits for it before the event goes on.
const cursorHookWait = 2 * time.Second

// CursorReportJSON is the report the hook sends the node for Cursor's hook input of event. False when the event is not
// one Persona listens to or the input names no conversation id in UUID form (a session_id that disagrees with it is
// not Cursor's input either).
func CursorReportJSON(event string, input []byte) (json.RawMessage, bool) {
	rep, ok := parseCursorReport(event, input)
	if !ok {
		return nil, false
	}
	body, err := json.Marshal(rep)
	return body, err == nil
}

func parseCursorReport(event string, input []byte) (cursorReport, bool) {
	canonEvent, known := CanonicalCursorEvent(event)
	var in struct {
		Conversation        string   `json:"conversation_id"`
		Session             string   `json:"session_id"`
		Event               string   `json:"hook_event_name"`
		Transcript          string   `json:"transcript_path"`
		Command             string   `json:"command"`
		Cwd                 string   `json:"cwd"`
		ToolUseID           string   `json:"tool_use_id"`
		Status              string   `json:"status"`
		ToolName            string   `json:"tool_name"`
		Server              string   `json:"server"`
		Trigger             string   `json:"trigger"`
		ContextUsagePercent *float64 `json:"context_usage_percent"`
		ContextTokens       int      `json:"context_tokens"`
		ContextWindowSize   int      `json:"context_window_size"`
		MessageCount        int      `json:"message_count"`
		MessagesToCompact   int      `json:"messages_to_compact"`
		IsFirstCompaction   *bool    `json:"is_first_compaction"`
	}
	if !known || json.Unmarshal(input, &in) != nil || !agyUUID.MatchString(in.Conversation) ||
		in.Session != "" && !strings.EqualFold(in.Session, in.Conversation) {
		return cursorReport{}, false
	}
	if in.Event != "" {
		inEvent := in.Event
		if canonEvent == CursorEventPreCompact {
			if norm, ok := CanonicalCursorEvent(in.Event); ok {
				inEvent = norm
			}
		}
		if inEvent != canonEvent {
			return cursorReport{}, false
		}
	}
	rep := cursorReport{Event: canonEvent, Conversation: strings.ToLower(in.Conversation), TranscriptPath: in.Transcript,
		Cwd: in.Cwd, ToolUseID: clipUTF8(in.ToolUseID, 128)}
	switch canonEvent {
	case "beforeShellExecution":
		rep.Command = clipUTF8(in.Command, cursorCommandMax)
	case "beforeMCPExecution":
		rep.Command = clipUTF8(strings.TrimSpace(in.Server+" "+in.ToolName), cursorCommandMax)
	case "stop":
		rep.Status = clipUTF8(in.Status, 32)
	case CursorEventPreCompact:
		rep.Trigger = clipUTF8(strings.TrimSpace(in.Trigger), 32)
		if in.ContextUsagePercent != nil && *in.ContextUsagePercent >= 0 {
			v := *in.ContextUsagePercent
			rep.ContextUsagePercent = &v
		}
		if in.ContextTokens > 0 {
			rep.ContextTokens = in.ContextTokens
		}
		if in.ContextWindowSize > 0 {
			rep.ContextWindowSize = in.ContextWindowSize
		}
		if in.MessageCount > 0 {
			rep.MessageCount = in.MessageCount
		}
		if in.MessagesToCompact > 0 {
			rep.MessagesToCompact = in.MessagesToCompact
		}
		if in.IsFirstCompaction != nil {
			v := *in.IsFirstCompaction
			rep.IsFirstCompaction = &v
		}
	}
	return rep, true
}

// clipUTF8 cuts s to at most n bytes on a character boundary.
func clipUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// RunCursorHook is `<binary> hook --cursor <event>`: Cursor's hook input on stdin, `{}` on stdout whatever happens, so
// Cursor goes on at once. For pane events, no pane in the environment (the Cursor editor runs the same user hooks)
// means nothing is read or dialed. For preCompact, ACP workers run without terminal pane variables and route by
// conversation_id instead, so pane may be empty.
func RunCursorHook(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer, getenv func(string) string) {
	defer func() { _, _ = io.WriteString(stdout, "{}\n") }()
	if len(args) == 0 {
		return
	}
	canonEvent, ok := CanonicalCursorEvent(args[0])
	if !ok {
		return
	}
	pane := HookPane(getenv)
	if pane == "" && canonEvent != CursorEventPreCompact {
		return
	}
	if !hasNodeSocket() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, cursorHookWait)
	defer cancel()
	read := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(io.LimitReader(stdin, cursorInputLimit))
		read <- b
	}()
	var input []byte
	select {
	case input = <-read:
	case <-ctx.Done():
		return
	}
	body, ok := CursorReportJSON(canonEvent, input)
	if !ok {
		return
	}
	_, _ = Dial(ctx, Request{Kind: CursorHookKind, Input: body, Pane: pane})
}
