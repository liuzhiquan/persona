package db

import (
	"context"
	"maps"
	"math"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/usagemeter"
)

// Each machine's file writes share the 60-second primary key. Keep a
// transaction-local view so consecutive reports in a batch see each other.
type usageIdentity struct {
	minute                      int64
	model, launcher, agent, dir string
}

func usageKeyOf(b proto.UsageBucket) usageIdentity {
	return usageIdentity{b.Minute, b.Model, b.Launcher, b.Agent, b.Dir}
}

type usageCredit struct {
	total  devicewire.UsageTokens
	parts  []devicewire.UsageAllocation
	shards map[string]devicewire.UsageTokens
}

type usageSnapshot map[usageIdentity]usageCredit

func usageSnapshots(ctx context.Context, tx pgx.Tx, writes []UsageWrite) (map[string]usageSnapshot, error) {
	type window struct{ from, to int64 }
	windows := map[string]window{}
	for _, w := range writes {
		if w.Add || len(w.Buckets) == 0 && w.ReplaceFrom.IsZero() {
			continue
		}
		r, ok := windows[w.Machine]
		if !ok {
			r = window{math.MaxInt64, math.MinInt64}
		}
		for _, b := range w.Buckets {
			r.from, r.to = min(r.from, b.Minute), max(r.to, b.Minute)
		}
		if !w.ReplaceFrom.IsZero() {
			r.from, r.to = min(r.from, w.ReplaceFrom.Unix()), math.MaxInt64
		}
		windows[w.Machine] = r
	}
	if len(windows) == 0 {
		return nil, nil
	}
	// FOR UPDATE cannot lock a missing minute. Serialize file replacements
	// per machine before reading, including concurrent first reports. Take
	// locks in the same order across batches. Runtime additions stay atomic
	// in their own disjoint agent keys and need no snapshot.
	prior := make(map[string]usageSnapshot, len(windows))
	batch := &pgx.Batch{}
	for _, machine := range slices.Sorted(maps.Keys(windows)) {
		r := windows[machine]
		batch.Queue(`SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "usage:"+machine)
		batch.Queue(`SELECT extract(epoch FROM ts)::bigint, model, launcher, agent, dir,
			input, cache_write, cache_read, output, requests, directions
			FROM machine_usage WHERE machine_id = $1 AND step = 60 AND ts >= to_timestamp($2)
			AND ($3::bigint IS NULL OR ts <= to_timestamp($3)) AND agent = ANY($4) FOR UPDATE`,
			machine, r.from, usageWindowEnd(r.to), append(usagemeter.FileAgents(), "")).Query(func(rows pgx.Rows) error {
			entries := usageSnapshot{}
			for rows.Next() {
				var k usageIdentity
				var c usageCredit
				t := &c.total
				if err := rows.Scan(&k.minute, &k.model, &k.launcher, &k.agent, &k.dir,
					&t.Input, &t.CacheWrite, &t.CacheRead, &t.Output, &t.Requests, &c.parts); err != nil {
					return err
				}
				entries[k] = c
			}
			prior[machine] = entries
			return rows.Err()
		})
		batch.Queue(`SELECT extract(epoch FROM ts)::bigint, model, launcher, agent, dir, session_id,
				input, cache_write, cache_read, output, requests
				FROM usage_session_shards WHERE machine_id = $1 AND ts >= to_timestamp($2)
				AND ($3::bigint IS NULL OR ts <= to_timestamp($3)) AND agent = ANY($4) FOR UPDATE`,
			machine, r.from, usageWindowEnd(r.to), append(usagemeter.FileAgents(), "")).Query(func(rows pgx.Rows) error {
			entries := prior[machine]
			for rows.Next() {
				var k usageIdentity
				var sid string
				var t devicewire.UsageTokens
				if err := rows.Scan(&k.minute, &k.model, &k.launcher, &k.agent, &k.dir, &sid,
					&t.Input, &t.CacheWrite, &t.CacheRead, &t.Output, &t.Requests); err != nil {
					return err
				}
				if c, ok := entries[k]; ok {
					if c.shards == nil {
						c.shards = map[string]devicewire.UsageTokens{}
					}
					c.shards[sid] = t
					entries[k] = c
				}
			}
			return rows.Err()
		})
	}
	return prior, tx.SendBatch(ctx, batch).Close()
}

func usageShardTokens(shards map[string]proto.UsageCounts) map[string]devicewire.UsageTokens {
	out := make(map[string]devicewire.UsageTokens, len(shards))
	for sid, c := range shards {
		out[sid] = devicewire.UsageTokens(c)
	}
	return out
}

func usageWindowEnd(to int64) *int64 {
	if to == math.MaxInt64 {
		return nil
	}
	return &to
}

// A full report still removes stale keys. A change of launcher, model,
// agent or directory can move counts between keys in the same minute.
// Without keeping session identities we cannot identify which ones moved.
func (prior usageSnapshot) removeMissing(b *pgx.Batch, w UsageWrite) map[int64]bool {
	if w.ReplaceFrom.IsZero() {
		return nil
	}
	present := make(map[usageIdentity]bool, len(w.Buckets))
	for _, x := range w.Buckets {
		present[usageKeyOf(x)] = true
	}
	moved := make(map[int64]bool)
	for k := range prior {
		if k.minute < w.ReplaceFrom.Unix() || present[k] {
			continue
		}
		b.Queue(`DELETE FROM machine_usage WHERE machine_id = $1 AND ts = to_timestamp($2) AND step = 60
			AND model = $3 AND launcher = $4 AND agent = $5 AND dir = $6`, w.Machine, k.minute, k.model, k.launcher, k.agent, k.dir)
		// The session shards are the same minute key's decomposition; remove
		// them with the stale parent so a full replay never keeps ghosts.
		b.Queue(`DELETE FROM usage_session_shards WHERE machine_id = $1 AND ts = to_timestamp($2)
			AND model = $3 AND launcher = $4 AND agent = $5 AND dir = $6`,
			w.Machine, k.minute, k.model, k.launcher, k.agent, k.dir)
		delete(prior, k)
		moved[k.minute] = true
	}
	return moved
}

func mergeUsageAllocation(parts []devicewire.UsageAllocation, add devicewire.UsageAllocation) []devicewire.UsageAllocation {
	for i, p := range parts {
		if p.UsageOwner == add.UsageOwner {
			t := &parts[i].UsageTokens
			t.Input += add.Input
			t.CacheWrite += add.CacheWrite
			t.CacheRead += add.CacheRead
			t.Output += add.Output
			t.Requests += add.Requests
			parts[i].Locked = p.Locked || add.Locked
			return parts
		}
	}
	return append(parts, add)
}

// reconcileWithShards attributes per-session counter growth using the
// transaction-local usage_session_shards snapshot, preserving already-credited
// allocations across concurrent sessions in a shared directory. Any counter
// regression, missing prior shard, or non-conserving shard sum falls back to
// fail-closed reconciliation.
func (old usageCredit) reconcileWithShards(
	machine string,
	minute int64,
	total devicewire.UsageTokens,
	incoming []devicewire.UsageAllocation,
	newShards map[string]proto.UsageCounts,
	lookup func(machine, session string, minute int64) devicewire.UsageOwner,
	moved bool,
) []devicewire.UsageAllocation {
	if moved || lookup == nil || len(newShards) == 0 {
		return old.reconcile(total, incoming, moved)
	}
	resolveOwner := func(sid string) devicewire.UsageOwner {
		owner := lookup(machine, sid, minute)
		if owner.DirectionID == "" || owner.Role == "" {
			return devicewire.UsageOwner{DirectionID: devicewire.UsageUnassigned, Role: devicewire.UsageUnknown}
		}
		return owner
	}
	remTotal := total
	for sid, c := range newShards {
		t := devicewire.UsageTokens(c)
		if sid == "" && t != (devicewire.UsageTokens{}) {
			return old.reconcile(total, incoming, true)
		}
		if !remTotal.Take(t) {
			return old.reconcile(total, incoming, true)
		}
	}
	if remTotal != (devicewire.UsageTokens{}) {
		return old.reconcile(total, incoming, true)
	}
	observedDelta := total
	if !observedDelta.Take(old.total) {
		return old.reconcile(total, incoming, true)
	}
	// A failed owner lookup stores the new metered total but retains the last
	// confirmed parts and shards. Recover only when both checkpoints agree;
	// malformed or regressing evidence still follows the fail-closed path.
	var checkpoint, credited devicewire.UsageTokens
	for _, counts := range old.shards {
		checkpoint = addUsageTokens(checkpoint, counts)
	}
	for _, part := range old.parts {
		credited = addUsageTokens(credited, part.UsageTokens)
	}
	remaining := old.total
	if len(old.shards) > 0 && checkpoint == credited && remaining.Take(checkpoint) {
		old.total = checkpoint
	}
	expectedDelta := total
	if !expectedDelta.Take(old.total) {
		return old.reconcile(total, incoming, true)
	}
	if len(old.parts) == 0 {
		var parts []devicewire.UsageAllocation
		for _, sid := range slices.Sorted(maps.Keys(newShards)) {
			t := devicewire.UsageTokens(newShards[sid])
			if sid == "" || t == (devicewire.UsageTokens{}) {
				continue
			}
			owner := resolveOwner(sid)
			parts = mergeUsageAllocation(parts, devicewire.UsageAllocation{
				UsageOwner: owner, UsageTokens: t, Mixed: len(newShards) > 1,
				Locked: len(newShards) > 1 && owner.DirectionID == devicewire.UsageUnassigned && owner.Role == devicewire.UsageUnknown,
			})
		}
		return parts
	}
	if old.total != (devicewire.UsageTokens{}) {
		if len(old.shards) == 0 {
			return old.reconcile(total, incoming, moved)
		}
		remOld := old.total
		for _, t := range old.shards {
			if !remOld.Take(t) {
				return old.reconcile(total, incoming, true)
			}
		}
		if remOld != (devicewire.UsageTokens{}) {
			return old.reconcile(total, incoming, moved)
		}
	}
	remOldParts := old.total
	for _, p := range old.parts {
		if !remOldParts.Take(p.UsageTokens) {
			return old.reconcile(total, incoming, true)
		}
	}
	if remOldParts != (devicewire.UsageTokens{}) {
		return old.reconcile(total, incoming, moved)
	}
	for sid, prev := range old.shards {
		if prev == (devicewire.UsageTokens{}) {
			continue
		}
		cur, ok := newShards[sid]
		if !ok {
			return old.reconcile(total, incoming, true)
		}
		d := devicewire.UsageTokens(cur)
		if !d.Take(prev) {
			return old.reconcile(total, incoming, true)
		}
	}
	if len(old.parts) == 1 && old.parts[0].DirectionID == devicewire.UsageUnassigned &&
		old.parts[0].Role == devicewire.UsageUnknown && !old.parts[0].Locked && len(newShards) == 1 {
		for sid, c := range newShards {
			if sid != "" {
				return []devicewire.UsageAllocation{{UsageOwner: resolveOwner(sid), UsageTokens: devicewire.UsageTokens(c)}}
			}
		}
	}
	remDelta := expectedDelta
	keep := slices.Clone(old.parts)
	for _, sid := range slices.Sorted(maps.Keys(newShards)) {
		delta := devicewire.UsageTokens(newShards[sid])
		if prev, ok := old.shards[sid]; ok {
			if !delta.Take(prev) {
				return old.reconcile(total, incoming, true)
			}
		}
		if delta == (devicewire.UsageTokens{}) {
			continue
		}
		if !remDelta.Take(delta) {
			return old.reconcile(total, incoming, true)
		}
		if sid == "" {
			continue
		}
		keep = mergeUsageAllocation(keep, devicewire.UsageAllocation{UsageOwner: resolveOwner(sid), UsageTokens: delta})
	}
	if remDelta != (devicewire.UsageTokens{}) {
		return old.reconcile(total, incoming, true)
	}
	return keep
}

// reconcile keeps credited vectors, never a percentage. A whole-minute
// replay can fill a gap or credit growth only when one session accounts
// for the entire report. Ambiguous corrections must stay ambiguous even
// on the next identical full scan.
func (old usageCredit) reconcile(total devicewire.UsageTokens, incoming []devicewire.UsageAllocation, moved bool) []devicewire.UsageAllocation {
	unknown := func(t devicewire.UsageTokens) devicewire.UsageAllocation {
		return devicewire.UsageAllocation{
			UsageOwner:  devicewire.UsageOwner{DirectionID: devicewire.UsageUnassigned, Role: devicewire.UsageUnknown},
			UsageTokens: t, Locked: true,
		}
	}
	delta := total
	grew := delta.Take(old.total)
	if grew && len(incoming) == 0 && !moved {
		return old.parts // an older node has no new evidence, including for the unsplit delta
	}
	left := total
	var keep []devicewire.UsageAllocation
	var locked devicewire.UsageAllocation
	for _, p := range old.parts {
		if p.DirectionID == devicewire.UsageUnassigned && p.Role == devicewire.UsageUnknown {
			if p.Locked {
				locked = p
			}
			continue
		}
		if !left.Take(p.UsageTokens) {
			// The corrected counters cannot hold the original claims. There
			// is no evidence for choosing a losing owner or scaling a vector.
			return []devicewire.UsageAllocation{unknown(total)}
		}
		keep = append(keep, p)
	}
	if grew && locked.Locked && left.Take(locked.UsageTokens) {
		keep = append(keep, locked)
	}
	if left == (devicewire.UsageTokens{}) {
		if grew {
			return old.parts
		}
		return keep
	}
	next := unknown(left)
	if grew && !moved && len(incoming) == 1 && !incoming[0].Mixed && incoming[0].UsageTokens == total {
		next = incoming[0]
		next.UsageTokens = left
	}
	for i, p := range keep {
		if p.UsageOwner == next.UsageOwner {
			t := &keep[i].UsageTokens
			t.Input += left.Input
			t.CacheWrite += left.CacheWrite
			t.CacheRead += left.CacheRead
			t.Output += left.Output
			t.Requests += left.Requests
			keep[i].Locked = p.Locked || next.Locked
			return keep
		}
	}
	return append(keep, next)
}

func addUsageTokens(a, b devicewire.UsageTokens) devicewire.UsageTokens {
	a.Input += b.Input
	a.Output += b.Output
	a.CacheRead += b.CacheRead
	a.CacheWrite += b.CacheWrite
	a.Requests += b.Requests
	return a
}
