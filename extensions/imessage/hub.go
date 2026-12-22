package main

// hub.go is the hub-side connector program of the official imessage package. The no-argument command reads the one
// selected Mac from config, accepts only the declared credential-free grants, resolves its display name through
// machines.status when machines.read was granted, and serves the same connector RPC rules as the built-in Manager.
// Content reads and the Inbox/archive loops live in internal/hubconn.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona-extensions/extensions/imessage/internal/hubconn"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// hubConfig is the package's configuration schema (persona-extension.json "configuration"): one picked Mac id.
type hubConfig struct {
	Machines []string `json:"machines"`
}

var connectorContribution = func() wire.ConnectorItem {
	var m wire.Manifest
	if err := json.Unmarshal(manifest, &m); err != nil {
		panic(err)
	}
	if len(m.Contributes.Connectors) != 1 {
		panic("imessage manifest must declare one connector")
	}
	return m.Contributes.Connectors[0]
}()

// hubProgram returns the ext.Program the no-argument binary serves. The Conn is created in Init because the hub
// handle and initialize payload arrive there; the SDK answers no namespace call before initialize finishes.
func hubProgram() ext.Program {
	var conn *hubconn.Conn
	var watchOnce sync.Once
	var runOnce sync.Once
	var startWatch func()
	var startRun func()
	return ext.Program{
		ID:       about.ID,
		Version:  about.Version,
		Manifest: manifest,
		Init: func(ctx context.Context, in *ext.Init, hub *ext.Hub) (map[string]any, error) {
			var cfg hubConfig
			if in.Info().ID != about.ID || !in.On("connectors", about.ID) || in.Config(&cfg) != nil ||
				len(cfg.Machines) != 1 || strings.TrimSpace(cfg.Machines[0]) == "" {
				return nil, &ext.Error{Code: wire.ErrorCodePermissionDenied, Message: "Messages requires one selected Mac"}
			}
			if len(in.Secrets) != 0 || in.Granted.Secrets != nil || len(in.Granted.Network) != 0 || in.Granted.HubAPI {
				return nil, &ext.Error{Code: wire.ErrorCodePermissionDenied, Message: "Messages accepts no secrets or network access"}
			}
			machineID := cfg.Machines[0]

			zone := time.UTC
			if tz := strings.TrimSpace(in.Hub.Timezone); tz != "" {
				if loc, err := time.LoadLocation(tz); err == nil {
					zone = loc
				}
			}

			// A display name is text only. The host RPC is available after initialize and is used only when the
			// initialize grant includes machines.read. Cache a successful lookup; a transient failure stays on the
			// configured id and a later status check can retry instead of pinning the fallback for the process.
			var nameMu sync.Mutex
			displayName := ""
			name := func() string {
				nameMu.Lock()
				defer nameMu.Unlock()
				if displayName != "" {
					return displayName
				}
				if !slices.Contains(in.Granted.Hub, "machines.read") {
					displayName = machineID
					return displayName
				}
				var machine wire.MachinesStatusResult
				if hub.Call(ctx, "machines.status", wire.MachinesStatusParams{MachineID: machineID}, &machine) == nil &&
					machine.MachineID == machineID && machine.Name != "" {
					displayName = machine.Name
				} else {
					return machineID
				}
				return displayName
			}

			conn = hubconn.New(hubconn.Config{
				Machine: machineID,
				Zone:    zone,
				Now:     time.Now,
				Nodes:   hubconn.HubNodeCaller(hub),
				Name:    name,
				Changed: func(scope string) error {
					return hub.ConnectorChanged(about.ID, scope)
				},
			})
			startWatch = func() { go conn.Watch(ctx) }
			startRun = func() { go conn.Run(ctx) }
			return map[string]any{"connectors": []wire.ConnectorItem{connectorContribution}}, nil
		},
		Namespaces: map[string]ext.Handler{
			"connector": func(ctx context.Context, method string, params json.RawMessage) (any, error) {
				if err := validateManagerTarget(method, params); err != nil {
					return nil, err
				}

				switch method {
				case "status":
					conn.Check(ctx)
					runOnce.Do(startRun)
					result, err := conn.Handle(ctx, method, params)
					if err == nil && conn.Status(ctx).State == hubconn.StateOK {
						watchOnce.Do(startWatch)
					}
					return result, err
				case "machines.online":
					var p wire.ConnectorMachineParams
					if err := json.Unmarshal(params, &p); err != nil {
						return nil, &ext.Error{Code: "invalid_params", Message: "machines.online: " + err.Error()}
					}
					if p.Machine == conn.Machine() {
						conn.Check(ctx)
						runOnce.Do(startRun)
						if conn.Status(ctx).State == hubconn.StateOK {
							started := false
							watchOnce.Do(func() {
								started = true
								startWatch()
							})
							if !started {
								conn.WakeWatch()
							}
							// The host caches status and archive state. Ask it to refresh even when the newest
							// conversation did not move.
							conn.NotifyChanged(wire.ConnectorScopeChats)
						}
					}
					return ext.Empty{}, nil
				default:
					return conn.Handle(ctx, method, params)
				}
			},
		},
	}
}

// validateManagerTarget binds every RPC to this one contribution. The catalog source is a lookup key, and only
// machines.online may name a machine; no call can redirect an archive read to another source or Mac.
func validateManagerTarget(method string, params json.RawMessage) error {
	var target struct{ Contribution, Source, Machine string }
	if err := json.Unmarshal(params, &target); err != nil {
		return ext.Unsupported("invalid parameters")
	}
	if target.Contribution != about.ID {
		return ext.NoContribution(target.Contribution)
	}
	if (target.Source != "" && method != "catalog.call") ||
		(target.Machine != "" && method != "machines.online") {
		return &ext.Error{Code: wire.ErrorCodePermissionDenied, Message: "unexpected source or machine"}
	}
	return nil
}
