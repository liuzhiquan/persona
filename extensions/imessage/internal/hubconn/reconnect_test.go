package hubconn

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/imessage/internal/imessagewire"
	"github.com/nwverse/persona/sdk/go/wire"
)

func TestCheckWakesWatchOnTransitionToOK(t *testing.T) {
	var online atomic.Bool
	online.Store(true)
	type connectorEntry struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	nodes := func(_ context.Context, _ string, method string, _ any, out any) error {
		if method != imessagewire.MethodList {
			t.Fatalf("unexpected method %q", method)
		}
		state := "error"
		if online.Load() {
			state = "ok"
		}
		payload := struct {
			Connectors []connectorEntry `json:"connectors"`
		}{Connectors: []connectorEntry{{ID: imessagewire.ID, Status: state}}}
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, out)
	}
	c := New(Config{Machine: testMacID, Name: testName(), Nodes: nodes})

	c.Check(t.Context())
	if got := c.Status(t.Context()).State; got != wire.ConnectorStateOk {
		t.Fatalf("status = %q, want ok", got)
	}
	select {
	case <-c.watchNow:
	default:
		t.Fatal("Check transitioning error -> ok did not wake Watch")
	}

	c.Check(t.Context())
	select {
	case <-c.watchNow:
		t.Fatal("Check staying ok unexpectedly woke Watch")
	default:
	}

	online.Store(false)
	c.Check(t.Context())
	select {
	case <-c.watchNow:
		t.Fatal("Check transitioning ok -> error unexpectedly woke Watch")
	default:
	}

	online.Store(true)
	c.Check(t.Context())
	select {
	case <-c.watchNow:
	default:
		t.Fatal("Check recovering error -> ok did not wake Watch")
	}
}
