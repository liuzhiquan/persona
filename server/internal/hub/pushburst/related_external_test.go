package pushburst_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/hub/pushburst"
)

// The to-do a related key names, in every form a client follows: the legacy round, the reason, the bare to-do.
func TestRelatedTodoKeysStillNameTheirTodo(t *testing.T) {
	for _, key := range []string{"todo:todo_1", "todo:todo_1@2026-11-14T10:00:00Z", "todo:todo_1:needs_user", " todo:todo_1:decide "} {
		if got := pushburst.RelatedTodoID(key, false); got != "todo_1" {
			t.Errorf("pushburst.RelatedTodoID(%q) = %q", key, got)
		}
		if got := pushburst.RelatedDestination(key); got != "todo:todo_1" {
			t.Errorf("pushburst.RelatedDestination(%q) = %q", key, got)
		}
	}
	for _, key := range []string{"todo:", "todo::needs_user", "ask:todo_1", "reply:s1@1"} {
		if got := pushburst.RelatedTodoID(key, false); got != "" {
			t.Errorf("pushburst.RelatedTodoID(%q) = %q, want none", key, got)
		}
	}
}
