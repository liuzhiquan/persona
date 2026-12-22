package assistantwire

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"testing"
	"time"
)

func TestTaskPageConversationFilterAndCursorBinding(t *testing.T) {
	page, err := ReadTaskPage(url.Values{"related_conversation_id": {" conv_1 "}})
	if err != nil {
		t.Fatal(err)
	}
	if got := page.RelatedConversationID(); got != "conv_1" {
		t.Fatalf("related conversation = %q, want conv_1", got)
	}
	unfiltered, _ := ReadTaskPage(nil)
	if page.CacheKey() == unfiltered.CacheKey() {
		t.Fatal("conversation-scoped and unfiltered reads share a cache key")
	}

	key := taskPageKey{
		ID: "todo_1", Manager: "manager_1", UpdatedAt: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC),
		RelatedConversation: taskSearchKey("conv_1"),
	}
	raw, _ := json.Marshal(key)
	cursor := base64.RawURLEncoding.EncodeToString(raw)
	q := url.Values{"cursor": {cursor}, "related_conversation_id": {"conv_1"}}
	if _, err := ReadTaskPage(q); err != nil {
		t.Fatalf("cursor with the same conversation: %v", err)
	}
	q.Set("related_conversation_id", "conv_2")
	if _, err := ReadTaskPage(q); err == nil {
		t.Fatal("cursor mixed with another conversation was accepted")
	}
}
