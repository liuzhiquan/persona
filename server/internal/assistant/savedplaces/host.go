// Package savedplaces is the user's saved places (docs/apple/phone-tools.md "Saved places", #1598): the places the user
// names (home, the office) with their coordinates and reminder radius, kept in the manager's settings, the routes under
// /api/v1/assistant/places that the app adds, changes and deletes them with, and the list_places and save_place tools
// the assistant reads and saves them with. It moved out of the root package as one component
// (docs/server/architecture.md "The assistant root package"): it takes only the store accessor it needs, keeps its own
// write lock and registers its HTTP routes and tools through kernel/seam.
//
//persona:layer application
package savedplaces

import (
	"sync"

	"github.com/nwverse/persona/server/internal/assistant/platform"
)

// Component is the saved places. Its one state is the lock under which one change at a time reads, changes and writes
// them; the store itself is read through the accessor on every use.
type Component struct {
	store func() platform.Store
	mu    sync.Mutex
}

// New is the saved places on store. The accessor is called for each read and write, so a caller that replaces its
// store after construction keeps the component on the current one.
func New(store func() platform.Store) *Component { return &Component{store: store} }
