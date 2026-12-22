package pushburst_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/hub/pushburst"
	"github.com/nwverse/persona/server/internal/i18n"
)

// The pairing receipts' payloads (docs/protocol/protocol.md "Computer pairing codes"): the category picks the buttons, `pair` carries
// the ids they act on, and the alert text never has an id.
func TestPairReceiptPayloads(t *testing.T) {
	for _, tc := range []struct {
		name string
		got  map[string]any
		want string
	}{
		{"computer_code", pushburst.ComputerCodePayload(i18n.En, "iPhone", "Office Mac", "cred_issuer", "mach_office"),
			`{"aps":{"alert":{"body":"iPhone made a pairing code for the computer “Office Mac”","title":"Persona"},"category":"pair_receipt","sound":"default"},` +
				`"pair":{"device_id":"cred_issuer","kind":"computer_code","machine":"mach_office"}}`},
		{"computer_joining", pushburst.ComputerJoiningPayload(i18n.En, "Office Mac", "mach_office"),
			`{"aps":{"alert":{"body":"A new computer, “Office Mac”, wants to join. Open the app to confirm it’s yours","title":"Persona"},"category":"computer_joining","sound":"default"},` +
				`"pair":{"kind":"computer_joining","machine":"mach_office"}}`},
		{"device", pushburst.DevicePairedPayload(i18n.En, "iPad", "cred_new"),
			`{"aps":{"alert":{"body":"New device paired: iPad","title":"Persona"},"category":"pair_receipt","sound":"default"},` +
				`"pair":{"device_id":"cred_new","kind":"device"}}`},
	} {
		b, _ := json.Marshal(tc.got)
		if string(b) != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, b, tc.want)
		}
		alert, _ := json.Marshal(tc.got["aps"].(map[string]any)["alert"])
		for _, id := range []string{"cred_", "mach_"} {
			if bytes.Contains(alert, []byte(id)) {
				t.Errorf("%s: alert has an id: %s", tc.name, alert)
			}
		}
	}
}
