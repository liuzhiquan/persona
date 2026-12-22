package devices

import (
	"context"
	"slices"

	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/usagemeter"
)

// UsageOwnerLookup returns at most one owner per session and minute. The
// zero owner means there is no unique, registered direction.
type UsageOwnerLookup func(machine, session string, minute int64) devicewire.UsageOwner

func (d *Devices) usageOwners(ctx context.Context, writes []usageWrite) (UsageOwnerLookup, bool) {
	if d.opts.UsageOwners == nil || !slices.ContainsFunc(writes, func(w usageWrite) bool { return w.sessions != nil }) {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, usageWriteTimeout)
	defer cancel()
	sessions := map[string][]string{}
	for _, w := range writes {
		if _, ok := sessions[w.machine]; !ok {
			sessions[w.machine] = nil
		}
		for _, shards := range w.sessions {
			for session := range shards {
				if session != "" && !slices.Contains(sessions[w.machine], session) {
					sessions[w.machine] = append(sessions[w.machine], session)
				}
			}
		}
	}
	owners, err := d.opts.UsageOwners(ctx, sessions)
	if err != nil {
		// Preserve metered totals even if membership could not be read.
		// Keep the last confirmed attribution checkpoint when membership is unavailable.
		d.logf("usage: direction lookup unavailable: %v", err)
		return nil, true
	}
	return owners, false
}

func (w usageWrite) allocations(lookup UsageOwnerLookup) [][]devicewire.UsageAllocation {
	if lookup == nil || w.sessions == nil {
		return nil
	}
	parts := make([][]devicewire.UsageAllocation, len(w.buckets))
	for i, sessions := range w.sessions {
		parts[i] = allocateUsage(w.machine, w.buckets[i], sessions, lookup)
	}
	return parts
}

var unassignedUsage = devicewire.UsageOwner{DirectionID: devicewire.UsageUnassigned, Role: devicewire.UsageUnknown}

// The node can supply local session IDs but never direction IDs or roles.
// A partial or malformed partition leaves the whole parent not split.
func allocateUsage(machine string, b proto.UsageBucket, sessions map[string]proto.UsageCounts, lookup UsageOwnerLookup) []devicewire.UsageAllocation {
	return usagemeter.Allocate(machine, b, sessions, lookup)
}
