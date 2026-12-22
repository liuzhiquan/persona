package integration_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/repositorystore"
	"github.com/nwverse/persona/server/internal/assistant/schedule"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/bus"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
	"github.com/nwverse/persona/server/internal/hub"
	"github.com/nwverse/persona/server/internal/update"
)

const (
	realManagerToken   = "jb_real_ledger_manager_token_0001"
	realManagerBToken  = "jb_real_ledger_manager_b_token_0001"
	realOwnerToken     = "owner-test-token"
	realManagerID      = assistantwire.AssistantID
	realOtherManagerID = "manager-b"
)

func hashRealToken(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ownRealDatabase creates a disposable isolated database for one real integration fixture; the shared test
// database is refused so schema changes and failures in one test never touch another.
func ownRealDatabase(t *testing.T, baseDSN string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dsn, drop, err := dbtest.Own(ctx, baseDSN)
	if err != nil {
		t.Fatalf("create isolated database: %v", err)
	}
	t.Cleanup(drop)
	if dsn == baseDSN {
		t.Skipf("isolated PostgreSQL database requires CREATEDB on the %s role; dbtest.Own fell back to the shared database", dbtest.Env)
	}
	return dsn
}

func requireRealPostgres(t *testing.T) string {
	t.Helper()
	base := os.Getenv(dbtest.Env)
	if base == "" {
		t.Skip(dbtest.Env + " not set")
	}
	return base
}

func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

func realManagerSettings(t *testing.T, d *db.DB) {
	t.Helper()
	ctx := context.Background()
	if err := d.PutSetting(ctx, "assistant", map[string]any{"machine_id": "m1", "main": "conv-main", "timezone": "UTC"}); err != nil {
		t.Fatal(err)
	}
	if err := d.PutSetting(ctx, "assistant.tasks", []schedule.Task{{
		ID: "rt_sub", Title: "Build watch", Prompt: "Watch the build", Repeat: schedule.RepeatInterval, EveryMinutes: 15,
		Enabled: true, Push: assistantwire.PushAsked, RunMachineID: "m1", RunSessionID: "sub-conv",
	}}); err != nil {
		t.Fatal(err)
	}
}

// realHubProc runs the production Hub process in-process against an isolated Hub database.
type realHubProc struct {
	t       *testing.T
	addr    string
	url     string
	dsn     string
	home    string
	mu      sync.Mutex
	stopFn  func()
	ownerTo string
}

func newRealHubProc(t *testing.T, baseDSN string, machines []map[string]any, seed func(context.Context, *db.DB)) *realHubProc {
	t.Helper()
	dsn := ownRealDatabase(t, baseDSN)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	store, err := db.Open(ctx, dsn, db.HubSet)
	if err != nil {
		t.Fatal(err)
	}
	if seed != nil {
		seed(ctx, store)
	}
	store.Close()
	addr := freeLoopbackAddr(t)
	home := t.TempDir()
	cfg := map[string]any{
		"listen": addr, "database_url": dsn, "token": realOwnerToken,
		"assistant": map[string]any{"external": true},
	}
	if len(machines) > 0 {
		cfg["machines"] = machines
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "hub.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PERSONA_HOME", home)
	t.Setenv("PERSONA_DATABASE_URL", "")
	t.Setenv("PERSONA_LISTEN", "")
	p := &realHubProc{t: t, addr: addr, url: "http://" + addr, dsn: dsn, home: home, ownerTo: realOwnerToken}
	t.Cleanup(p.stop)
	return p
}

func (p *realHubProc) start() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopFn != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- hub.Run(ctx, update.Build{Version: "v0.0.0-test"}) }()
	deadline := time.After(20 * time.Second)
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		resp, err := http.Get(p.url + "/api/v1/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		select {
		case err := <-done:
			cancel()
			p.t.Fatalf("hub.Run exited before health became ready: %v", err)
		case <-deadline:
			cancel()
			<-done
			p.t.Fatal("hub health did not become ready in time")
		case <-tick.C:
		}
	}
	stopped := false
	p.stopFn = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			p.t.Error("hub.Run did not stop in time")
		}
	}
}

func (p *realHubProc) stop() {
	p.mu.Lock()
	fn := p.stopFn
	p.stopFn = nil
	p.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func seedRealBusIdentity(ctx context.Context, d *db.DB, id, token string) {
	if err := d.SaveBusIdentity(ctx, db.BusIdentity{ID: id, Role: bus.RoleManager, Name: id}, hashRealToken(token)); err != nil {
		panic(err)
	}
}

func seedRealGradingAllowsP1(ctx context.Context, d *db.DB) {
	if err := d.PutSetting(ctx, "hub.push_grading", map[string]any{
		"version": 1, "enabled": true,
		"actions": map[string]any{"P0": "push", "P1": "push", "P2": "silence"},
	}); err != nil {
		panic(err)
	}
}

// realApp is a device WebSocket connected to the production Hub that records notify frames.
type realApp struct {
	conn   *websocket.Conn
	mu     sync.Mutex
	notify map[string]int
	cancel context.CancelFunc
}

func dialRealApp(t *testing.T, baseURL, token string) *realApp {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	wsURL := "ws" + strings.TrimPrefix(baseURL, "http") + "/api/v1/ws?token=" + token
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{
		"X-Persona-Client-Protocol": {"2"}, "X-Persona-Min-Hub-Protocol": {"1"},
	}})
	if err != nil {
		cancel()
		t.Fatalf("dial hub websocket: %v", err)
	}
	conn.SetReadLimit(64 << 20)
	app := &realApp{conn: conn, notify: map[string]int{}, cancel: cancel}
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"client_hello","features":["ws_notify"]}`)); err != nil {
		cancel()
		t.Fatalf("client_hello: %v", err)
	}
	ack := make(chan struct{})
	go func() {
		var once sync.Once
		for {
			_, b, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var m map[string]any
			if json.Unmarshal(b, &m) != nil {
				continue
			}
			if m["type"] == "client_hello_ack" {
				once.Do(func() { close(ack) })
				continue
			}
			if m["type"] == "notify" {
				title, _ := m["title"].(string)
				app.mu.Lock()
				app.notify[title]++
				app.mu.Unlock()
			}
		}
	}()
	select {
	case <-ack:
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("the app did not receive client_hello_ack")
	}
	t.Cleanup(func() {
		cancel()
		_ = conn.CloseNow()
	})
	return app
}

func (a *realApp) count(title string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.notify[title]
}

// capturedLog collects manager logs so the test can wait on an exact failure that crossed the real RPC path.
type capturedLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *capturedLog) Logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	l.mu.Lock()
	l.lines = append(l.lines, line)
	l.mu.Unlock()
}

func (l *capturedLog) contains(substr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		if strings.Contains(line, substr) {
			return true
		}
	}
	return false
}

func (l *capturedLog) joined() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

// ledgerFaultStore is the real repository store with an injected atomic card-ledger write failure.
type ledgerFaultStore struct {
	*repositorystore.Store
	failCard atomic.Bool
	attempt  chan struct{}
	once     sync.Once
}

func (s *ledgerFaultStore) PutSettings(ctx context.Context, values map[string]any) error {
	if _, ok := values["assistant.card_ledger"]; ok && s.failCard.Load() {
		s.once.Do(func() { close(s.attempt) })
		return errors.New("injected card ledger settlement write failure")
	}
	return s.Store.PutSettings(ctx, values)
}

// storeWithoutResultSave hides the durable result saver from the manager, modelling a store that cannot persist
// terminal receipts yet so the hub's receipt read path decides the replay outcome.
type storeWithoutResultSave struct {
	assistant.Store
	assistant.OutboxStore
	batch interface {
		PutSettings(ctx context.Context, values map[string]any) error
	}
}

func (s *storeWithoutResultSave) PutSettings(ctx context.Context, values map[string]any) error {
	return s.batch.PutSettings(ctx, values)
}

type runningRealManager struct {
	bh     *assistant.BusHub
	svc    *assistant.Service
	stopFn func()
}

func (m *runningRealManager) stop() {
	if m.stopFn != nil {
		m.stopFn()
		m.stopFn = nil
	}
}

func startRealManager(t *testing.T, hubURL, token, id string, store assistant.Store, outbox assistant.OutboxStore, logf func(string, ...any)) *runningRealManager {
	t.Helper()
	bh := assistant.NewBusHub(assistant.BusOptions{
		ID: id, Hub: hubURL, Token: token, Logf: logf, Backoff: 20 * time.Millisecond, Outbox: outbox,
	})
	svc := assistant.New(assistant.Options{ID: id, Hub: bh, Store: func() assistant.Store { return store }, Logf: logf})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = bh.Serve(ctx, svc)
	}()
	var once sync.Once
	m := &runningRealManager{bh: bh, svc: svc, stopFn: func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}}
	t.Cleanup(m.stop)
	return m
}

func realLedgerRows(t *testing.T, st assistant.Store) map[string]assistantwire.CardLedgerCount {
	t.Helper()
	var ledger map[string][]assistantwire.CardLedgerCount
	found, err := st.Setting(context.Background(), "assistant.card_ledger", &ledger)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]assistantwire.CardLedgerCount{}
	if !found {
		return out
	}
	for _, rows := range ledger {
		for _, r := range rows {
			cur := out[r.Source]
			cur.Source, cur.Category = r.Source, r.Category
			cur.N += r.N
			cur.Held += r.Held
			out[r.Source] = cur
		}
	}
	return out
}

func outboxRows(t *testing.T, d *db.DB) []db.OutboxItem {
	t.Helper()
	items, err := d.OutboxItems(context.Background(), 2000)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func outboxPushRows(t *testing.T, d *db.DB) []db.OutboxItem {
	t.Helper()
	var out []db.OutboxItem
	for _, it := range outboxRows(t, d) {
		if it.Kind == "push" {
			out = append(out, it)
		}
	}
	return out
}

func queueNotifyWhileHubAway(t *testing.T, d *db.DB, id, token, session, title string, extra map[string]any) string {
	t.Helper()
	ctx := context.Background()
	realManagerSettings(t, d)
	store := repositorystore.New(d)
	addr := freeLoopbackAddr(t)
	m := startRealManager(t, "http://"+addr, token, id, store, store, func(string, ...any) {})
	args := map[string]any{"title": title, "body": "details for " + title}
	for k, v := range extra {
		args[k] = v
	}
	raw, _ := json.Marshal(args)
	res := m.svc.Tool(ctx, assistant.ToolCall{Name: "notify_user", Arguments: raw, MachineID: "m1", SessionID: session})
	if res.IsError {
		t.Fatalf("queued notify_user failed: %+v", res)
	}
	m.stop()
	rows := outboxPushRows(t, d)
	if len(rows) != 1 || rows[0].ID == "" {
		t.Fatalf("queued manager_outbox pushes = %+v, want one push", rows)
	}
	return rows[0].ID
}

// Real production Hub + real Manager + isolated PostgreSQL: the Hub dispatches the queued push once, the manager
// persists the terminal receipt before its card-ledger write fails, then the Hub restarts without any handover
// receipt and the manager settles locally without querying the Hub again.
func TestRealHubManagerPostgresLedgerFailureThenHubRestartSettlesLocallyOnce(t *testing.T) {
	baseDSN := requireRealPostgres(t)
	hubProc := newRealHubProc(t, baseDSN, nil, func(ctx context.Context, d *db.DB) {
		seedRealBusIdentity(ctx, d, realManagerID, realManagerToken)
		seedRealGradingAllowsP1(ctx, d)
	})
	managerDSN := ownRealDatabase(t, baseDSN)
	managerDB, err := db.Open(context.Background(), managerDSN, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(managerDB.Close)
	mgrStore := &ledgerFaultStore{Store: repositorystore.New(managerDB), attempt: make(chan struct{})}
	mgrStore.failCard.Store(true)

	const title = "Queued settlement"
	noticeID := queueNotifyWhileHubAway(t, managerDB, realManagerID, realManagerToken, "sub-conv", title, nil)

	hubProc.start()
	firstApp := dialRealApp(t, hubProc.url, realOwnerToken)
	logs := &capturedLog{}
	mgr := startRealManager(t, hubProc.url, realManagerToken, realManagerID, mgrStore, mgrStore, logs.Logf)

	select {
	case <-mgrStore.attempt:
	case <-time.After(20 * time.Second):
		t.Fatalf("card-ledger settlement write failure was never reached; logs:\n%s", logs.joined())
	}
	waitForCondition(t, "first hub dispatch reached the app", func() bool { return firstApp.count(title) == 1 })
	rows := outboxPushRows(t, managerDB)
	if len(rows) != 1 || rows[0].ID != noticeID || rows[0].Result == "" || !strings.Contains(rows[0].Result, `"ok":true`) {
		t.Fatalf("persisted outbox rows = %+v, want one row with a terminal receipt", rows)
	}
	if got := realLedgerRows(t, mgrStore)["notify_scheduled"]; got.N != 0 {
		t.Fatalf("ledger counted a push while settlement was failing: %+v", got)
	}

	// The Hub restarts and its durable handover receipt is gone: the manager must settle from its persisted
	// receipt without sending the notification to the Hub again.
	mgr.stop()
	hubProc.stop()
	if err := hubExec(t, hubProc.dsn, `DELETE FROM handed_over`); err != nil {
		t.Fatal(err)
	}
	mgrStore.failCard.Store(false)
	hubProc.start()
	secondApp := dialRealApp(t, hubProc.url, realOwnerToken)
	mgr2 := startRealManager(t, hubProc.url, realManagerToken, realManagerID, mgrStore, mgrStore, (&capturedLog{}).Logf)
	waitForCondition(t, "outbox settles from the persisted local receipt", func() bool {
		return len(outboxRows(t, managerDB)) == 0 && realLedgerRows(t, mgrStore)["notify_scheduled"].N == 1
	})
	if got := hubScalarInt(t, hubProc.dsn, `SELECT count(*) FROM handed_over WHERE id = $1`, noticeID); got != 0 {
		t.Fatalf("local settlement contacted the Hub again for %s: handed_over rows = %d", noticeID, got)
	}
	assertRealAppNotificationStays(t, "second app stays quiet after local settlement", secondApp, title, 0, 250*time.Millisecond)
	if got := secondApp.count(title); got != 0 || firstApp.count(title) != 1 {
		t.Fatalf("app notifications: first=%d second=%d, want first=1 second=0 (single dispatch)", firstApp.count(title), got)
	}
	if got := realLedgerRows(t, mgrStore)["notify_scheduled"]; got.N != 1 || got.Held != 0 || got.Category != 7 {
		t.Fatalf("notify_scheduled ledger = %+v, want category 7 N=1", got)
	}
	_ = mgr2
}

// Real production Hub + real Manager + isolated PostgreSQL: the Hub already has a durable terminal receipt, but a
// transient database read failure while recalling it must return a retryable error rather than Unknown+Done. The
// manager keeps the queued item, and once the receipt column is readable again it settles exactly once.
func TestRealHubTransientReceiptReadFailureKeepsQueuedNotification(t *testing.T) {
	baseDSN := requireRealPostgres(t)
	hubProc := newRealHubProc(t, baseDSN, nil, func(ctx context.Context, d *db.DB) {
		seedRealBusIdentity(ctx, d, realManagerID, realManagerToken)
		seedRealGradingAllowsP1(ctx, d)
	})
	managerDSN := ownRealDatabase(t, baseDSN)
	managerDB, err := db.Open(context.Background(), managerDSN, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(managerDB.Close)
	const title = "Receipt read failure"
	noticeID := queueNotifyWhileHubAway(t, managerDB, realManagerID, realManagerToken, "sub-conv", title, nil)
	if err := hubExec(t, hubProc.dsn, `INSERT INTO handed_over (manager, id, result) VALUES ($1, $2, $3)`,
		realManagerID, noticeID, `{"ok":true,"devices":1}`); err != nil {
		t.Fatal(err)
	}
	if err := hubExec(t, hubProc.dsn, `ALTER TABLE handed_over RENAME COLUMN result TO result_broken`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = hubExec(t, hubProc.dsn, `ALTER TABLE handed_over RENAME COLUMN result_broken TO result IF EXISTS`)
	})

	hubProc.start()
	app := dialRealApp(t, hubProc.url, realOwnerToken)
	baseStore := repositorystore.New(managerDB)
	limited := &storeWithoutResultSave{Store: baseStore, OutboxStore: managerDB, batch: baseStore}
	logs := &capturedLog{}
	mgr := startRealManager(t, hubProc.url, realManagerToken, realManagerID, limited, limited, logs.Logf)
	waitForCondition(t, "Hub receipt read failure reached the manager", func() bool {
		return logs.contains("handover result read failed")
	})
	rows := outboxPushRows(t, managerDB)
	if len(rows) != 1 || rows[0].ID != noticeID || rows[0].Result != "" {
		t.Fatalf("outbox after transient read failure = %+v, want the queued item retained with no receipt", rows)
	}
	if got := realLedgerRows(t, baseStore)["notify_scheduled"]; got.N != 0 {
		t.Fatalf("ledger settled before the receipt could be read: %+v", got)
	}
	if got := app.count(title); got != 0 {
		t.Fatalf("app received %d notifications for a duplicate item, want 0", got)
	}
	var retry assistantwire.Notification
	if err := json.Unmarshal(rows[0].Body, &retry); err != nil {
		t.Fatal(err)
	}
	mgr.stop()
	directDSN := ownRealDatabase(t, baseDSN)
	directDB, err := db.Open(context.Background(), directDSN, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(directDB.Close)
	realManagerSettings(t, directDB)
	directStore := repositorystore.New(directDB)
	direct := startRealManager(t, hubProc.url, realManagerToken, realManagerID, directStore, directStore, (&capturedLog{}).Logf)
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer waitCancel()
	if err := direct.bh.WaitConnected(waitCtx); err != nil {
		t.Fatalf("direct manager did not connect: %v", err)
	}
	if res, err := direct.bh.NotifyRequest(context.Background(), assistant.NotifyRequest{Notification: retry}); err != nil || !res.Queued {
		t.Fatalf("direct retry under transient receipt read failure = (%+v, %v), want Queued without losing the item", res, err)
	}
	if got := outboxPushRows(t, directDB); len(got) != 1 || got[0].Result != "" {
		t.Fatalf("direct manager outbox after retryable Hub error = %+v, want one retained push", got)
	}
	direct.stop()
	if err := hubExec(t, hubProc.dsn, `ALTER TABLE handed_over RENAME COLUMN result_broken TO result`); err != nil {
		t.Fatal(err)
	}
	logs2 := &capturedLog{}
	mgr2 := startRealManager(t, hubProc.url, realManagerToken, realManagerID, limited, limited, logs2.Logf)
	defer func() {
		if t.Failed() {
			t.Logf("second manager logs:\n%s", logs2.joined())
			t.Logf("outbox rows: %+v", outboxRows(t, managerDB))
		}
	}()
	waitForConditionTimeout(t, "retry settles from the restored durable receipt", 15*time.Second, func() bool {
		return len(outboxRows(t, managerDB)) == 0 && realLedgerRows(t, limited)["notify_scheduled"].N == 1
	})
	if got := realLedgerRows(t, limited)["notify_scheduled"]; got.N != 1 || got.Held != 0 || got.Category != 7 {
		t.Fatalf("notify_scheduled ledger = %+v, want category 7 N=1", got)
	}
	if got := app.count(title); got != 0 {
		t.Fatalf("app received %d notifications, want 0 (duplicate receipt must not redeliver)", got)
	}
	if got := hubScalarInt(t, hubProc.dsn, `SELECT count(*) FROM handed_over WHERE id = $1`, noticeID); got != 1 {
		t.Fatalf("handed_over rows for %s = %d, want the original durable receipt kept", noticeID, got)
	}
	_ = mgr2
}

// Real production Hub + real Manager + isolated PostgreSQL: a corrupt handed_over.result row is treated as a missing
// receipt (Unknown), logged, and must not block the rest of the outbox batch from replaying and settling.
func TestRealHubCorruptReceiptDoesNotBlockOutboxBatchReplay(t *testing.T) {
	baseDSN := requireRealPostgres(t)
	hubProc := newRealHubProc(t, baseDSN, nil, func(ctx context.Context, d *db.DB) {
		seedRealBusIdentity(ctx, d, realManagerID, realManagerToken)
		seedRealGradingAllowsP1(ctx, d)
	})
	managerDSN := ownRealDatabase(t, baseDSN)
	managerDB, err := db.Open(context.Background(), managerDSN, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(managerDB.Close)
	const badTitle, goodTitle = "Corrupt receipt", "Following good receipt"
	badID := queueNotifyWhileHubAway(t, managerDB, realManagerID, realManagerToken, "sub-conv", badTitle, nil)
	store := repositorystore.New(managerDB)
	addr := freeLoopbackAddr(t)
	m := startRealManager(t, "http://"+addr, realManagerToken, realManagerID, store, store, func(string, ...any) {})
	raw, _ := json.Marshal(map[string]any{"title": goodTitle, "body": "details for " + goodTitle})
	if res := m.svc.Tool(context.Background(), assistant.ToolCall{Name: "notify_user", Arguments: raw, MachineID: "m1", SessionID: "sub-conv"}); res.IsError {
		t.Fatalf("second queued notify_user failed: %+v", res)
	}
	m.stop()
	rows := outboxPushRows(t, managerDB)
	if len(rows) != 2 {
		t.Fatalf("queued manager_outbox pushes = %+v, want 2", rows)
	}
	goodID := ""
	for _, it := range rows {
		if it.ID != badID {
			goodID = it.ID
		}
	}
	if goodID == "" {
		t.Fatalf("second queued push missing from %+v", rows)
	}
	if err := hubExec(t, hubProc.dsn, `INSERT INTO handed_over (manager, id, result) VALUES ($1, $2, $3)`,
		realManagerID, badID, `{broken`); err != nil {
		t.Fatal(err)
	}

	hubProc.start()
	app := dialRealApp(t, hubProc.url, realOwnerToken)
	mgr := startRealManager(t, hubProc.url, realManagerToken, realManagerID, store, store, (&capturedLog{}).Logf)
	waitForConditionTimeout(t, "corrupt receipt does not block batch replay", 15*time.Second, func() bool {
		return len(outboxRows(t, managerDB)) == 0 && realLedgerRows(t, store)["notify_scheduled"].N == 1
	})
	if got := realLedgerRows(t, store)["notify_scheduled"]; got.N != 1 || got.Held != 0 || got.Category != 7 {
		t.Fatalf("notify_scheduled ledger = %+v, want category 7 N=1 (corrupt receipt uncounted)", got)
	}
	if got := app.count(goodTitle); got != 1 {
		t.Fatalf("second notification deliveries = %d, want 1", got)
	}
	if got := app.count(badTitle); got != 0 {
		t.Fatalf("corrupt-receipt notification deliveries = %d, want 0", got)
	}
	if got := hubScalarInt(t, hubProc.dsn, `SELECT count(*) FROM handed_over WHERE id = $1`, goodID); got != 1 {
		t.Fatalf("good handed_over rows for %s = %d, want 1", goodID, got)
	}
	_ = mgr
}

// Real production Hub + real non-default Manager + isolated PostgreSQL with actions.P1=push: the Hub advertises
// UnverifiedP0Held to every manager and consumes the marker for every manager, so an unverified P0 does not ring
// and is counted only as Held in category 0.
func TestRealHubNonDefaultManagerUnverifiedP0Held(t *testing.T) {
	baseDSN := requireRealPostgres(t)
	machines := []map[string]any{{"id": "m1", "name": "m1", "kind": "link"}}
	hubProc := newRealHubProc(t, baseDSN, machines, func(ctx context.Context, d *db.DB) {
		seedRealBusIdentity(ctx, d, realOtherManagerID, realManagerBToken)
		seedRealGradingAllowsP1(ctx, d)
		if err := d.PutSetting(ctx, "managers.machines", map[string]string{"m1": realOtherManagerID}); err != nil {
			panic(err)
		}
	})
	managerDSN := ownRealDatabase(t, baseDSN)
	managerDB, err := db.Open(context.Background(), managerDSN, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(managerDB.Close)
	realManagerSettings(t, managerDB)
	store := repositorystore.New(managerDB)
	hubProc.start()
	app := dialRealApp(t, hubProc.url, realOwnerToken)
	mgr := startRealManager(t, hubProc.url, realManagerBToken, realOtherManagerID, store, store, (&capturedLog{}).Logf)
	waitCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := mgr.bh.WaitConnected(waitCtx); err != nil {
		t.Fatalf("manager-b did not connect: %v", err)
	}
	const title = "Unverified P0"
	raw, _ := json.Marshal(map[string]any{"title": title, "body": "Model claims urgency", "push_level": "P0"})
	res := mgr.svc.Tool(context.Background(), assistant.ToolCall{Name: "notify_user", Arguments: raw, MachineID: "m1", SessionID: "conv-main"})
	if res.IsError {
		t.Fatalf("notify_user on non-default manager failed: %+v", res)
	}
	got := realLedgerRows(t, store)["notify_user"]
	if got.N != 0 || got.Held != 1 || got.Category != 0 {
		t.Fatalf("notify_user ledger = %+v, want category 0 N=0 Held=1", got)
	}
	if rows := hubScalarInt(t, hubProc.dsn, `SELECT count(*) FROM handed_over`); rows != 1 {
		t.Fatalf("handed_over rows = %d, want 1 (manager sent the marked push to the Hub which held it)", rows)
	}
	result := hubScalarText(t, hubProc.dsn, `SELECT result FROM handed_over LIMIT 1`)
	if !strings.Contains(result, `"held":true`) || !strings.Contains(result, assistantwire.PushHeldDecisionGate) {
		t.Fatalf("hub held receipt = %s, want held decision-gate receipt", result)
	}
	assertRealAppNotificationStays(t, "unverified P0 held notification", app, title, 0, 400*time.Millisecond)
	if got := app.count(title); got != 0 {
		t.Fatalf("non-default manager unverified P0 rang %d devices", got)
	}
}

func hubExec(t *testing.T, dsn, sql string, args ...any) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	_, err = conn.Exec(ctx, sql, args...)
	return err
}

func hubScalarInt(t *testing.T, dsn, sql string, args ...any) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	var out int
	if err := conn.QueryRow(ctx, sql, args...).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// assertRealAppNotificationStays observes the app through a bounded ticker window and fails as soon as the
// notification count leaves want, so a negative assertion catches an unexpected late dispatch without a fixed sleep.
func assertRealAppNotificationStays(t *testing.T, desc string, app *realApp, title string, want int, window time.Duration) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(window)
	defer deadline.Stop()
	for {
		if got := app.count(title); got != want {
			t.Fatalf("%s: %q notification count = %d, want %d", desc, title, got, want)
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			if got := app.count(title); got != want {
				t.Fatalf("%s: %q notification count = %d, want %d", desc, title, got, want)
			}
			return
		}
	}
}

func waitForConditionTimeout(t *testing.T, desc string, timeout time.Duration, cond func() bool) {
	t.Helper()
	if cond() {
		return
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case <-ticker.C:
			if cond() {
				return
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", desc)
		}
	}
}

func hubScalarText(t *testing.T, dsn, sql string, args ...any) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	var out string
	if err := conn.QueryRow(ctx, sql, args...).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}
