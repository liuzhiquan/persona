package topics

import (
	"context"
	"errors"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func TestBeforeCallForwardsEveryDeviceCall(t *testing.T) {
	tests := []struct {
		name   string
		method string
	}{
		{name: "ordinary read", method: "session.items"},
		{name: "compaction without a bridge", method: assistantwire.DeviceAssistantCompact},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			component := &Component{}
			called := 0
			wantErr := errors.New("node unavailable")
			err := component.BeforeCall(context.Background(), "machine-1", tc.method, nil, nil,
				func(_ context.Context, device, method string, params, out any) error {
					called++
					if device != "machine-1" || method != tc.method {
						t.Fatalf("forwarded %s/%s", device, method)
					}
					return wantErr
				})
			if !errors.Is(err, wantErr) || called != 1 {
				t.Fatalf("err=%v called=%d", err, called)
			}
		})
	}
}
