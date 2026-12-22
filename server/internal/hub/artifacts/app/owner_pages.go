package artifactapp

import (
	"context"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
)

type versionDTO struct {
	Version        int       `json:"version"`
	Title          string    `json:"title"`
	NetworkLevel   string    `json:"network_level"`
	AllowDownloads bool      `json:"allow_downloads"`
	ContentSHA256  string    `json:"content_sha256"`
	TotalBytes     int64     `json:"total_bytes"`
	FileCount      int       `json:"file_count"`
	ByKind         string    `json:"by_kind"`
	ByActor        string    `json:"by_actor,omitempty"`
	Note           string    `json:"note,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// VersionDTO is an immutable published-version projection.
type VersionDTO = versionDTO

type updateInput struct {
	ExpectedRevision    int64   `json:"expected_revision"`
	Title               *string `json:"title,omitempty"`
	ExpiresInDays       *int    `json:"expires_in_days,omitempty"`
	AutoUpdateEnabled   *bool   `json:"auto_update_enabled,omitempty"`
	NetworkLevel        *string `json:"network_level,omitempty"`
	AllowDownloads      *bool   `json:"allow_downloads,omitempty"`
	ExpiryReminderMuted *bool   `json:"expiry_reminder_muted,omitempty"`
	OwnerStateLocked    *bool   `json:"owner_state_locked,omitempty"`
	GuestAppendEnabled  *bool   `json:"guest_append_enabled,omitempty"`
}

// UpdateInput is the decoded owner page patch. Validation and persistence policy stay in the application layer.
type UpdateInput = updateInput

// OwnerPageStore contains the version and lifecycle writes owned by artifact persistence.
type OwnerPageStore interface {
	ListArtifactVersionsForOwner(ctx context.Context, issuer, ownerSubject, artifactID string) ([]db.PublishedArtifactVersion, error)
	RestoreArtifactVersionForOwnerCred(ctx context.Context, issuer, ownerSubject, artifactID string, version int, expectedRev int64, byActor, credentialID string, maxVersions int, now time.Time) (db.PublishedArtifact, error)
	UpdateArtifactForOwner(ctx context.Context, issuer, ownerSubject, artifactID string, patch db.ArtifactUpdatePatch) (db.PublishedArtifact, error)
	RevokeArtifactForOwner(ctx context.Context, issuer, ownerSubject, artifactID string, expectedRevision int64, byCredentialID string, now time.Time) (db.PublishedArtifact, error)
	PermanentDeleteArtifactForOwner(ctx context.Context, issuer, ownerSubject, artifactID string, expectedRevision int64, credentialID string, now time.Time) (db.ArtifactPermanentDeleteResult, error)
	RepublishArtifactForOwner(ctx context.Context, issuer, ownerSubject, artifactID string, expectedRev int64, tokenHash, tokenSealed string, expiresAt *time.Time, credentialID string, maxActivePerUser int, now time.Time) (db.PublishedArtifact, error)
	GetArtifactForOwner(ctx context.Context, issuer, ownerSubject, artifactID string) (db.PublishedArtifact, error)
	CreateArtifactPreview(ctx context.Context, in db.PublishedArtifactPreview) error
}

type ownerPages struct {
	store OwnerPageStore
	opt   DraftOptions
}

// OwnerPages coordinates persistent versions and page lifecycle writes.
type OwnerPages = ownerPages

// NewOwnerPages binds owner page commands to artifact persistence and link adapters.
func NewOwnerPages(store OwnerPageStore, opt DraftOptions) *OwnerPages {
	return &ownerPages{store: store, opt: opt}
}

// ListVersions projects every retained immutable version.
func (p *ownerPages) ListVersions(ctx context.Context, issuer, ownerSubject, artifactID string) ([]VersionDTO, error) {
	versions, err := p.store.ListArtifactVersionsForOwner(ctx, issuer, ownerSubject, artifactID)
	if err != nil {
		return nil, err
	}
	out := make([]VersionDTO, 0, len(versions))
	for _, version := range versions {
		out = append(out, VersionDTO{
			Version:        version.Version,
			Title:          version.Title,
			NetworkLevel:   version.NetworkLevel,
			AllowDownloads: version.AllowDownloads,
			ContentSHA256:  version.ContentSHA256,
			TotalBytes:     version.TotalBytes,
			FileCount:      version.FileCount,
			ByKind:         version.ByKind,
			ByActor:        version.ByActor,
			Note:           version.Note,
			CreatedAt:      version.CreatedAt,
		})
	}
	return out, nil
}

// Restore creates a new current version from a retained version under optimistic concurrency control.
func (p *ownerPages) Restore(ctx context.Context, issuer, ownerSubject, credentialID, artifactID string, version int, expectedRevision int64, now time.Time) (db.PublishedArtifact, error) {
	return p.store.RestoreArtifactVersionForOwnerCred(ctx, issuer, ownerSubject, artifactID,
		version, expectedRevision, credentialID, credentialID, p.opt.MaxVersionsPerSite, now)
}

// Update validates an owner patch and writes it under the expected revision.
func (p *ownerPages) Update(ctx context.Context, issuer, ownerSubject, credentialID, artifactID string, in UpdateInput, now time.Time) (db.PublishedArtifact, error) {
	if in.ExpectedRevision <= 0 {
		return db.PublishedArtifact{}, ErrInvalidRequest
	}
	patch := db.ArtifactUpdatePatch{
		ExpectedRevision:    in.ExpectedRevision,
		AutoUpdateEnabled:   in.AutoUpdateEnabled,
		AllowDownloads:      in.AllowDownloads,
		ExpiryReminderMuted: in.ExpiryReminderMuted,
		OwnerStateLocked:    in.OwnerStateLocked,
		GuestAppendEnabled:  in.GuestAppendEnabled,
		ByCredentialID:      credentialID,
		Now:                 now,
	}
	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		if title == "" || len(title) > 200 {
			return db.PublishedArtifact{}, ErrInvalidRequest
		}
		patch.Title = &title
	}
	if in.ExpiresInDays != nil {
		expiresAt, valid := artifactrules.ParseExpiryDays(*in.ExpiresInDays, now)
		if !valid {
			return db.PublishedArtifact{}, ErrInvalidExpiry
		}
		patch.ExpiresAtSet = true
		patch.ExpiresAt = expiresAt
	}
	if in.NetworkLevel != nil {
		network := strings.ToLower(strings.TrimSpace(*in.NetworkLevel))
		if !validNetworkLevel(network) {
			return db.PublishedArtifact{}, ErrInvalidRequest
		}
		patch.NetworkLevel = &network
	}
	return p.store.UpdateArtifactForOwner(ctx, issuer, ownerSubject, artifactID, patch)
}

// Revoke immediately takes a page offline.
func (p *ownerPages) Revoke(ctx context.Context, issuer, ownerSubject, credentialID, artifactID string, expectedRevision int64, now time.Time) (db.PublishedArtifact, error) {
	return p.store.RevokeArtifactForOwner(ctx, issuer, ownerSubject, artifactID, expectedRevision, credentialID, now)
}

// PermanentDelete removes an already-revoked page and returns the revoked drafts that must be settled.
func (p *ownerPages) PermanentDelete(ctx context.Context, issuer, ownerSubject, credentialID, artifactID string, expectedRevision int64, now time.Time) (db.ArtifactPermanentDeleteResult, error) {
	return p.store.PermanentDeleteArtifactForOwner(ctx, issuer, ownerSubject, artifactID, expectedRevision, credentialID, now)
}

// Republish creates a fresh capability token and restores a revoked page at a new revision.
func (p *ownerPages) Republish(ctx context.Context, issuer, ownerSubject, credentialID, artifactID string, expectedRevision int64, expiresInDays int, now time.Time) (db.PublishedArtifact, string, error) {
	expiresAt, valid := artifactrules.ParseExpiryDays(expiresInDays, now)
	if !valid {
		return db.PublishedArtifact{}, "", ErrInvalidExpiry
	}
	rawToken, tokenHash, err := NewToken()
	if err != nil {
		return db.PublishedArtifact{}, "", err
	}
	sealed, err := p.opt.SealLink(rawToken)
	if err != nil {
		return db.PublishedArtifact{}, "", err
	}
	art, err := p.store.RepublishArtifactForOwner(ctx, issuer, ownerSubject, artifactID,
		expectedRevision, tokenHash, sealed, expiresAt, credentialID, p.opt.MaxActivePerOwner, now)
	if err != nil {
		return db.PublishedArtifact{}, "", err
	}
	return art, p.opt.PublicURL(rawToken), nil
}

// Preview mints a short-lived owner preview capability for the page's current revision.
func (p *ownerPages) Preview(ctx context.Context, issuer, ownerSubject, artifactID string, now time.Time) (string, error) {
	art, err := p.store.GetArtifactForOwner(ctx, issuer, ownerSubject, artifactID)
	if err != nil {
		return "", err
	}
	return mintPreviewURL(ctx, p.store, p.opt.PreviewURL, issuer, ownerSubject,
		"artifact", art.ArtifactID, art.Revision, ArtifactPreviewTTL, now)
}
