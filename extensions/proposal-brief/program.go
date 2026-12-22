// Command proposal-brief wires the brief extension program and its built-in entry point.
//
//persona:layer application
package main

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Program wires the real brief handler into the outbound namespace. The hub is
// delivered during initialize and satisfies the engine's model-completer seam;
// before initialization the engine runs with no model and fails open.
func Program() ext.Program {
	h := newBriefHandler()
	return ext.Program{
		ID:       extensionID,
		Version:  extensionVersion,
		Manifest: manifest,
		Drain:    h.engine.drain.Handler(),
		Init: func(_ context.Context, init *ext.Init, hub *ext.Hub) (map[string]any, error) {
			h.engine.drain.Enable(init != nil && slices.Contains(init.Hub.Capabilities, wire.HubCapabilityExtensionDrain))
			h.engine.complete = hub
			return nil, nil
		},
		Namespaces: map[string]ext.Handler{
			ext.OutboundNamespace: ext.Methods{
				"prepare": ext.Method(h.Prepare),
				// Observe answers no result; ext.Method still expects a value.
				"observe": ext.Method(func(ctx context.Context, p wire.OutboundObserveParams) (ext.Empty, error) {
					return ext.Empty{}, h.Observe(ctx, p)
				}),
			}.For(extensionID),
		},
	}
}

// Run is the built-in subcommand entry (personad proposal-brief). It serves the
// same program as the standalone binary; ext.Main also answers the manifest
// probe the host sends before spawning the process.
func Run(ctx context.Context, _ string) error {
	if len(os.Args) > 1 && os.Args[1] == "manifest" {
		_, err := os.Stdout.Write(manifest)
		return err
	}
	if err := ext.Serve(ctx, os.Stdin, os.Stdout, Program()); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}
