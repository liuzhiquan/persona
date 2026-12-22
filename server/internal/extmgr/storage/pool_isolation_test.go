package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/nwverse/persona/server/internal/assistant/dbpools/pooltest"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extmgr/storage"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Main(m)) }

// openPools opens a manager with one foreground connection, two for extensions, and an observer session of its own.
func openPools(t *testing.T) (*db.DB, *pgx.Conn) {
	t.Helper()
	d, observer, _ := pooltest.OpenObserved(t, pooltest.Migrated(t, db.ManagerSet, true),
		db.WithPoolRole(db.PoolForeground), db.WithMaxConns(1),
		db.WithRolePool(db.PoolBackground, 1), db.WithRolePool(db.PoolExtension, 2))
	return d, observer
}

// install records an example extension and binds its first run.
func install(t *testing.T, d *db.DB, id string) (extension.Record, storage.Scope) {
	t.Helper()
	row, scope := record(t, d, id)
	if err := start(t.Context(), d, scope); err != nil {
		t.Fatal(err)
	}
	scope.Start = false
	return row, scope
}

// start binds scope's run, creating its space the first time.
func start(ctx context.Context, d *db.DB, scope storage.Scope) error {
	initial, _ := json.Marshal(storage.NewState())
	_, err := d.ExtensionStorage(ctx, scope, initial, storage.BindRun(scope.Run))
	return err
}

func record(t *testing.T, d *db.DB, id string) (extension.Record, storage.Scope) {
	t.Helper()
	at := time.Now().UTC().Truncate(time.Microsecond)
	grant := &extension.StoragePermission{Patterns: []string{"state/*"}}
	row := extension.Record{ID: id, Source: extension.SourceInstalled, Origin: "market:example/" + id, MarketKey: "example-key", Version: "1.0.0",
		Manifest: json.RawMessage(`{"id":"` + id + `"}`), Granted: extension.Permissions{Storage: grant}, Enabled: true, InstalledAt: at, UpdatedAt: at, NewInstallation: true}
	if err := d.PrepareExtensionReinstall(t.Context(), &row); err != nil {
		t.Fatal(err)
	}
	if err := d.PutExtension(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	return row, storage.Scope{Plugin: id, PublicID: id, InstalledAt: at, UpdatedAt: at, Run: "run-1", Granted: grant, Start: true}
}

// caller makes storage calls the way the extension manager does.
type caller struct {
	d    *db.DB
	gate storage.PerPluginGate
}

func (c *caller) call(ctx context.Context, scope storage.Scope, method, params string) (any, error) {
	return storage.RunCall(ctx, &c.gate, scope, method, json.RawMessage(params), c.d.ExtensionStorageCheckScope,
		func(ctx context.Context, s storage.Scope, read func(json.RawMessage, string) (json.RawMessage, any, bool, error)) (any, error) {
			return c.d.ExtensionStorageRead(ctx, s, read)
		},
		func(ctx context.Context, s storage.Scope, initial json.RawMessage, update func(json.RawMessage, string) (json.RawMessage, any, bool, error)) (any, error) {
			return c.d.ExtensionStorage(ctx, s, initial, update)
		})
}

func (c *caller) put(ctx context.Context, scope storage.Scope, key string) error {
	_, err := c.call(ctx, scope, "storage.transaction", fmt.Sprintf(`{"request_id":%q,"operations":[{"kind":"put","key":%q,"data":"YQ=="}]}`, storage.NewRequestID(time.Now()), key))
	return err
}

func poolStat(t *testing.T, d *db.DB, role db.PoolRole) db.PoolStat {
	t.Helper()
	for _, p := range d.PoolStats().Pools {
		if p.Role == role.String() {
			return p
		}
	}
	t.Fatalf("no %s pool", role)
	return db.PoolStat{}
}

// With every foreground connection taken an extension still starts, writes, reads and lists what it kept, and no part
// of it asks the foreground pool for a connection.
func TestExtensionStorageStaysOffTheForegroundPool(t *testing.T) {
	d, _ := openPools(t)
	row, scope := install(t, d, "example-store")
	c := &caller{d: d}
	pooltest.HoldForeground(t, d)
	foreground, extensions := poolStat(t, d, db.PoolForeground).AcquireCount, poolStat(t, d, db.PoolExtension).AcquireCount
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	owner := scope
	owner.Owner = true
	initial, _ := json.Marshal(storage.NewState())
	restart := scope
	restart.Start, restart.Run = true, "run-2"
	for _, step := range []struct {
		name string
		run  func() error
		want error
	}{
		{name: "write", run: func() error { return c.put(ctx, scope, "state/a") }},
		{name: "get", run: func() error { _, err := c.call(ctx, scope, "storage.get", `{"key":"state/a"}`); return err }},
		{name: "list", run: func() error { _, err := c.call(ctx, scope, "storage.list", `{}`); return err }},
		{name: "request", run: func() error { _, err := c.call(ctx, scope, "storage.request", `{}`); return err }},
		{name: "restart", run: func() error { return start(ctx, d, restart) }},
		{name: "retained", run: func() error { _, err := d.RetainedExtensionStorage(ctx, owner); return err }},
		{name: "archives", run: func() error {
			return d.VisitExtensionArchives(ctx, row.ID, "example-key", nil, func(json.RawMessage, *extension.StoragePermission) error { return nil })
		}},
		{name: "restore", want: extension.ErrStorageScope, run: func() error {
			return d.RestoreExtensionStorage(ctx, owner, "no-such-space", "request", "fingerprint", initial, storage.BindRun(scope.Run))
		}},
	} {
		if err := step.run(); !errors.Is(err, step.want) {
			t.Errorf("%s with the foreground pool taken = %v, want %v", step.name, err, step.want)
		}
	}
	if got := poolStat(t, d, db.PoolForeground).AcquireCount; got != foreground {
		t.Errorf("extension storage took %d foreground connections", got-foreground)
	}
	if got := poolStat(t, d, db.PoolExtension).AcquireCount; got <= extensions {
		t.Error("extension storage did not use its own pool")
	}
}

// Extensions stuck on a lock fill their own pool and nothing else: requests go on at once, and what waited gives up in
// time for the 5 second call around it.
func TestStuckExtensionsLeaveTheForegroundFree(t *testing.T) {
	d, observer := openPools(t)
	c := &caller{d: d}
	ctx := t.Context()
	tx, err := observer.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var wg sync.WaitGroup
	started := time.Now()
	scopes := make([]storage.Scope, 2)
	for i := range scopes {
		_, scopes[i] = install(t, d, fmt.Sprintf("example-stuck-%d", i))
	}
	if _, err := tx.Exec(ctx, `SELECT id FROM plugins FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	for _, scope := range scopes {
		wg.Go(func() {
			if err := c.put(ctx, scope, "state/a"); err == nil || errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("a write behind a held installation = %v, want Postgres to end its wait", err)
			}
		})
	}
	for poolStat(t, d, db.PoolExtension).Acquired < int32(len(scopes)) {
		if time.Since(started) > 30*time.Second {
			t.Error("the extension pool never filled")
			break
		}
		<-time.After(10 * time.Millisecond)
	}
	for range 20 {
		request, cancel := context.WithTimeout(ctx, time.Second)
		var one int
		if err := d.QueryRow(request, `SELECT 1`).Scan(&one); err != nil {
			t.Errorf("a request behind stuck extensions: %v", err)
		}
		cancel()
	}
	wg.Wait()
}

// Writers of several extensions, their readers and requests run side by side and lose nothing.
func TestStorageAndRequestsRunSideBySide(t *testing.T) {
	d, _ := openPools(t)
	c := &caller{d: d}
	const extensions, writes = 3, 8
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range extensions {
		_, scope := install(t, d, fmt.Sprintf("example-busy-%d", i))
		wg.Go(func() {
			for n := range writes {
				if err := c.put(ctx, scope, fmt.Sprintf("state/%d", n)); err != nil {
					t.Errorf("write %d: %v", n, err)
				}
			}
			out, err := c.call(ctx, scope, "storage.list", `{"limit":64}`)
			raw, _ := json.Marshal(out)
			var got struct {
				Items []storage.Item `json:"items"`
			}
			if err != nil || json.Unmarshal(raw, &got) != nil || len(got.Items) != writes {
				t.Errorf("%d of %d writes kept: %v", len(got.Items), writes, err)
			}
		})
		wg.Go(func() {
			for range writes {
				if _, err := c.call(ctx, scope, "storage.list", `{}`); err != nil {
					t.Errorf("read: %v", err)
				}
				var one int
				if err := d.QueryRow(ctx, `SELECT 1`).Scan(&one); err != nil {
					t.Errorf("request: %v", err)
				}
			}
		})
	}
	wg.Wait()
}

// The lock every installation shares covers the quota check alone. One extension's write that Postgres is still busy
// with holds no other extension up.
func TestSlowWriteDoesNotHoldOtherExtensions(t *testing.T) {
	d, observer := openPools(t)
	c := &caller{d: d}
	ctx := t.Context()
	_, slow := install(t, d, "example-slow")
	_, quick := install(t, d, "example-quick")
	if _, err := observer.Exec(ctx, `CREATE FUNCTION example_slow_write() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN PERFORM pg_advisory_xact_lock(38846, 1); RETURN NEW; END $$;
		CREATE TRIGGER example_slow_write BEFORE UPDATE ON extension_storage_spaces FOR EACH ROW WHEN (NEW.plugin = 'example-slow') EXECUTE FUNCTION example_slow_write();
		SELECT pg_advisory_lock(38846, 1)`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.put(ctx, slow, "state/a") }()
	deadline := time.Now().Add(30 * time.Second)
	for blocked := false; !blocked && time.Now().Before(deadline); <-time.After(10 * time.Millisecond) {
		if err := observer.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE locktype='advisory' AND classid=38846 AND NOT granted)`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
	}
	write, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := c.put(write, quick, "state/a"); err != nil {
		t.Errorf("another extension's write waited for the slow one: %v", err)
	}
	if _, err := observer.Exec(ctx, `SELECT pg_advisory_unlock(38846, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Errorf("the slow write: %v", err)
	}
}

// Writers check the shared quota one after another, though each has written its space before: of several that overlap
// only as many get through as there is room for.
func TestConcurrentWritersKeepTheSharedQuota(t *testing.T) {
	d, observer := openPools(t)
	ctx := t.Context()
	const most, room, writers = 512, 1, 4 // most is internal/db extensionStorageSpacesMost
	scopes := make([]storage.Scope, writers)
	for i := range scopes {
		_, scopes[i] = record(t, d, fmt.Sprintf("example-quota-%d", i))
	}
	if _, err := observer.Exec(ctx, fmt.Sprintf(`INSERT INTO extension_storage_spaces(id,extension_key,retained,retired_at,state)
		SELECT 'example-retained-space-'||n, 'example-retired', true, now(), '{}' FROM generate_series(1,%d) n;
		CREATE FUNCTION example_overlap() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_sleep(0.1); RETURN NEW; END $$;
		CREATE TRIGGER example_overlap AFTER INSERT ON extension_storage_spaces FOR EACH ROW EXECUTE FUNCTION example_overlap()`, most-room)); err != nil {
		t.Fatal(err)
	}
	errs := make([]error, writers)
	var wg sync.WaitGroup
	for i, scope := range scopes {
		wg.Go(func() { errs[i] = start(ctx, d, scope) })
	}
	wg.Wait()
	through := 0
	for i, err := range errs {
		if err == nil {
			through++
		} else if !errors.Is(err, extension.ErrStorageQuota) {
			t.Errorf("writer %d: %v", i, err)
		}
	}
	if through != room {
		t.Errorf("%d writers got through, want %d", through, room)
	}
}
