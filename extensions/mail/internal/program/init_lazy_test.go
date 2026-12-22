package program

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

func TestInitDoesNotLoadAccountsUntilFirstConnectorRequest(t *testing.T) {
	raw := testManifest(t)
	opens := 0
	prog := newProgram(raw, func(context.Context, *ext.Hub, []byte) (ext.Handler, error) {
		opens++
		return func(context.Context, string, json.RawMessage) (any, error) {
			return wire.ConnectorStatus{State: wire.ConnectorStateOk}, nil
		}, nil
	})
	if prog.ID != id || prog.Version != "1.0.0" || string(prog.Manifest) != string(raw) {
		t.Fatalf("program identity or manifest not taken from the package: %+v", prog)
	}

	init := &ext.Init{InitializeParams: wire.InitializeParams{
		Extension: &wire.ExtensionInfo{ID: id, Version: "1.0.0"},
		Active:    map[string][]string{"connectors": {id}},
	}}
	contributed, err := prog.Init(t.Context(), init, nil)
	if err != nil {
		t.Fatal(err)
	}
	if contributed["connectors"] == nil {
		t.Fatal("initialize did not contribute the Mail connector")
	}
	if opens != 0 {
		t.Fatalf("account store opened during initialize; got %d loads", opens)
	}

	dispatch := prog.Namespaces[ext.ConnectorNamespace]
	params := json.RawMessage(`{"contribution":"mail"}`)
	for i := 0; i < 2; i++ {
		if _, err := dispatch(t.Context(), "status", params); err != nil {
			t.Fatal(err)
		}
	}
	if opens != 1 {
		t.Fatalf("first connector request must open the account store once; got %d", opens)
	}
}
