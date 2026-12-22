//go:build !hub_shard || hub_push

package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

// A card whose summary is longer than APNs takes (a gated Feishu write shows up to 2000 characters, about 6 KB of
// Chinese) goes out shortened on a direct push, not refused whole with 413 (#3809).
func TestDirectPushOfALongCardFitsAPNs(t *testing.T) {
	h, f := testLive(t)
	ix := proto.Interaction{ID: "ix_long", Kind: proto.IxPermission, MachineID: "m1", SessionID: "s1", ToolName: "飞书",
		Summary: strings.Repeat("以你的身份在飞书上发消息", 200)}
	h.push.notifyInteraction(ix, "box")
	got := f.calls(t, 1)[0]
	if len(got.Body) > apnsMaxAlert {
		t.Fatalf("direct push of %d bytes: APNs refuses more than %d", len(got.Body), apnsMaxAlert)
	}
	var p struct {
		APS struct {
			Alert    map[string]string `json:"alert"`
			Category string            `json:"category"`
		} `json:"aps"`
		InteractionID string `json:"interaction_id"`
	}
	if err := json.Unmarshal(got.Body, &p); err != nil {
		t.Fatal(err)
	}
	if p.APS.Category != "INTERACTION_PERMISSION" || p.InteractionID != "ix_long" || p.APS.Alert["title"] == "" ||
		!strings.HasPrefix(p.APS.Alert["body"], "以你的身份") {
		t.Fatalf("shortened push lost what it is: %+v", p)
	}
	if got.Collapse != "ix_long" {
		t.Fatalf("collapse id %q", got.Collapse)
	}
}

// A push that fits is sent as it is.
func TestDirectPushThatFitsIsUnchanged(t *testing.T) {
	h, f := testLive(t)
	ix := proto.Interaction{ID: "ix_short", Kind: proto.IxPermission, MachineID: "m1", SessionID: "s1", Summary: "rm -rf build"}
	h.push.notifyInteraction(ix, "box")
	if body := string(f.calls(t, 1)[0].Body); !strings.Contains(body, `"body":"rm -rf build"`) {
		t.Fatalf("short push changed: %s", body)
	}
}

// A direct push that stays over APNs' 4 KB even shortened (a background push with a big field of its own, as an
// extension's hub.push_background sends) is not sent, since APNs would refuse it with 413, and the device's route
// says it failed and why.
func TestDirectOversizePushIsNotSentAndIsRecorded(t *testing.T) {
	h, f := testLive(t)
	attempts := pushAttempts(h)
	h.push.sendAs(map[string]any{"aps": map[string]any{"content-available": 1}, "blob": strings.Repeat("x", 5000)},
		"", "background", "5", nil)
	if n := attempts.Load(); n != 0 {
		t.Fatalf("the hub started %d pushes over APNs' limit", n)
	}
	r, _ := h.push.routeOfID("phone")
	var n int
	if _, err := fmt.Sscanf(r.Detail, "push of %d bytes", &n); err != nil || r.Route != pushDirect || r.Reason != pushFailed ||
		n <= 5000 || !strings.Contains(r.Detail, "4096") || r.FailedAt == nil {
		t.Fatalf("route after an oversize push: %+v", r)
	}
	// A push that fits goes and clears it.
	h.push.sendAs(map[string]any{"aps": map[string]any{"content-available": 1}}, "", "background", "5", nil)
	f.calls(t, 1)
	waitRoute(t, h.push, func(r pushRoute) bool { return r.Route == pushDirect && r.Reason == "" })
}

// A push the hub cannot seal for the relay (its body does not fit even shortened) is not sent, never in the clear, and
// the device's route says it failed: it used to keep saying relay with nothing wrong while every such push was dropped.
func TestRelayUnsealablePushIsRecorded(t *testing.T) {
	h, _, _ := relayHub(t)
	attempts := pushAttempts(h)
	h.push.sendAs(map[string]any{"aps": map[string]any{"content-available": 1}, "blob": strings.Repeat("x", 3000)},
		"", "background", "5", nil)
	if n := attempts.Load(); n != 0 {
		t.Fatalf("the hub started %d relay pushes it could not seal", n)
	}
	if r, _ := h.push.routeOfID("phone"); r.Route != pushRelay || r.Reason != pushFailed || !strings.HasPrefix(r.Detail, "seal: ") ||
		!strings.Contains(r.Detail, "does not fit") {
		t.Fatalf("route after an unsealable push: %+v", r)
	}
}
