// Package recordingext is the recording standard extension's composition
// root. Both the standalone binary and personad's built-in subcommand enter
// through the same ext.Main program. Initialization builds the authenticated
// KB, session, audio and transcription clients before any business route is
// admitted; the SDK owns liveness and process-wide HTTP shutdown.
//
//persona:layer application
package recordingext

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	extensionID         = "recording"
	extensionVersion    = "0.1.0"
	captureTokenEnv     = "PERSONA_RECORDING_CAPTURE_TOKEN"
	recordingAPIPrefix  = "/api/v1/recordings"
	authorizationScheme = "Bearer "
)

// Manifest is the embedded extension manifest, shared by both entrypoints.
//
//go:embed manifest.json
var Manifest []byte

// Program builds the recording extension program.
func Program() ext.Program {
	gateway := newRecordingGateway()
	return ext.Program{
		ID:       extensionID,
		Version:  extensionVersion,
		Manifest: Manifest,
		HTTP:     gateway,
		Init:     gateway.init,
		Drain:    gateway.drainRPC,
		Namespaces: map[string]ext.Handler{
			"kb": func(ctx context.Context, method string, params json.RawMessage) (any, error) {
				if method != "changed" {
					return nil, ext.UnknownMethod(method)
				}
				if app := gateway.app.Load(); app != nil {
					app.background.wakeUp()
					app.final.kick()
					var ev wire.KBChangedEvent
					if json.Unmarshal(params, &ev) == nil && ev.Kind == "recordings" && ev.ID != "" {
						checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hostEventWait)
						app.checkPhoneStopped(checkCtx, ev.ID)
						cancel()
					}
				}
				return struct{}{}, nil
			},
		},
	}
}

type recordingGateway struct {
	app   atomic.Pointer[runtimeApp]
	token string
}

func newRecordingGateway() *recordingGateway {
	return &recordingGateway{token: os.Getenv(captureTokenEnv)}
}

// newHTTPHandler retains the composition root's plain handler constructor for
// focused socket tests. Production uses the same gateway through Program.
func newHTTPHandler() http.Handler { return newRecordingGateway() }

func (g *recordingGateway) init(ctx context.Context, _ *ext.Init, hub *ext.Hub) (map[string]any, error) {
	app, err := newRuntimeApp(hub, g.token)
	if err != nil {
		return nil, err
	}
	g.app.Store(app)
	app.background.start(ctx)
	app.final.start(ctx)
	return nil, nil
}

func (g *recordingGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if isCapturePath(r.URL.Path) {
		app := g.app.Load()
		if app == nil {
			writeGatewayError(w, http.StatusServiceUnavailable, "recording_not_ready", "recording extension is initializing")
			return
		}
		if !validBearer(r.Header.Get("Authorization"), g.token) {
			writeGatewayError(w, http.StatusUnauthorized, "unauthorized", "a valid recording capture token is required")
			return
		}
		app.capture.Handler().ServeHTTP(w, r)
		return
	}
	if isRecordingAPIPath(r.URL.Path) {
		app := g.app.Load()
		if app == nil {
			writeGatewayError(w, http.StatusServiceUnavailable, "recording_not_ready", "recording extension is initializing")
			return
		}
		if !validBearer(r.Header.Get("Authorization"), g.token) {
			writeGatewayError(w, http.StatusUnauthorized, "unauthorized", "a valid recording API credential is required")
			return
		}
		role, ok := recordingRoleHeader(r)
		if !ok || (role != "" && role != "full" && !(role == "extension" && isMinutesTodosPath(r))) {
			writeGatewayError(w, http.StatusForbidden, "forbidden", "full recording credentials are required")
			return
		}
		app.api.ServeHTTP(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"code":"recording_http_not_declared","error":"recording_http_not_declared"}`))
}

// recordingRoleHeader reads the single X-Persona-Role value the Manager sets.
// Missing is allowed for direct tests; multiple values, blanks and any other
// role are refused here (minutes/todos may additionally accept extension).
func recordingRoleHeader(r *http.Request) (string, bool) {
	total := 0
	raw := ""
	for key, vals := range r.Header {
		if !strings.EqualFold(key, "X-Persona-Role") {
			continue
		}
		total += len(vals)
		if len(vals) == 1 {
			raw = vals[0]
		}
	}
	if total == 0 {
		return "", true
	}
	if total != 1 {
		return "", false
	}
	role := strings.TrimSpace(raw)
	if role == "" {
		return "", false
	}
	return role, true
}

func isMinutesTodosPath(r *http.Request) bool {
	return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, recordingAPIPrefix+"/") &&
		strings.HasSuffix(r.URL.Path, "/minutes/todos")
}

func isCapturePath(path string) bool {
	return path == "/capture" || strings.HasPrefix(path, "/capture/")
}

func isRecordingAPIPath(path string) bool {
	return path == recordingAPIPrefix || strings.HasPrefix(path, recordingAPIPrefix+"/")
}

func validBearer(header, token string) bool {
	if token == "" || !strings.HasPrefix(header, authorizationScheme) {
		return false
	}
	got := strings.TrimPrefix(header, authorizationScheme)
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

type gatewayError struct {
	Code    string `json:"code"`
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeGatewayError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = writeJSONValue(w, gatewayError{Code: code, Error: code, Message: message})
}

func (g *recordingGateway) drainRPC(ctx context.Context, req wire.DrainParams) (wire.DrainResult, error) {
	app := g.app.Load()
	if app == nil {
		return wire.DrainResult{}, errors.New("recording extension is not ready")
	}
	switch req.Action {
	case wire.DrainActionStatus:
		return app.drainStatus(), nil
	case wire.DrainActionResume:
		app.resumeAdmission()
		result := app.drainStatus()
		result.Resumed = true
		return result, nil
	case wire.DrainActionDrain:
		if req.TimeoutMS > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutMS)*time.Millisecond)
			defer cancel()
		}
		if app.capture != nil {
			app.capture.BeginQuiesce()
		}
		app.gate.beginQuiesce()
		var backgroundErr, finalErr, captureErr error
		if app.background != nil {
			backgroundErr = app.background.drain(ctx)
		}
		finalErr = app.final.drain(ctx)
		gateErr := app.gate.drain(ctx)
		if app.capture != nil {
			captureErr = app.capture.Drain(ctx)
		}
		drainErr := errors.Join(backgroundErr, finalErr, gateErr, captureErr)
		result := app.drainStatus()
		if drainErr != nil || ctx.Err() != nil {
			// A canceled or timed-out drain reopens admission on the same
			// instance and the next scan picks up whatever remained.
			app.resumeAdmission()
			result = app.drainStatus()
			result.Drained = false
			if drainErr == nil {
				drainErr = ctx.Err()
			}
			return result, drainErr
		}
		result.Drained = result.SafeToCutover
		return result, nil
	default:
		return wire.DrainResult{}, ext.UnknownMethod("drain:" + string(req.Action))
	}
}

// manifestProbeRequested reports the read-only argv used by both entries.
func manifestProbeRequested() bool {
	return len(os.Args) > 1 && os.Args[1] == "manifest"
}

// Run is the built-in personad recording subcommand.
func Run(_ context.Context, _ string) error {
	if !manifestProbeRequested() && ext.Env().Socket == "" {
		return errors.New("recording extension: PERSONA_EXTENSION_SOCKET is required when runtime.http is enabled")
	}
	ext.Main(Program())
	return nil
}
