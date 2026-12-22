package inboxcontext_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/inboxcontext"
	"github.com/nwverse/persona/server/internal/prompts"
)

// A note for an item without a title still reads as the inbox's notice: the item's id stands in.
func TestInboxHandoffNoteWithoutATitle(t *testing.T) {
	note := inboxcontext.RenderHandoffNote(prompts.NoteRejected, "示例用户", "lark:f1:100", "", "", "好的", "", "", "", false, false)
	if in := prompts.ParseInjected(note); in == nil || in.State != "inbox" || in.Title != "lark:f1:100" {
		t.Fatalf("ParseInjected = %+v\n%s", in, note)
	}
}
