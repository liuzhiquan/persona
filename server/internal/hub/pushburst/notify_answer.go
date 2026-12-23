package pushburst

import "github.com/nwverse/persona/server/internal/assistantwire"

// Delivery-drop reasons reported by notify.request. Unlike grading holds, neither creates a held-push intercept.
const (
	DropReasonMuted          = "muted"
	DropReasonNotifyCooldown = "ln_notify_cooldown_10m"
)

// notifyOutcome is the transport result that notify.request reports. Reported is represented by a non-nil pointer:
// nil means delivery was not reported yet, while an empty outcome reports zero selected devices.
type notifyOutcome struct {
	Devices      int
	Reachable    int
	Kept         int
	Held         string
	Dropped      string
	GradingBasis string
}

// NotifyOutcome names the transport result at the hub-to-pushburst seam.
type NotifyOutcome = notifyOutcome

// NotifyReason explains why no device received a reported push: something was reachable but filtered, or there was
// no device route at all.
func NotifyReason(devices, reachable int) string {
	switch {
	case devices > 0:
		return ""
	case reachable > 0:
		return "filtered"
	default:
		return "no_device"
	}
}

// NotifyAnswer maps a push delivery outcome to notify.request's answer for a push that went where out says (nil: not
// reported). held/reason mark a grading, attention or structured-dedup hold. A mute or keyless cooldown has
// held=false with its own reason, matching the delivery-drop distinction in POST /api/v1/notify. Devices (always
// there when out is) counts selected device routes; kept counts offline devices that get it on reconnect. A hub
// before devices answered only ok and held.
func NotifyAnswer(out *NotifyOutcome) assistantwire.NotifyResult {
	res := assistantwire.NotifyResult{OK: true}
	if out == nil {
		return res
	}
	devices := out.Devices
	res.Devices = &devices
	res.GradingBasis = out.GradingBasis
	if out.Kept > 0 {
		res.Kept = out.Kept
	}
	switch {
	case out.Held != "":
		res.Held = true
		res.Reason = out.Held
	case out.Dropped != "":
		res.Reason = out.Dropped
	case out.Devices == 0:
		res.Reason = NotifyReason(out.Devices, out.Reachable)
	}
	return res
}
