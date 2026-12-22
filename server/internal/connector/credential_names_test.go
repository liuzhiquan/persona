package connector

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestCredentialNamesAtConnectorExits runs the shared table (connectorwire/testdata/credential_names.json) through the
// connector's exits of the credential-name rule: no "always allow" rule and no card option for a sensitive name, no
// persisted batch grant for it, and no write policy applied to it; a plain name passes each of them, everything else
// being equal.
func TestCredentialNamesAtConnectorExits(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "connectorwire", "testdata", "credential_names.json"))
	if err != nil {
		t.Fatal(err)
	}
	var names struct{ Sensitive, Plain []string }
	if err := json.Unmarshal(raw, &names); err != nil || len(names.Sensitive) == 0 || len(names.Plain) == 0 {
		t.Fatalf("credential_names.json: %v", err)
	}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	check := func(name string, sensitive bool) {
		t.Helper()
		if got := AutoAllowBlocked("ex", name); got != sensitive {
			t.Errorf("AutoAllowBlocked(%q) = %v, want %v", name, got, sensitive)
		}
		if got := AutoAllowKeptName(name); got != sensitive {
			t.Errorf("AutoAllowKeptName(%q) = %v, want %v", name, got, sensitive)
		}
		g := PersistedBatchGrant{Conversation: "main-1", Connector: "ex", Action: name, Resource: "r", Expires: now.Add(time.Minute), Left: 1}
		if got := validPersistedBatchGrant(g, now); got == sensitive {
			t.Errorf("validPersistedBatchGrant(%q) = %v, want %v", name, got, !sensitive)
		}
		m := Manifest{WritePolicies: []WritePolicy{{Action: name, Reversible: true}}}
		if _, got := policyFor(ownerIn("main-1"), Confirm, nil, m, name, json.RawMessage(`{}`)); got == sensitive {
			t.Errorf("policyFor(%q) applies = %v, want %v", name, got, !sensitive)
		}
	}
	for _, name := range names.Sensitive {
		check(name, true)
	}
	for _, name := range names.Plain {
		check(name, false)
	}
}
