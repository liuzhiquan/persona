package usagemeter

import (
	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/proto"
)

var unassignedUsage = devicewire.UsageOwner{DirectionID: devicewire.UsageUnassigned, Role: devicewire.UsageUnknown}

// Allocate partitions a node report by authoritative owner. The node can supply local session IDs but never direction IDs or roles.
// A partial or malformed partition leaves the whole parent not split.
func Allocate(machine string, b proto.UsageBucket, sessions map[string]proto.UsageCounts, lookup func(string, string, int64) devicewire.UsageOwner) []devicewire.UsageAllocation {
	if len(sessions) == 0 {
		return nil
	}
	left := devicewire.UsageTokens{Input: b.Input, Output: b.Output, CacheWrite: b.CacheWrite, CacheRead: b.CacheRead, Requests: b.Requests}
	byOwner := make(map[devicewire.UsageOwner]int)
	var parts []devicewire.UsageAllocation
	for session, c := range sessions {
		part := devicewire.UsageTokens(c)
		if !left.Take(part) {
			return nil
		}
		if session == "" && part != (devicewire.UsageTokens{}) {
			return nil
		}
		if part == (devicewire.UsageTokens{}) {
			continue
		}
		owner := lookup(machine, session, b.Minute)
		if owner.DirectionID == "" || owner.Role == "" {
			owner = unassignedUsage
		}
		i, ok := byOwner[owner]
		if !ok {
			i = len(parts)
			byOwner[owner] = i
			mixed := len(sessions) > 1
			parts = append(parts, devicewire.UsageAllocation{
				UsageOwner: owner, Mixed: mixed, Locked: mixed && owner == unassignedUsage,
			})
		}
		parts[i].Input += part.Input
		parts[i].Output += part.Output
		parts[i].CacheRead += part.CacheRead
		parts[i].CacheWrite += part.CacheWrite
		parts[i].Requests += part.Requests
	}
	if left != (devicewire.UsageTokens{}) {
		return nil
	}
	return parts
}
