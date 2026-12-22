package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/rpc"
)

type capturedRelayEnvelope struct {
	Extension   string                         `json:"extension"`
	Request     json.RawMessage                `json:"request"`
	Origin      *wire.DeviceRelayOriginBinding `json:"origin"`
	OriginProof string                         `json:"origin_proof"`
}

func TestExtensionDeviceRelayOriginIsDerivedFromInstallation(t *testing.T) {
	const (
		manager = "assistant"
		key     = "relay-test-proof-key"
		scope   = extension.ScopeDeviceRelayPrefix + "health"
	)
	h := newTestManager(t)
	runtime := kbExtensionSpec(t, h, "relay-origin", extension.Permissions{Hub: []string{scope}})
	h.opts.ManagerID = manager
	h.opts.HubProofKey = key
	record := h.extensions.reg.Get("relay-origin")
	installed := time.Unix(1_700_000_000, 123_456_000).UTC()
	record.Record.InstalledAt = installed
	refreshRuntime := func() {
		t.Helper()
		spec, err := h.extensions.specOf(context.Background(), record, &hubExtension{id: "relay-origin"})
		if err != nil {
			t.Fatal(err)
		}
		runtime = spec
	}
	refreshRuntime()

	var envelopes []capturedRelayEnvelope
	th := hubOf(h)
	th.mu.Lock()
	th.app = func(method string, raw json.RawMessage) (any, error) {
		var env capturedRelayEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, err
		}
		envelopes = append(envelopes, env)
		return json.RawMessage(`{"call_id":"dr_origin","device_id":"dev_phone","channel":"health","ok":true}`), nil
	}
	th.mu.Unlock()

	params := json.RawMessage(`{
		"device_id":"dev_phone","channel":"health","call_id":"dr_origin",
		"origin_binding":{"version":1},
		"payload":{"origin_binding":{"manager_id":"attacker","installation_generation":1}}
	}`)
	if _, err := runtime.Handle(context.Background(), "device.relay.call", params); err != nil {
		t.Fatalf("bound call: %v", err)
	}
	if len(envelopes) != 1 {
		t.Fatalf("hub envelopes = %d, want 1", len(envelopes))
	}
	env := envelopes[0]
	if env.Extension != "relay-origin" || env.Origin == nil || env.OriginProof == "" {
		t.Fatalf("missing authenticated envelope: %+v", env)
	}
	origin := *env.Origin
	if origin.ManagerID != manager || origin.Channel != "health" || string(origin.DeviceID) != "dev_phone" ||
		origin.Operation != "device.relay.call" || origin.Scope != scope || origin.Version != 1 {
		t.Fatalf("origin claims do not preserve operation context: %+v", origin)
	}
	wantGeneration := installed.Truncate(time.Microsecond).UnixMicro()
	if origin.InstallationGeneration != wantGeneration || len(origin.InstallationID) != 64 {
		t.Fatalf("installation identity = %q/%d, want 64-char pseudonym/%d", origin.InstallationID, origin.InstallationGeneration, wantGeneration)
	}
	if origin.InstallationID == "relay-origin" || origin.InstallationID == "attacker" {
		t.Fatalf("installation pseudonym leaked or trusted a payload value: %q", origin.InstallationID)
	}
	if !extwire.ValidDeviceRelayOrigin(key, manager, "relay-origin", origin, env.OriginProof) {
		t.Fatal("manager proof does not verify for the authenticated extension")
	}
	if extwire.ValidDeviceRelayOrigin(key, manager, "other-install", origin, env.OriginProof) {
		t.Fatal("proof verified for a different extension")
	}
	var forwarded map[string]any
	if err := json.Unmarshal(env.Request, &forwarded); err != nil {
		t.Fatal(err)
	}
	if forwarded["device_id"] != "dev_phone" {
		t.Fatalf("request was not forwarded verbatim: %s", env.Request)
	}

	// A second installation of the same public id after uninstall/reinstall gets a new generation and pseudonym.
	reinstalled := installed.Add(2 * time.Hour)
	record.Record.InstalledAt = reinstalled
	refreshRuntime()
	if _, err := runtime.Handle(context.Background(), "device.relay.call", params); err != nil {
		t.Fatalf("call after reinstall generation change: %v", err)
	}
	next := envelopes[1].Origin
	if next == nil || next.InstallationGeneration != reinstalled.UnixMicro() || next.InstallationID == origin.InstallationID {
		t.Fatalf("reused old installation identity after reinstall: old=%+v new=%+v", origin, next)
	}
	if extwire.ValidDeviceRelayOrigin(key, manager, "relay-origin", origin, envelopes[0].OriginProof) == false {
		t.Fatal("sanity: original proof should remain self-consistent")
	}

	// Immediate revocation is checked against the live registry before the hub is called.
	before := len(envelopes)
	record.Record.Granted = extension.Permissions{}
	_, err := runtime.Handle(context.Background(), "device.relay.call", params)
	var rpcErr *rpc.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != extension.CodePermissionDenied {
		t.Fatalf("revoked call err = %v, want permission_denied", err)
	}
	if len(envelopes) != before {
		t.Fatal("revoked call reached the hub")
	}
}

func TestExtensionDeviceRelayOriginUnavailableFailsClosedWhenRequested(t *testing.T) {
	const scope = extension.ScopeDeviceRelayPrefix + "health"
	h := newTestManager(t)
	runtime := kbExtensionSpec(t, h, "relay-no-generation", extension.Permissions{Hub: []string{scope}})
	h.opts.HubProofKey = ""
	record := h.extensions.reg.Get("relay-no-generation")
	record.Record.InstalledAt = time.Time{}

	called := false
	th := hubOf(h)
	th.mu.Lock()
	th.app = func(string, json.RawMessage) (any, error) {
		called = true
		return json.RawMessage(`{"call_id":"x","device_id":"d","channel":"health","ok":true}`), nil
	}
	th.mu.Unlock()

	_, err := runtime.Handle(context.Background(), "device.relay.call", json.RawMessage(
		`{"device_id":"dev_phone","channel":"health","origin_binding":{"version":1}}`))
	var rpcErr *rpc.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != "origin_binding_unavailable" {
		t.Fatalf("err = %v, want origin_binding_unavailable", err)
	}
	if called {
		t.Fatal("unverifiable protected request reached the hub")
	}
}
