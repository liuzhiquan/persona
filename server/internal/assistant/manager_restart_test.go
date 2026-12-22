package assistant

import (
	"errors"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/bus"
	"github.com/nwverse/persona/server/internal/rpc"
)

func TestManagerRestartIsOnlyOnTheHubBus(t *testing.T) {
	b := NewBusHub(BusOptions{StopForRestart: func() {}})
	b.svc = New(Options{Hub: b})
	close(b.helloed)
	_, err := b.Answer(t.Context(), assistantwire.MethodManagerRestart, []byte(`{}`))
	var refused *rpc.Error
	if !errors.As(err, &refused) || refused.Code != bus.CodeUnknownMethod {
		t.Fatalf("local manager.restart returned %v, want unknown method", err)
	}
}
