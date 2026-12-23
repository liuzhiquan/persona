package pushburst

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/lazyre"
)

// ErrorSummaryMax bounds the sanitized error summary stored in hub_push_sent.last_error and forwarded to managers.
const ErrorSummaryMax = 160

var (
	errorURLPattern    = lazyre.New(`https?://\S+`)
	errorBearerPattern = lazyre.New(`(?i)\bBearer\s+\S+`)
	errorTokenPattern  = lazyre.New(`\b[0-9a-fA-F]{32,}\b`)
)

// SanitizeError turns a push preparation or transport error into a short, single-line summary safe to persist and
// forward to managers. It strips request URLs (which carry APNs device tokens or relay URLs), bearer credentials,
// remote endpoints, and raw hex tokens. Hub-specific sentinels stay in the root and are handled before this rule.
func SanitizeError(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "request timeout"
	case errors.Is(err, context.Canceled):
		return "request canceled"
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() {
			return "request timeout"
		}
		if ue.Err != nil {
			err = ue.Err
		}
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "network timeout"
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		if opErr.Err != nil {
			return CleanErrorText(fmt.Sprintf("%s: %v", opErr.Op, opErr.Err))
		}
		return CleanErrorText(opErr.Op + " failed")
	}
	return CleanErrorText(err.Error())
}

// CleanErrorText collapses whitespace, redacts credentials and tokens, and bounds the summary to ErrorSummaryMax
// bytes without splitting a UTF-8 rune.
func CleanErrorText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = errorURLPattern.ReplaceAllString(s, "<url>")
	s = errorBearerPattern.ReplaceAllString(s, "Bearer <redacted>")
	s = errorTokenPattern.ReplaceAllString(s, "<token>")
	return ClipText(strings.TrimSpace(s), ErrorSummaryMax)
}

// ClipText trims s and bounds it to maxBytes, adding an ellipsis when it is cut at a rune boundary.
func ClipText(s string, maxBytes int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
