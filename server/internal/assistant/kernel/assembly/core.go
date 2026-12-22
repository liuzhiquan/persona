// Package assembly constructs the assistant's core components and registers their routes, tools and lifecycle
// entries through kernel/seam. It is the one explicit composition graph for the components every assistant binary
// serves: package assistant calls Register once while New runs, before the registry is sealed and before optional
// modules are loaded. It takes only the narrow platform ports a component needs, never the root Service, a lock, a
// mutable registry of services or a name lookup.
//
//persona:layer application
package assembly

import (
	"github.com/nwverse/persona/server/internal/assistant/kernel/seam"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistant/savedplaces"
)

// Register constructs the core components on their ports and registers them through reg. store is read on every use
// rather than captured, so replacing the assistant's store after New keeps the components on the current one.
func Register(reg *seam.Registry, store func() platform.Store) {
	reg.Register(savedplaces.New(store)) // /api/v1/assistant/places, list_places and save_place
}
