//go:build !persona_without_lark && !persona_core_only

package all

import (
	"context"
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/modules/lark/larksync"
)

// Locks larksync.CalendarScope and CalendarScopes to the calendar scope contract used by extmgr's larkMeetingHost
// (which cannot import internal/modules/lark/larksync), and verifies *larksync.Service implements the browser grant methods.
func TestLarkSyncCalendarScopeContract(t *testing.T) {
	if larksync.CalendarScope != "calendar:calendar:readonly" {
		t.Fatalf("larksync.CalendarScope = %q, want calendar:calendar:readonly", larksync.CalendarScope)
	}
	for _, want := range []string{"calendar:calendar:readonly", "calendar:calendar:read", "calendar:calendar.event:read", "calendar:calendar"} {
		if !slices.Contains(larksync.CalendarScopes, want) {
			t.Fatalf("larksync.CalendarScopes = %v, missing %q", larksync.CalendarScopes, want)
		}
	}
	var _ interface {
		CanAskOwnerInBrowser(ctx context.Context) bool
		AskOwnerInBrowser(ctx context.Context, ownerOpenID, redirect, scope string) (string, error)
	} = (*larksync.Service)(nil)
}
