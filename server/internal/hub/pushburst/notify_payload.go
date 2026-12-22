package pushburst

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/extwire"
)

// ActionIDsHash computes an 8-hex hash of action IDs for a dynamic notification category.
func ActionIDsHash(actions []wire.NotifyAction) string {
	ids := make([]string, len(actions))
	for i, a := range actions {
		ids[i] = a.ID
	}
	sum := sha256.Sum256([]byte(strings.Join(ids, ",")))
	return hex.EncodeToString(sum[:4])
}

// NotifyPayload builds the APNs alert for a caller's notification.
func NotifyPayload(r extwire.NotifyRequest, machine, extID string) map[string]any {
	alert := map[string]any{"title": r.Title, "body": r.Body}
	if machine != "" {
		alert["subtitle"] = machine
	}
	aps := map[string]any{"alert": alert, "sound": "default", "interruption-level": r.Level}
	if r.Silent {
		delete(aps, "sound")
	}
	if r.SessionID != "" {
		aps["thread-id"] = r.SessionID.String()
	} else if extID != "" {
		aps["thread-id"] = "extension." + extID
	}
	if extID != "" && len(r.Actions) > 0 {
		aps["category"] = "ext." + extID + "." + ActionIDsHash(r.Actions)
		aps["mutable-content"] = 1
	}
	payload := map[string]any{"aps": aps, "machine_id": r.MachineID.String(), "session_id": r.SessionID.String()}
	if r.Link != "" {
		payload["link"] = r.Link
	}
	if r.Route != "" {
		payload["route"] = r.Route
	}
	if extID != "" {
		extNotif := map[string]any{"extension": extID}
		if r.Category != "" {
			extNotif["category"] = r.Category
		}
		if r.UI != "" {
			extNotif["ui"] = r.UI
		}
		if r.State != "" {
			extNotif["state"] = string(r.State)
		}
		if len(r.Actions) > 0 {
			extNotif["actions"] = r.Actions
		}
		payload["extension_notification"] = extNotif
	}
	return payload
}
