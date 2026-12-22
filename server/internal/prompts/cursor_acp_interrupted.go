package prompts

import (
	"strings"

	"github.com/nwverse/persona/server/internal/lazyre"
)

// CursorACPInterruptedTurn is one cancelled Cursor ACP turn whose transcript was not checkpointed.
type CursorACPInterruptedTurn struct {
	UserText            string
	ImagesMeta          string
	AssistantText       string
	AssistantTruncated  bool
	InterruptedTools    []string
	AfterCompletedTools bool
}

var (
	acpInterruptedTagRe        = lazyre.New(`(?i)<(\s*/?\s*(?:persona-acp-interrupted|interrupted-turn|interrupted-tools|user|assistant)\b)`)
	escapedACPInterruptedTagRe = lazyre.New(`(?i)&lt;(\s*/?\s*(?:persona-acp-interrupted|interrupted-turn|interrupted-tools|user|assistant)\b)`)
)

// EscapeCursorACPInterruptedBody escapes any internal interrupted-turn XML tags inside quoted user or
// assistant text so untrusted content cannot close or spoof a <persona-acp-interrupted> block.
func EscapeCursorACPInterruptedBody(s string) string {
	if !strings.ContainsRune(s, '<') {
		return s
	}
	return acpInterruptedTagRe.ReplaceAllString(s, "&lt;$1")
}

// UnescapeCursorACPInterruptedBody losslessly restores tags escaped by EscapeCursorACPInterruptedBody.
func UnescapeCursorACPInterruptedBody(s string) string {
	if !strings.ContainsRune(s, '&') {
		return s
	}
	return escapedACPInterruptedTagRe.ReplaceAllString(s, "<$1")
}

// RenderCursorACPInterrupted wraps uncheckpointed interrupted turns in <persona-acp-interrupted>
// so the next Cursor ACP prompt receives the exact breakpoint context without duplicating or misleading the model.
func RenderCursorACPInterrupted(turns []CursorACPInterruptedTurn) string {
	return render("agents/cursor_acp_interrupted", turns)
}
