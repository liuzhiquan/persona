package artifactapp

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
	"github.com/nwverse/persona/server/internal/wireids"
)

// ConversationStore lists the pages, origin conversations and drafts visible to a manager session.
type ConversationStore interface {
	ListArtifactsForOwner(ctx context.Context, issuer, ownerSubject string) ([]db.PublishedArtifact, error)
	ListArtifactOriginConversationsForOwner(ctx context.Context, issuer, ownerSubject string) (map[string]db.ArtifactOriginConversation, error)
	ListArtifactDraftsForOwner(ctx context.Context, issuer, ownerSubject string, now time.Time) ([]db.PublishedArtifactDraft, error)
}

// MatchesCallerSession reports whether an artifact or origin conversation belongs to the calling manager session.
func MatchesCallerSession(
	art db.PublishedArtifact,
	orig db.ArtifactOriginConversation,
	hasOrig bool,
	sourceKind assistantwire.ArtifactSourceKind,
	storedMgr, machineID, convID string,
) bool {
	if convID == "" {
		return false
	}
	if db.ArtifactAutoUpdateSourceKindMatches(art.AutoUpdateSourceKind, string(sourceKind)) &&
		art.AutoUpdateManager == storedMgr &&
		art.AutoUpdateMachine == machineID &&
		art.AutoUpdateConversation == convID {
		return true
	}
	if hasOrig &&
		orig.SourceKind == string(sourceKind) &&
		orig.SourceManager == storedMgr &&
		orig.SourceConversation == convID &&
		((sourceKind == assistantwire.ArtifactSourceAgentSession && orig.SourceMachine != "" && orig.SourceMachine == machineID) ||
			(sourceKind != assistantwire.ArtifactSourceAgentSession && (orig.SourceMachine == "" || machineID == "" || orig.SourceMachine == machineID))) {
		return true
	}
	return false
}

func ListConversations(
	ctx context.Context, store ConversationStore,
	resolveOrigin func(machineID, sessionID, storedMachineName, storedSessionTitle string) (string, string),
	issuer, ownerSubject, storedMgr string, now time.Time,
	p assistantwire.ArtifactConversationListParams,
) (assistantwire.ArtifactConversationListResult, error) {
	arts, err := store.ListArtifactsForOwner(ctx, issuer, ownerSubject)
	if err != nil {
		return assistantwire.ArtifactConversationListResult{}, err
	}
	origins, err := store.ListArtifactOriginConversationsForOwner(ctx, issuer, ownerSubject)
	if err != nil {
		return assistantwire.ArtifactConversationListResult{}, err
	}
	drafts, err := store.ListArtifactDraftsForOwner(ctx, issuer, ownerSubject, now)
	if err != nil {
		return assistantwire.ArtifactConversationListResult{}, err
	}
	listSourceKind := p.SourceKind
	if listSourceKind == "" {
		listSourceKind = assistantwire.ArtifactSourceAssistantTool
	}
	artOut := make([]assistantwire.ArtifactSummaryItem, 0, len(arts))
	for _, a := range arts {
		orig, hasOrig := origins[a.ArtifactID]
		sameConv := MatchesCallerSession(a, orig, hasOrig, listSourceKind, storedMgr, string(p.MachineID), string(p.ConversationID))
		if listSourceKind == assistantwire.ArtifactSourceAgentSession && !sameConv {
			continue
		}
		var expTime time.Time
		if a.ExpiresAt != nil {
			expTime = *a.ExpiresAt
		}
		machineName, sessionTitle := resolveOrigin(a.SourceMachine, a.SourceSession, a.SourceMachineName, a.SourceSessionTitle)
		artOut = append(artOut, assistantwire.ArtifactSummaryItem{
			ArtifactID:         assistantwire.ArtifactID(a.ArtifactID),
			Title:              a.Title,
			Status:             assistantwire.ArtifactStatus(a.Status),
			CurrentVersion:     a.CurrentVersion,
			NetworkLevel:       a.NetworkLevel,
			AllowDownloads:     a.AllowDownloads,
			FileCount:          a.FileCount,
			TotalBytes:         a.TotalBytes,
			AutoUpdateEnabled:  a.AutoUpdateEnabled,
			SameConversation:   sameConv,
			SourceKind:         artifactrules.SourceKindOf(a.SourceKind, a.AutoUpdateConversation),
			SourceMachineID:    wireids.MachineID(a.SourceMachine),
			SourceMachineName:  machineName,
			SourceSessionID:    wireids.SessionID(a.SourceSession),
			SourceSessionTitle: sessionTitle,
			SourceTodoID:       wireids.TodoID(a.SourceTodoID),
			SourceTodoTitle:    a.SourceTodoTitle,
			ExpiresAt:          expTime,
			GuestAppend:        a.GuestAppendEnabled,
			UpdatedAt:          a.UpdatedAt,
		})
	}
	draftOut := make([]assistantwire.ArtifactDraftSummaryItem, 0, len(drafts))
	for _, d := range drafts {
		if listSourceKind == assistantwire.ArtifactSourceAgentSession {
			if d.SourceKind != string(assistantwire.ArtifactSourceAgentSession) ||
				d.SourceManager != storedMgr ||
				d.SourceMachine != string(p.MachineID) ||
				d.SourceConversation != string(p.ConversationID) {
				continue
			}
		}
		machineName, sessionTitle := resolveOrigin(d.SourceMachine, d.SourceConversation, d.SourceMachineName, d.SourceSessionTitle)
		draftOut = append(draftOut, assistantwire.ArtifactDraftSummaryItem{
			DraftID:            assistantwire.ArtifactDraftID(d.DraftID),
			Title:              d.Title,
			Status:             assistantwire.ArtifactDraftStatus(d.Status),
			Revision:           d.Revision,
			TargetArtifact:     assistantwire.ArtifactID(d.TargetArtifactID),
			NetworkLevel:       d.NetworkLevel,
			AllowDownloads:     d.AllowDownloads,
			FileCount:          d.FileCount,
			TotalBytes:         d.TotalBytes,
			SourceKind:         assistantwire.ArtifactSourceKind(d.SourceKind),
			SourceMachineID:    wireids.MachineID(d.SourceMachine),
			SourceMachineName:  machineName,
			SourceSessionID:    wireids.SessionID(d.SourceConversation),
			SourceSessionTitle: sessionTitle,
			SourceTodoID:       wireids.TodoID(d.SourceTodoID),
			SourceTodoTitle:    d.SourceTodoTitle,
			ExpiresAt:          d.ExpiresAt,
			UpdatedAt:          d.UpdatedAt,
		})
	}
	return assistantwire.ArtifactConversationListResult{
		Artifacts: artOut,
		Drafts:    draftOut,
	}, nil
}
