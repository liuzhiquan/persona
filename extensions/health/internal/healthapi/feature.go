// Package healthapi contains the private contracts shared by the Health package
// root and its feature slices. It is not a host or marketplace API: only packages
// inside extensions/health may import it, and its shapes may change when the
// integration sheet wires the real hosts.
//
//persona:layer contract
package healthapi

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Clock is the shared time source. Feature constructors take it so tests and
// replay checks never depend on the wall clock.
type Clock interface {
	Now() time.Time
}

// SystemClock reads the real wall clock.
type SystemClock struct{}

// Now returns the current local time.
func (SystemClock) Now() time.Time { return time.Now() }

// AreaID is one Health home area. The root owns the canonical order and the
// localized title; a feature slice owns the behavior behind its area.
type AreaID string

const (
	// AreaHome is the declarative home itself, not a registered feature.
	AreaHome AreaID = "home"
	// AreaIntake covers water, protein, items and reminders (the I slice).
	AreaIntake AreaID = "intake"
	// AreaStrength covers sets, workouts, catalogs and reports (the S slice).
	AreaStrength AreaID = "strength"
	// AreaActivity covers activity and trend summaries. A later slice may own it.
	AreaActivity AreaID = "activity"
	// AreaArchive covers raw samples, import batches and change history (the A slice).
	AreaArchive AreaID = "archive"
	// AreaDevices covers phone transport, told entries and workout receipts (the E slice).
	AreaDevices AreaID = "devices"
)

// areaOrder is the order the old Health catalog presented, with archive and
// device status added after it. Keep it stable unless the owner changes it.
var areaOrder = []AreaID{
	AreaIntake,
	AreaStrength,
	AreaActivity,
	AreaArchive,
	AreaDevices,
}

// Areas returns a copy of the canonical home order.
func Areas() []AreaID { return append([]AreaID(nil), areaOrder...) }

// Known reports whether id is a routable non-home area.
func (a AreaID) Known() bool {
	for _, candidate := range areaOrder {
		if a == candidate {
			return true
		}
	}
	return false
}

// Capability names a verified facility a write action needs. These are
// package-private decisions, not hub permission scopes: never put one in
// persona-extension.json or ask the hub for a permission with the same name.
type Capability string

const (
	CapabilityIntakeWrite   Capability = "intake.write"
	CapabilityStrengthWrite Capability = "strength.write"
	CapabilityArchiveWrite  Capability = "archive.write"
	CapabilityDeviceWrite   Capability = "device.write"
)

// Access fails closed. The integration sheet constructs it from actual host
// capability checks and the current installation binding; NoAccess is the
// production default until those checks exist.
type Access interface {
	Allows(Capability) bool
}

// AccessFunc adapts a function to Access.
type AccessFunc func(Capability) bool

// Allows reports whether c is allowed. A nil function allows nothing.
func (f AccessFunc) Allows(c Capability) bool { return f != nil && f(c) }

// NoAccess denies every private write capability.
var NoAccess Access = AccessFunc(nil)

// StatusRequest is the localized home-status request.
type StatusRequest struct {
	// Locale is one of en, ja or zh-Hans, already normalized by the root.
	Locale string
	// Now is the root's clock reading for this render.
	Now time.Time
	// Access is the same fail-closed set used by the action write gate.
	Access Access
}

// Can reports whether capability is allowed for this status render.
func (r StatusRequest) Can(capability Capability) bool {
	return r.Access != nil && r.Access.Allows(capability)
}

// Status is an area's safe summary for the home page. Value and Detail are
// localized, short and derived from the minimum data needed for the row. They
// must never contain raw samples, notes, credentials, file paths or device
// identifiers. When Ready is false, an empty Value makes the root show a
// neutral unavailable label rather than a zero: missing access is not zero.
type Status struct {
	Ready  bool
	Value  string
	Detail string
}

// StatusProvider supplies an area's home summary. Returning an error makes the
// root show that area as unavailable without failing the rest of the home.
type StatusProvider interface {
	HealthStatus(context.Context, StatusRequest) (Status, error)
}

// PageRequest is the normalized UI request plus this run's private Access.
// Pages use Can while drawing to omit write controls the host cannot support;
// the root checks the same Access again before forwarding a reported write.
type PageRequest struct {
	*ext.UIRequest
	Access Access
}

// Can reports whether capability is allowed for this page render or action.
func (r PageRequest) Can(capability Capability) bool {
	return r.Access != nil && r.Access.Allows(capability)
}

// Page is one feature-owned full page. State routing and locale normalization
// happen in the root; the page receives the original request with a normalized
// Locale and must keep its own state below the wire limit.
type Page interface {
	Render(context.Context, PageRequest) (*wire.View, error)
	Action(context.Context, PageRequest) (*wire.ActionResult, error)
}

// WritePage is implemented by pages that can mutate records. The root calls
// WriteCapability before forwarding an action. If it reports a capability, the
// action is forwarded only when Access allows it. Navigation, opening editors
// and other read-only actions must report ok=false. A page that does not
// implement this interface is treated as read-only.
type WritePage interface {
	Page
	WriteCapability(action string) (Capability, bool)
}

// Feature registers one area's optional home status and page. Either may be
// nil: a status-only area is visible but not tappable, and a page-only area is
// tappable with the root's generic status.
type Feature struct {
	Area   AreaID
	Page   Page
	Status StatusProvider
}

// ErrDuplicateArea reports a second registration for the same area.
var ErrDuplicateArea = errors.New("health: area already registered")

// Registry holds the features compiled into this process. It is safe for
// concurrent reads after startup registration.
type Registry struct {
	features map[AreaID]Feature
}

// NewRegistry returns an empty feature registry.
func NewRegistry() *Registry { return &Registry{features: make(map[AreaID]Feature)} }

// Register adds one feature. It rejects home, unknown and duplicate areas so a
// typo cannot silently create an unreachable route.
func (r *Registry) Register(feature Feature) error {
	if !feature.Area.Known() {
		return fmt.Errorf("health: unknown area %q", feature.Area)
	}
	if r.features == nil {
		r.features = make(map[AreaID]Feature)
	}
	if _, exists := r.features[feature.Area]; exists {
		return fmt.Errorf("%w: %s", ErrDuplicateArea, feature.Area)
	}
	r.features[feature.Area] = feature
	return nil
}

// Feature returns the registered feature for area.
func (r *Registry) Feature(area AreaID) (Feature, bool) {
	if r == nil {
		return Feature{}, false
	}
	feature, ok := r.features[area]
	return feature, ok
}
