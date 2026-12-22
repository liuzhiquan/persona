package artifactapp

import (
	"context"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/db"
)

// ViewStore persists the buffered page-view counters.
type ViewStore interface {
	FlushArtifactViewCounts(ctx context.Context, batch []db.ArtifactViewDelta) error
}

// Views aggregates page opens in memory. A failed flush puts the batch back so the next attempt retries it.
type Views struct {
	mu sync.Mutex
	m  map[string]*db.ArtifactViewDelta
}

func (v *Views) Clear(artifactID string) {
	if artifactID == "" {
		return
	}
	v.mu.Lock()
	delete(v.m, artifactID)
	v.mu.Unlock()
}

func (v *Views) Record(artifactID string, now time.Time) {
	if artifactID == "" {
		return
	}
	v.mu.Lock()
	if v.m == nil {
		v.m = map[string]*db.ArtifactViewDelta{}
	}
	d := v.m[artifactID]
	if d == nil {
		d = &db.ArtifactViewDelta{ArtifactID: artifactID}
		v.m[artifactID] = d
	}
	d.Count++
	if now.After(d.LastAt) {
		d.LastAt = now
	}
	v.mu.Unlock()
}

// Flush takes the current batch and clears it. When the store is unavailable the batch is dropped, matching the
// hub's best-effort view counting; when the store returns an error the counts are merged back for retry.
func (v *Views) Flush(ctx context.Context, store ViewStore) {
	v.mu.Lock()
	if len(v.m) == 0 {
		v.mu.Unlock()
		return
	}
	batch := make([]db.ArtifactViewDelta, 0, len(v.m))
	for _, d := range v.m {
		batch = append(batch, *d)
	}
	v.m = map[string]*db.ArtifactViewDelta{}
	v.mu.Unlock()

	if store == nil {
		return
	}
	if err := store.FlushArtifactViewCounts(ctx, batch); err != nil {
		v.mu.Lock()
		if v.m == nil {
			v.m = map[string]*db.ArtifactViewDelta{}
		}
		for _, item := range batch {
			d := v.m[item.ArtifactID]
			if d == nil {
				cp := item
				v.m[item.ArtifactID] = &cp
			} else {
				d.Count += item.Count
				if item.LastAt.After(d.LastAt) {
					d.LastAt = item.LastAt
				}
			}
		}
		v.mu.Unlock()
	}
}
