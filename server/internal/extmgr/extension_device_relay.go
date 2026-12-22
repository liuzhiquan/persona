package extmgr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/wireids"
)

// extensionDeviceRelayCall handles device.relay.devices, device.relay.call, and device.relay.cancel from extension id.
// Every method requires the exact parameterized scope device.relay:<channel> explicitly granted to the extension
// (HubScopeGranted only; never satisfied by legacy hub_api: true or another channel's grant).
//
// The extension's params select the operation and may ask for an origin binding, but they never identify the
// installation. For targeted calls the manager derives those claims from the live registry record and signs them
// with its authenticated bus-proof key; the hub verifies them before forwarding anything to a device.
func (ps *extensions) extensionDeviceRelayCall(ctx context.Context, id, method string, params json.RawMessage) (any, error) {
	var target struct {
		Channel string `json:"channel"`
	}
	if len(params) == 0 {
		return nil, &rpc.Error{Code: "invalid_params", Message: method + ": params must be a JSON object with channel"}
	}
	if err := json.Unmarshal(params, &target); err != nil {
		return nil, &rpc.Error{Code: "invalid_params", Message: method + ": " + err.Error()}
	}
	if !extension.ValidID(target.Channel) {
		return nil, &rpc.Error{Code: "invalid_params", Message: method + ": invalid channel"}
	}
	scope := extension.ScopeDeviceRelayPrefix + target.Channel
	if ps.reg == nil {
		return nil, deviceRelayScopeError(method, scope)
	}
	snapshot := ps.reg.SnapshotExact(id)
	if snapshot == nil || !snapshot.Record.Enabled || snapshot.Problem != "" || !slices.Contains(snapshot.Record.Granted.Hub, scope) {
		return nil, deviceRelayScopeError(method, scope)
	}
	var hubMethod string
	switch method {
	case "device.relay.devices":
		hubMethod = extwire.HubDeviceRelayDevices
	case "device.relay.call":
		hubMethod = extwire.HubDeviceRelayCall
	case "device.relay.cancel":
		hubMethod = extwire.HubDeviceRelayCancel
	default:
		return nil, &rpc.Error{Code: extension.CodeUnknownMethod, Message: "unknown method " + method}
	}
	if ps.h == nil {
		return nil, &rpc.Error{Code: assistantwire.CodeAssistantOffline, Message: errAssistantOffline.Error()}
	}

	var deviceID wireids.DeviceID
	var bindingRequested bool
	parsedTarget := false
	switch method {
	case "device.relay.call":
		var p wire.DeviceRelayCallParams
		if err := json.Unmarshal(params, &p); err == nil {
			deviceID = wireids.DeviceID(strings.TrimSpace(string(p.DeviceID)))
			bindingRequested = p.OriginBinding != nil
			parsedTarget = deviceID != ""
		}
	case "device.relay.cancel":
		var p wire.DeviceRelayCancelParams
		if err := json.Unmarshal(params, &p); err == nil {
			deviceID = wireids.DeviceID(strings.TrimSpace(string(p.DeviceID)))
			bindingRequested = p.OriginBinding != nil
			parsedTarget = deviceID != ""
		}
	}

	req := struct {
		Extension   wireids.ExtensionID            `json:"extension"`
		Request     json.RawMessage                `json:"request,omitempty"`
		Origin      *wire.DeviceRelayOriginBinding `json:"origin,omitempty"`
		OriginProof string                         `json:"origin_proof,omitempty"`
	}{Extension: wireids.ExtensionID(id), Request: params}

	if parsedTarget {
		record := snapshot.Record
		generation := record.InstalledAt.UTC().Truncate(time.Microsecond).UnixMicro()
		proofKey := ps.h.opts.HubProofKey
		if generation <= 0 || proofKey == "" {
			if bindingRequested {
				return nil, &rpc.Error{Code: "origin_binding_unavailable", Message: method + ": this manager cannot issue an installation origin binding"}
			}
		} else {
			managerID := deviceRelayManagerID(ps.h.opts.ManagerID)
			now := time.Now().UTC()
			origin := &wire.DeviceRelayOriginBinding{
				Version:                extwire.DeviceRelayOriginVersion,
				ManagerID:              wire.DeviceRelayManagerID(managerID),
				InstallationID:         wire.DeviceRelayInstallationID(deviceRelayInstallationID(managerID, record.StorageKey(), generation)),
				InstallationGeneration: generation,
				Channel:                target.Channel,
				DeviceID:               wire.DeviceRelayDeviceID(deviceID),
				Operation:              method,
				Scope:                  scope,
				IssuedAt:               now,
				ExpiresAt:              now.Add(extwire.DeviceRelayOriginTTL),
			}
			req.Origin = origin
			req.OriginProof = extwire.SignDeviceRelayOrigin(proofKey, managerID, id, *origin)
		}
	}

	var out json.RawMessage
	if err := ps.h.callHub(ctx, hubMethod, req, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func deviceRelayScopeError(method, scope string) error {
	data, _ := json.Marshal(map[string]string{"scope": scope})
	return &rpc.Error{Code: extension.CodePermissionDenied, Message: method + ": requires " + scope, Data: data}
}

func deviceRelayManagerID(configured string) string {
	if strings.TrimSpace(configured) == "" {
		return assistantwire.AssistantID
	}
	return strings.TrimSpace(configured)
}

// deviceRelayInstallationID is the phone-visible pseudonym. It deliberately excludes the public extension name:
// it is stable for one installation, differs after uninstall/reinstall, and cannot be claimed by another install.
func deviceRelayInstallationID(managerID, storageKey string, generation int64) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		"persona-device-relay-installation/v1", managerID, storageKey, strconv.FormatInt(generation, 10),
	}, "\x00")))
	return hex.EncodeToString(sum[:])
}
