package healthapi

import (
	"encoding/json"
	"errors"
	"strings"
)

// MaxStateBytes is the hub's bound on a page's opaque state.
const MaxStateBytes = 16 << 10

// ErrInvalidState reports malformed or oversized page state. The root turns it
// into a localized recovery page instead of forwarding it to a feature.
var ErrInvalidState = errors.New("health: invalid page state")

// Route is the area part of a page state. Page keeps the full feature-local
// value (for example "strength.draft") for the feature's own state parser.
type Route struct {
	Area   AreaID
	Page   string
	Legacy bool
}

// Home is the home route.
func Home() Route { return Route{Area: AreaHome, Page: "home"} }

// ParseRoute reads the shared routing field without rejecting fields owned by
// a feature: later slices add their own state fields and must remain compatible.
// Unknown page names return a route whose Area is not Known; the root renders
// the unavailable page for it. Only malformed JSON and oversized state fail.
func ParseRoute(raw string) (Route, error) {
	if raw == "" {
		return Home(), nil
	}
	if len(raw) > MaxStateBytes {
		return Route{}, ErrInvalidState
	}
	var state struct {
		Page string `json:"page"`
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return Route{}, ErrInvalidState
	}
	page := strings.TrimSpace(state.Page)
	if page == "" {
		// The old reserved intake page stored {kind, days, offset, edit} with
		// no page field. Its zero value selected water, so an empty object is
		// part of that compatibility shape too.
		switch state.Kind {
		case "", "water", "protein":
			return Route{Area: AreaIntake, Page: "intake", Legacy: true}, nil
		default:
			return Route{}, ErrInvalidState
		}
	}
	if page == "home" {
		return Home(), nil
	}
	base, _, _ := strings.Cut(page, ".")
	area := AreaID(base)
	switch base {
	case "device", "devices", "tell", "workouts":
		area = AreaDevices
	}
	return Route{Area: area, Page: page}, nil
}

// StateForPage encodes a shared route. Feature-specific fields can be added by
// the feature before it returns a View; this helper is for navigation entries.
func StateForPage(page string) string {
	if page == "" || page == "home" {
		return ""
	}
	raw, err := json.Marshal(struct {
		Page string `json:"page"`
	}{Page: page})
	if err != nil {
		// The only field is a string, so json.Marshal cannot fail.
		return ""
	}
	return string(raw)
}

// StateForArea returns the canonical state that opens an area's root page.
func StateForArea(area AreaID) string {
	if area == AreaHome {
		return ""
	}
	return StateForPage(string(area))
}
