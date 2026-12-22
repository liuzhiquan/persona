package hubconn

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/imessage/internal/imessagewire"
)

func TestArchiveRejectsBadCursorAndAllowsTerminalReplay(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		next string
		more bool
		from string
	}{
		{"regressed", "17", false, "22"},
		{"stalled with more", "22", true, "22"},
		{"malformed", "not-a-position", false, "22"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := &scriptedNode{answers: map[string]json.RawMessage{
				imessagewire.MethodChanges: json.RawMessage(`{"batches":[],"next":"` + tc.next + `","more":` + boolJSON(tc.more) + `}`),
			}}
			c := New(Config{Machine: testMacID, Name: testName(), Nodes: node.call})
			batches, next, more, err := c.ArchiveChanges(ctx, tc.from, 0)
			if err == nil || err.Error() != "bad cursor" {
				t.Fatalf("error = %v, want bad cursor", err)
			}
			if next != tc.from || more || len(batches) != 0 {
				t.Fatalf("result = batches %d next %q more %v; want unchanged cursor %q", len(batches), next, more, tc.from)
			}
		})
	}

	t.Run("empty terminal replay at 22", func(t *testing.T) {
		node := &scriptedNode{answers: map[string]json.RawMessage{
			imessagewire.MethodChanges: json.RawMessage(`{"batches":[],"next":"22"}`),
		}}
		c := New(Config{Machine: testMacID, Name: testName(), Nodes: node.call})
		batches, next, more, err := c.ArchiveChanges(ctx, "22", 0)
		if err != nil || next != "22" || more || len(batches) != 0 {
			t.Fatalf("terminal replay: batches=%d next=%q more=%v err=%v", len(batches), next, more, err)
		}
	})
}

func boolJSON(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func TestInboxEmptyContextDirectChatGetsActionFallback(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	last := now.Add(-time.Minute).Format(time.RFC3339Nano)
	node := &scriptedNode{answers: map[string]json.RawMessage{
		imessagewire.MethodChats: json.RawMessage(`{"chats":[{"id":"imessage-0123456789ab","name":"Example","last":"` + last + `","unread":1,"preview":"hello"}]}`),
		imessagewire.MethodOlder: json.RawMessage(`{"messages":[]}`),
	}}
	c := New(Config{
		Machine: testMacID,
		Name:    testName(),
		Nodes:   node.call,
		Now:     func() time.Time { return now },
		Zone:    time.UTC,
	})
	things, _, err := c.rows(context.Background())
	if err != nil {
		t.Fatalf("rows: %v", err)
	}
	if len(things) != 1 {
		t.Fatalf("rows returned %d things, want 1", len(things))
	}
	got := things[0]
	if got.Tier != "action" || got.Extra == nil || got.Extra.RuleTier != "action" {
		t.Fatalf("direct empty-context fallback = tier %q extra %+v, want top-level and rule action", got.Tier, got.Extra)
	}
}

func TestRevocationDuringRowsStopsBeforeHistoryCacheWrite(t *testing.T) {
	inbox := loadInboxGolden(t)
	node := &scriptedNode{answers: inbox.Answers}
	now := parseMetaNow(t, inbox.Now)
	var c *Conn
	var revoked atomic.Bool
	c = New(Config{
		Machine: testMacID,
		Name:    testName(),
		Nodes:   node.call,
		Now: func() time.Time {
			// Revoke after the chats read succeeded but before this conversation's history is read or cached.
			if revoked.CompareAndSwap(false, true) {
				c.setHandedOff()
			}
			return now
		},
		Zone: time.UTC,
	})
	things, newest, err := c.rows(context.Background())
	if !errors.Is(err, ErrNotHanded) {
		t.Fatalf("rows error = %v, want ErrNotHanded (things=%d newest=%s)", err, len(things), newest)
	}
	c.inboxMu.Lock()
	defer c.inboxMu.Unlock()
	if len(c.contexts) != 0 {
		t.Fatalf("context cache has %d entries after revocation, want empty", len(c.contexts))
	}
	if len(c.things) != 0 {
		t.Fatalf("things has %d entries after revocation, want empty", len(c.things))
	}
}
