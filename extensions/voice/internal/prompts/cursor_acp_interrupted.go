package prompts

import (
	"github.com/nwverse/persona-extensions/extensions/voice/internal/lazyre"
	"strings"
)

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
