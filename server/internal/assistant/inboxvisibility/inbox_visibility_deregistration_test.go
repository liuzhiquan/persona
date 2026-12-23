package inboxvisibility_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func TestInboxVisibilityResultFailsClosedWhenProviderDisappears(t *testing.T) {
	raw := `{"messages":[{"message_id":"om_excluded","chat_id":"oc_excluded","chat_type":"group","content":{"text":"DEREGISTERED-SECRET"}}],"total":1}`
	h, ext := inboxVisibilityResultHub(t, "acme_search", raw,
		&assistantwire.InboxVisibilityConfig{Sources: []string{"acme"}, Chats: []string{"oc_excluded"}})
	ext.sources["acme_search"] = "acme"
	ext.afterCall = func() { delete(ext.sources, "acme_search") }
	res := h.call("acme_search", json.RawMessage(`{"query":"synthetic"}`))
	if !res.IsError || visibilityToolText(res) != "The chat visibility boundary could not verify this tool result." || strings.Contains(visibilityToolText(res), "DEREGISTERED-SECRET") {
		t.Fatalf("provider deregistration bypassed result filtering: %+v", res)
	}
	if len(ext.calls) != 1 {
		t.Fatalf("provider calls = %v, want one", ext.calls)
	}
}
