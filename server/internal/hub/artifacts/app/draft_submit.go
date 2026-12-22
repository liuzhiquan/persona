package artifactapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/textfmt"
)

func SubmitDraft(
	ctx context.Context, store SubmitStore, blobs *Blobs, opt DraftOptions,
	issuer, ownerSubject, storedMgr string, now time.Time,
	p assistantwire.ArtifactDraftSubmitParams,
) (assistantwire.ArtifactDraftSubmitResult, error) {
	entries, totalBytes, err := artifactrules.ValidateManifestEntries(p.Files, opt.BundleLimits)
	if err != nil {
		return assistantwire.ArtifactDraftSubmitResult{}, &rpc.Error{Code: "invalid_bundle", Message: err.Error()}
	}

	// Verify every referenced blob exists and matches size, and load text files for scanning.
	scanInputs := make([]artifactrules.File, 0, len(entries))
	for i := range entries {
		data, err := blobs.Read(opt.DataDir, entries[i].SHA256)
		if err != nil {
			return assistantwire.ArtifactDraftSubmitResult{}, &rpc.Error{Code: "missing_blob", Message: fmt.Sprintf("missing blob %s for %s", entries[i].SHA256, entries[i].Path)}
		}
		if int64(len(data)) != entries[i].SizeBytes {
			return assistantwire.ArtifactDraftSubmitResult{}, &rpc.Error{Code: "invalid_bundle", Message: fmt.Sprintf("size mismatch for %s", entries[i].Path)}
		}
		if artifactrules.IsTextFile(entries[i].Path, string(entries[i].ContentType)) {
			scanInputs = append(scanInputs, artifactrules.NewFile(
				entries[i].Path,
				string(entries[i].ContentType),
				data,
			))
		}
	}

	mode := opt.Mode
	var warnings []assistantwire.ArtifactWarning
	if mode == "" || mode == "path" {
		warnings = append(warnings, artifactrules.DetectAbsoluteAssetWarnings(scanInputs)...)
	}
	hasSecretWarning := false
	if opt.SecretScan {
		secFindings := artifactrules.ScanSecrets(scanInputs)
		if len(secFindings) > 0 {
			hasSecretWarning = true
			warnings = append(warnings, secFindings...)
		}
	}

	sourceKind := p.SourceKind
	if sourceKind == "" {
		sourceKind = assistantwire.ArtifactSourceAssistantTool
	}
	if sourceKind != assistantwire.ArtifactSourceAssistantTool && sourceKind != assistantwire.ArtifactSourceAgentSession {
		return assistantwire.ArtifactDraftSubmitResult{}, &rpc.Error{Code: "invalid_request", Message: "invalid source_kind"}
	}

	targetID := string(p.TargetArtifactID)
	var target *db.PublishedArtifact
	if targetID != "" {
		found, err := store.GetArtifactForOwner(ctx, issuer, ownerSubject, targetID)
		if err != nil {
			if errors.Is(err, db.ErrArtifactNotFound) {
				return assistantwire.ArtifactDraftSubmitResult{}, &rpc.Error{Code: "not_found", Message: "target artifact not found"}
			}
			return assistantwire.ArtifactDraftSubmitResult{}, err
		}
		target = &found
	}

	title := strings.TrimSpace(p.Title)
	if title == "" && target != nil {
		title = target.Title
	}
	if title == "" {
		title = "Untitled page"
	}
	title = textfmt.CutBytes(title, 200)
	summary := strings.TrimSpace(p.Summary)
	if summary == "" && target != nil {
		summary = target.Summary
	}
	summary = textfmt.CutBytes(summary, 1000)
	machineID := strings.TrimSpace(string(p.MachineID))
	convID := strings.TrimSpace(string(p.ConversationID))
	sourceMachineName := proto.BoundedListText(strings.TrimSpace(p.SourceMachineName), 128)
	sourceSessionTitle := proto.BoundedListText(strings.TrimSpace(p.SourceSessionTitle), 200)
	sourceMachineName, sourceSessionTitle = opt.ResolveOrigin(machineID, convID, sourceMachineName, sourceSessionTitle)
	sourceTodoID := proto.BoundedListText(strings.TrimSpace(string(p.SourceTodoID)), 128)
	sourceTodoTitle := proto.BoundedListText(strings.TrimSpace(p.SourceTodoTitle), 200)

	netLevel := strings.ToLower(strings.TrimSpace(p.NetworkLevel))
	if netLevel == "" {
		if target != nil {
			netLevel = target.NetworkLevel
		} else {
			netLevel = opt.DefaultNetwork
		}
	}
	if !validNetworkLevel(netLevel) {
		return assistantwire.ArtifactDraftSubmitResult{}, &rpc.Error{Code: "invalid_request", Message: "invalid network_level"}
	}
	if !p.DownloadsPolicy.Valid() {
		return assistantwire.ArtifactDraftSubmitResult{}, &rpc.Error{Code: "invalid_request", Message: "invalid downloads_policy"}
	}
	allowDL := opt.DefaultAllowDownloads
	switch p.DownloadsPolicy {
	case assistantwire.ArtifactDownloadsAllow:
		allowDL = true
	case assistantwire.ArtifactDownloadsDeny:
		allowDL = false
	default:
		if target != nil {
			allowDL = target.AllowDownloads
		}
	}
	suggestedDays := 7
	if target != nil {
		suggestedDays = assistantwire.ArtifactExpiryKeepCurrent
	}
	if p.SuggestedExpiryDays != nil {
		if _, valid := artifactrules.ParseExpiryDays(*p.SuggestedExpiryDays, now); !valid {
			return assistantwire.ArtifactDraftSubmitResult{}, &rpc.Error{Code: "invalid_expiry", Message: "invalid suggested_expiry_days"}
		}
		suggestedDays = *p.SuggestedExpiryDays
	}

	var currentExpiresAt time.Time
	var currentExpiryLongTerm bool
	if target != nil {
		if target.ExpiresAt != nil {
			currentExpiresAt = *target.ExpiresAt
		}
		currentExpiryLongTerm = target.ExpiresAt == nil
	}

	manifestJSON, _ := json.Marshal(entries)
	warningsJSON, _ := json.Marshal(warnings)
	contentSHA := artifactrules.ComputeContentSHA256(entries, netLevel, allowDL)

	// Check whether updating an existing artifact is eligible for direct auto-update.
	var fallbackReason string
	if target != nil {
		switch {
		case opt.Paused():
			fallbackReason = "globally_paused"
		case !p.Interactive:
			fallbackReason = "unattended_caller"
		case target.Status != "active" || (target.ExpiresAt != nil && !target.ExpiresAt.After(now)):
			fallbackReason = "artifact_inactive"
		case !target.AutoUpdateEnabled:
			fallbackReason = "auto_update_disabled"
		case !db.ArtifactAutoUpdateSourceKindMatches(target.AutoUpdateSourceKind, string(sourceKind)) ||
			target.AutoUpdateManager != storedMgr ||
			target.AutoUpdateMachine != machineID ||
			target.AutoUpdateConversation != convID ||
			convID == "":
			fallbackReason = "conversation_changed"
		case networkRank(netLevel) > networkRank(target.NetworkLevel):
			fallbackReason = "network_escalated"
		case !target.AllowDownloads && allowDL:
			fallbackReason = "downloads_escalated"
		case hasSecretWarning:
			fallbackReason = "secret_warning"
		default:
			updated, err := store.AutoUpdateArtifact(ctx, db.ArtifactAutoUpdateInput{
				ArtifactID:     target.ArtifactID,
				Issuer:         issuer,
				OwnerSubject:   ownerSubject,
				SourceKind:     string(sourceKind),
				Manager:        storedMgr,
				Machine:        machineID,
				MachineName:    sourceMachineName,
				Conversation:   convID,
				SessionTitle:   sourceSessionTitle,
				TodoID:         sourceTodoID,
				TodoTitle:      sourceTodoTitle,
				Title:          title,
				Summary:        summary,
				NetworkLevel:   netLevel,
				AllowDownloads: allowDL,
				EntryPath:      "index.html",
				ManifestJSON:   manifestJSON,
				ContentSHA256:  contentSHA,
				TotalBytes:     totalBytes,
				FileCount:      len(entries),
				Note:           strings.TrimSpace(p.Note),
				MaxVersions:    opt.MaxVersionsPerSite,
				Now:            now,
			})
			if err == nil {
				var pubURL string
				if rawTok, err := opt.OpenLink(updated.TokenSealed); err == nil {
					pubURL = opt.PublicURL(rawTok)
				}
				var expTime time.Time
				if updated.ExpiresAt != nil {
					expTime = *updated.ExpiresAt
				}
				return assistantwire.ArtifactDraftSubmitResult{
					Status:                assistantwire.ArtifactSubmitAutoUpdated,
					ContentSHA256:         updated.ContentSHA256,
					Title:                 updated.Title,
					Summary:               updated.Summary,
					Warnings:              warnings,
					NetworkLevel:          updated.NetworkLevel,
					AllowDownloads:        updated.AllowDownloads,
					SuggestedExpiryDays:   suggestedDays,
					CurrentExpiresAt:      expTime,
					CurrentExpiryLongTerm: updated.ExpiresAt == nil,
					FileCount:             updated.FileCount,
					TotalBytes:            updated.TotalBytes,
					ArtifactID:            assistantwire.ArtifactID(updated.ArtifactID),
					Version:               updated.CurrentVersion,
					URL:                   pubURL,
					ExpiresAt:             expTime,
				}, nil
			}
			if !errors.Is(err, db.ErrArtifactAutoUpdateBlocked) {
				return assistantwire.ArtifactDraftSubmitResult{}, err
			}
			fallbackReason = "auto_update_blocked"
		}
	}

	// Never allow auto-update opt-in for non-interactive callers or missing conversation IDs.
	allowAutoOptIn := p.Interactive && p.AllowAutoUpdateOptIn && convID != ""

	draft, err := store.CreateArtifactDraft(ctx, db.ArtifactDraftInput{
		Issuer:              issuer,
		OwnerSubject:        ownerSubject,
		SourceKind:          string(sourceKind),
		SourceManager:       storedMgr,
		SourceMachine:       machineID,
		SourceMachineName:   sourceMachineName,
		SourceConversation:  convID,
		SourceSessionTitle:  sourceSessionTitle,
		SourceTodoID:        sourceTodoID,
		SourceTodoTitle:     sourceTodoTitle,
		AllowAutoUpdateOpt:  allowAutoOptIn,
		TargetArtifactID:    targetID,
		Title:               title,
		Summary:             summary,
		NetworkLevel:        netLevel,
		AllowDownloads:      allowDL,
		EntryPath:           "index.html",
		ManifestJSON:        manifestJSON,
		ContentSHA256:       contentSHA,
		TotalBytes:          totalBytes,
		FileCount:           len(entries),
		WarningsJSON:        warningsJSON,
		SuggestedExpiryDays: suggestedDays,
		FallbackReason:      fallbackReason,
		ExpiresAt:           now.Add(DraftTTL),
		Now:                 now,
	}, opt.MaxPendingDraftsPerOwner)
	if err != nil {
		if errors.Is(err, db.ErrArtifactQuotaExceeded) {
			return assistantwire.ArtifactDraftSubmitResult{}, &rpc.Error{Code: "quota_exceeded", Message: "too many pending drafts"}
		}
		if errors.Is(err, db.ErrArtifactNotActive) {
			return assistantwire.ArtifactDraftSubmitResult{}, &rpc.Error{Code: "not_active", Message: "target published page is not active"}
		}
		if errors.Is(err, db.ErrArtifactNotFound) {
			return assistantwire.ArtifactDraftSubmitResult{}, &rpc.Error{Code: "not_found", Message: "target artifact not found"}
		}
		return assistantwire.ArtifactDraftSubmitResult{}, err
	}

	previewURL, err := mintPreviewURL(ctx, store, opt.PreviewURL, issuer, ownerSubject, "draft", draft.DraftID, draft.Revision, DraftPreviewTTL, now)
	if err != nil {
		return assistantwire.ArtifactDraftSubmitResult{}, err
	}

	return assistantwire.ArtifactDraftSubmitResult{
		Status:                assistantwire.ArtifactSubmitPendingConfirmation,
		DraftID:               assistantwire.ArtifactDraftID(draft.DraftID),
		Revision:              draft.Revision,
		ContentSHA256:         draft.ContentSHA256,
		PreviewURL:            previewURL,
		Title:                 draft.Title,
		Summary:               draft.Summary,
		FallbackReason:        fallbackReason,
		Warnings:              warnings,
		NetworkLevel:          draft.NetworkLevel,
		AllowDownloads:        draft.AllowDownloads,
		SuggestedExpiryDays:   draft.SuggestedExpiryDays,
		CurrentExpiresAt:      currentExpiresAt,
		CurrentExpiryLongTerm: currentExpiryLongTerm,
		AllowAutoUpdateOptIn:  draft.AllowAutoUpdateOptIn,
		FileCount:             draft.FileCount,
		TotalBytes:            draft.TotalBytes,
	}, nil
}

func validNetworkLevel(level string) bool {
	switch level {
	case artifactrules.CSPOffline, artifactrules.CSPStandard, artifactrules.CSPOpen:
		return true
	default:
		return false
	}
}

func networkRank(level string) int {
	switch level {
	case artifactrules.CSPOffline:
		return 0
	case artifactrules.CSPStandard:
		return 1
	case artifactrules.CSPOpen:
		return 2
	default:
		return 99
	}
}
