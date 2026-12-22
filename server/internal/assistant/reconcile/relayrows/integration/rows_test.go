package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/repositorystore"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
	"github.com/nwverse/persona/server/internal/modapi"
)

const (
	relayKey  = "assistant.relay"
	rowPrefix = "assistant.relay.conv:"
	cutover   = "PERSONA_RELAY_ROW_WRITES"
)

// hub answers the few calls an owner message and a queued send make; no conversation is listed, so nothing drains.
type hub struct{ assistant.Hub }

func (hub) Hello(context.Context) (assistant.Hello, error) {
	return assistant.Hello{Locale: "en", Assistant: assistantwire.Placement{MachineID: "server", Launcher: "claude"}}, nil
}
func (hub) CredentialRevoked(context.Context, string) (bool, error)  { return false, nil }
func (hub) Broadcast(context.Context, assistant.Broadcast)           {}
func (hub) Tell(string, any) error                                   { return nil }
func (hub) InboxChanged(context.Context, assistantwire.InboxChanged) {}
func (hub) Snapshot(context.Context, assistant.Snapshot) (assistant.SnapshotResult, error) {
	return assistant.SnapshotResult{}, nil
}
func (hub) NotifyRequest(context.Context, assistant.NotifyRequest) (assistant.NotifyResult, error) {
	return assistant.NotifyResult{OK: true}, nil
}
func (hub) AppCall(context.Context, assistant.AppCall) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (hub) DeviceCall(context.Context, assistant.DeviceCall) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

type message struct {
	OnceID string `json:"once_id"`
	Text   string `json:"text"`
}

type document struct {
	Queue               map[string][]message `json:"queue"`
	Spoke               map[string]time.Time `json:"spoke"`
	ConsumedConclusions map[string]time.Time `json:"consumed_conclusions"`
}

type row struct {
	Queue []message `json:"queue"`
	Spoke time.Time `json:"spoke"`
}

func open(t *testing.T) *db.DB {
	t.Helper()
	if os.Getenv(dbtest.Env) == "" {
		t.Skip(dbtest.Env + " not set")
	}
	database, err := db.Open(context.Background(), os.Getenv(dbtest.Env), db.AllSets)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	if err := database.TruncateForTest(context.Background()); err != nil {
		t.Fatal(err)
	}
	return database
}

// start is a manager process over database.
func start(t *testing.T, database *db.DB) *assistant.Service {
	t.Helper()
	store := repositorystore.New(database)
	s := assistant.New(assistant.Options{Hub: hub{}, Store: func() assistant.Store { return store }, Modules: []modapi.Module{}})
	t.Cleanup(s.Close)
	return s
}

func spoke(s *assistant.Service, conv string) {
	s.UserSpoke(context.Background(), assistant.SessionRef{MachineID: "server", SessionID: conv})
}

func send(t *testing.T, s *assistant.Service, to, text string) {
	t.Helper()
	if _, err := s.QueueWake(context.Background(), to, "from-"+to, "Sender", "conversation_send", "", text, time.Now()); err != nil {
		t.Errorf("send to %s: %v", to, err)
	}
}

func head(t *testing.T, database *db.DB) document {
	t.Helper()
	var doc document
	if _, err := database.Setting(context.Background(), relayKey, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func rows(t *testing.T, database *db.DB) map[string]row {
	t.Helper()
	stored, err := database.SettingsPrefix(context.Background(), rowPrefix)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]row{}
	for key, raw := range stored {
		var r row
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatal(err)
		}
		out[strings.TrimPrefix(key, rowPrefix)] = r
	}
	return out
}

func texts(q []message) string {
	var out []string
	for _, m := range q {
		out = append(out, m.Text)
	}
	return strings.Join(out, ",")
}

func seed(t *testing.T, database *db.DB, queue map[string]string) {
	t.Helper()
	now := time.Now().UTC()
	q := map[string]any{}
	for conv, text := range queue {
		q[conv] = []any{map[string]any{"once_id": text, "from": "peer", "tool": "conversation_send", "text": text, "at": now, "queued_at": now}}
	}
	doc := map[string]any{"queue": q, "spoke": map[string]any{"conv-b": now}, "consumed_conclusions": map[string]any{"done-1": now}}
	if err := database.PutSetting(context.Background(), relayKey, doc); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyDocumentMigratesFoldsBackAndTakesAnOlderWrite(t *testing.T) {
	database := open(t)
	seed(t, database, map[string]string{"conv-a": "kept-a", "conv-b": "kept-b"})

	t.Setenv(cutover, "1")
	for range 2 { // the second process finds nothing left to move
		s := start(t, database)
		spoke(s, "conv-a")
		s.Close()
		doc, stored := head(t, database), rows(t, database)
		if len(doc.Queue) != 0 || len(doc.Spoke) != 0 || len(doc.ConsumedConclusions) != 1 {
			t.Fatalf("head after migration: %+v", doc)
		}
		if texts(stored["conv-a"].Queue) != "kept-a" || texts(stored["conv-b"].Queue) != "kept-b" {
			t.Fatalf("rows lost or repeated: %+v", stored)
		}
		if stored["conv-a"].Spoke.IsZero() || stored["conv-b"].Spoke.IsZero() {
			t.Fatalf("owner times lost: %+v", stored)
		}
	}

	t.Setenv(cutover, "")
	s := start(t, database)
	spoke(s, "conv-a")
	s.Close()
	doc := head(t, database)
	if texts(doc.Queue["conv-a"]) != "kept-a" || texts(doc.Queue["conv-b"]) != "kept-b" || len(doc.Spoke) != 2 {
		t.Fatalf("an older manager cannot read the folded document: %+v", doc)
	}
	for conv, r := range rows(t, database) {
		if len(r.Queue) != 0 || !r.Spoke.IsZero() {
			t.Fatalf("row %s still holds state: %+v", conv, r)
		}
	}

	// Rows left by a crash, then an older manager that only knows the document.
	t.Setenv(cutover, "1")
	s = start(t, database)
	spoke(s, "conv-a")
	s.Close()
	seed(t, database, map[string]string{"conv-b": "older-write"})
	s = start(t, database)
	spoke(s, "conv-a")
	s.Close()
	if got := texts(rows(t, database)["conv-b"].Queue); got != "kept-b,older-write" {
		t.Fatalf("union of rows and the older write: %q", got)
	}
}

func TestConversationsWrittenConcurrentlySurviveARestart(t *testing.T) {
	database := open(t)
	t.Setenv(cutover, "1")
	s := start(t, database)
	spoke(s, "warm")
	var wg sync.WaitGroup
	const n = 16
	for i := range n {
		conv := fmt.Sprintf("conv-%02d", i)
		wg.Add(2)
		go func() { defer wg.Done(); send(t, s, conv, "hello "+conv) }()
		go func() { defer wg.Done(); spoke(s, conv) }()
	}
	wg.Wait()
	s.Close()
	check := func() {
		t.Helper()
		stored := rows(t, database)
		for i := range n {
			conv := fmt.Sprintf("conv-%02d", i)
			if texts(stored[conv].Queue) != "hello "+conv || stored[conv].Spoke.IsZero() {
				t.Fatalf("%s: %+v", conv, stored[conv])
			}
		}
	}
	check()
	s = start(t, database)
	spoke(s, "warm")
	s.Close()
	check()
}

func TestAStalledConversationRowDoesNotHoldUpOthers(t *testing.T) {
	database := open(t)
	t.Setenv(cutover, "1")
	s := start(t, database)
	spoke(s, "warm")
	send(t, s, "conv-a", "first")
	send(t, s, "conv-b", "first")

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, os.Getenv(dbtest.Env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	if _, err := tx.Exec(ctx, `SELECT 1 FROM settings WHERE key=$1 FOR UPDATE`, rowPrefix+"conv-a"); err != nil {
		t.Fatal(err)
	}

	watch, err := pgx.Connect(ctx, os.Getenv(dbtest.Env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = watch.Close(ctx) })

	stalled := make(chan struct{})
	go func() { defer close(stalled); send(t, s, "conv-a", "second") }()
	for deadline := time.After(3 * time.Second); ; {
		var waiting int
		if err := watch.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the send to conv-a never reached its row lock")
		case <-time.After(10 * time.Millisecond):
		}
	}

	others := make(chan struct{})
	go func() {
		defer close(others)
		spoke(s, "conv-b")
		send(t, s, "conv-b", "second")
	}()
	select {
	case <-others:
	case <-time.After(3 * time.Second): // under the 5s write timeout that would release a global lock
		t.Fatal("another conversation waited for conv-a's row")
	}
	select {
	case <-stalled:
		t.Fatal("conv-a's send returned before its row was written")
	default:
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	<-stalled
	s.Close()
	if got := texts(rows(t, database)["conv-a"].Queue); got != "first,second" {
		t.Fatalf("conv-a: %q", got)
	}
}
