package extwire

// Manager-authenticated origin claims for targeted device relay calls. The manager signs the installation
// generation and the exact channel/device/operation with the key derived from its bus token; the hub verifies
// them with the live connection's key. Extension params never contain these claims or the proof.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/rpc"
)

// DeviceRelayOriginVersion is the only origin-binding version currently issued and accepted.
const DeviceRelayOriginVersion = 1

// DeviceRelayOriginTTL bounds how long a manager's claim may be used to start the hub side of an operation.
// The hub gives the copy forwarded to the device a lifetime tied to the call deadline instead.
const DeviceRelayOriginTTL = 60 * time.Second

// DeviceRelayCancelOriginTTL is how long a host-origin binding forwarded with a cancel remains valid.
const DeviceRelayCancelOriginTTL = 15 * time.Second

const (
	deviceRelayOriginMACLabel       = "persona-device-relay-origin/v1"
	deviceRelayOriginMaxDeviceBytes = 128
)

// SignDeviceRelayOrigin returns the opaque proof for one manager-signed relay origin.
func SignDeviceRelayOrigin(key, manager, extension string, origin wire.DeviceRelayOriginBinding) string {
	if key == "" {
		return ""
	}
	sig := deviceRelayOriginMAC(key, manager, extension, origin)
	return base64.RawURLEncoding.EncodeToString(sig)
}

// ValidDeviceRelayOrigin reports whether proof matches the manager, extension and every claim field.
func ValidDeviceRelayOrigin(key, manager, extension string, origin wire.DeviceRelayOriginBinding, proof string) bool {
	if key == "" || proof == "" {
		return false
	}
	got, err := base64.RawURLEncoding.DecodeString(proof)
	if err != nil || len(got) != sha256.Size {
		return false
	}
	want := deviceRelayOriginMAC(key, manager, extension, origin)
	return hmac.Equal(got, want)
}

func deviceRelayOriginMAC(key, manager, extension string, origin wire.DeviceRelayOriginBinding) []byte {
	mac := hmac.New(sha256.New, []byte(key))
	parts := [...]string{
		deviceRelayOriginMACLabel,
		manager,
		extension,
		strconv.Itoa(origin.Version),
		string(origin.ManagerID),
		string(origin.InstallationID),
		strconv.FormatInt(origin.InstallationGeneration, 10),
		origin.Channel,
		string(origin.DeviceID),
		origin.Operation,
		origin.Scope,
		strconv.FormatInt(origin.IssuedAt.UTC().UnixNano(), 10),
		strconv.FormatInt(origin.ExpiresAt.UTC().UnixNano(), 10),
	}
	for _, part := range parts {
		_, _ = mac.Write([]byte(strconv.Itoa(len(part))))
		_, _ = mac.Write([]byte{0})
		_, _ = mac.Write([]byte(part))
	}
	return mac.Sum(nil)
}

func relayOriginError(code, message string) *rpc.Error {
	return &rpc.Error{Code: code, Message: message}
}

// VerifyDeviceRelayOrigin authenticates the manager's signed claims. Neither claim nor proof means a legacy manager
// request; a partial or altered origin always fails closed. The extension id is covered by the MAC even though the
// phone sees only the anonymous installation pseudonym.
func VerifyDeviceRelayOrigin(key, from, extID string, origin *wire.DeviceRelayOriginBinding, proof string, now time.Time) (*wire.DeviceRelayOriginBinding, error) {
	if origin == nil && proof == "" {
		return nil, nil
	}
	if origin == nil || proof == "" {
		return nil, relayOriginError("origin_binding_invalid", "incomplete manager origin binding")
	}
	validShape := origin.Version == DeviceRelayOriginVersion &&
		origin.ManagerID != "" && origin.ManagerID == wire.DeviceRelayManagerID(from) &&
		len(origin.InstallationID) >= 32 && len(origin.InstallationID) <= 64 &&
		origin.InstallationGeneration > 0 && ValidDeviceRelayChannel(origin.Channel) &&
		strings.TrimSpace(string(origin.DeviceID)) != "" && len(origin.DeviceID) <= deviceRelayOriginMaxDeviceBytes &&
		(origin.Operation == HubDeviceRelayCall || origin.Operation == HubDeviceRelayCancel) &&
		origin.Scope == ScopeDeviceRelayPrefix+origin.Channel &&
		!origin.IssuedAt.IsZero() && !origin.ExpiresAt.IsZero()
	if !validShape {
		return nil, relayOriginError("origin_binding_invalid", "invalid manager origin binding")
	}
	if !ValidDeviceRelayOrigin(key, from, strings.TrimSpace(extID), *origin, proof) {
		return nil, relayOriginError("origin_binding_invalid", "manager origin proof is not valid")
	}
	if !origin.ExpiresAt.After(now) {
		return nil, relayOriginError("origin_binding_expired", "manager origin binding has expired")
	}
	if origin.ExpiresAt.Sub(origin.IssuedAt) > 2*DeviceRelayOriginTTL ||
		origin.IssuedAt.After(now.Add(ProofWindow)) {
		return nil, relayOriginError("origin_binding_invalid", "manager origin binding lifetime is invalid")
	}
	return origin, nil
}

// CheckDeviceRelayOriginTarget binds signed claims to the exact parsed operation, channel and device.
func CheckDeviceRelayOriginTarget(origin *wire.DeviceRelayOriginBinding, operation, channel, deviceID string) error {
	if origin == nil {
		return nil
	}
	if origin.Operation != operation || origin.Channel != channel || string(origin.DeviceID) != deviceID {
		return relayOriginError("origin_binding_invalid", "origin binding does not match the requested operation, channel, and device")
	}
	return nil
}

func deviceRelayOriginSupported(support *wire.DeviceRelayOriginSupport) bool {
	return support != nil && support.Version == DeviceRelayOriginVersion
}

// AuthorizeDeviceRelayCall decides whether a call must carry an origin and whether the hub may forward one.
func AuthorizeDeviceRelayCall(support *wire.DeviceRelayOriginSupport, request *wire.DeviceRelayOriginRequest, originPresent bool) (bool, error) {
	if request != nil && request.Version != DeviceRelayOriginVersion {
		return false, relayOriginError("origin_binding_unsupported", "requested origin binding version is not supported")
	}
	required := request != nil || (support != nil && support.Required)
	if required && !deviceRelayOriginSupported(support) {
		return false, relayOriginError("origin_binding_unsupported", "target device channel has not negotiated origin binding")
	}
	if required && !originPresent {
		return false, relayOriginError("origin_binding_required", "a verified manager installation origin is required for this protected channel")
	}
	return originPresent && deviceRelayOriginSupported(support), nil
}

// AuthorizeDeviceRelayCancel keeps a bound call's cancellation on the same installation generation and refuses an
// old device that cannot receive a requested cancel binding.
func AuthorizeDeviceRelayCancel(support *wire.DeviceRelayOriginSupport, request *wire.DeviceRelayOriginRequest, pendingBound, originPresent bool) (bool, error) {
	if request != nil && request.Version != DeviceRelayOriginVersion {
		return false, relayOriginError("origin_binding_unsupported", "requested origin binding version is not supported")
	}
	if pendingBound && !originPresent {
		return false, relayOriginError("origin_binding_required", "this relay call belongs to a verified installation generation")
	}
	if request != nil && !deviceRelayOriginSupported(support) {
		return false, relayOriginError("origin_binding_unsupported", "target device channel has not negotiated origin binding")
	}
	return originPresent && deviceRelayOriginSupported(support), nil
}

// BoundDeviceRelayOwner adds the anonymous installation and generation to the hub's call-ownership key.
func BoundDeviceRelayOwner(manager, extID string, origin *wire.DeviceRelayOriginBinding) string {
	key := manager + "\x00" + strings.TrimSpace(extID)
	if origin != nil {
		key += "\x00" + string(origin.InstallationID) + "\x00" + strconv.FormatInt(origin.InstallationGeneration, 10)
	}
	return key
}

// DeviceRelayNegotiatedSupport returns a channel's advertised origin support. Protocol version 2 also negotiates
// version 1, but only an explicit origin_binding object can make binding mandatory.
func DeviceRelayNegotiatedSupport(advertised *wire.DeviceRelayOriginSupport, protocolVersion int) *wire.DeviceRelayOriginSupport {
	if advertised != nil {
		return advertised
	}
	if protocolVersion >= 2 {
		return &wire.DeviceRelayOriginSupport{Version: DeviceRelayOriginVersion}
	}
	return nil
}

// DeviceRelayFrameOrigin gives the phone a fresh host copy whose expiry follows the bounded device operation.
// Opaque payload data never overrides these claims.
func DeviceRelayFrameOrigin(origin *wire.DeviceRelayOriginBinding, ttl time.Duration) *wire.DeviceRelayOriginBinding {
	if origin == nil {
		return nil
	}
	copy := *origin
	now := time.Now().UTC()
	copy.IssuedAt = now
	copy.ExpiresAt = now.Add(ttl)
	return &copy
}

// DeviceRelayFrameOriginWhen omits the binding from a frame when the device did not negotiate it.
func DeviceRelayFrameOriginWhen(origin *wire.DeviceRelayOriginBinding, forward bool, ttl time.Duration) *wire.DeviceRelayOriginBinding {
	if !forward {
		return nil
	}
	return DeviceRelayFrameOrigin(origin, ttl)
}
