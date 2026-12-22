// Node plugin leases share one deadline boundary across calls, renewal, status and the periodic sweeper.
package nodekit

import "time"

// PluginLeaseDefault is the lease when the hub names none; the hub renews it well before this.
const PluginLeaseDefault = 30 * time.Minute

// PluginNow uses the host clock when tests supply one and the wall clock otherwise.
func PluginNow(now func() time.Time) time.Time {
	if now != nil {
		return now()
	}
	return time.Now()
}

// PluginLeaseDeadline is the end of a lease started or renewed at now. Non-positive seconds select the default.
func PluginLeaseDeadline(seconds int, now time.Time) time.Time {
	d := time.Duration(seconds) * time.Second
	if d <= 0 {
		d = PluginLeaseDefault
	}
	return now.Add(d)
}

// PluginLeaseAlive reports whether a run is within its lease at now. The deadline itself is expired, a leased run
// without a deadline fails closed, and an always-on run has no time boundary.
func PluginLeaseAlive(expired, always bool, until, now time.Time) bool {
	if expired {
		return false
	}
	if always {
		return true
	}
	return !until.IsZero() && now.Before(until)
}

// PluginLeaseExpire marks the first transition past the deadline and reports whether this caller owns the shutdown.
// The caller holds the registry lock and stops the process after unlocking.
func PluginLeaseExpire(expired *bool, always bool, until, now time.Time) bool {
	if *expired || PluginLeaseAlive(false, always, until, now) {
		return false
	}
	*expired = true
	return true
}

// PluginLeaseRenew extends a live lease. A late renewal cannot revive it; only a newly started run gets a deadline.
func PluginLeaseRenew(expired *bool, always bool, until time.Time, seconds int, now time.Time) (time.Time, bool) {
	if PluginLeaseExpire(expired, always, until, now) || *expired {
		return time.Time{}, false
	}
	return PluginLeaseDeadline(seconds, now), true
}
