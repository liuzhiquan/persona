// Package program serves Mail over the same process protocol in personad and the market package.
//
//persona:layer application
package program

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"

	portable "github.com/nwverse/persona-extensions/extensions/mail/internal/mail"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/mailwire"
	"github.com/nwverse/persona/sdk/go/wire"
)

const id = "mail"

func Run(ctx context.Context, manifest []byte) error {
	return ext.Serve(ctx, os.Stdin, os.Stdout, New(manifest))
}

// New builds the Mail program. manifest is the packaged extension manifest
// embedded by the module root, so there is only one persona-extension.json.
func New(rawManifest []byte) ext.Program {
	return newProgram(rawManifest, openMethods)
}

type methodsOpener func(context.Context, *ext.Hub, []byte) (ext.Handler, error)

func newProgram(rawManifest []byte, open methodsOpener) ext.Program {
	var manifest wire.Manifest
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		panic(err)
	}
	var dispatch ext.Handler
	var drain ext.DrainGate
	return ext.Program{
		ID: id, Version: manifest.Version, Manifest: rawManifest,
		Drain: drain.Handler(),
		Init: func(ctx context.Context, in *ext.Init, hub *ext.Hub) (map[string]any, error) {
			drain.Enable(in != nil && slices.Contains(in.Hub.Capabilities, wire.HubCapabilityExtensionDrain))
			if in.Info().ID != id || !in.On("connectors", id) {
				return nil, ext.NoContribution(id)
			}
			// The host binds credential access to an initialized run. Load on
			// the first connector request, after initialize has returned.
			var mu sync.Mutex
			var methods ext.Handler
			dispatch = func(call context.Context, method string, raw json.RawMessage) (any, error) {
				mu.Lock()
				if methods == nil {
					var err error
					methods, err = open(ctx, hub, rawManifest)
					if err != nil {
						mu.Unlock()
						return nil, err
					}
				}
				handle := methods
				mu.Unlock()
				return handle(call, method, raw)
			}
			return map[string]any{"connectors": manifest.Contributes.Connectors}, nil
		},
		Namespaces: map[string]ext.Handler{ext.ConnectorNamespace: func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
			finish, ok := drain.Begin()
			if !ok {
				return nil, errors.New("mail is draining for package replacement")
			}
			defer finish()
			return dispatch(ctx, method, raw)
		}},
	}
}

// Only the initial load reads the account table. Subsequent operations see
// the committed snapshot in Service. No credentials go to generic storage.
type records struct {
	hub  *ext.Hub
	rows []mailwire.AccountRow
}

func (r *records) MailAccounts(context.Context) ([]AccountRow, error) { return r.rows, nil }

func (r *records) ReplaceMailAccounts(ctx context.Context, rows []AccountRow) error {
	return r.hub.Call(ctx, "mailstore.replace", rows, nil)
}

func (r *records) Setting(ctx context.Context, key string, out any) (bool, error) {
	if key != microsoftClientSetting {
		return false, errors.New("unknown mail setting")
	}
	var v mailwire.ClientSetting
	if err := r.hub.Call(ctx, "mailstore.microsoft", wire.Empty{}, &v); err != nil {
		return false, err
	}
	out.(*portable.SealedSetting).Enc = v.Enc
	return v.Found, nil
}

func (r *records) PutSetting(ctx context.Context, key string, v any) error {
	if key != microsoftClientSetting {
		return errors.New("unknown mail setting")
	}
	return r.hub.Call(ctx, "mailstore.microsoft.set", v, nil)
}

func openMethods(ctx context.Context, hub *ext.Hub, rawManifest []byte) (ext.Handler, error) {
	var snapshot mailwire.AccountSnapshot
	if err := hub.Call(ctx, "mailstore.load", wire.Empty{}, &snapshot); err != nil {
		return nil, err
	}
	cfg := snapshot.Config
	box, err := newBox(cfg.Key)
	if err != nil {
		return nil, err
	}
	store := &records{hub: hub, rows: snapshot.Rows}
	s, err := Open("", store, box)
	store.rows = nil
	if err != nil {
		return nil, err
	}
	s.SetGoogleClientID(cfg.GoogleClientID.String())
	s.SetMicrosoft(cfg.MicrosoftClientID.String(), cfg.MicrosoftRedirect)
	if err := s.SetGoogleProxy(cfg.GoogleProxy); err != nil {
		s.Close()
		return nil, err
	}
	context.AfterFunc(ctx, func() { s.Close() })
	return s.Methods(rawManifest), nil
}
