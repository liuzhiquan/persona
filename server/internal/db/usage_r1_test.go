package db

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/usagemeter"
)

func TestUsageReplayShardBoundaries(t *testing.T) {
	a := devicewire.UsageOwner{DirectionID: "a", Role: devicewire.UsageWorker}
	manual := devicewire.UsageOwner{DirectionID: devicewire.UsageUnassigned, Role: devicewire.UsageManual}
	unknown := devicewire.UsageOwner{DirectionID: devicewire.UsageUnassigned, Role: devicewire.UsageUnknown}
	lookup := func(_, sid string, _ int64) devicewire.UsageOwner {
		if sid == "cli" {
			return manual
		}
		if sid == "missing" {
			return unknown
		}
		return a
	}
	counts := func(n int64) proto.UsageCounts { return proto.UsageCounts(replayTokens(n)) }
	locked := replayPart(unknown, 2)
	locked.Locked = true
	mixedUnknown := replayPart(unknown, 4)
	mixedUnknown.Locked, mixedUnknown.Mixed = true, true
	mixedA := replayPart(a, 6)
	mixedA.Mixed = true
	for _, tc := range []struct {
		name           string
		old            usageCredit
		total          int64
		shards         map[string]proto.UsageCounts
		incoming, want []devicewire.UsageAllocation
	}{
		{name: "nonzero empty session fails closed", old: usageCredit{total: replayTokens(10), parts: []devicewire.UsageAllocation{replayPart(a, 10)}, shards: map[string]devicewire.UsageTokens{"s": replayTokens(10)}}, total: 12, shards: map[string]proto.UsageCounts{"s": counts(10), "": counts(2)}, want: []devicewire.UsageAllocation{replayPart(a, 10), locked}},
		{name: "missing parts backfill and mixed unknown lock", old: usageCredit{total: replayTokens(10)}, total: 10, shards: map[string]proto.UsageCounts{"s": counts(6), "missing": counts(4)}, want: []devicewire.UsageAllocation{mixedUnknown, mixedA}},
		{name: "single session late filing", old: usageCredit{total: replayTokens(10), parts: []devicewire.UsageAllocation{replayPart(unknown, 10)}, shards: map[string]devicewire.UsageTokens{"s": replayTokens(10)}}, total: 12, shards: map[string]proto.UsageCounts{"s": counts(12)}, want: []devicewire.UsageAllocation{replayPart(a, 12)}},
		{name: "legacy fallback retains manual", old: usageCredit{total: replayTokens(10), parts: []devicewire.UsageAllocation{replayPart(manual, 10)}}, total: 12, incoming: []devicewire.UsageAllocation{replayPart(a, 12)}, want: []devicewire.UsageAllocation{replayPart(manual, 10), replayPart(a, 2)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.old.reconcileWithShards("box", 60, replayTokens(tc.total), tc.incoming, tc.shards, lookup, false)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestUsageReplayDeferredAndConcurrentPostgres(t *testing.T) {
	d, ctx := open(t), t.Context()
	now := time.Now().UTC().Truncate(time.Minute)
	a := devicewire.UsageOwner{DirectionID: "a", Role: devicewire.UsageWorker}
	b := devicewire.UsageOwner{DirectionID: "b", Role: devicewire.UsageWorker}
	lookup := func(_, sid string, _ int64) devicewire.UsageOwner {
		if sid == "s1" {
			return a
		}
		return b
	}
	write := func(x, y int64) UsageWrite {
		total := replayTokens(x + y)
		bucket := proto.UsageBucket{Minute: now.Unix(), Agent: "claude", Model: "model", Dir: "/repo/shared", Input: total.Input, Output: total.Output, CacheRead: total.CacheRead, CacheWrite: total.CacheWrite, Requests: total.Requests}
		shards := map[string]proto.UsageCounts{"s1": proto.UsageCounts(replayTokens(x)), "s2": proto.UsageCounts(replayTokens(y))}
		return UsageWrite{Machine: "box", Buckets: []proto.UsageBucket{bucket}, SessionShards: []map[string]proto.UsageCounts{shards}, OwnerLookup: lookup, Directions: [][]devicewire.UsageAllocation{usagemeter.Allocate("box", bucket, shards, lookup)}}
	}
	put := func(w UsageWrite) error {
		rejected, err := d.PutUsages(ctx, []UsageWrite{w})
		if err != nil {
			return err
		}
		if len(rejected) > 0 {
			return fmt.Errorf("rejected: %v", rejected)
		}
		return nil
	}
	check := func(x, y int64) {
		t.Helper()
		rows, err := d.UsageDirectionSpans(ctx, now.Add(-time.Minute), now.Add(time.Minute))
		if err != nil || len(rows) != 1 || rows[0].Total != replayTokens(x+y) {
			t.Fatalf("totals: %+v %v", rows, err)
		}
		got := map[devicewire.UsageOwner]devicewire.UsageTokens{}
		for _, p := range rows[0].Parts {
			got[p.UsageOwner] = p.UsageTokens
		}
		if len(got) != 2 || got[a] != replayTokens(x) || got[b] != replayTokens(y) {
			t.Fatalf("parts: %+v", got)
		}
	}
	if err := put(write(6, 4)); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int64{1, 2} {
		failed := write(6+n, 4+n)
		failed.OwnerLookup, failed.Directions, failed.DeferOwnership = nil, nil, true
		if err := put(failed); err != nil {
			t.Fatal(err)
		}
		var shardTotal int64
		if err := d.pool.QueryRow(ctx, `SELECT sum(input) FROM usage_session_shards WHERE machine_id='box'`).Scan(&shardTotal); err != nil || shardTotal != 10 {
			t.Fatalf("failed lookup advanced checkpoint: %d %v", shardTotal, err)
		}
	}
	// Recovery with unchanged counters must assign the outage growth exactly once.
	if err := put(write(8, 6)); err != nil {
		t.Fatal(err)
	}
	check(8, 6)
	for _, n := range []int64{9, 10, 11} {
		var wg sync.WaitGroup
		errs := make(chan error, 6)
		for range 6 {
			wg.Add(1)
			go func() { defer wg.Done(); errs <- put(write(n, n-2)) }()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		check(n, n-2)
	}
	// Overwriting one key with a new session set removes old sibling rows.
	replacement := write(20, 0)
	delete(replacement.SessionShards[0], "s2")
	replacement.SessionShards[0]["s3"] = replacement.SessionShards[0]["s1"]
	delete(replacement.SessionShards[0], "s1")
	if err := put(replacement); err != nil {
		t.Fatal(err)
	}
	var ids []string
	rows, err := d.pool.Query(ctx, `SELECT session_id FROM usage_session_shards WHERE machine_id='box' ORDER BY session_id`)
	if err != nil {
		t.Fatal(err)
	}
	ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || !slices.Equal(ids, []string{"s3"}) {
		t.Fatalf("stale shards: %v %v", ids, err)
	}
}

func TestPersonaStartedSessionsIndexed(t *testing.T) {
	d, ctx := open(t), t.Context()
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	// Populate realistic retained history so the planner distinguishes a bounded
	// timestamp index from scanning every primary-key row on one machine.
	if _, err := tx.Exec(ctx, `INSERT INTO node_sessions(machine_id,session_id,started_at,updated_at,launcher,cwd)
	 SELECT 'box','history-' || n,now()-interval '1 year',now()-interval '1 year','default','/repo'
	 FROM generate_series(1,20000) n`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `ANALYZE node_sessions`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan=off`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct{ name, sql, types, args string }{
		{"recent", personaStartedSessionsRecentSQL, "text[],text[],timestamptz", "ARRAY['box'], ARRAY['session'], now() - interval '1 hour'"},
		{"all", personaStartedSessionsAllSQL, "text[]", "ARRAY['box']"},
	} {
		name := "usage_provenance_" + q.name
		if _, err := tx.Exec(ctx, "PREPARE "+name+"("+q.types+") AS "+q.sql); err != nil {
			t.Fatal(err)
		}
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			if _, err := tx.Exec(ctx, "SET LOCAL plan_cache_mode="+mode); err != nil {
				t.Fatal(err)
			}
			rows, err := tx.Query(ctx, "EXPLAIN EXECUTE "+name+"("+q.args+")")
			if err != nil {
				t.Fatal(err)
			}
			lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatal(err)
			}
			plan := strings.Join(lines, "\n")
			if strings.Contains(plan, "Seq Scan on node_sessions") || !strings.Contains(plan, "Index") {
				t.Fatalf("%s %s: unindexed query:\n%s", q.name, mode, plan)
			}
			if q.name == "recent" && (!strings.Contains(plan, "node_sessions_started") || !strings.Contains(plan, "node_sessions_updated") || !strings.Contains(plan, "node_sessions_pkey")) {
				t.Fatalf("missing bounded lookup indexes:\n%s", plan)
			}
		}
		if _, err := tx.Exec(ctx, "DEALLOCATE "+name); err != nil {
			t.Fatal(err)
		}
	}
}
