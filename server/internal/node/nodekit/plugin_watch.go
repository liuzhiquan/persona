package nodekit

import "time"

// WatchPluginLeases runs check every lease-sweep interval until the process exits. Calls and renewals apply the same
// deadline immediately; this periodic pass also stops runs nobody calls.
func WatchPluginLeases(check func()) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for range t.C {
		check()
	}
}
