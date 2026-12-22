package artifactapp

import (
	"context"
	"encoding/json"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
)

// PageStore is the owner-page and preview state persistence used by the public __state routes.
type PageStore interface {
	GetArtifactState(ctx context.Context, issuer, ownerSubject, artifactID, scope, key string) (db.ArtifactStateItem, bool, error)
	GetArtifactStateMany(ctx context.Context, issuer, ownerSubject, artifactID, scope string, keys []string) (map[string]db.ArtifactStateItem, error)
	ListArtifactState(ctx context.Context, issuer, ownerSubject, artifactID, scope string, opts db.ArtifactStateListOptions) (db.ArtifactStateListPage, error)
	GetArtifactPreviewState(ctx context.Context, previewTokenHash, scope, key string, now time.Time) (db.ArtifactStateItem, bool, error)
	GetArtifactPreviewStateMany(ctx context.Context, previewTokenHash, scope string, keys []string, now time.Time) (map[string]db.ArtifactStateItem, error)
	ListArtifactPreviewState(ctx context.Context, previewTokenHash, scope string, opts db.ArtifactStateListOptions, now time.Time) (db.ArtifactStateListPage, error)
	SetArtifactState(ctx context.Context, issuer, ownerSubject, artifactID string, in db.ArtifactStateWrite) (db.ArtifactStateItem, error)
	SetArtifactPreviewState(ctx context.Context, previewTokenHash string, in db.ArtifactStateWrite) (db.ArtifactStateItem, error)
	DeleteArtifactState(ctx context.Context, issuer, ownerSubject, artifactID string, in db.ArtifactStateDelete) (bool, error)
	DeleteArtifactPreviewState(ctx context.Context, previewTokenHash string, in db.ArtifactStateDelete) (bool, error)
	ArtifactStateUsageFor(ctx context.Context, issuer, ownerSubject, artifactID string) (db.ArtifactStateUsage, error)
	ArtifactPreviewStateUsage(ctx context.Context, previewTokenHash string, now time.Time) (db.ArtifactStateUsage, error)
}

// Page commands implement the page-runtime reads and owner-page writes. The Hub performs route parsing, caller
// admission, CSRF and response framing.
type Page struct{ store PageStore }

func NewPage(store PageStore) *Page { return &Page{store: store} }

func preview(caller artifactrules.Caller) bool { return caller.Mode() == artifactrules.ModePreview }

func (p *Page) List(ctx context.Context, caller artifactrules.Caller, scope string, opts db.ArtifactStateListOptions, now time.Time) (db.ArtifactStateListPage, error) {
	if preview(caller) {
		return p.store.ListArtifactPreviewState(ctx, caller.PreviewHash(), scope, opts, now)
	}
	a := caller.Art()
	return p.store.ListArtifactState(ctx, a.Issuer, a.OwnerSubject, a.ArtifactID, scope, opts)
}

func (p *Page) Many(ctx context.Context, caller artifactrules.Caller, scope string, keys []string, now time.Time) (map[string]db.ArtifactStateItem, error) {
	if preview(caller) {
		return p.store.GetArtifactPreviewStateMany(ctx, caller.PreviewHash(), scope, keys, now)
	}
	a := caller.Art()
	return p.store.GetArtifactStateMany(ctx, a.Issuer, a.OwnerSubject, a.ArtifactID, scope, keys)
}

func (p *Page) Get(ctx context.Context, caller artifactrules.Caller, scope, key string, now time.Time) (db.ArtifactStateItem, bool, error) {
	if preview(caller) {
		return p.store.GetArtifactPreviewState(ctx, caller.PreviewHash(), scope, key, now)
	}
	a := caller.Art()
	return p.store.GetArtifactState(ctx, a.Issuer, a.OwnerSubject, a.ArtifactID, scope, key)
}

func (p *Page) Put(ctx context.Context, caller artifactrules.Caller, scope, key string, value json.RawMessage, ifMatch *int64, limits db.ArtifactStateLimits, now time.Time) (db.ArtifactStateItem, error) {
	write := db.ArtifactStateWrite{Scope: scope, Key: key, Value: value, IfMatch: ifMatch, By: db.ArtifactStateByOwnerPage, Now: now}
	if preview(caller) {
		write.Limits = limits
		return p.store.SetArtifactPreviewState(ctx, caller.PreviewHash(), write)
	}
	a := caller.Art()
	write.Limits = limits
	return p.store.SetArtifactState(ctx, a.Issuer, a.OwnerSubject, a.ArtifactID, write)
}

func (p *Page) Delete(ctx context.Context, caller artifactrules.Caller, scope, key string, ifMatch *int64, now time.Time) (bool, error) {
	del := db.ArtifactStateDelete{Scope: scope, Key: key, IfMatch: ifMatch, By: db.ArtifactStateByOwnerPage, Now: now}
	if preview(caller) {
		return p.store.DeleteArtifactPreviewState(ctx, caller.PreviewHash(), del)
	}
	a := caller.Art()
	return p.store.DeleteArtifactState(ctx, a.Issuer, a.OwnerSubject, a.ArtifactID, del)
}

func (p *Page) Usage(ctx context.Context, caller artifactrules.Caller, now time.Time) (db.ArtifactStateUsage, error) {
	if preview(caller) {
		return p.store.ArtifactPreviewStateUsage(ctx, caller.PreviewHash(), now)
	}
	a := caller.Art()
	return p.store.ArtifactStateUsageFor(ctx, a.Issuer, a.OwnerSubject, a.ArtifactID)
}
