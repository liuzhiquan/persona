package inboxvisibility_test

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestInboxVisibilityMixedThreadAndAtMeVetoBeforeConnectorCall(t *testing.T) {
	cfg := &assistantwire.InboxVisibilityConfig{Sources: []string{"lark"}, Chats: []string{"synthetic-private"}}
	h, ext := inboxVisibilityResultHub(t, "lark_messages", "", cfg)
	h.host.Preflight()["lark_messages"] = false
	h.host.Preflight()["lark_chats"] = false
	for _, call := range [][2]string{
		{"lark_messages", `{"chat_id":"synthetic-allowed-group","thread":"synthetic-private-thread"}`},
		{"lark_chats", `{"filter":"at_me"}`}, {"lark_chats", `{"filter":"recent"}`},
	} {
		if res := h.call(call[0], json.RawMessage(call[1])); !res.IsError {
			t.Errorf("visibility allowed %s %s: %+v", call[0], call[1], res)
		}
	}
	if len(ext.calls) != 0 {
		t.Fatalf("mixed-thread or at_me veto reached connector: %v", ext.calls)
	}
	if res := h.call("lark_messages", json.RawMessage(`{"chat_id":"synthetic-allowed-group"}`)); res.IsError || len(ext.calls) != 1 {
		t.Fatalf("ordinary metadata read lark_messages: %+v calls=%v", res, ext.calls)
	}
}

func TestInboxVisibilityDirectToolsRequireProviderPreflight(t *testing.T) {
	for _, capable := range []bool{false, true} {
		t.Run(map[bool]string{false: "older provider fails closed", true: "declared preflight allows provider check"}[capable], func(t *testing.T) {
			h, ext := inboxVisibilityResultHub(t, "lark_messages", "",
				&assistantwire.InboxVisibilityConfig{Sources: []string{"lark"}, DirectChats: true})
			h.host.Preflight()["lark_messages"] = capable
			h.host.Preflight()["lark_chats"] = capable
			ext.results["lark_chats"] = proto.TextResult(`{"chats":[],"total":0}`, false)
			for _, call := range [][2]string{{"lark_messages", `{"chat_id":"synthetic-unlisted-chat"}`}, {"lark_chats", `{"filter":"recent"}`}} {
				if res := h.call(call[0], json.RawMessage(call[1])); res.IsError == capable {
					t.Errorf("capable=%v: %s returned %+v", capable, call[0], res)
				}
			}
			wantCalls := map[bool]int{false: 0, true: 2}[capable]
			if len(ext.calls) != wantCalls {
				t.Fatalf("capable=%v: connector calls = %v, want %d", capable, ext.calls, wantCalls)
			}
			res := h.call("lark_chats", json.RawMessage(`{"filter":"at_me"}`))
			if capable {
				wantCalls++
			}
			if res.IsError == capable || len(ext.calls) != wantCalls {
				t.Fatalf("capable=%v at_me: res=%+v calls=%v want=%d", capable, res, ext.calls, wantCalls)
			}
			h.setConfig(func(c *assistantwire.InboxConfig) { c.Visibility = nil })
			if res := h.call("lark_chats", json.RawMessage(`{"filter":"at_me"}`)); res.IsError || len(ext.calls) != wantCalls+1 {
				t.Fatalf("capable=%v empty visibility at_me: %+v calls=%v", capable, res, ext.calls)
			}
		})
	}
}
