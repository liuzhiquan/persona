package extwire

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/rpc"
)

const relayOriginPolicyTestKey = "device-relay-origin-policy-test-key"

func relayPolicyTestOrigin(manager, channel, device, operation string, generation int64, now time.Time) wire.DeviceRelayOriginBinding {
	return wire.DeviceRelayOriginBinding{
		Version:                DeviceRelayOriginVersion,
		ManagerID:              wire.DeviceRelayManagerID(manager),
		InstallationID:         wire.DeviceRelayInstallationID(fmt.Sprintf("%064x", generation)),
		InstallationGeneration: generation,
		Channel:                channel,
		DeviceID:               wire.DeviceRelayDeviceID(device),
		Operation:              operation,
		Scope:                  ScopeDeviceRelayPrefix + channel,
		IssuedAt:               now,
		ExpiresAt:              now.Add(DeviceRelayOriginTTL),
	}
}

func signRelayPolicyTestOrigin(manager, extension string, origin wire.DeviceRelayOriginBinding) string {
	return SignDeviceRelayOrigin(relayOriginPolicyTestKey, manager, extension, origin)
}

func requireRelayOriginCode(t *testing.T, err error, code string) {
	t.Helper()
	var rpcErr *rpc.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
}

func TestVerifyDeviceRelayOriginRejectsForgeryAndMismatch(t *testing.T) {
	now := time.Now().UTC()
	origin := relayPolicyTestOrigin("mgr-a", "health", "dev_phone", HubDeviceRelayCall, 42, now)
	proof := signRelayPolicyTestOrigin("mgr-a", "ext-a", origin)

	verified, err := VerifyDeviceRelayOrigin(relayOriginPolicyTestKey, "mgr-a", "ext-a", &origin, proof, now)
	if err != nil || verified == nil {
		t.Fatalf("valid origin: %+v, %v", verified, err)
	}
	if _, err := VerifyDeviceRelayOrigin(relayOriginPolicyTestKey, "mgr-a", "ext-b", &origin, proof, now); err == nil {
		t.Fatal("proof accepted for another extension")
	}
	if _, err := VerifyDeviceRelayOrigin(relayOriginPolicyTestKey, "mgr-a", "ext-a", &origin, "forged", now); err == nil {
		t.Fatal("forged proof accepted")
	}
	if _, err := VerifyDeviceRelayOrigin(relayOriginPolicyTestKey, "mgr-a", "ext-a", nil, proof, now); err == nil {
		t.Fatal("proof without claims accepted")
	}
	wrongManager := origin
	wrongManager.ManagerID = "mgr-b"
	if _, err := VerifyDeviceRelayOrigin(relayOriginPolicyTestKey, "mgr-a", "ext-a", &wrongManager, proof, now); err == nil {
		t.Fatal("manager mismatch accepted")
	}
	tampered := origin
	tampered.DeviceID = "dev_other"
	if _, err := VerifyDeviceRelayOrigin(relayOriginPolicyTestKey, "mgr-a", "ext-a", &tampered, proof, now); err == nil {
		t.Fatal("tampered device accepted")
	}
	expired := relayPolicyTestOrigin("mgr-a", "health", "dev_phone", HubDeviceRelayCall, 43, now.Add(-2*time.Minute))
	expiredProof := signRelayPolicyTestOrigin("mgr-a", "ext-a", expired)
	if _, err := VerifyDeviceRelayOrigin(relayOriginPolicyTestKey, "mgr-a", "ext-a", &expired, expiredProof, now); err == nil {
		t.Fatal("expired origin accepted")
	} else {
		requireRelayOriginCode(t, err, "origin_binding_expired")
	}

	if err := CheckDeviceRelayOriginTarget(&origin, HubDeviceRelayCall, "health", "dev_phone"); err != nil {
		t.Fatalf("matching target: %v", err)
	}
	for _, bad := range []struct {
		operation, channel, device string
	}{
		{HubDeviceRelayCancel, "health", "dev_phone"},
		{HubDeviceRelayCall, "other", "dev_phone"},
		{HubDeviceRelayCall, "health", "dev_other"},
	} {
		if err := CheckDeviceRelayOriginTarget(&origin, bad.operation, bad.channel, bad.device); err == nil {
			t.Fatalf("confused target accepted: %+v", bad)
		}
	}
}

func TestAuthorizeDeviceRelayNegotiationFailsClosed(t *testing.T) {
	v1 := &wire.DeviceRelayOriginSupport{Version: 1}
	required := &wire.DeviceRelayOriginSupport{Version: 1, Required: true}
	request := &wire.DeviceRelayOriginRequest{Version: 1}

	forward, err := AuthorizeDeviceRelayCall(nil, nil, false)
	if err != nil || forward {
		t.Fatalf("legacy optional call: forward=%v err=%v", forward, err)
	}
	forward, err = AuthorizeDeviceRelayCall(v1, nil, true)
	if err != nil || !forward {
		t.Fatalf("supported automatic binding: forward=%v err=%v", forward, err)
	}
	if _, err := AuthorizeDeviceRelayCall(nil, request, true); err == nil {
		t.Fatal("old device accepted an explicit binding request")
	} else {
		requireRelayOriginCode(t, err, "origin_binding_unsupported")
	}
	if _, err := AuthorizeDeviceRelayCall(v1, request, false); err == nil {
		t.Fatal("requested binding accepted without manager origin")
	} else {
		requireRelayOriginCode(t, err, "origin_binding_required")
	}
	if _, err := AuthorizeDeviceRelayCall(required, nil, false); err == nil {
		t.Fatal("required channel accepted a legacy request")
	} else {
		requireRelayOriginCode(t, err, "origin_binding_required")
	}
	if _, err := AuthorizeDeviceRelayCall(&wire.DeviceRelayOriginSupport{Version: 2, Required: true}, nil, false); err == nil {
		t.Fatal("unsupported required version was not rejected")
	} else {
		requireRelayOriginCode(t, err, "origin_binding_unsupported")
	}
	if _, err := AuthorizeDeviceRelayCall(v1, &wire.DeviceRelayOriginRequest{Version: 2}, true); err == nil {
		t.Fatal("unsupported request version accepted")
	} else {
		requireRelayOriginCode(t, err, "origin_binding_unsupported")
	}

	if _, err := AuthorizeDeviceRelayCancel(v1, nil, true, false); err == nil {
		t.Fatal("bound call accepted an unbound cancel")
	} else {
		requireRelayOriginCode(t, err, "origin_binding_required")
	}
	if _, err := AuthorizeDeviceRelayCancel(nil, request, false, true); err == nil {
		t.Fatal("cancel binding request accepted from an old device")
	} else {
		requireRelayOriginCode(t, err, "origin_binding_unsupported")
	}
	forward, err = AuthorizeDeviceRelayCancel(v1, request, true, true)
	if err != nil || !forward {
		t.Fatalf("same-generation cancel: forward=%v err=%v", forward, err)
	}
}

func TestBoundDeviceRelayOwnerSeparatesInstallGenerations(t *testing.T) {
	now := time.Now().UTC()
	first := relayPolicyTestOrigin("mgr-a", "health", "dev_phone", HubDeviceRelayCall, 9, now)
	second := first
	second.InstallationGeneration = 10
	second.InstallationID = wire.DeviceRelayInstallationID(fmt.Sprintf("%064x", 10))

	legacy := BoundDeviceRelayOwner("mgr-a", "ext-a", nil)
	if legacy == BoundDeviceRelayOwner("mgr-a", "ext-a", &first) {
		t.Fatal("bound and legacy ownership keys are identical")
	}
	if BoundDeviceRelayOwner("mgr-a", "ext-a", &first) == BoundDeviceRelayOwner("mgr-a", "ext-a", &second) {
		t.Fatal("reinstall generation inherited the previous call owner key")
	}
	copy := DeviceRelayFrameOrigin(&first, time.Second)
	if copy == &first || copy.InstallationID != first.InstallationID || copy.DeviceID != first.DeviceID {
		t.Fatalf("frame origin changed identity: %+v", copy)
	}
	if !copy.ExpiresAt.After(copy.IssuedAt) {
		t.Fatal("frame origin has no bounded lifetime")
	}
}
