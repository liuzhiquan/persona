package memorymerge

import (
	"context"

	"github.com/nwverse/persona/server/internal/assistant/kernel/seam"
)

// Name is the component's module name in the kernel registry.
func (c *Component) Name() seam.ModuleName { return seam.NewModuleName("memory-merge") }

// Register runs the report's loop through the kernel while the assistant runs, instead of a forwarder in service_run.go.
func (c *Component) Register(k seam.Kernel) {
	k.Loop(seam.NewLoopName("memory-merge"), func(ctx context.Context) { c.Loop(ctx) })
}
