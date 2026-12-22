package pushburst_test

import (
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/hub/pushburst"
	"github.com/nwverse/persona/server/internal/wireids"
)

const (
	levelActive        = "active"
	levelTimeSensitive = "time-sensitive"
)

func TestNotifyPayload(t *testing.T) {
	p := pushburst.NotifyPayload(extwire.NotifyRequest{Title: "卡住了", Body: "API 错误 30 分钟", MachineID: "m1", SessionID: "s1", Level: levelTimeSensitive}, "笔记本", "")
	aps := p["aps"].(map[string]any)
	if aps["interruption-level"] != levelTimeSensitive || aps["thread-id"] != "s1" || aps["sound"] != "default" {
		t.Fatalf("aps %v", aps)
	}
	alert := aps["alert"].(map[string]any)
	if alert["title"] != "卡住了" || alert["subtitle"] != "笔记本" || alert["body"] != "API 错误 30 分钟" {
		t.Fatalf("alert %v", alert)
	}
	if p["machine_id"] != "m1" || p["session_id"] != "s1" {
		t.Fatalf("ids %v", p)
	}
	if _, ok := p["extension_notification"]; ok {
		t.Fatalf("extension_notification for non-extension caller: %v", p)
	}
	// Without a session: no thread, no subtitle, nothing to open.
	p = pushburst.NotifyPayload(extwire.NotifyRequest{Title: "t", Level: levelActive}, "", "")
	aps = p["aps"].(map[string]any)
	if _, ok := aps["thread-id"]; ok {
		t.Fatalf("thread-id without a session: %v", aps)
	}
	if _, ok := aps["alert"].(map[string]any)["subtitle"]; ok {
		t.Fatalf("subtitle without a machine: %v", aps)
	}
	// The pair is still there, empty: Android decodes the WebSocket event's ids as non-null strings.
	if p["machine_id"] != "" || p["session_id"] != "" {
		t.Fatalf("ids without a session: %v", p)
	}

	// Extension caller with actions, ui, and state:
	actions := []wire.NotifyAction{
		{ID: "raise", Title: "预算加 ¥10"},
		{ID: "note", Title: "回复", Input: &wire.NotifyActionInput{Placeholder: "说点什么"}},
		{ID: "stop", Title: "停用这个 Key", Role: "destructive", Foreground: true},
	}
	req := extwire.NotifyRequest{
		Title:   "Example 网关面板",
		Body:    "今天的预算用了 90%",
		UI:      "usage",
		State:   "range=1d",
		Actions: actions,
		Level:   levelActive,
	}
	p = pushburst.NotifyPayload(req, "", "example-gateway")
	aps = p["aps"].(map[string]any)
	if aps["thread-id"] != "extension.example-gateway" {
		t.Fatalf("thread-id for extension: %v", aps["thread-id"])
	}
	expectedHash := pushburst.ActionIDsHash(actions)
	if len(expectedHash) != 8 {
		t.Fatalf("actionIDsHash length: %d, want 8", len(expectedHash))
	}
	if aps["category"] != "ext.example-gateway."+expectedHash {
		t.Fatalf("category: %v, want ext.example-gateway.%s", aps["category"], expectedHash)
	}
	en, ok := p["extension_notification"].(map[string]any)
	if !ok || en["extension"] != "example-gateway" || en["ui"] != "usage" || en["state"] != "range=1d" {
		t.Fatalf("extension_notification %v", p["extension_notification"])
	}
	enActions, ok := en["actions"].([]wire.NotifyAction)
	if !ok || len(enActions) != 3 || enActions[0].ID != "raise" {
		t.Fatalf("extension actions: %v", enActions)
	}

	// Extension caller with session_id: threads by session instead of extension.<id>.
	req.SessionID, req.MachineID = "sess-1", "m1"
	p = pushburst.NotifyPayload(req, "笔记本", "example-gateway")
	aps = p["aps"].(map[string]any)
	if aps["thread-id"] != "sess-1" {
		t.Fatalf("thread-id with session: %v", aps["thread-id"])
	}
}

func TestNotifyPayloadMutableContent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		extID   string
		actions []wire.NotifyAction
		silent  bool
		session wireids.SessionID
		mutable bool
	}{
		{name: "ordinary alert"},
		{name: "ordinary caller cannot set a dynamic category", actions: []wire.NotifyAction{{ID: "reply", Title: "Reply"}}},
		{name: "extension metadata only", extID: "example"},
		{name: "empty actions", extID: "example", actions: []wire.NotifyAction{}},
		{name: "extension buttons", extID: "example", actions: []wire.NotifyAction{{ID: "reply", Title: "Reply"}}, mutable: true},
		{name: "silent extension buttons", extID: "example", actions: []wire.NotifyAction{{ID: "reply", Title: "Reply"}}, silent: true, mutable: true},
		{name: "session extension buttons", extID: "example", actions: []wire.NotifyAction{{ID: "reply", Title: "Reply"}}, session: "session-1", mutable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := pushburst.NotifyPayload(extwire.NotifyRequest{Title: "Example alert", Level: levelTimeSensitive, UI: "details", State: "range=1d", Actions: tc.actions, Silent: tc.silent, SessionID: tc.session}, "", tc.extID)
			aps := payload["aps"].(map[string]any)
			if value, present := aps["mutable-content"]; tc.mutable {
				if !present || value != 1 {
					t.Fatalf("mutable-content = %v, want 1 for dynamic buttons", value)
				}
			} else if present {
				t.Fatalf("mutable-content = %v for notification without dynamic buttons", value)
			}
			if aps["interruption-level"] != levelTimeSensitive {
				t.Fatalf("interruption-level changed: %v", aps)
			}
			if _, present := aps["sound"]; present == tc.silent {
				t.Fatalf("silent behavior changed: %v", aps)
			}
		})
	}
}
