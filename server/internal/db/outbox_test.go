package db

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// The outbox keeps items in order, each id once, byte for byte; each kind is bounded on its own, and stale live
// updates go when the next item is kept.
func TestOutbox(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, migratedDatabase(t, ManagerSet), ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	now := time.Now()
	add := func(id, kind, body string, at time.Time) {
		t.Helper()
		if err := d.OutboxAdd(ctx, OutboxItem{ID: id, Kind: kind, Body: []byte(body), CreatedAt: at}, 2, now.Add(-10*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	ids := func() []string {
		t.Helper()
		items, err := d.OutboxItems(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, it := range items {
			out = append(out, it.ID)
		}
		return out
	}
	dup := `{"type":"todos","a":1,"a":2}` // kept as it was (jsonb would fold it)
	add("bc_old", "broadcast", `{}`, now.Add(-time.Hour))
	if err := d.OutboxAdd(ctx, OutboxItem{ID: "ntf_1", Kind: "push", Body: []byte(`{"id":"ntf_1"}`), CreatedAt: now, CardSource: "notify_scheduled", CardOwner: "conv-1"}, 2, now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if items, _ := d.OutboxItems(ctx, 10); len(items) != 1 || items[0].CardSource != "notify_scheduled" || items[0].CardOwner != "conv-1" {
		t.Fatalf("card metadata lost: %+v", items)
	}
	if got := ids(); !slices.Equal(got, []string{"ntf_1"}) {
		t.Fatalf("a stale live update kept: %v", got)
	}
	add("bc_1", "broadcast", dup, now)
	add("ntf_1", "push", `{"id":"again"}`, now) // the same id: not twice
	add("bc_2", "broadcast", `{}`, now)
	add("bc_3", "broadcast", `{}`, now)
	if got := ids(); !slices.Equal(got, []string{"ntf_1", "bc_2", "bc_3"}) {
		t.Fatalf("kept %v: each kind bounded on its own, the oldest first", got)
	}
	add("bc_4", "broadcast", dup, now)
	items, _ := d.OutboxItems(ctx, 10)
	if string(items[0].Body) != `{"id":"ntf_1"}` || string(items[len(items)-1].Body) != dup {
		t.Fatalf("bodies %q / %q", items[0].Body, items[len(items)-1].Body)
	}
	if n, err := d.OutboxCount(ctx); err != nil || n != 3 {
		t.Fatalf("count %d %v", n, err)
	}
	if err := d.OutboxDone(ctx, []string{"ntf_1", "bc_3"}); err != nil {
		t.Fatal(err)
	}
	if got := ids(); !slices.Equal(got, []string{"bc_4"}) {
		t.Fatalf("after done: %v", got)
	}
}

// What managers handed the hub is recorded per manager, once, forgotten on request and after its time.
func TestHandOver(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, migratedDatabase(t, HubSet), HubSet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	first := func(manager, id string) bool {
		t.Helper()
		ok, err := d.HandOverFirst(ctx, manager, id, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !first("assistant", "ntf_1") || first("assistant", "ntf_1") {
		t.Fatal("ntf_1 twice")
	}
	if !first("desk", "ntf_1") {
		t.Fatal("another manager's ntf_1 taken for the assistant's")
	}
	if err := d.HandOverForget(ctx, "assistant", "ntf_1"); err != nil {
		t.Fatal(err)
	}
	if !first("assistant", "ntf_1") {
		t.Fatal("not forgotten")
	}
	if _, err := d.pool.Exec(ctx, `UPDATE handed_over SET at = now() - interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	if !first("desk", "ntf_1") {
		t.Fatal("not forgotten after its time")
	}
}

// A handed-over notification keeps its final receipt across hub restarts; rows from an older hub have no result.
func TestHandOverResult(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, migratedDatabase(t, HubSet), HubSet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, id := range []string{"ntf_result", "ntf_legacy", "ntf_corrupt"} {
		if _, err := d.HandOverFirst(ctx, "assistant", id, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	zero := 0
	want := assistantwire.NotifyResult{OK: true, Devices: &zero, Reason: "no_device"}
	if err := d.HandOverSaveResult(ctx, "assistant", "ntf_result", want); err != nil {
		t.Fatal(err)
	}
	got, found, err := d.HandOverResult(ctx, "assistant", "ntf_result")
	if err != nil || !found || got.Devices == nil || *got.Devices != 0 || got.Reason != "no_device" {
		t.Fatalf("stored handover result = %+v found=%v err=%v, want %+v", got, found, err, want)
	}
	if _, found, err := d.HandOverResult(ctx, "assistant", "ntf_legacy"); err != nil || found {
		t.Fatalf("legacy handover result found=%v err=%v, want none", found, err)
	}
	if _, err := d.pool.Exec(ctx, `UPDATE handed_over SET result = '{broken' WHERE manager = 'assistant' AND id = 'ntf_corrupt'`); err != nil {
		t.Fatal(err)
	}
	if _, found, err := d.HandOverResult(ctx, "assistant", "ntf_corrupt"); found || !errors.Is(err, ErrHandOverResultCorrupt) {
		t.Fatalf("corrupt handover result found=%v err=%v, want ErrHandOverResultCorrupt", found, err)
	}
	if err := d.HandOverForget(ctx, "assistant", "ntf_result"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := d.HandOverResult(ctx, "assistant", "ntf_result"); err != nil || found {
		t.Fatalf("forgotten handover result found=%v err=%v, want none", found, err)
	}
}

// A full outbox insert and its capacity trim commit or roll back as one transaction even without a writer lease:
// failing the trim after the insert must leave the previous 1,000 items and their card metadata intact and the
// 1,001st item absent.
func TestOutboxAddIsAtomicWhenTrimFailsOnPostgres(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, migratedDatabase(t, ManagerSet), ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	now := time.Now().Round(0)
	for i := range 1000 {
		it := OutboxItem{
			ID: "ntf_seed_" + fmt.Sprintf("%04d", i), Kind: "push", Body: []byte(fmt.Sprintf(`{"id":"ntf_seed_%04d"}`, i)),
			CreatedAt: now, CardSource: "notify_scheduled", CardOwner: "owner-" + fmt.Sprintf("%04d", i),
		}
		if err := d.OutboxAdd(ctx, it, 1000, now.Add(-10*time.Minute)); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}
	if _, err := d.pool.Exec(ctx, `CREATE SEQUENCE outbox_trim_fault_seq`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.pool.Exec(ctx, `CREATE FUNCTION outbox_trim_fault() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	PERFORM nextval('outbox_trim_fault_seq');
	RAISE EXCEPTION 'injected outbox trim failure';
END $$`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.pool.Exec(ctx, `CREATE TRIGGER outbox_trim_fault_trigger BEFORE DELETE ON manager_outbox
		FOR EACH ROW WHEN (OLD.kind = 'push') EXECUTE FUNCTION outbox_trim_fault()`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS outbox_trim_fault_trigger ON manager_outbox; DROP FUNCTION IF EXISTS outbox_trim_fault(); DROP SEQUENCE IF EXISTS outbox_trim_fault_seq`)
	})
	err = d.OutboxAdd(ctx, OutboxItem{
		ID: "ntf_overflow", Kind: "push", Body: []byte(`{"id":"ntf_overflow"}`), CreatedAt: now,
		CardSource: "notify_scheduled", CardOwner: "owner-overflow",
	}, 1000, now.Add(-10*time.Minute))
	if err == nil {
		t.Fatal("full outbox add succeeded despite the injected trim failure")
	}
	var calls int64
	if err := d.QueryRow(ctx, `SELECT CASE WHEN is_called THEN last_value ELSE 0 END FROM outbox_trim_fault_seq`).Scan(&calls); err != nil || calls != 1 {
		t.Fatalf("trim fault trigger calls = %d (err %v), want 1", calls, err)
	}
	var count int
	if err := d.QueryRow(ctx, `SELECT count(*) FROM manager_outbox`).Scan(&count); err != nil || count != 1000 {
		t.Fatalf("outbox count after failed full add = %d (err %v), want 1000", count, err)
	}
	var overflow int
	if err := d.QueryRow(ctx, `SELECT count(*) FROM manager_outbox WHERE id = 'ntf_overflow'`).Scan(&overflow); err != nil || overflow != 0 {
		t.Fatalf("overflow row survived rollback: count=%d err=%v", overflow, err)
	}
	var badMetadata int
	if err := d.QueryRow(ctx, `SELECT count(*) FROM manager_outbox WHERE card_source = 'notify_scheduled' AND card_owner = 'owner-' || substr(id, 10)`).Scan(&badMetadata); err != nil || badMetadata != 1000 {
		t.Fatalf("old rows card metadata = %d (err %v), want 1000 intact", badMetadata, err)
	}
	var first, last string
	if err := d.QueryRow(ctx, `SELECT min(id), max(id) FROM manager_outbox`).Scan(&first, &last); err != nil || first != "ntf_seed_0000" || last != "ntf_seed_0999" {
		t.Fatalf("old rows bounds = %q..%q (err %v), want ntf_seed_0000..ntf_seed_0999", first, last, err)
	}
}
