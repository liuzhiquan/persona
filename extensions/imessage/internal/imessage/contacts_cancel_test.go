package imessage

// Cancellation regressions for the address-book cache. A canceled address-book query must not be treated as an
// empty contact book: doing so cached an empty map and silently dropped contact-only conversations for five
// minutes, including an inbound message from a saved contact.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestSQLiteCancelHelper is the fake sqlite3 used by makeCancelSQLiteWrapper. It waits for the test to cancel the
// query before exiting, while forwarding every other invocation to the real sqlite3.
func TestSQLiteCancelHelper(t *testing.T) {
	realSQLite := os.Getenv("IMESSAGE_TEST_REAL_SQLITE")
	if realSQLite == "" {
		return
	}
	var args []string
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	match := os.Getenv("IMESSAGE_TEST_CANCEL_MATCH")
	cancelURL := os.Getenv("IMESSAGE_TEST_CANCEL_URL")
	if match != "" && cancelURL != "" && len(args) > 0 && strings.Contains(args[len(args)-1], match) {
		resp, err := http.Get(cancelURL)
		if err == nil {
			_ = resp.Body.Close()
		}
		os.Exit(1)
	}
	cmd := exec.Command(realSQLite, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func makeCancelSQLiteWrapper(t *testing.T, realSQLite, match string, onMatch func()) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell wrapper requires POSIX sh")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(onMatch)
		select {
		case <-r.Context().Done():
		case <-done:
		}
	}))
	t.Cleanup(srv.Close)

	wrapper := filepath.Join(t.TempDir(), "sqlite3-wrap")
	script := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in\n  *%s*) IMESSAGE_TEST_REAL_SQLITE=%q IMESSAGE_TEST_CANCEL_MATCH=%q IMESSAGE_TEST_CANCEL_URL=%q exec %q -test.run=^TestSQLiteCancelHelper$ -- \"$@\" ;;\n  *) exec %q \"$@\" ;;\nesac\n",
		match, realSQLite, match, srv.URL, self, realSQLite)
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return wrapper
}

func copyHomeWithInboundContact(t *testing.T, realSQLite string, withEmptyTopBook bool) string {
	t.Helper()
	home := t.TempDir()
	if err := os.CopyFS(home, os.DirFS(messagesHome)); err != nil {
		t.Fatal(err)
	}
	chatDB := filepath.Join(home, "Library", "Messages", "chat.db")
	if err := os.Chmod(chatDB, 0o600); err != nil {
		t.Fatal(err)
	}
	// Saved contact +15550101 (李四) writes to us in a one-to-one chat where we have never replied. Working
	// contacts retain it under KeepContacts; an empty fallback contact cache drops it.
	sql := `INSERT INTO chat (ROWID, guid, style, chat_identifier, service_name, display_name)
  VALUES (950, 'iMessage;-;+15550101', 45, '+15550101', 'iMessage', '');
INSERT INTO message (ROWID, guid, text, handle_id, service, date, is_from_me, is_read, item_type, associated_message_type)
  VALUES (950, 'msg-950', 'Inbound from saved contact', 4, 'iMessage', 800000000000000000, 0, 0, 0, 0);
INSERT INTO chat_handle_join (chat_id, handle_id) VALUES (950, 4);
INSERT INTO chat_message_join (chat_id, message_id, message_date) VALUES (950, 950, 800000000000000000);`
	if out, err := exec.CommandContext(t.Context(), realSQLite, chatDB, sql).CombinedOutput(); err != nil {
		t.Fatalf("insert inbound contact chat: %v: %s", err, out)
	}
	if withEmptyTopBook {
		schema, err := os.ReadFile(filepath.Join("testdata", "gen", "addressbook-schema.sql"))
		if err != nil {
			t.Fatal(err)
		}
		topBook := filepath.Join(home, "Library", "Application Support", "AddressBook", "AddressBook-v22.abcddb")
		cmd := exec.CommandContext(t.Context(), realSQLite, topBook)
		cmd.Stdin = strings.NewReader(string(schema))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("create top-level address book: %v: %s", err, out)
		}
	}
	return home
}

func TestContactsCancelDoesNotPoisonCache(t *testing.T) {
	realSQLite := sqlite3WithJSON(t)

	hasInboundContact := func(page ChangesPage) bool {
		for _, b := range page.Batches {
			if b.Chat.Name == "李四" {
				for _, m := range b.Messages {
					if m.ID == "950" {
						return true
					}
				}
			}
		}
		return false
	}

	t.Run("cold_cancel_does_not_cache_empty_contacts", func(t *testing.T) {
		home := copyHomeWithInboundContact(t, realSQLite, false)
		cctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := &Reader{
			Home:   home,
			SQLite: makeCancelSQLiteWrapper(t, realSQLite, "AddressBook-v22.abcddb", cancel),
			Via:    "ssh",
		}
		if _, err := r.Changes(cctx, "949", 50, time.Time{}, KeepContacts); !errors.Is(err, context.Canceled) {
			t.Errorf("canceled Changes = %v, want context.Canceled", err)
		}
		r.SQLite = realSQLite
		page, err := r.Changes(context.Background(), "949", 50, time.Time{}, KeepContacts)
		if err != nil {
			t.Fatalf("healthy Changes after cancel: %v", err)
		}
		if !hasInboundContact(page) {
			t.Fatalf("inbound saved-contact message was dropped after earlier cancel: %+v", page)
		}
	})

	t.Run("mid_multibook_cancel_does_not_return_partial_or_poison_cache", func(t *testing.T) {
		home := copyHomeWithInboundContact(t, realSQLite, true)
		cctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := &Reader{
			Home:   home,
			SQLite: makeCancelSQLiteWrapper(t, realSQLite, filepath.Join("Sources", "S1", "AddressBook-v22.abcddb"), cancel),
			Via:    "ssh",
		}
		if _, err := r.Changes(cctx, "949", 50, time.Time{}, KeepContacts); !errors.Is(err, context.Canceled) {
			t.Errorf("mid-multibook canceled Changes = %v, want context.Canceled", err)
		}
		r.SQLite = realSQLite
		page, err := r.Changes(context.Background(), "949", 50, time.Time{}, KeepContacts)
		if err != nil {
			t.Fatalf("healthy Changes after mid-multibook cancel: %v", err)
		}
		if !hasInboundContact(page) {
			t.Fatalf("inbound saved-contact message was dropped after mid-multibook cancel: %+v", page)
		}
	})

	t.Run("expired_cache_refresh_cancel_preserves_existing_contacts", func(t *testing.T) {
		home := copyHomeWithInboundContact(t, realSQLite, false)
		r := &Reader{Home: home, SQLite: realSQLite, Via: "ssh"}
		if _, err := r.Chats(context.Background(), 50, "", KeepContacts); err != nil {
			t.Fatalf("warm Chats: %v", err)
		}
		r.mu.Lock()
		r.loaded = time.Now().Add(-10 * time.Minute)
		r.mu.Unlock()

		cctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r.SQLite = makeCancelSQLiteWrapper(t, realSQLite, "AddressBook-v22.abcddb", cancel)
		if _, err := r.Chats(cctx, 50, "", KeepContacts); !errors.Is(err, context.Canceled) {
			t.Errorf("canceled refresh Chats = %v, want context.Canceled", err)
		}
		r.mu.Lock()
		cached := r.contacts
		r.mu.Unlock()
		if cached == nil || cached.name("+15550101") != "李四" {
			t.Fatalf("canceled refresh wiped cached contacts: %+v", cached)
		}
	})
}

func TestContactsAreaCodeAmbiguity(t *testing.T) {
	// A 10-digit stored contact must not match a 10+-digit handle from another area code; shared 10-digit numbers
	// across two contacts resolve to "" (ambiguous).
	c := &contacts{byNumber: map[string]string{}, bySeven: map[string]string{}, byEmail: map[string]string{}}
	c.addNumber("(415) 555-0100", "Example B")
	c.addNumber("555 0101", "Example Seven")
	if got := c.name("+12125550100"); got != "" {
		t.Fatalf("cross-area-code 10-digit handle matched %q, want empty", got)
	}
	if got := c.name("5550100"); got != "Example B" {
		t.Fatalf("7-digit handle = %q, want Example B", got)
	}
	if got := c.name("+12125550101"); got != "Example Seven" {
		t.Fatalf("area-code handle for 7-digit contact = %q, want Example Seven", got)
	}
}
