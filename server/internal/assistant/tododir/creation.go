package tododir

import (
	"context"
	"strings"

	"github.com/nwverse/persona/server/internal/db"
)

// SetCreatedDirection stores a creation decision once. Only legacy parents may infer a direction from
// supervision; an explicitly cleared parent's old supervisor must not restore its direction.
// parent and resolve keep the assistant's snapshots and topology access outside this pure rule.
func SetCreatedDirection[T any](row *db.TodoRow, parent func(string) (T, bool),
	stored func(T) (string, bool), resolve func(T) string, origin T, isLeader func(string) bool,
) {
	row.DirectionID = strings.TrimSpace(row.DirectionID)
	if row.DirectionID == "" && !row.DirectionStored {
		if isLeader(row.Origin) {
			row.DirectionID = row.Origin
		} else if p, ok := parent(row.PartOf); ok {
			id, explicit := stored(p)
			row.DirectionID = id
			if id == "" && !explicit {
				row.DirectionID = resolve(p)
			}
		}
		if row.DirectionID == "" && row.Origin != "" {
			row.DirectionID = resolve(origin)
		}
	}
	row.DirectionStored = true
}

// SupervisorDirection resolves either a direction leader or a task-leader supervision chain.
func SupervisorDirection[T, D any](ctx context.Context, supervisor string, origin T,
	isLeader func(context.Context, string) bool, resolve func(context.Context, T) (string, *D, bool),
) string {
	if isLeader(ctx, supervisor) {
		return supervisor
	}
	id, _, _ := resolve(ctx, origin)
	return id
}
