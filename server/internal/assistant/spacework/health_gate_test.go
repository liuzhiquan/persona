package spacework

import (
	"context"
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestHealthWriteDisabledAndCapabilityFilters(t *testing.T) {
	ctx := context.Background()
	sessions := map[string]proto.Session{
		"sleep-1": {SessionID: "sleep-1", Space: identity.SpaceHealth, Cwd: "/home/me/.persona/health", Assistant: true},
		"main-1":  {SessionID: "main-1", Cwd: "/home/me/.persona/assistant", Assistant: true},
	}
	lookup := func(_ context.Context, _ string, sid string) (proto.Session, bool) {
		c, ok := sessions[sid]
		return c, ok
	}
	selfSpace := func(_ context.Context, sid string) (string, bool) {
		if sid == "noted-health" {
			return identity.SpaceHealth, true
		}
		return "", false
	}
	noted := func(_ context.Context, ids []string) (map[string]string, error) {
		return map[string]string{"offline-health": identity.SpaceHealth}, nil
	}

	if !HealthWriteDisabled(ctx, false, "server", "sleep-1", lookup, selfSpace, noted) {
		t.Fatal("live Health session must be write-disabled when health is off")
	}
	if !HealthWriteDisabled(ctx, false, "server", "noted-health", lookup, selfSpace, noted) {
		t.Fatal("selfSpace Health session must be write-disabled when health is off")
	}
	if !HealthWriteDisabled(ctx, false, "server", "offline-health", lookup, selfSpace, noted) {
		t.Fatal("noted Health session must be write-disabled when health is off")
	}
	if HealthWriteDisabled(ctx, false, "server", "main-1", lookup, selfSpace, noted) {
		t.Fatal("ordinary non-Health session must stay writable when health is off")
	}
	if HealthWriteDisabled(ctx, true, "server", "sleep-1", lookup, selfSpace, noted) {
		t.Fatal("Health session must be writable when health is on")
	}

	hCaps := FilterHealthCapabilities([]string{
		assistantwire.CapabilityConfigOwn,
		assistantwire.CapabilityHealthTell,
		assistantwire.CapabilityHealthIntake,
		assistantwire.CapabilityHealthItems,
		assistantwire.CapabilityHealthStrength,
	}, false)
	if !slices.Equal(hCaps, []string{assistantwire.CapabilityConfigOwn}) {
		t.Fatalf("FilterHealthCapabilities(off) = %v", hCaps)
	}

	rCaps := FilterRecordingCapabilities([]string{
		assistantwire.CapabilityConfigOwn,
		assistantwire.CapabilityMeetingAttendance,
		assistantwire.CapabilityRecordingDay,
	}, false)
	if !slices.Equal(rCaps, []string{assistantwire.CapabilityConfigOwn}) {
		t.Fatalf("FilterRecordingCapabilities(off) = %v", rCaps)
	}
}
