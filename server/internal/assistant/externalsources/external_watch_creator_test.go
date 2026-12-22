package externalsources

import (
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/requestrole"
	w "github.com/nwverse/persona/server/internal/assistantwire"
)

// Creating a watch records the caller's #34993 visitor mark from the dispatch context on the rule, server-derived and
// never from the client arguments. The stored input is what the store persists and the wake replays, and the mark fields
// stay out of the JSON returned to the model.
func TestWatchSourceCreateRecordsCreatorRole(t *testing.T) {
	args := []byte(`{"action":"create","external_ref":{"provider":"lark","container":{"kind":"chat","id":"oc_group"}},"on_match":"wake","new_conversation":true,"user_requested":true}`)

	t.Run("visitor tree", func(t *testing.T) {
		store := newWatchFakeStore()
		h := newWatchHost(t, store)
		h.fleetOK = true
		ctx := requestrole.WithVisitor(requestrole.WithNotOwner(t.Context(), true), "visitor-full-session")
		call := w.ToolCall{Name: WatchTool, MachineID: "server", SessionID: "main"}

		res := New(h).RunWatchTool(ctx, call, args)
		if res.IsError {
			t.Fatalf("create failed: %+v", res)
		}
		if len(store.created) != 1 {
			t.Fatalf("created %d rules, want 1", len(store.created))
		}
		got := store.created[0]
		if !got.CreatorVisitor || got.CreatorDMVisitor != "visitor-full-session" {
			t.Fatalf("stored creator mark = (%v, %q), want (true, visitor-full-session)", got.CreatorVisitor, got.CreatorDMVisitor)
		}
		for _, block := range res.Content {
			for _, forbidden := range []string{"creator_visitor", "creator_dm_visitor", "visitor-full-session"} {
				if strings.Contains(block.Text, forbidden) {
					t.Fatalf("tool JSON leaked %q: %s", forbidden, block.Text)
				}
			}
		}
	})

	t.Run("not-owner without a DM root (Lark /agent / extension)", func(t *testing.T) {
		store := newWatchFakeStore()
		h := newWatchHost(t, store)
		h.fleetOK = true
		// The tool dispatch marks NotOwner for an outward conversation but no private-DM visitor root.
		ctx := requestrole.WithNotOwner(t.Context(), true)
		call := w.ToolCall{Name: WatchTool, MachineID: "server", SessionID: "outward"}

		res := New(h).RunWatchTool(ctx, call, args)
		if res.IsError {
			t.Fatalf("create failed: %+v", res)
		}
		if len(store.created) != 1 {
			t.Fatalf("created %d rules, want 1", len(store.created))
		}
		got := store.created[0]
		if !got.CreatorVisitor || got.CreatorDMVisitor != "" {
			t.Fatalf("not-owner mark = (%v, %q), want (true, \"\")", got.CreatorVisitor, got.CreatorDMVisitor)
		}
	})

	t.Run("owner", func(t *testing.T) {
		store := newWatchFakeStore()
		h := newWatchHost(t, store)
		h.fleetOK = true

		res := runWatchTool(t, h, string(args))
		if res.IsError {
			t.Fatalf("create failed: %+v", res)
		}
		if len(store.created) != 1 {
			t.Fatalf("created %d rules, want 1", len(store.created))
		}
		got := store.created[0]
		if got.CreatorVisitor || got.CreatorDMVisitor != "" {
			t.Fatalf("owner stored creator mark = (%v, %q), want zero", got.CreatorVisitor, got.CreatorDMVisitor)
		}
	})
}
