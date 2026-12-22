package artifactapp

import (
	"context"
	"encoding/json"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
	"github.com/nwverse/persona/server/internal/textfmt"
)

type ownerDraftInput struct {
	DraftID             string
	TargetArtifactID    string
	Title               string
	Summary             string
	NetworkLevel        string
	AllowDownloads      bool
	SuggestedExpiryDays int
	HasSummary          bool
	HasAllowDownloads   bool
	HasExpiry           bool
	Files               []artifactrules.File
}

// OwnerDraftInput is the decoded owner-console draft command. HTTP remains responsible for parsing the body and query.
type OwnerDraftInput = ownerDraftInput

func applyTargetExpiry(dto *DraftDTO, target *db.PublishedArtifact) {
	if target == nil {
		return
	}
	if target.ExpiresAt != nil {
		dto.CurrentExpiresAt = *target.ExpiresAt
	}
	dto.CurrentExpiryLongTerm = target.ExpiresAt == nil
}

// ListOwnerDrafts returns drafts and the current expiry of their update targets.
func ListOwnerDrafts(ctx context.Context, store OwnerDraftStore, presenter *Presenter, issuer, ownerSubject string, now time.Time) ([]DraftDTO, error) {
	drafts, err := store.ListArtifactDraftsForOwner(ctx, issuer, ownerSubject, now)
	if err != nil {
		return nil, err
	}
	out := make([]DraftDTO, 0, len(drafts))
	targetCache := map[string]*db.PublishedArtifact{}
	for _, draft := range drafts {
		dto := presenter.Draft(draft, false)
		if draft.TargetArtifactID != "" {
			target, seen := targetCache[draft.TargetArtifactID]
			if !seen {
				if found, getErr := store.GetArtifactForOwner(ctx, issuer, ownerSubject, draft.TargetArtifactID); getErr == nil {
					target = &found
				}
				targetCache[draft.TargetArtifactID] = target
			}
			applyTargetExpiry(&dto, target)
		}
		out = append(out, dto)
	}
	return out, nil
}

// GetOwnerDraft returns one draft, its optional preview URL and current target expiry.
func GetOwnerDraft(
	ctx context.Context, store OwnerDraftStore, presenter *Presenter, opt DraftOptions,
	issuer, ownerSubject, draftID string, now time.Time,
) (DraftDTO, string, error) {
	draft, err := store.GetArtifactDraftForOwner(ctx, issuer, ownerSubject, draftID)
	if err != nil {
		return DraftDTO{}, "", err
	}
	var previewURL string
	if draft.Status == "pending" && draft.ExpiresAt.After(now) && opt.OriginConfigured {
		previewURL, _ = mintPreviewURL(ctx, store, opt.PreviewURL, issuer, ownerSubject,
			"draft", draft.DraftID, draft.Revision, ArtifactPreviewTTL, now)
	}
	dto := presenter.Draft(draft, true)
	if draft.TargetArtifactID != "" {
		if target, getErr := store.GetArtifactForOwner(ctx, issuer, ownerSubject, draft.TargetArtifactID); getErr == nil {
			applyTargetExpiry(&dto, &target)
		}
	}
	return dto, previewURL, nil
}

// CreateOwnerDraft validates and persists an owner-uploaded draft and mints its first preview. The boolean is true
// when an existing draft was updated rather than created.
func CreateOwnerDraft(
	ctx context.Context, store OwnerDraftStore, quota BlobQuota, blobs *Blobs, presenter *Presenter, opt DraftOptions,
	issuer, ownerSubject, credentialID string, in OwnerDraftInput, now time.Time,
) (db.PublishedArtifactDraft, *db.PublishedArtifact, string, bool, error) {
	var target *db.PublishedArtifact
	if in.TargetArtifactID != "" {
		found, err := store.GetArtifactForOwner(ctx, issuer, ownerSubject, in.TargetArtifactID)
		if err != nil {
			return db.PublishedArtifactDraft{}, nil, "", false, err
		}
		if found.Status != "active" || (found.ExpiresAt != nil && !found.ExpiresAt.After(now)) {
			return db.PublishedArtifactDraft{}, nil, "", false, db.ErrArtifactNotActive
		}
		target = &found
		if in.Title == "" {
			in.Title = target.Title
		}
		if !in.HasSummary {
			in.Summary = target.Summary
		}
		if in.NetworkLevel == "" {
			in.NetworkLevel = target.NetworkLevel
		}
		if !in.HasAllowDownloads {
			in.AllowDownloads = target.AllowDownloads
		}
		if !in.HasExpiry {
			in.SuggestedExpiryDays = assistantwire.ArtifactExpiryKeepCurrent
		}
	}

	if in.Title == "" {
		in.Title = "Untitled page"
	}
	in.Title = textfmt.CutBytes(in.Title, 200)
	if in.NetworkLevel == "" {
		in.NetworkLevel = opt.DefaultNetwork
	}
	if !validNetworkLevel(in.NetworkLevel) {
		return db.PublishedArtifactDraft{}, nil, "", false, ErrInvalidRequest
	}
	if !(in.TargetArtifactID != "" && in.SuggestedExpiryDays == assistantwire.ArtifactExpiryKeepCurrent) {
		if _, valid := artifactrules.ParseExpiryDays(in.SuggestedExpiryDays, now); !valid {
			return db.PublishedArtifactDraft{}, nil, "", false, ErrInvalidExpiry
		}
	}

	entries, warnings, err := artifactrules.ValidateFiles(in.Files, opt.BundleLimits, opt.Mode)
	if err != nil {
		return db.PublishedArtifactDraft{}, nil, "", false, &bundleValidationError{err: err}
	}
	if opt.SecretScan {
		warnings = append(warnings, artifactrules.ScanSecrets(in.Files)...)
	}

	for _, file := range in.Files {
		if _, err := blobs.Put(ctx, opt.DataDir, quota, file.Bytes(), opt.MaxTotalHubBytes, now); err != nil {
			return db.PublishedArtifactDraft{}, nil, "", false, err
		}
	}

	var totalBytes int64
	for _, entry := range entries {
		totalBytes += entry.SizeBytes
	}
	manifestJSON, _ := json.Marshal(entries)
	warningsJSON, _ := json.Marshal(warnings)
	contentSHA := artifactrules.ComputeContentSHA256(entries, in.NetworkLevel, in.AllowDownloads)
	draftIn := db.ArtifactDraftInput{
		DraftID:             in.DraftID,
		Issuer:              issuer,
		OwnerSubject:        ownerSubject,
		SourceKind:          "owner_upload",
		AllowAutoUpdateOpt:  false,
		TargetArtifactID:    in.TargetArtifactID,
		Title:               in.Title,
		Summary:             in.Summary,
		NetworkLevel:        in.NetworkLevel,
		AllowDownloads:      in.AllowDownloads,
		EntryPath:           "index.html",
		ManifestJSON:        manifestJSON,
		ContentSHA256:       contentSHA,
		TotalBytes:          totalBytes,
		FileCount:           len(entries),
		WarningsJSON:        warningsJSON,
		SuggestedExpiryDays: in.SuggestedExpiryDays,
		ExpiresAt:           now.Add(DraftTTL),
		Now:                 now,
	}
	updated := in.DraftID != ""
	var draft db.PublishedArtifactDraft
	if updated {
		draft, err = store.UpdateOwnerArtifactDraft(ctx, draftIn, credentialID)
	} else {
		draft, err = store.CreateArtifactDraft(ctx, draftIn, opt.MaxPendingDraftsPerOwner)
	}
	if err != nil {
		return db.PublishedArtifactDraft{}, nil, "", updated, err
	}
	previewURL, err := mintPreviewURL(ctx, store, opt.PreviewURL, issuer, ownerSubject,
		"draft", draft.DraftID, draft.Revision, DraftPreviewTTL, now)
	if err != nil {
		return db.PublishedArtifactDraft{}, nil, "", updated, err
	}
	return draft, target, previewURL, updated, nil
}

// PublishOwnerDraft commits an owner-confirmed draft. It returns the pre-publish draft for settlement notification
// and the public URL only for a newly published page.
func PublishOwnerDraft(
	ctx context.Context, store OwnerDraftStore, opt DraftOptions,
	issuer, ownerSubject, credentialID, draftID string, expectedRevision int64, contentSHA string,
	expiresInDays *int, autoUpdate bool, now time.Time,
) (db.PublishedArtifactDraft, db.PublishedArtifact, string, error) {
	draftBefore, err := store.GetArtifactDraftForOwner(ctx, issuer, ownerSubject, draftID)
	if err != nil {
		return db.PublishedArtifactDraft{}, db.PublishedArtifact{}, "", err
	}
	var expiresAt *time.Time
	var expiresAtSet bool
	if expiresInDays != nil {
		if *expiresInDays == assistantwire.ArtifactExpiryKeepCurrent && draftBefore.TargetArtifactID != "" {
			// Explicitly preserve the target page's current expiry.
		} else {
			exp, valid := artifactrules.ParseExpiryDays(*expiresInDays, now)
			if !valid {
				return draftBefore, db.PublishedArtifact{}, "", ErrInvalidExpiry
			}
			expiresAt = exp
			expiresAtSet = true
		}
	} else if draftBefore.TargetArtifactID == "" {
		exp, valid := artifactrules.ParseExpiryDays(draftBefore.SuggestedExpiryDays, now)
		if !valid {
			return draftBefore, db.PublishedArtifact{}, "", ErrInvalidExpiry
		}
		expiresAt = exp
		expiresAtSet = true
	}

	rawTok, tokHash, err := NewToken()
	if err != nil {
		return draftBefore, db.PublishedArtifact{}, "", err
	}
	sealed, err := opt.SealLink(rawTok)
	if err != nil {
		return draftBefore, db.PublishedArtifact{}, "", err
	}
	art, err := store.PublishArtifactDraft(ctx, db.ArtifactPublishInput{
		DraftID:          draftID,
		Issuer:           issuer,
		OwnerSubject:     ownerSubject,
		ExpectedRevision: expectedRevision,
		ContentSHA256:    contentSHA,
		TokenHash:        tokHash,
		TokenSealed:      sealed,
		ExpiresAt:        expiresAt,
		ExpiresAtSet:     expiresAtSet,
		AutoUpdate:       autoUpdate,
		ByActor:          credentialID,
		ByCredentialID:   credentialID,
		MaxActivePerUser: opt.MaxActivePerOwner,
		MaxVersions:      opt.MaxVersionsPerSite,
		Now:              now,
	})
	if err != nil {
		return draftBefore, db.PublishedArtifact{}, "", err
	}
	publicURL := ""
	if draftBefore.TargetArtifactID == "" {
		publicURL = opt.PublicURL(rawTok)
	}
	return draftBefore, art, publicURL, nil
}
