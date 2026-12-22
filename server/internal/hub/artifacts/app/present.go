package artifactapp

import (
	"encoding/json"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
	"github.com/nwverse/persona/server/internal/wireids"
)

// ArtifactDTO is the owner-page projection. The alias keeps its fields available to the HTTP package without
// adding an exported application record to the layer ratchet.
type ArtifactDTO = artifactDTO

// DraftDTO is the owner draft projection.
type DraftDTO = artifactDraftDTO

type presenter struct {
	resolveOrigin func(machineID, sessionID, storedMachineName, storedSessionTitle string) (string, string)
	openLink      func(sealed string) (string, error)
	publicURL     func(rawToken string) string
}

// Presenter turns stored artifacts and drafts into owner API projections.
type Presenter = presenter

// NewPresenter binds the projection to the hub's display and capability-link adapters.
func NewPresenter(
	resolveOrigin func(machineID, sessionID, storedMachineName, storedSessionTitle string) (string, string),
	openLink func(sealed string) (string, error),
	publicURL func(rawToken string) string,
) *Presenter {
	return &presenter{resolveOrigin: resolveOrigin, openLink: openLink, publicURL: publicURL}
}

type artifactDTO struct {
	ArtifactID             string                            `json:"artifact_id"`
	Title                  string                            `json:"title"`
	Summary                string                            `json:"summary,omitempty"`
	Status                 string                            `json:"status"`
	Expired                bool                              `json:"expired"`
	CurrentVersion         int                               `json:"current_version"`
	Revision               int64                             `json:"revision"`
	NetworkLevel           string                            `json:"network_level"`
	AllowDownloads         bool                              `json:"allow_downloads"`
	EntryPath              string                            `json:"entry_path"`
	ContentSHA256          string                            `json:"content_sha256"`
	TotalBytes             int64                             `json:"total_bytes"`
	FileCount              int                               `json:"file_count"`
	SourceKind             assistantwire.ArtifactSourceKind  `json:"source_kind"`
	SourceMachineID        wireids.MachineID                 `json:"source_machine_id,omitempty"`
	SourceMachineName      string                            `json:"source_machine_name,omitempty"`
	SourceSessionID        wireids.SessionID                 `json:"source_session_id,omitempty"`
	SourceSessionTitle     string                            `json:"source_session_title,omitempty"`
	SourceTodoID           wireids.TodoID                    `json:"source_todo_id,omitempty"`
	SourceTodoTitle        string                            `json:"source_todo_title,omitempty"`
	AutoUpdateEnabled      bool                              `json:"auto_update_enabled"`
	AutoUpdateSourceKind   assistantwire.ArtifactSourceKind  `json:"auto_update_source_kind,omitempty"`
	AutoUpdateMachineID    wireids.MachineID                 `json:"auto_update_machine_id,omitempty"`
	AutoUpdateConversation string                            `json:"auto_update_conversation,omitempty"`
	CanToggleAutoUpdate    bool                              `json:"can_toggle_auto_update"`
	ExpiresAt              *time.Time                        `json:"expires_at,omitempty"`
	ExpiryReminderMuted    bool                              `json:"expiry_reminder_muted,omitempty"`
	ViewCount              int64                             `json:"view_count"`
	LastViewedAt           *time.Time                        `json:"last_viewed_at,omitempty"`
	RevokedAt              *time.Time                        `json:"revoked_at,omitempty"`
	RevokedByKind          string                            `json:"revoked_by_kind,omitempty"`
	RevokedReason          string                            `json:"revoked_reason,omitempty"`
	URL                    string                            `json:"url,omitempty"`
	LinkUnavailable        bool                              `json:"link_unavailable,omitempty"`
	Files                  []assistantwire.ArtifactFileEntry `json:"files,omitempty"`
	CreatedAt              time.Time                         `json:"created_at"`
	UpdatedAt              time.Time                         `json:"updated_at"`
	// The page's stored data (#26565): totals across every scope, and whether the owner made it read-only.
	StateBytes       int64 `json:"state_bytes"`
	StateKeyCount    int   `json:"state_key_count"`
	OwnerStateLocked bool  `json:"owner_state_locked"`
	// Whether visitors may add entries to the page's guest-append scope (#27556).
	GuestAppendEnabled bool `json:"guest_append_enabled"`
}

func (p *presenter) Artifact(a db.PublishedArtifact, includeFiles bool, now time.Time) artifactDTO {
	expired := a.Status == "active" && a.ExpiresAt != nil && !a.ExpiresAt.After(now)
	sourceKind := artifactrules.SourceKindOf(a.SourceKind, a.AutoUpdateConversation)
	sourceMachine := a.SourceMachine
	sourceSession := a.SourceSession
	if sourceMachine == "" && a.AutoUpdateMachine != "" {
		sourceMachine = a.AutoUpdateMachine
	}
	if sourceSession == "" && a.AutoUpdateConversation != "" {
		sourceSession = a.AutoUpdateConversation
	}
	machineName, sessionTitle := p.resolveOrigin(sourceMachine, sourceSession, a.SourceMachineName, a.SourceSessionTitle)
	var autoKind assistantwire.ArtifactSourceKind
	if a.AutoUpdateSourceKind != "" {
		autoKind = assistantwire.ArtifactSourceKind(a.AutoUpdateSourceKind)
	} else if a.AutoUpdateConversation != "" {
		autoKind = assistantwire.ArtifactSourceAssistantTool
	}
	dto := artifactDTO{
		ArtifactID:             a.ArtifactID,
		Title:                  a.Title,
		Summary:                a.Summary,
		Status:                 a.Status,
		Expired:                expired,
		CurrentVersion:         a.CurrentVersion,
		Revision:               a.Revision,
		NetworkLevel:           a.NetworkLevel,
		AllowDownloads:         a.AllowDownloads,
		EntryPath:              a.EntryPath,
		ContentSHA256:          a.ContentSHA256,
		TotalBytes:             a.TotalBytes,
		FileCount:              a.FileCount,
		SourceKind:             sourceKind,
		SourceMachineID:        wireids.MachineID(sourceMachine),
		SourceMachineName:      machineName,
		SourceSessionID:        wireids.SessionID(sourceSession),
		SourceSessionTitle:     sessionTitle,
		SourceTodoID:           wireids.TodoID(a.SourceTodoID),
		SourceTodoTitle:        a.SourceTodoTitle,
		AutoUpdateEnabled:      a.AutoUpdateEnabled,
		AutoUpdateSourceKind:   autoKind,
		AutoUpdateMachineID:    wireids.MachineID(a.AutoUpdateMachine),
		AutoUpdateConversation: a.AutoUpdateConversation,
		CanToggleAutoUpdate:    a.AutoUpdateManager != "" && a.AutoUpdateConversation != "",
		ExpiresAt:              a.ExpiresAt,
		ExpiryReminderMuted:    a.ExpiryReminderMuted,
		ViewCount:              a.ViewCount,
		LastViewedAt:           a.LastViewedAt,
		RevokedAt:              a.RevokedAt,
		RevokedByKind:          a.RevokedByKind,
		RevokedReason:          a.RevokedReason,
		CreatedAt:              a.CreatedAt,
		UpdatedAt:              a.UpdatedAt,
		OwnerStateLocked:       a.OwnerStateLocked,
		GuestAppendEnabled:     a.GuestAppendEnabled,
	}
	if a.Status == "active" && !expired {
		if rawTok, err := p.openLink(a.TokenSealed); err == nil {
			dto.URL = p.publicURL(rawTok)
		} else {
			dto.LinkUnavailable = true
		}
	}
	if includeFiles {
		var files []assistantwire.ArtifactFileEntry
		_ = json.Unmarshal(a.ManifestJSON, &files)
		dto.Files = files
	}
	return dto
}

type artifactDraftDTO struct {
	DraftID               string                            `json:"draft_id"`
	SourceKind            string                            `json:"source_kind"`
	SourceConversation    string                            `json:"source_conversation,omitempty"`
	SourceMachineID       wireids.MachineID                 `json:"source_machine_id,omitempty"`
	SourceMachineName     string                            `json:"source_machine_name,omitempty"`
	SourceSessionID       wireids.SessionID                 `json:"source_session_id,omitempty"`
	SourceSessionTitle    string                            `json:"source_session_title,omitempty"`
	SourceTodoID          wireids.TodoID                    `json:"source_todo_id,omitempty"`
	SourceTodoTitle       string                            `json:"source_todo_title,omitempty"`
	AllowAutoUpdateOptIn  bool                              `json:"allow_auto_update_opt_in"`
	TargetArtifactID      string                            `json:"target_artifact_id,omitempty"`
	Status                string                            `json:"status"`
	Title                 string                            `json:"title"`
	Summary               string                            `json:"summary,omitempty"`
	NetworkLevel          string                            `json:"network_level"`
	AllowDownloads        bool                              `json:"allow_downloads"`
	EntryPath             string                            `json:"entry_path"`
	ContentSHA256         string                            `json:"content_sha256"`
	TotalBytes            int64                             `json:"total_bytes"`
	FileCount             int                               `json:"file_count"`
	Warnings              []assistantwire.ArtifactWarning   `json:"warnings"`
	SuggestedExpiryDays   int                               `json:"suggested_expiry_days"`
	CurrentExpiresAt      time.Time                         `json:"current_expires_at,omitzero"`
	CurrentExpiryLongTerm bool                              `json:"current_expiry_long_term,omitempty"`
	FallbackReason        string                            `json:"fallback_reason,omitempty"`
	Revision              int64                             `json:"revision"`
	PublishedArtifactID   string                            `json:"published_artifact_id,omitempty"`
	PublishedVersion      int                               `json:"published_version,omitempty"`
	InteractionID         string                            `json:"interaction_id,omitempty"`
	Files                 []assistantwire.ArtifactFileEntry `json:"files,omitempty"`
	ExpiresAt             time.Time                         `json:"expires_at"`
	CreatedAt             time.Time                         `json:"created_at"`
	UpdatedAt             time.Time                         `json:"updated_at"`
}

func (p *presenter) Draft(d db.PublishedArtifactDraft, includeFiles bool) artifactDraftDTO {
	var warnings []assistantwire.ArtifactWarning
	_ = json.Unmarshal(d.WarningsJSON, &warnings)
	if warnings == nil {
		warnings = []assistantwire.ArtifactWarning{}
	}
	machineName, sessionTitle := p.resolveOrigin(d.SourceMachine, d.SourceConversation, d.SourceMachineName, d.SourceSessionTitle)
	dto := artifactDraftDTO{
		DraftID:              d.DraftID,
		SourceKind:           d.SourceKind,
		SourceConversation:   d.SourceConversation,
		SourceMachineID:      wireids.MachineID(d.SourceMachine),
		SourceMachineName:    machineName,
		SourceSessionID:      wireids.SessionID(d.SourceConversation),
		SourceSessionTitle:   sessionTitle,
		SourceTodoID:         wireids.TodoID(d.SourceTodoID),
		SourceTodoTitle:      d.SourceTodoTitle,
		AllowAutoUpdateOptIn: d.AllowAutoUpdateOptIn,
		TargetArtifactID:     d.TargetArtifactID,
		Status:               d.Status,
		Title:                d.Title,
		Summary:              d.Summary,
		NetworkLevel:         d.NetworkLevel,
		AllowDownloads:       d.AllowDownloads,
		EntryPath:            d.EntryPath,
		ContentSHA256:        d.ContentSHA256,
		TotalBytes:           d.TotalBytes,
		FileCount:            d.FileCount,
		Warnings:             warnings,
		SuggestedExpiryDays:  d.SuggestedExpiryDays,
		FallbackReason:       d.FallbackReason,
		Revision:             d.Revision,
		PublishedArtifactID:  d.PublishedArtifactID,
		PublishedVersion:     d.PublishedVersion,
		InteractionID:        d.InteractionID,
		ExpiresAt:            d.ExpiresAt,
		CreatedAt:            d.CreatedAt,
		UpdatedAt:            d.UpdatedAt,
	}
	if includeFiles {
		var files []assistantwire.ArtifactFileEntry
		_ = json.Unmarshal(d.ManifestJSON, &files)
		dto.Files = files
	}
	return dto
}
