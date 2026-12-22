package program

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

func TestProgramDrainPausesConnectorCalls(t *testing.T) {
	p := New()
	in := &ext.Init{InitializeParams: wire.InitializeParams{
		Hub:       wire.HubInfo{Locale: "en", Capabilities: []string{wire.HubCapabilityExtensionDrain}},
		Extension: &wire.ExtensionInfo{ID: id},
		Config:    json.RawMessage(`{"host":"github.com"}`),
	}}
	if _, err := p.Init(t.Context(), in, nil); err != nil {
		t.Fatal(err)
	}
	drain, err := p.Drain(t.Context(), wire.DrainParams{Action: wire.DrainActionDrain})
	if err != nil || !drain.Drained || !drain.SafeToCutover {
		t.Fatalf("drain = %+v, %v", drain, err)
	}
	handle := p.Namespaces[ext.ConnectorNamespace]
	if _, err := handle(t.Context(), "manifest", nil); err == nil {
		t.Fatal("a new connector call was admitted while drained")
	}
	resumed, err := p.Drain(t.Context(), wire.DrainParams{Action: wire.DrainActionResume})
	if err != nil || !resumed.Resumed {
		t.Fatalf("resume = %+v, %v", resumed, err)
	}
	if _, err := handle(context.Background(), "manifest", nil); err != nil {
		t.Fatalf("connector call after resume: %v", err)
	}
}
