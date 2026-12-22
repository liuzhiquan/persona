package program

import (
	"testing"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

func TestProgramDrainPausesConnectorCalls(t *testing.T) {
	p := New([]byte(`{"version":"1.0.0","contributes":{"connectors":[{"id":"mail"}]}}`))
	in := &ext.Init{InitializeParams: wire.InitializeParams{
		Hub:       wire.HubInfo{Locale: "en", Capabilities: []string{wire.HubCapabilityExtensionDrain}},
		Extension: &wire.ExtensionInfo{ID: id},
	}}
	if _, err := p.Init(t.Context(), in, nil); err != nil {
		t.Fatal(err)
	}
	drained, err := p.Drain(t.Context(), wire.DrainParams{Action: wire.DrainActionDrain})
	if err != nil || !drained.Drained || !drained.SafeToCutover {
		t.Fatalf("drain = %+v, %v", drained, err)
	}
	handle := p.Namespaces[ext.ConnectorNamespace]
	if _, err := handle(t.Context(), "manifest", nil); err == nil {
		t.Fatal("a new connector call was admitted while drained")
	}
	resumed, err := p.Drain(t.Context(), wire.DrainParams{Action: wire.DrainActionResume})
	if err != nil || !resumed.Resumed {
		t.Fatalf("resume = %+v, %v", resumed, err)
	}
}
