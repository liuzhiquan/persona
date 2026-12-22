// Package livecalls is the calls going on now on the owner's devices (#21320, docs/assistant/voice.md "Calls going
// on now"): the registry of which device a call is on, the conversation it talks in and since when, its routes (the
// list, the voice extension's reports and ends, another device's end) and the review meeting's call that the urgent
// calls register. It moved out of the root package as one component (docs/server/architecture.md "The assistant root
// package"): it reaches the rest of the assistant only through its Host, and the root reaches it only through its
// exported names.
//
//persona:layer application
package livecalls

import (
	"context"

	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

// Host is what the calls going on now take from the rest of the assistant: the platform's base (the hub's
// devices.describe through AppCall) and its routes, and the apps' message that the list changed
// (docs/server/architecture.md "The assistant root package"). The root's livecalls_wire.go implements it.
type Host interface {
	platform.Base
	platform.Routes

	// BroadcastLiveCalls tells the apps the list of calls changed (the live_calls message); end names the calls
	// another device asked to end, so the device each is on hangs up.
	BroadcastLiveCalls(ctx context.Context, end ...assistantwire.LiveCallID)
}

// Component is the calls going on now. Its one state is the registry, which the assistant keeps across its uses, so
// the root makes one on each use.
type Component struct {
	host  Host
	calls *Calls
}

// New is the calls going on now on h, keeping them in calls.
func New(h Host, calls *Calls) *Component { return &Component{host: h, calls: calls} }

// NewWired builds the component over the shared base and routes and the root's broadcast function, so the root needs
// no adapter type of its own. admitD3, when non-nil, reports whether the writer lease still admits a D3 write.
func NewWired(base platform.Base, routes platform.Routes, broadcast func(context.Context, ...assistantwire.LiveCallID), calls *Calls, admitD3 func() bool) *Component {
	calls.SetD3Admit(admitD3)
	return New(wiredHost{Base: base, Routes: routes, broadcast: broadcast}, calls)
}

type wiredHost struct {
	platform.Base
	platform.Routes
	broadcast func(context.Context, ...assistantwire.LiveCallID)
}

func (h wiredHost) BroadcastLiveCalls(ctx context.Context, end ...assistantwire.LiveCallID) {
	h.broadcast(ctx, end...)
}
