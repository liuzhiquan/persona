package pushburst_test

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/hub/pushburst"
)

func TestNotifyAnswerLegacyJSON(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  *pushburst.NotifyOutcome
		want string
	}{
		{"unreported", nil, `{"ok":true}`},
		{"no device", &pushburst.NotifyOutcome{}, `{"devices":0,"ok":true,"reason":"no_device"}`},
		{"filtered", &pushburst.NotifyOutcome{Reachable: 1}, `{"devices":0,"ok":true,"reason":"filtered"}`},
		{"delivered and kept", &pushburst.NotifyOutcome{Devices: 2, Kept: 1}, `{"devices":2,"kept":1,"ok":true}`},
		{"held", &pushburst.NotifyOutcome{Held: pushburst.LegacyReasonP1}, `{"devices":0,"held":true,"ok":true,"reason":"ln_p1_held"}`},
		{"muted is not held", &pushburst.NotifyOutcome{Dropped: pushburst.DropReasonMuted}, `{"devices":0,"ok":true,"reason":"muted"}`},
		{"cooldown is not held", &pushburst.NotifyOutcome{Dropped: pushburst.DropReasonNotifyCooldown}, `{"devices":0,"ok":true,"reason":"ln_notify_cooldown_10m"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := json.Marshal(pushburst.NotifyAnswer(tc.out))
			if err != nil || string(got) != tc.want {
				t.Errorf("notifyAnswer JSON = %s, %v, want %s", got, err, tc.want)
			}
		})
	}
}
