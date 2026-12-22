package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/keptwatch"
	"github.com/nwverse/persona/server/internal/assistant/reconcile/relayrows"
	"github.com/nwverse/persona/server/internal/assistant/repositorystore"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/proto"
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

// gate holds back the single-row write of one conversation once armed.
type gate struct {
	*repositorystore.Store
	armed            atomic.Bool
	entered, release chan struct{}
}

func newGate(database *db.DB) *gate {
	return &gate{Store: repositorystore.New(database), entered: make(chan struct{}), release: make(chan struct{})}
}

func (g *gate) CompareSettingRevision(ctx context.Context, key string, rev int64, value any) (int64, bool, error) {
	if key == rowPrefix+"conv-a" && g.armed.CompareAndSwap(true, false) {
		close(g.entered)
		<-g.release
	}
	return g.Store.CompareSettingRevision(ctx, key, rev, value)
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

func TestAConflictingWholeSaveKeepsAMessageStillBeingWritten(t *testing.T) {
	ctx := context.Background()
	database := open(t)
	t.Setenv(cutover, "1")
	store := newGate(database)
	s := assistant.New(assistant.Options{Hub: hub{}, Store: func() assistant.Store { return store }, Modules: []modapi.Module{}})
	t.Cleanup(s.Close)
	spoke(s, "warm")
	send(t, s, "conv-a", "first")
	send(t, s, "conv-b", "first")

	store.armed.Store(true)
	written := make(chan struct{})
	go func() { defer close(written); send(t, s, "conv-a", "second") }()
	<-store.entered
	// Another row moved on, so the whole-state save below conflicts and rereads while conv-a's row is still old.
	var other json.RawMessage
	if _, err := database.Setting(ctx, rowPrefix+"conv-b", &other); err != nil {
		t.Fatal(err)
	}
	if err := database.PutSetting(ctx, rowPrefix+"conv-b", other); err != nil {
		t.Fatal(err)
	}
	if _, err := s.QueueWake(ctx, "conv-b", "compact_audit", "Persona", "compact_audit", "", "audit", time.Now()); err != nil {
		t.Fatal(err)
	}
	close(store.release)
	<-written
	s.Close()
	if got := texts(rows(t, database)["conv-a"].Queue); got != "first,second" {
		t.Fatalf("conv-a: %q", got)
	}
}

type state struct {
	Queue map[string][]message `json:"queue,omitempty"`
}

func TestRowsWrittenAroundTheBookAreNotTakenForUnchanged(t *testing.T) {
	ctx := context.Background()
	database := open(t)
	t.Setenv(cutover, "1")
	var book relayrows.Book
	var doc state
	rev, _, err := book.Open(ctx, repositorystore.New(database), relayKey, &doc)
	if err != nil {
		t.Fatal(err)
	}
	doc.Queue = map[string][]message{"conv-a": {{Text: "kept"}}}
	rev, saved, err := book.CompareSettingRevision(ctx, relayKey, rev, doc)
	if err != nil || !saved {
		t.Fatalf("saved=%v err=%v", saved, err)
	}
	// An answer commit writes an existing row and a new one in its own transaction.
	answered := state{Queue: map[string][]message{"conv-a": {{Text: "kept"}, {Text: "answer"}}, "conv-new": {{Text: "answer"}}}}
	values, err := book.Values(relayKey, answered)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.PutSettings(ctx, values); err != nil {
		t.Fatal(err)
	}
	book.Invalidate()
	// Both answers are delivered, so the state is what the Book last wrote.
	if _, saved, err := book.CompareSettingRevision(ctx, relayKey, rev+1, doc); err != nil || saved {
		t.Fatalf("a stale save went through: saved=%v err=%v", saved, err)
	}
	var fresh state
	next, _, err := book.SettingWithRevision(ctx, relayKey, &fresh)
	if err != nil {
		t.Fatal(err)
	}
	if _, saved, err := book.CompareSettingRevision(ctx, relayKey, next, doc); err != nil || !saved {
		t.Fatalf("saved=%v err=%v", saved, err)
	}
	stored := rows(t, database)
	if texts(stored["conv-a"].Queue) != "kept" || len(stored["conv-new"].Queue) != 0 {
		t.Fatalf("delivered answers stayed stored: %+v", stored)
	}
}

func TestAReloadDuringAWriteIsReported(t *testing.T) {
	ctx := context.Background()
	database := open(t)
	t.Setenv(cutover, "1")
	store := newGate(database)
	var book relayrows.Book
	var live, persisted state
	rev, _, err := book.Open(ctx, store, relayKey, &live)
	if err != nil {
		t.Fatal(err)
	}
	if _, saved, err := book.CompareSettingRevision(ctx, relayKey, rev, live); err != nil || !saved {
		t.Fatalf("saved=%v err=%v", saved, err)
	}
	var mu sync.Mutex
	loaded := true
	live.Queue = map[string][]message{"conv-a": {{Text: "new"}}}
	store.armed.Store(true)
	result := make(chan error)
	go func() {
		mu.Lock()
		defer mu.Unlock()
		result <- book.Unlocked(ctx, &mu, &live, &persisted, &loaded, "conv-a")
	}()
	<-store.entered
	mu.Lock()
	var fresh state
	fresh = relayrows.KeepInFlight(&book, fresh, live, func(_, target, cur state) state {
		cur.Queue = target.Queue
		return cur
	})
	if texts(fresh.Queue["conv-a"]) != "new" {
		t.Errorf("the row being written is not kept: %+v", fresh)
	}
	live = state{}
	if _, _, err := book.Open(ctx, store, relayKey, &live); err != nil {
		t.Error(err)
	}
	mu.Unlock()
	close(store.release)
	if err := <-result; !errors.Is(err, relayrows.ErrReloaded) {
		t.Fatalf("err = %v", err)
	}
}

// hookHub captures node assistant.send calls and can pause one to keep b.draining[conv] true.
type hookHub struct {
	hub
	mu          sync.Mutex
	sends       []string
	pauseFirst  bool
	sendEntered chan struct{}
	sendRelease chan struct{}
}

func (h *hookHub) DeviceCall(_ context.Context, p assistant.DeviceCall) (json.RawMessage, error) {
	if p.Method == assistantwire.DeviceAssistantSend {
		h.mu.Lock()
		raw, _ := json.Marshal(p.Params)
		h.sends = append(h.sends, string(raw))
		pause := h.pauseFirst
		h.pauseFirst = false
		entered, release := h.sendEntered, h.sendRelease
		h.mu.Unlock()
		if pause {
			close(entered)
			<-release
		}
	}
	return json.RawMessage(`{}`), nil
}

func (h *hookHub) sendCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.sends)
}

type hookStore struct {
	*repositorystore.Store
	mu        sync.Mutex
	onCompare func(ctx context.Context, key string, rev int64, value any) (handled bool, next int64, saved bool, err error)
}

func (h *hookStore) CompareSettingRevision(ctx context.Context, key string, rev int64, value any) (int64, bool, error) {
	h.mu.Lock()
	fn := h.onCompare
	h.mu.Unlock()
	if fn != nil {
		if handled, next, saved, err := fn(ctx, key, rev, value); handled {
			return next, saved, err
		}
	}
	return h.Store.CompareSettingRevision(ctx, key, rev, value)
}

func TestDurableSendNeverSwallowsErrorsWhileDrainingOrFenced(t *testing.T) {
	ctx := context.Background()
	database := open(t)
	t.Setenv(cutover, "1")

	hh := &hookHub{sendEntered: make(chan struct{}), sendRelease: make(chan struct{})}
	hs := &hookStore{Store: repositorystore.New(database)}
	s := assistant.New(assistant.Options{Hub: hh, Store: func() assistant.Store { return hs }, Modules: []modapi.Module{}})
	t.Cleanup(s.Close)

	// Warm migration and seed an initial message on conv-a.
	spoke(s, "warm")

	// 1. Hold conv-a's DB write before commit and trigger SessionsChanged (drainRelays):
	// the uncommitted message must NEVER be delivered to the node before DB + lease confirmation.
	entered := make(chan struct{})
	release := make(chan struct{})
	hs.mu.Lock()
	hs.onCompare = func(_ context.Context, key string, _ int64, _ any) (bool, int64, bool, error) {
		if key == rowPrefix+"conv-a" {
			close(entered)
			<-release
			return true, 0, false, db.ErrWriterLeaseLost
		}
		return false, 0, false, nil
	}
	hs.mu.Unlock()

	fencedErr := make(chan error, 1)
	go func() {
		_, err := s.QueueWake(ctx, "conv-a", "peer", "Sender", "conversation_send", "", "must-not-deliver-before-commit", time.Now())
		fencedErr <- err
	}()
	<-entered
	idleList := assistant.DeviceSessions{
		MachineID: "server",
		Sessions:  []proto.Session{{SessionID: "conv-a", MachineID: "server", Assistant: true, Status: proto.StatusIdle}},
	}
	s.SessionsChanged(ctx, idleList)
	if hh.sendCount() != 0 {
		t.Fatalf("drainRelays delivered an uncommitted message before writer lease check: sends=%d", hh.sendCount())
	}
	close(release)
	if err := <-fencedErr; !errors.Is(err, db.ErrWriterLeaseLost) {
		t.Fatalf("fenced send err = %v, want ErrWriterLeaseLost", err)
	}

	// 2. Queue a real first message and pause its drain in hub.DeviceCall so b.draining["conv-a"] == true.
	hs.mu.Lock()
	hs.onCompare = nil
	hs.mu.Unlock()
	send(t, s, "conv-a", "draining-head")

	hh.mu.Lock()
	hh.pauseFirst = true
	hh.mu.Unlock()
	s.SessionsChanged(ctx, idleList)
	<-hh.sendEntered

	// While b.draining["conv-a"] == true:
	// (a) ErrWriterLeaseLost must NOT be swallowed.
	hs.mu.Lock()
	hs.onCompare = func(_ context.Context, key string, _ int64, _ any) (bool, int64, bool, error) {
		if key == rowPrefix+"conv-a" {
			return true, 0, false, db.ErrWriterLeaseLost
		}
		return false, 0, false, nil
	}
	hs.mu.Unlock()
	if _, err := s.QueueWake(ctx, "conv-a", "peer", "Sender", "conversation_send", "", "lease-fail-while-draining", time.Now()); !errors.Is(err, db.ErrWriterLeaseLost) {
		t.Fatalf("while draining, ErrWriterLeaseLost was swallowed or altered: %v", err)
	}

	// (b) Exhausted CAS conflicts must return ErrConflict, NOT nil.
	hs.mu.Lock()
	hs.onCompare = func(_ context.Context, key string, _ int64, _ any) (bool, int64, bool, error) {
		if key == rowPrefix+"conv-a" {
			return true, 0, false, nil
		}
		return false, 0, false, nil
	}
	hs.mu.Unlock()
	if _, err := s.QueueWake(ctx, "conv-a", "peer", "Sender", "conversation_send", "", "conflict-while-draining", time.Now()); !errors.Is(err, relayrows.ErrConflict) {
		t.Fatalf("while draining, ErrConflict was swallowed or altered: %v", err)
	}

	// (c) Uncertain commit (DB committed, client got timeout) must return the error and force reload,
	// without rolling back the committed row in DB.
	hs.mu.Lock()
	hs.onCompare = func(callCtx context.Context, key string, rev int64, value any) (bool, int64, bool, error) {
		if key == rowPrefix+"conv-a" {
			_, _, _ = hs.Store.CompareSettingRevision(callCtx, key, rev, value)
			return true, 0, false, context.DeadlineExceeded
		}
		return false, 0, false, nil
	}
	hs.mu.Unlock()
	if _, err := s.QueueWake(ctx, "conv-a", "peer", "Sender", "conversation_send", "", "uncertain-commit", time.Now()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("while draining, uncertain timeout err = %v, want DeadlineExceeded", err)
	}

	hs.mu.Lock()
	hs.onCompare = nil
	hs.mu.Unlock()
	close(hh.sendRelease)

	// Wait for the follow-up send (which reloads from DB because loaded=false) and verify uncertain-commit survived.
	send(t, s, "conv-a", "after-reload")
	s.Close()
	got := texts(rows(t, database)["conv-a"].Queue)
	if !strings.Contains(got, "uncertain-commit") || !strings.Contains(got, "after-reload") {
		t.Fatalf("conv-a queue after uncertain commit and reload: %q", got)
	}
	if strings.Contains(got, "lease-fail-while-draining") || strings.Contains(got, "conflict-while-draining") || strings.Contains(got, "must-not-deliver-before-commit") {
		t.Fatalf("rejected messages leaked into DB: %q", got)
	}
}

func TestConflictingWholeSavePreservesDBQueueAdditionsDuringInFlightUserSpoke(t *testing.T) {
	ctx := context.Background()
	database := open(t)
	t.Setenv(cutover, "1")
	store := newGate(database)
	s := assistant.New(assistant.Options{Hub: hub{}, Store: func() assistant.Store { return store }, Modules: []modapi.Module{}})
	t.Cleanup(s.Close)
	spoke(s, "warm")
	send(t, s, "conv-a", "first")
	send(t, s, "conv-b", "first")

	// Hold userSpoke("conv-a") in flight inside CompareSettingRevision.
	store.armed.Store(true)
	spokeDone := make(chan struct{})
	go func() { defer close(spokeDone); spoke(s, "conv-a") }()
	<-store.entered

	// Externally append a new message directly to conv-a's DB row AND bump conv-b to force a whole-state CAS reread.
	var convARaw map[string]any
	if _, err := database.Setting(ctx, rowPrefix+"conv-a", &convARaw); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	existingQ, _ := convARaw["queue"].([]any)
	convARaw["queue"] = append(existingQ, map[string]any{
		"once_id": "from-db", "from": "peer", "tool": "conversation_send", "text": "from-db", "at": now, "queued_at": now,
	})
	if err := database.PutSetting(ctx, rowPrefix+"conv-a", convARaw); err != nil {
		t.Fatal(err)
	}
	var other json.RawMessage
	if _, err := database.Setting(ctx, rowPrefix+"conv-b", &other); err != nil {
		t.Fatal(err)
	}
	if err := database.PutSetting(ctx, rowPrefix+"conv-b", other); err != nil {
		t.Fatal(err)
	}

	// Trigger a conflicting whole-state save on conv-b while userSpoke("conv-a") is still in flight.
	if _, err := s.QueueWake(ctx, "conv-b", "compact_audit", "Persona", "compact_audit", "", "audit", time.Now()); err != nil {
		t.Fatal(err)
	}
	close(store.release)
	<-spokeDone
	s.Close()

	stored := rows(t, database)["conv-a"]
	if got := texts(stored.Queue); got != "first,from-db" {
		t.Fatalf("KeepInFlight clobbered DB queue addition during userSpoke: got %q, want %q", got, "first,from-db")
	}
	if stored.Spoke.IsZero() {
		t.Fatal("in-flight userSpoke timestamp was lost")
	}
}

func TestPromoteRelayLaterMultiRowAtomicAndConflictRollback(t *testing.T) {
	ctx := context.Background()
	database := open(t)
	t.Setenv(cutover, "1")
	store := repositorystore.New(database)

	if err := database.PutSetting(ctx, "assistant.delayed_waits", json.RawMessage(`{"revision":1,"waits":[{"id":"target-wait","kind":"conversation_fanout_wake","fanout":{"target":"conv-a"}},{"id":"other-wait","kind":"conversation_fanout_wake","fanout":{"target":"conv-b"}}]}`)); err != nil {
		t.Fatal(err)
	}
	laterID, err := database.AppendRelayLater(ctx, db.RelayLaterRow{
		ConversationID: "conv-a", Tool: "conversation_send", QueuedAt: time.Now().UTC(),
		Payload: json.RawMessage(`{"once_id":"kept-1","text":"kept note"}`),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	var book relayrows.Book
	var doc state
	rev, engaged, err := book.Open(ctx, store, relayKey, &doc)
	if err != nil || !engaged {
		t.Fatalf("Open: engaged=%v err=%v", engaged, err)
	}
	doc = state{Queue: map[string][]message{
		"conv-a": {{OnceID: "a1", Text: "existing-a"}},
		"conv-b": {{OnceID: "b1", Text: "existing-b"}},
	}}
	rev, saved, err := book.CompareSettingRevision(ctx, relayKey, rev, doc)
	if err != nil || !saved {
		t.Fatalf("seed rows: saved=%v err=%v", saved, err)
	}

	// Bump conv-a directly in DB so conv-a's revision is stale while head's revision still matches.
	var convARaw json.RawMessage
	if _, err := database.Setting(ctx, rowPrefix+"conv-a", &convARaw); err != nil {
		t.Fatal(err)
	}
	if err := database.PutSetting(ctx, rowPrefix+"conv-a", convARaw); err != nil {
		t.Fatal(err)
	}

	promoted := state{Queue: map[string][]message{
		"conv-a": {{OnceID: "a1", Text: "existing-a"}, {OnceID: "kept-1", Text: "kept note"}},
		"conv-b": {{OnceID: "b1", Text: "existing-b"}},
	}}
	if _, err := keptwatch.PromoteRelayLater(ctx, store, &book, relayKey, "conv-a", []int64{laterID}, rev, promoted); err == nil {
		t.Fatal("expected conflict error when conv-a row revision was stale")
	}
	// Verify full rollback: later row, delayed_waits, and conv-a row are all untouched.
	laterRows, _, err := database.LoadRelayLater(ctx)
	if err != nil || len(laterRows) != 1 {
		t.Fatalf("conflict rollback lost relay_later row: len=%d err=%v", len(laterRows), err)
	}
	var waitsRaw json.RawMessage
	if _, err := database.Setting(ctx, "assistant.delayed_waits", &waitsRaw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(waitsRaw), "target-wait") {
		t.Fatalf("conflict rollback cancelled target-wait: %s", waitsRaw)
	}
	if got := texts(rows(t, database)["conv-a"].Queue); got != "existing-a" {
		t.Fatalf("conflict rollback modified conv-a: %q", got)
	}

	// Refresh Book and retry: multi-key atomic commit succeeds.
	var fresh state
	rev, _, err = book.SettingWithRevision(ctx, relayKey, &fresh)
	if err != nil {
		t.Fatal(err)
	}
	nextRev, err := keptwatch.PromoteRelayLater(ctx, store, &book, relayKey, "conv-a", []int64{laterID}, rev, promoted)
	if err != nil || nextRev <= rev {
		t.Fatalf("PromoteRelayLater: rev=%d next=%d err=%v", rev, nextRev, err)
	}
	laterRows, _, err = database.LoadRelayLater(ctx)
	if err != nil || len(laterRows) != 0 {
		t.Fatalf("promoted relay_later row still present: len=%d err=%v", len(laterRows), err)
	}
	if _, err := database.Setting(ctx, "assistant.delayed_waits", &waitsRaw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(waitsRaw), "target-wait") || !strings.Contains(string(waitsRaw), "other-wait") {
		t.Fatalf("delayed_waits after promotion: %s", waitsRaw)
	}
	stored := rows(t, database)
	if got := texts(stored["conv-a"].Queue); got != "existing-a,kept note" {
		t.Fatalf("conv-a after promotion: %q", got)
	}
	if got := texts(stored["conv-b"].Queue); got != "existing-b" {
		t.Fatalf("conv-b unexpectedly changed: %q", got)
	}
}
