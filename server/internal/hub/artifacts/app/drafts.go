package artifactapp

import (
	"context"
	"errors"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
)

var (
	// ErrInvalidRequest marks a command rejected before persistence because its fields are invalid.
	ErrInvalidRequest = errors.New("invalid artifact request")
	// ErrInvalidExpiry marks an expiry that the shared artifact rules reject.
	ErrInvalidExpiry = errors.New("invalid artifact expiry")
)

type bundleValidationError struct{ err error }

func (e *bundleValidationError) Error() string { return e.err.Error() }
func (e *bundleValidationError) Unwrap() error { return e.err }

// BundleValidation returns the underlying bundle-rule rejection for HTTP error framing.
func BundleValidation(err error) (error, bool) {
	var target *bundleValidationError
	if errors.As(err, &target) {
		return target.err, true
	}
	return nil, false
}

const (
	// DraftTTL is how long an unconfirmed owner or assistant draft remains publishable.
	DraftTTL = 7 * 24 * time.Hour
	// DraftPreviewTTL bounds a draft preview capability.
	DraftPreviewTTL = 30 * time.Minute
	// ArtifactPreviewTTL bounds a published-page preview capability.
	ArtifactPreviewTTL = 5 * time.Minute
)

type draftOptions struct {
	DataDir                  string
	BundleLimits             artifactrules.Limits
	MaxTotalHubBytes         int64
	MaxPendingDraftsPerOwner int
	MaxVersionsPerSite       int
	MaxActivePerOwner        int
	DefaultNetwork           string
	DefaultAllowDownloads    bool
	Mode                     string
	SecretScan               bool
	Paused                   func() bool
	OriginConfigured         bool

	ResolveOrigin func(machineID, sessionID, storedMachineName, storedSessionTitle string) (string, string)
	OpenLink      func(sealed string) (string, error)
	SealLink      func(plain string) (string, error)
	PublicURL     func(rawToken string) string
	PreviewURL    func(rawToken string) string
}

// DraftOptions carries the effective quotas, feature policy and narrow Hub adapters used by draft orchestration.
// It is an alias to an unexported record so the application package does not add an exported-record ratchet entry.
type DraftOptions = draftOptions

// SubmitStore is the artifact-owned persistence needed by assistant draft submission and auto-update.
type SubmitStore interface {
	GetArtifactForOwner(ctx context.Context, issuer, ownerSubject, artifactID string) (db.PublishedArtifact, error)
	AutoUpdateArtifact(ctx context.Context, in db.ArtifactAutoUpdateInput) (db.PublishedArtifact, error)
	CreateArtifactDraft(ctx context.Context, in db.ArtifactDraftInput, maxPending int) (db.PublishedArtifactDraft, error)
	CreateArtifactPreview(ctx context.Context, in db.PublishedArtifactPreview) error
}

// OwnerDraftStore adds owner-console draft lifecycle operations to submission persistence.
type OwnerDraftStore interface {
	SubmitStore
	UpdateOwnerArtifactDraft(ctx context.Context, in db.ArtifactDraftInput, byCredentialID string) (db.PublishedArtifactDraft, error)
	GetArtifactDraftForOwner(ctx context.Context, issuer, ownerSubject, draftID string) (db.PublishedArtifactDraft, error)
	ListArtifactDraftsForOwner(ctx context.Context, issuer, ownerSubject string, now time.Time) ([]db.PublishedArtifactDraft, error)
	PublishArtifactDraft(ctx context.Context, in db.ArtifactPublishInput) (db.PublishedArtifact, error)
	DeclineArtifactDraftForOwner(ctx context.Context, issuer, ownerSubject, draftID string, expectedRevision int64, byCredentialID string, now time.Time) (db.PublishedArtifactDraft, error)
}

// PreviewStore persists preview capability hashes.
type PreviewStore interface {
	CreateArtifactPreview(ctx context.Context, in db.PublishedArtifactPreview) error
}

func mintPreviewURL(
	ctx context.Context, store PreviewStore, previewURL func(string) string,
	issuer, ownerSubject, targetKind, targetID string, targetRev int64, ttl time.Duration, now time.Time,
) (string, error) {
	rawTok, tokHash, err := NewToken()
	if err != nil {
		return "", err
	}
	if err := store.CreateArtifactPreview(ctx, db.PublishedArtifactPreview{
		TokenHash:      tokHash,
		Issuer:         issuer,
		OwnerSubject:   ownerSubject,
		TargetKind:     targetKind,
		TargetID:       targetID,
		TargetRevision: targetRev,
		ExpiresAt:      now.Add(ttl),
		CreatedAt:      now,
	}); err != nil {
		return "", err
	}
	return previewURL(rawTok), nil
}
