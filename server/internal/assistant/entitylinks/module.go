package entitylinks

import (
	"context"
	"errors"

	"github.com/nwverse/persona/server/internal/assistant/kernel/seam"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// Name is the component's module name in the kernel registry.
func (c *Component) Name() seam.ModuleName { return seam.NewModuleName("entity-links") }

// Register adds the graph's six HTTP routes through its Host's kernel-backed route port and the
// entities.session_links bus method through k while assistant.New runs. The caller's identity, visibility and Inbox
// policy are checked by package assistant before a call reaches the kernel.
func (c *Component) Register(k seam.Kernel) {
	c.Routes()
	k.Bus(seam.NewBusMethod(assistantwire.MethodEntitySessionLinks, c.sessionLinks))
}

// sessionLinks answers a session start's initial links. A missing resource is not_found; any other refused batch is
// the bad request the central dispatch answered before the method moved here.
func (c *Component) sessionLinks(ctx context.Context, p assistantwire.EntitySessionLinksParams) (assistantwire.EntitySessionLinksResult, error) {
	links, err := c.AttachStartLinks(ctx, p.Session, p.Links)
	if errors.Is(err, ErrNotFound) {
		return assistantwire.EntitySessionLinksResult{}, &rpc.Error{Code: proto.CodeNotFound, Message: err.Error()}
	}
	if err != nil {
		lang := i18n.From(ctx).Or(c.host.Lang(ctx))
		return assistantwire.EntitySessionLinksResult{}, &rpc.Error{Code: assistantwire.CodeBadRequest, Message: i18n.Localize(err, lang)}
	}
	return assistantwire.EntitySessionLinksResult{Links: links, Ok: true}, nil
}
