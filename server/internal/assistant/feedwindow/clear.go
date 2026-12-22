package feedwindow

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/db"
)

// ClearFloorAt returns the logical conversation's clear floor, nil when it has none or the store does not keep
// logical conversations. Reading it changes nothing: a page and every continuation cursor resolve the same durable
// row, including after a restart.
func ClearFloorAt(ctx context.Context, store any, machine, conversation string) (*time.Time, error) {
	st, ok := store.(interface {
		LogicalConversation(context.Context, string, string) (*db.LogicalConversation, error)
	})
	if !ok {
		return nil, nil
	}
	c, err := st.LogicalConversation(ctx, machine, conversation)
	if err != nil || c == nil {
		return nil, err
	}
	return c.ClearFloorAt, nil
}
