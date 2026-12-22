package savedplaces

import (
	"context"
	"encoding/json"

	"github.com/nwverse/persona/server/internal/assistant/kernel/seam"
)

const (
	// ListToolName is the read-only saved-places tool. Its description and schema stay in internal/prompts
	// (mcp/places) and its name stays in package assistant's tool list; the component only answers it, behind the
	// checks package assistant runs on every call.
	ListToolName = "list_places"
	// SaveToolName adds or changes a saved place after the user confirmed it. It follows the same checks as
	// list_places and reaches the same Component instance and lock as the routes.
	SaveToolName = "save_place"
)

// Name is the component's module name in the kernel registry.
func (c *Component) Name() seam.ModuleName { return seam.NewModuleName("saved-places") }

// Register adds the saved places' four HTTP routes and both tools through k, once, while assistant.New runs. The
// caller's identity, visibility and Inbox policy are checked by package assistant before a tool reaches the kernel.
func (c *Component) Register(k seam.Kernel) {
	c.routes(k)
	k.Tool(seam.NewTool(ListToolName, c.answerList))
	k.Tool(seam.NewTool(SaveToolName, c.answerSave))
}

// answerList adapts the tool's raw arguments (list_places takes none) to ListTool.
func (c *Component) answerList(ctx context.Context, _ json.RawMessage) (string, error) {
	return c.ListTool(ctx)
}

// answerSave adapts save_place's raw arguments to SaveTool.
func (c *Component) answerSave(ctx context.Context, args json.RawMessage) (string, error) {
	return c.SaveTool(ctx, args)
}
