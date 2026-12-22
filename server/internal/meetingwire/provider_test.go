package meetingwire

import (
	"context"
	"testing"
)

func TestCalendarGrantRedirectContext(t *testing.T) {
	if got := CalendarGrantRedirect(context.Background()); got != "" {
		t.Fatalf("empty ctx redirect = %q, want empty", got)
	}
	if got := CalendarGrantRedirect(nil); got != "" {
		t.Fatalf("nil ctx redirect = %q, want empty", got)
	}
	ctx := WithCalendarGrantRedirect(context.Background(), "https://hub.example.com/persona/oauth-return")
	if got := CalendarGrantRedirect(ctx); got != "https://hub.example.com/persona/oauth-return" {
		t.Fatalf("redirect = %q, want https://hub.example.com/persona/oauth-return", got)
	}
	if same := WithCalendarGrantRedirect(context.Background(), ""); CalendarGrantRedirect(same) != "" {
		t.Fatalf("empty redirect unexpectedly stored: %q", CalendarGrantRedirect(same))
	}
}
