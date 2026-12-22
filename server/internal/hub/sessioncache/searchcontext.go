package sessioncache

import (
	"strings"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/sessionlist"
)

// SearchMachineNames builds the display labels a runtime search shows for each machine. With more than one hub in the
// fleet every label is qualified by its hub; the decision is fleet-wide, not per machine, so names do not change
// meaning between rows.
func SearchMachineNames(machines []proto.Machine) map[string]string {
	hubs := map[string]bool{}
	for _, m := range machines {
		hubs[m.HubID] = true
	}
	multipleHubs := len(hubs) > 1
	names := make(map[string]string, len(machines))
	for _, m := range machines {
		names[m.ID] = MachineDisplayName(m.Name, m.ID, m.HubName, m.HubID, multipleHubs)
	}
	return names
}

// SearchPinnedIDs maps the hub's "machine/session" pin keys to composite list ids. Session ids may contain slashes, so
// each key is matched against the complete machine id prefix rather than split at its last slash. A key belonging to
// no listed machine is ignored. The returned map is always non-nil so search continuations never observe a nil
// distinction.
func SearchPinnedIDs(pinKeys []string, machines []proto.Machine) map[string]bool {
	pinned := map[string]bool{}
	for _, key := range pinKeys {
		for _, m := range machines {
			if sid, ok := strings.CutPrefix(key, m.ID+"/"); ok {
				pinned[sessionlist.ListID(m.ID, sid)] = true
			}
		}
	}
	return pinned
}

// SearchErrorIDs maps pending interaction cards to the list row whose search document carries the error marker. A
// card folded under a parent is credited to that parent, on the parent's machine when the fold names one.
func SearchErrorIDs(interactions []proto.Interaction) map[string]bool {
	errors := map[string]bool{}
	for _, ix := range interactions {
		mid, sid := ix.MachineID, ix.SessionID
		if ix.FoldedUnder != "" {
			sid = ix.FoldedUnder
			if ix.FoldedUnderMachineID != "" {
				mid = ix.FoldedUnderMachineID
			}
		}
		errors[sessionlist.ListID(mid, sid)] = true
	}
	return errors
}

// HistoryInScope applies the history relay's machine/manager filters. wantedMachine is the request's machine_id,
// extensionManager the manager an extension token is limited to, and namedManager the ?manager= filter; empty values
// leave that dimension unrestricted.
func HistoryInScope(mid, owner, wantedMachine, extensionManager, namedManager string) bool {
	if wantedMachine != "" && mid != wantedMachine {
		return false
	}
	if extensionManager != "" && owner != extensionManager {
		return false
	}
	if namedManager != "" && owner != namedManager {
		return false
	}
	return true
}

// CatalogScope selects the machines and places a catalog read covers. Project counts supply the directories to ask
// about repository origins; group counts supply the machines whose kept/archived rows carry space attributes. A
// directory with an empty key names no place and is skipped. seen applies the extension manager's machine scope.
func CatalogScope(counts sessionlist.PlaceCounts, seen func(mid string) bool) (machines map[string]bool, places []sessionlist.Place) {
	machines = map[string]bool{}
	for p := range counts.Project {
		if !seen(p.Machine) {
			continue
		}
		if p.Key != "" {
			places = append(places, p)
		}
	}
	for p := range counts.Group {
		if seen(p.Machine) && p.Key != "" {
			machines[p.Machine] = true
		}
	}
	return machines, places
}

// ProjectPageUnread decides whether a paged read binds the folded-background unread projection to its cursor and
// count cache. Ordinary inventory, explicit search and exact lookups keep canonical rows; Agents pages, folded
// summaries and space-order reads may project unread display. restrictedAgentData disables the projection for callers
// that may not read space conversations.
func ProjectPageUnread(restrictedAgentData bool, opts sessionlist.Options, sessionIDLookup, withSpaceOrder bool) bool {
	return !restrictedAgentData && opts.Search == "" && opts.Under == "" &&
		opts.BackgroundUnread == "" && !sessionIDLookup &&
		(opts.AgentsOnly || opts.Roots && opts.Summary || withSpaceOrder)
}

// ValidExactLookup reports whether a session_id query may select the exact-row path: exactly one nonempty session id
// together with a machine id, and neither a time window nor a cursor.
func ValidExactLookup(sessionIDValues []string, opts sessionlist.Options) bool {
	return len(sessionIDValues) == 1 && sessionIDValues[0] != "" && opts.Machine != "" &&
		opts.Since == "" && opts.Cursor == ""
}
