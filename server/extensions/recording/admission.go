package recordingext

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
)

// errDraining reports a write refused because the extension is draining.
var errDraining = errors.New("recording extension is draining")

// isAudioSocketPath reports whether path is the phone audio WebSocket route.
func isAudioSocketPath(path string) bool {
	return strings.HasPrefix(path, recordingAPIPrefix+"/") && strings.HasSuffix(path, "/audio")
}

// admissionGate is the recording extension's single write/stream admission
// boundary. Once quiesced no new unit is admitted; in-flight units converge and
// an idle channel wakes drain without polling. Resume reopens admission after a
// canceled or timed-out drain.
type admissionGate struct {
	mu        sync.Mutex
	quiescing bool
	active    int
	idle      chan struct{}
}

// admit registers one unit of work or fails while quiescing.
func (g *admissionGate) admit() (func(), error) {
	g.mu.Lock()
	if g.quiescing {
		g.mu.Unlock()
		return nil, errDraining
	}
	g.active++
	if g.active == 1 {
		g.idle = make(chan struct{})
	}
	g.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			g.active--
			if g.active == 0 && g.idle != nil {
				close(g.idle)
				g.idle = nil
			}
			g.mu.Unlock()
		})
	}, nil
}

func (g *admissionGate) beginQuiesce() {
	g.mu.Lock()
	g.quiescing = true
	g.mu.Unlock()
}

func (g *admissionGate) resume() {
	g.mu.Lock()
	g.quiescing = false
	g.mu.Unlock()
}

func (g *admissionGate) quiescingNow() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.quiescing
}

func (g *admissionGate) status() (quiescing bool, active int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.quiescing, g.active
}

func (g *admissionGate) drain(ctx context.Context) error {
	g.mu.Lock()
	if g.active == 0 {
		g.mu.Unlock()
		return nil
	}
	idle := g.idle
	g.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// withAdmission wraps a handler so mutating requests and controlled streams
// are admitted; plain reads during drain are still allowed.
func (a *recordingAPI) withAdmission(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !needsAdmission(r) {
			next.ServeHTTP(w, r)
			return
		}
		release, err := a.app.gate.admit()
		if err != nil {
			writeAPIError(w, http.StatusServiceUnavailable, "recording_draining", "recording extension is draining")
			return
		}
		defer release()
		next.ServeHTTP(w, r)
	})
}

// needsAdmission reports whether a request mutates state or opens a controlled
// stream. GET /{id}/live, GET /{id}/audio handshake inspection and undeclared
// reads are not admitted; the audio WebSocket upgrade is a stream and waits for
// the socket to close.
func needsAdmission(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		// The audio socket is a long-lived stream; other GETs are reads.
		return isAudioSocketPath(r.URL.Path)
	default:
		return true
	}
}
