package imessage

import (
	"context"
	"os/exec"
	"testing"
)

// TestPackagedReadScopeAndArchiveCursor runs the standalone node's dispatcher against the synthetic Messages DB.
// Owner chats/older pages may use an empty keep, while changes/search must be contact-scoped. Cursor 17 resumes at
// ROWID 22, and replaying the final position 22 is a valid empty terminal page.
func TestPackagedReadScopeAndArchiveCursor(t *testing.T) {
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 is required for the synthetic reader fixture")
	}
	ctx := context.Background()
	r := &Reader{Home: messagesHome, SQLite: sqlite}

	chats, err := ServePackaged(ctx, r, "connector.chats", []byte(`{"id":"imessage","limit":2}`))
	if err != nil {
		t.Fatalf("owner chats page without keep: %v", err)
	}
	firstChat := chats.(ChatsPage).Chats[0].ID
	if _, err := ServePackaged(ctx, r, "connector.older", []byte(`{"id":"imessage","chat":"`+firstChat+`","limit":3}`)); err != nil {
		t.Fatalf("owner older page without keep: %v", err)
	}
	for _, tc := range []struct{ method, params string }{
		{"connector.changes", `{"id":"imessage","cursor":"17","keep":""}`},
		{"connector.search", `{"id":"imessage","query":"周五","keep":"all"}`},
		{"connector.search", `{"id":"imessage","query":"周五","keep":""}`},
	} {
		_, err := ServePackaged(ctx, r, tc.method, []byte(tc.params))
		code, msg := extCodeMessage(t, err)
		if code != "permission_denied" || msg != "expected a contacts-only read" {
			t.Fatalf("%s %s: code=%q msg=%q", tc.method, tc.params, code, msg)
		}
	}
	_, err = ServePackaged(ctx, r, "connector.changes", []byte(`{"id":"imessage","cursor":"bad","keep":"contacts"}`))
	if err == nil || err.Error() != "bad cursor" {
		t.Fatalf("bad cursor error = %v, want bad cursor", err)
	}

	res, err := ServePackaged(ctx, r, "connector.changes", []byte(`{"id":"imessage","cursor":"17","days":4000,"limit":100,"keep":"contacts"}`))
	if err != nil {
		t.Fatalf("changes from 17: %v", err)
	}
	page := res.(ChangesPage)
	if page.Next != "22" || !Follows(page, "17") {
		t.Fatalf("cursor 17 page: next=%q more=%v batches=%d", page.Next, page.More, len(page.Batches))
	}
	if len(page.Batches) == 0 {
		t.Fatal("cursor 17 returned no contact-scoped messages")
	}

	res, err = ServePackaged(ctx, r, "connector.changes", []byte(`{"id":"imessage","cursor":"22","days":4000,"limit":100,"keep":"contacts"}`))
	if err != nil {
		t.Fatalf("terminal replay at 22: %v", err)
	}
	terminal := res.(ChangesPage)
	if terminal.Next != "22" || terminal.More || len(terminal.Batches) != 0 || !Follows(terminal, "22") {
		t.Fatalf("terminal replay: next=%q more=%v batches=%d", terminal.Next, terminal.More, len(terminal.Batches))
	}
}

func TestFollowsRejectsStalledAndRegressedCursors(t *testing.T) {
	cases := []struct {
		name string
		page ChangesPage
		from string
		want bool
	}{
		{"advanced", ChangesPage{Next: "22", More: true}, "17", true},
		{"terminal replay", ChangesPage{Next: "22", More: false}, "22", true},
		{"stalled with more", ChangesPage{Next: "17", More: true}, "17", false},
		{"regressed", ChangesPage{Next: "17", More: false}, "22", false},
		{"malformed next", ChangesPage{Next: "nope"}, "22", false},
		{"malformed previous", ChangesPage{Next: "22"}, "nope", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Follows(tc.page, tc.from); got != tc.want {
				t.Fatalf("Follows(%+v,%q)=%v, want %v", tc.page, tc.from, got, tc.want)
			}
		})
	}
}
