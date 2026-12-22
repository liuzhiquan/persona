package feed

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

// countingCards counts history reads without changing the records it answers. A new Component and a new Host over
// the same store model a restart: the component holds no read cursor, cache or write-back of its own.
type countingCards struct {
	cardStore
	reads int
}

func (st *countingCards) Interactions(ctx context.Context, machine, session string, limit int) ([]db.InteractionRecord, error) {
	st.reads++
	return st.cardStore.Interactions(ctx, machine, session, limit)
}

// Closed and archived spaces keep their existing cards. With the same space visibility before and after a restart,
// the same full reader and the same extension token receive the same history; hiding the space still fails closed.
func TestClosedSpaceReadsAfterRestartKeepEqualAccess(t *testing.T) {
	ctx := t.Context()
	rows := []proto.Session{
		{MachineID: "mac", SessionID: "space-chat", Space: "closed-space", Archived: true},
		{MachineID: "mac", SessionID: "active-chat", Space: "closed-space"},
	}
	list := func() []proto.Session {
		h := memoryHost(t)
		return New(h).ExtensionViewConversations(ctx, append([]proto.Session(nil), rows...))
	}
	if got := list(); len(got) != 2 || got[0].SessionID != "space-chat" || !got[0].Archived {
		t.Fatalf("archived and active conversations under the same grant = %+v, want both in order", got)
	}
	if got := list(); len(got) != 2 {
		t.Fatalf("list after a stateless restart = %+v, want both rows", got)
	}

	records := []db.InteractionRecord{
		{Interaction: asked("old-card", "mac", "space-chat", "tracks/closed", 1)},
	}
	store := &countingCards{cardStore: cardStore{recs: records}}
	open := func() *Component {
		h := memoryHost(t)
		h.interactions = store
		h.spaces = map[string]string{"space-chat": "closed-space"}
		return New(h)
	}
	query := url.Values{"machine_id": {"mac"}, "session_id": {"space-chat"}}

	beforeCode, beforeBody := history(t, open(), query, nil)
	afterCode, afterBody := history(t, open(), query, nil)
	if beforeCode != http.StatusOK || afterCode != http.StatusOK || beforeBody != afterBody {
		t.Fatalf("full history changed across restart: %d %q vs %d %q", beforeCode, beforeBody, afterCode, afterBody)
	}
	if store.reads != 2 {
		t.Fatalf("store reads = %d, want one for each stateless component", store.reads)
	}

	extHeaders := map[string]string{assistantwire.RoleHeader: roleExtension}
	extBeforeCode, extBeforeBody := history(t, open(), query, extHeaders)
	extAfterCode, extAfterBody := history(t, open(), query, extHeaders)
	if extBeforeCode != http.StatusOK || extAfterCode != http.StatusOK || extBeforeBody != extAfterBody {
		t.Fatalf("extension history changed across restart: %d %q vs %d %q",
			extBeforeCode, extBeforeBody, extAfterCode, extAfterBody)
	}

	hidden := memoryHost(t)
	hidden.interactions = &cardStore{recs: records}
	hidden.SetSessions("mac", proto.Session{MachineID: "mac", SessionID: "space-chat", Space: "closed-space"})
	hidden.hiddenSpaces = map[string]bool{"closed-space": true}
	if code, body := history(t, New(hidden), query, extHeaders); code != http.StatusOK || body != "{\"interactions\":[]}\n" {
		t.Fatalf("hidden closed-space history: %d %q; want an empty list", code, body)
	}
}
