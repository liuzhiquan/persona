package transcript

import (
	"strings"
)

// ReplyPlaceholder reports a known whole-reply stand-in emitted by a runtime.
func ReplyPlaceholder(text string) bool {
	switch strings.TrimRight(strings.ToLower(strings.TrimSpace(text)), ".。!！ ") {
	case "no response requested", "(no content)", "no content", "[no content]":
		return true
	}
	return false
}
