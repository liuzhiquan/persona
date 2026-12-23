package pushburst_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/hub/pushburst"
)

func TestSanitizePushError(t *testing.T) {
	urlErr := &url.Error{
		Op:  "Post",
		URL: "https://api.push.apple.com/3/device/0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Err: context.DeadlineExceeded,
	}
	if got := pushburst.SanitizeError(urlErr); got != "request timeout" {
		t.Fatalf("SanitizeError(deadline) = %q, want request timeout", got)
	}
	raw := errors.New("Authorization: Bearer secret-grant-value for https://relay.example.com/v1/push token 0123456789abcdef0123456789abcdef")
	got := pushburst.SanitizeError(raw)
	for _, leaked := range []string{"secret-grant-value", "https://relay.example.com", "0123456789abcdef0123456789abcdef"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("SanitizeError leaked %q in %q", leaked, got)
		}
	}
}
