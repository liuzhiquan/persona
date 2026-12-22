package cardpolicy

import (
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestAskCardHold(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	held := now.Add(-time.Minute)
	since := now.Add(-time.Minute)
	expires := now.Add(30 * time.Minute)
	const holdFor = 5 * time.Minute
	const busyMax = time.Hour

	tests := []struct {
		name           string
		held, since    time.Time
		expiresAt      time.Time
		chain          bool
		shown          bool
		busy           bool
		deliveryFailed bool
		unreachable    bool
		want           int
	}{
		{name: "busy undelivered chain rung pauses the hold", chain: true, held: held, since: since, expiresAt: expires, busy: true, want: HoldPause},
		{name: "busy chain rung past the maximum runs its hold", chain: true, held: now.Add(-61 * time.Minute), since: now.Add(-6 * time.Minute), expiresAt: expires, busy: true, want: HoldMove},
		{name: "failed relay does not pause a busy chain rung", chain: true, held: held, since: since, expiresAt: expires, busy: true, deliveryFailed: true, want: HoldWait},
		{name: "failed relay moves after its hold", chain: true, held: held, since: now.Add(-6 * time.Minute), expiresAt: expires, busy: true, deliveryFailed: true, want: HoldMove},
		{name: "idle undelivered chain rung waits for its hold", chain: true, held: held, since: since, expiresAt: expires, want: HoldWait},
		{name: "idle undelivered chain rung moves after its hold", chain: true, held: held, since: now.Add(-6 * time.Minute), expiresAt: expires, want: HoldMove},
		{name: "delivered chain card follows its own hold while busy", chain: true, shown: true, held: held, since: since, expiresAt: expires, busy: true, want: HoldWait},
		{name: "delivered chain card moves after its hold", chain: true, shown: true, held: held, since: now.Add(-6 * time.Minute), expiresAt: expires, busy: true, want: HoldMove},
		{name: "near expiry moves a busy undelivered chain card now", chain: true, held: held, since: since, expiresAt: now.Add(90 * time.Second), busy: true, want: HoldMove},
		{name: "enough time before expiry keeps the busy pause", chain: true, held: held, since: since, expiresAt: now.Add(3 * time.Minute), busy: true, want: HoldPause},
		{name: "no expiry has no ttl move", chain: true, held: held, since: since, busy: true, want: HoldPause},
		{name: "ttl does not cut short a delivered chain card's hold", chain: true, shown: true, held: held, since: since, expiresAt: now.Add(time.Minute), busy: true, want: HoldWait},
		{name: "busy to-do rung not shown in turn pauses", held: held, since: since, expiresAt: expires, busy: true, want: HoldPause},
		{name: "shown to-do card does not pause for a busy rung", shown: true, held: held, since: since, expiresAt: expires, busy: true, want: HoldWait},
		{name: "to-do hold is not cut by chain ttl", held: held, since: since, expiresAt: now.Add(time.Minute), busy: true, want: HoldPause},
		{name: "a chain rung that takes no message moves the card now", chain: true, shown: true, held: held, since: since, expiresAt: expires, busy: true, unreachable: true, want: HoldMove},
		{name: "a to-do rung that takes no message moves the card now", held: held, since: since, expiresAt: expires, busy: true, unreachable: true, want: HoldMove},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := AskCardHold(now, tt.held, tt.since, tt.expiresAt, tt.chain, tt.shown, tt.busy, tt.deliveryFailed, tt.unreachable, holdFor, busyMax)
			if got != tt.want {
				t.Fatalf("AskCardHold() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRungLeft(t *testing.T) {
	// Rungs are named by letter; dead lists the ones whose conversation takes no message.
	tests := []struct {
		name   string
		ladder string
		dead   string
		step   int
		chain  bool
		parked bool
		want   bool
	}{
		{name: "a chain card climbs past a dead rung to a live one", ladder: "abc", dead: "a", step: 0, chain: true, want: true},
		{name: "a chain card skips several dead rungs", ladder: "abc", dead: "ab", step: 0, chain: true, want: true},
		{name: "a chain card at a dead top has nobody left", ladder: "abc", dead: "c", step: 2, chain: true, want: false},
		{name: "a chain card never goes back down", ladder: "abc", dead: "bc", step: 1, chain: true, want: false},
		{name: "a parked chain card at a dead top has nobody left", ladder: "ab", dead: "b", step: 1, chain: true, parked: true, want: false},
		{name: "a to-do card past a dead top goes back to its task's supervisor", ladder: "abc", dead: "c", step: 2, want: true},
		{name: "a to-do card whose task's supervisor is dead too goes to the owner", ladder: "abc", dead: "ac", step: 2, want: false},
		{name: "a to-do card at its dead task supervisor climbs to a live rung", ladder: "abc", dead: "a", step: 0, want: true},
		{name: "a parked to-do card at its dead task supervisor goes to the owner", ladder: "abc", dead: "a", step: 0, parked: true, want: false},
		{name: "a lone dead rung leaves nobody", ladder: "a", dead: "a", step: 0, chain: true, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dead := func(i int) bool { return strings.ContainsRune(tt.dead, rune(tt.ladder[i])) }
			if got := RungLeft(tt.step, len(tt.ladder), tt.chain, tt.parked, dead); got != tt.want {
				t.Fatalf("RungLeft() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWithOwnerReason(t *testing.T) {
	if got := WithOwnerReason(nil, "why"); got == nil || got.Reason != "why" || got.What != "" {
		t.Fatalf("WithOwnerReason(nil) = %+v, want only the reason", got)
	}
	d := &proto.Delegate{What: "a deploy", Reason: "old"}
	got := WithOwnerReason(d, "why")
	if got.What != "a deploy" || got.Reason != "why" || d.Reason != "old" {
		t.Fatalf("WithOwnerReason kept %+v and left the original %+v, want the context kept and the original unchanged", got, d)
	}
}
