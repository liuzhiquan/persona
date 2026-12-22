package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/buswire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
	artifactapp "github.com/nwverse/persona/server/internal/hub/artifacts/app"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

const meshMethodArtifactsStateSettled = "artifacts.state.settled"

type meshArtifactStateSettled struct {
	ManagerID string                                  `json:"manager_id"`
	Event     assistantwire.ArtifactStateSettledEvent `json:"event"`
}

func init() {
	handleTypedBus(assistantwire.MethodArtifactsStateList, "artifacts state list: ", (*Hub).busArtifactsStateList)
	handleTypedBus(assistantwire.MethodArtifactsStateGet, "artifacts state get: ", (*Hub).busArtifactsStateGet)
	handleTypedBus(assistantwire.MethodArtifactsStateSet, "artifacts state set: ", (*Hub).busArtifactsStateSet)
	handleTypedBus(assistantwire.MethodArtifactsStateDelete, "artifacts state delete: ", (*Hub).busArtifactsStateDelete)
	handleTypedBus(assistantwire.MethodArtifactsStateBindCard, "artifacts state bind card: ", (*Hub).busArtifactsStateBindCard)
	handleTypedBus(assistantwire.MethodArtifactsStateCancel, "artifacts state cancel: ", (*Hub).busArtifactsStateCancel)
}

func (h *Hub) authorizeArtifactStateCaller(
	ctx context.Context,
	caller artifactBusCaller,
	sc assistantwire.ArtifactStateCaller,
	artifactID assistantwire.ArtifactID,
	write bool,
) (*db.DB, string, string, db.PublishedArtifact, error) {
	if h.artifactsOrigin() == "" {
		return nil, "", "", db.PublishedArtifact{}, errArtifactBusDisabled()
	}
	targetID := strings.TrimSpace(string(artifactID))
	if targetID == "" {
		return nil, "", "", db.PublishedArtifact{}, &rpc.Error{Code: "invalid_request", Message: "target_artifact_id is required"}
	}
	sourceKind := sc.SourceKind
	if sourceKind == "" {
		sourceKind = assistantwire.ArtifactSourceAssistantTool
	}
	if sourceKind != assistantwire.ArtifactSourceAssistantTool && sourceKind != assistantwire.ArtifactSourceAgentSession {
		return nil, "", "", db.PublishedArtifact{}, &rpc.Error{Code: "invalid_request", Message: "invalid source_kind"}
	}
	if write && !sc.Interactive {
		return nil, "", "", db.PublishedArtifact{}, &rpc.Error{Code: "forbidden", Message: "scheduled routines and background supervision have read-only access to published page data"}
	}
	machineID := strings.TrimSpace(string(sc.MachineID))
	convID := strings.TrimSpace(string(sc.ConversationID))
	if sourceKind == assistantwire.ArtifactSourceAgentSession && (machineID == "" || convID == "") {
		return nil, "", "", db.PublishedArtifact{}, &rpc.Error{Code: "invalid_request", Message: "machine_id and conversation_id are required for agent_session page data access"}
	}
	s, ok := h.artifactStore()
	if !ok || h.hubID() == "" {
		return nil, "", "", db.PublishedArtifact{}, errArtifactBusUnavailable()
	}
	issuer := h.hubID()
	ownerSubject, err := s.ResolveArtifactManagerOwner(ctx, issuer, caller.ownerLookupManagerID())
	if err != nil {
		if errors.Is(err, db.ErrOwnerAdmission) {
			return nil, "", "", db.PublishedArtifact{}, errArtifactManagerOwnerUnbound()
		}
		return nil, "", "", db.PublishedArtifact{}, errArtifactBusUnavailable()
	}
	art, err := s.GetArtifactForOwner(ctx, issuer, ownerSubject, targetID)
	if err != nil {
		return nil, "", "", db.PublishedArtifact{}, artifactrules.StateBusError(err)
	}
	if sourceKind == assistantwire.ArtifactSourceAgentSession {
		orig, hasOrig, err := s.GetArtifactOriginConversationForOwner(ctx, issuer, ownerSubject, art.ArtifactID)
		if err != nil {
			return nil, "", "", db.PublishedArtifact{}, errArtifactBusUnavailable()
		}
		if !artifactapp.MatchesCallerSession(art, orig, hasOrig, sourceKind, caller.storedManagerID(), machineID, convID) {
			return nil, "", "", db.PublishedArtifact{}, &rpc.Error{Code: "origin_mismatch", Message: "only the Agent session that published this page can access its data"}
		}
	}
	return s, issuer, ownerSubject, art, nil
}

func (h *Hub) busArtifactsStateList(ctx context.Context, c *busConn, p assistantwire.ArtifactStateListParams) (assistantwire.ArtifactStateListResult, error) {
	if err := h.requireArtifactManagerBus(c); err != nil {
		return assistantwire.ArtifactStateListResult{}, err
	}
	if h.isMember() {
		var out assistantwire.ArtifactStateListResult
		if err := h.forwardArtifactBusRPC(ctx, c, assistantwire.MethodArtifactsStateList.Name, p, &out); err != nil {
			return assistantwire.ArtifactStateListResult{}, err
		}
		return out, nil
	}
	return h.handleArtifactsStateList(ctx, artifactBusCaller{managerID: c.managerID()}, p)
}

func (h *Hub) handleArtifactsStateList(ctx context.Context, caller artifactBusCaller, p assistantwire.ArtifactStateListParams) (assistantwire.ArtifactStateListResult, error) {
	s, issuer, ownerSubject, art, err := h.authorizeArtifactStateCaller(ctx, caller, p.ArtifactStateCaller, p.ArtifactID, false)
	if err != nil {
		return assistantwire.ArtifactStateListResult{}, err
	}
	return artifactapp.New(s, &h.artifacts.pending).ListState(ctx, issuer, ownerSubject, art, p)
}

func (h *Hub) busArtifactsStateGet(ctx context.Context, c *busConn, p assistantwire.ArtifactStateGetParams) (assistantwire.ArtifactStateGetResult, error) {
	if err := h.requireArtifactManagerBus(c); err != nil {
		return assistantwire.ArtifactStateGetResult{}, err
	}
	if h.isMember() {
		var out assistantwire.ArtifactStateGetResult
		if err := h.forwardArtifactBusRPC(ctx, c, assistantwire.MethodArtifactsStateGet.Name, p, &out); err != nil {
			return assistantwire.ArtifactStateGetResult{}, err
		}
		return out, nil
	}
	return h.handleArtifactsStateGet(ctx, artifactBusCaller{managerID: c.managerID()}, p)
}

func (h *Hub) handleArtifactsStateGet(ctx context.Context, caller artifactBusCaller, p assistantwire.ArtifactStateGetParams) (assistantwire.ArtifactStateGetResult, error) {
	s, issuer, ownerSubject, art, err := h.authorizeArtifactStateCaller(ctx, caller, p.ArtifactStateCaller, p.ArtifactID, false)
	if err != nil {
		return assistantwire.ArtifactStateGetResult{}, err
	}
	return artifactapp.New(s, &h.artifacts.pending).GetState(ctx, issuer, ownerSubject, art, p)
}

func (h *Hub) busArtifactsStateSet(ctx context.Context, c *busConn, p assistantwire.ArtifactStateSetParams) (assistantwire.ArtifactStateSetResult, error) {
	if err := h.requireArtifactManagerBus(c); err != nil {
		return assistantwire.ArtifactStateSetResult{}, err
	}
	if h.isMember() {
		var out assistantwire.ArtifactStateSetResult
		if err := h.forwardArtifactBusRPC(ctx, c, assistantwire.MethodArtifactsStateSet.Name, p, &out); err != nil {
			return assistantwire.ArtifactStateSetResult{}, err
		}
		return out, nil
	}
	return h.handleArtifactsStateSet(ctx, artifactBusCaller{managerID: c.managerID()}, p)
}

func (h *Hub) handleArtifactsStateSet(ctx context.Context, caller artifactBusCaller, p assistantwire.ArtifactStateSetParams) (assistantwire.ArtifactStateSetResult, error) {
	s, issuer, ownerSubject, art, err := h.authorizeArtifactStateCaller(ctx, caller, p.ArtifactStateCaller, p.ArtifactID, true)
	if err != nil {
		return assistantwire.ArtifactStateSetResult{}, err
	}
	now := time.Now().UTC()
	return artifactapp.New(s, &h.artifacts.pending).SetState(ctx, now, h.artifactLimits().MaxPendingDraftsPerOwner,
		issuer, ownerSubject, caller.storedManagerID(), art, p, h.artifactStateLimits())
}

func (h *Hub) busArtifactsStateDelete(ctx context.Context, c *busConn, p assistantwire.ArtifactStateDeleteParams) (assistantwire.ArtifactStateDeleteResult, error) {
	if err := h.requireArtifactManagerBus(c); err != nil {
		return assistantwire.ArtifactStateDeleteResult{}, err
	}
	if h.isMember() {
		var out assistantwire.ArtifactStateDeleteResult
		if err := h.forwardArtifactBusRPC(ctx, c, assistantwire.MethodArtifactsStateDelete.Name, p, &out); err != nil {
			return assistantwire.ArtifactStateDeleteResult{}, err
		}
		return out, nil
	}
	return h.handleArtifactsStateDelete(ctx, artifactBusCaller{managerID: c.managerID()}, p)
}

func (h *Hub) handleArtifactsStateDelete(ctx context.Context, caller artifactBusCaller, p assistantwire.ArtifactStateDeleteParams) (assistantwire.ArtifactStateDeleteResult, error) {
	s, issuer, ownerSubject, art, err := h.authorizeArtifactStateCaller(ctx, caller, p.ArtifactStateCaller, p.ArtifactID, true)
	if err != nil {
		return assistantwire.ArtifactStateDeleteResult{}, err
	}
	now := time.Now().UTC()
	return artifactapp.New(s, &h.artifacts.pending).DeleteState(ctx, now, h.artifactLimits().MaxPendingDraftsPerOwner,
		issuer, ownerSubject, caller.storedManagerID(), art, p)
}

func (h *Hub) busArtifactsStateBindCard(ctx context.Context, c *busConn, p assistantwire.ArtifactStateBindCardParams) (buswire.None, error) {
	if err := h.requireArtifactManagerBus(c); err != nil {
		return buswire.None{}, err
	}
	if h.isMember() {
		var out buswire.None
		if err := h.forwardArtifactBusRPC(ctx, c, assistantwire.MethodArtifactsStateBindCard.Name, p, &out); err != nil {
			return buswire.None{}, err
		}
		return out, nil
	}
	return h.handleArtifactsStateBindCard(artifactBusCaller{managerID: c.managerID()}, p)
}

func (h *Hub) handleArtifactsStateBindCard(caller artifactBusCaller, p assistantwire.ArtifactStateBindCardParams) (buswire.None, error) {
	if p.PendingID == "" || p.InteractionID == "" || p.ConfirmLabel == "" || p.DeclineLabel == "" {
		return buswire.None{}, &rpc.Error{Code: "invalid_request", Message: "pending_id, interaction_id, confirm_label and decline_label are required"}
	}
	if h.hubID() == "" {
		return buswire.None{}, errArtifactBusUnavailable()
	}
	err := h.artifacts.pending.Bind(time.Now().UTC(), h.hubID(), caller.storedManagerID(),
		string(p.PendingID), string(p.InteractionID), p.QuestionText, p.ConfirmLabel, p.DeclineLabel)
	if err != nil {
		return buswire.None{}, err
	}
	return buswire.None{}, nil
}

func (h *Hub) busArtifactsStateCancel(ctx context.Context, c *busConn, p assistantwire.ArtifactStateCancelParams) (buswire.None, error) {
	if err := h.requireArtifactManagerBus(c); err != nil {
		return buswire.None{}, err
	}
	if h.isMember() {
		var out buswire.None
		if err := h.forwardArtifactBusRPC(ctx, c, assistantwire.MethodArtifactsStateCancel.Name, p, &out); err != nil {
			return buswire.None{}, err
		}
		return out, nil
	}
	return h.handleArtifactsStateCancel(artifactBusCaller{managerID: c.managerID()}, p)
}

func (h *Hub) handleArtifactsStateCancel(caller artifactBusCaller, p assistantwire.ArtifactStateCancelParams) (buswire.None, error) {
	if p.PendingID == "" {
		return buswire.None{}, &rpc.Error{Code: "invalid_request", Message: "pending_id is required"}
	}
	storedMgr := caller.storedManagerID()
	clearIxID := h.artifacts.pending.Cancel(string(p.PendingID), storedMgr)
	if caller.isRelayed() && clearIxID != "" {
		h.clearRelayedArtifactCard(storedMgr, clearIxID, time.Time{})
	}
	return buswire.None{}, nil
}

// cancelPendingArtifactStateByInteraction is called by the interaction lifecycle outside the artifacts files.
func (h *Hub) cancelPendingArtifactStateByInteraction(storedManager, interactionID string) {
	h.artifacts.pending.CancelByInteraction(storedManager, interactionID)
}

// artifactStateInteractionGate intercepts POST /api/v1/interactions/{id}/resolve when id is a
// Hub-tracked public-read state confirmation card. It enforces live interactive human owner
// admission and applies the staged write/delete only after explicit confirmation.
func (h *Hub) artifactStateInteractionGate(w http.ResponseWriter, r *http.Request, interactionID string, res proto.Resolution) bool {
	if interactionID == "" || h.hubID() == "" {
		return false
	}
	now := time.Now().UTC()
	peek, ok := h.artifacts.pending.Peek(now, h.hubID(), interactionID)
	if !ok {
		return false
	}

	caller, s, admitErr := h.admitArtifactHumanOwner(r)
	if admitErr != nil {
		h.writeArtifactAdmissionErr(w, r, admitErr)
		return true
	}
	if caller.OwnerSubject != peek.OwnerSubject() {
		h.artifactErr(w, r, http.StatusForbidden, "human_owner_required", "artifacts.human_owner_required")
		return true
	}

	var choice string // "confirm" | "decline"
	if res.Cancel || res.Dismiss {
		choice = "decline"
	} else if len(res.Answers) == 1 {
		var chosen string
		for q, a := range res.Answers {
			if peek.QuestionText() == "" || q == peek.QuestionText() {
				chosen = a
			}
		}
		switch {
		case chosen != "" && chosen == peek.ConfirmLabel():
			choice = "confirm"
		case chosen != "" && chosen == peek.DeclineLabel():
			choice = "decline"
		}
	}
	if choice == "" {
		h.artifactErr(w, r, http.StatusBadRequest, "invalid_request", "artifacts.invalid_request")
		return true
	}

	op, taken := h.artifacts.pending.Take(now, h.hubID(), interactionID, peek.PendingID())
	if !taken {
		h.artifactErr(w, r, http.StatusNotFound, "not_found", "artifacts.not_found")
		return true
	}

	ev := op.Event()
	if choice == "decline" {
		ev.Status = assistantwire.ArtifactStateSettledDeclined
		h.notifyArtifactStateSettled(op, ev)
	} else {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		var applyErr error
		ev, applyErr = artifactapp.New(s, &h.artifacts.pending).Apply(ctx, now, caller.Issuer, caller.OwnerSubject, h.artifactStateLimits(), op)
		if applyErr != nil {
			h.notifyArtifactStateSettled(op, ev)
			h.writeArtifactStateApplyErr(w, r, applyErr)
			return true
		}
		h.notifyArtifactStateSettled(op, ev)
	}

	_, pending := h.pendingInteraction(interactionID)
	if pending && op.SourceManager() != "" && h.busConnOf(op.SourceManager()) != nil {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactStateInteractionResolveResponse{
		OK:         true,
		Status:     ev.Status,
		ArtifactID: ev.ArtifactID,
		Scope:      ev.Scope,
		Key:        ev.Key,
	})
	return true
}

type artifactStateInteractionResolveResponse struct {
	OK         bool                                     `json:"ok"`
	Status     assistantwire.ArtifactStateSettledStatus `json:"status"`
	ArtifactID assistantwire.ArtifactID                 `json:"artifact_id"`
	Scope      assistantwire.ArtifactStateScope         `json:"scope"`
	Key        string                                   `json:"key"`
}

func (h *Hub) writeArtifactStateApplyErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, db.ErrArtifactStateLocked):
		h.artifactErr(w, r, http.StatusForbidden, "state_locked", "artifacts.state_locked")
	case errors.Is(err, db.ErrArtifactStateConflict):
		h.artifactErr(w, r, http.StatusConflict, "conflict", "artifacts.state_conflict")
	case errors.Is(err, db.ErrArtifactStateQuotaExceeded):
		h.artifactErr(w, r, http.StatusConflict, "quota_exceeded", "artifacts.quota_exceeded")
	case errors.Is(err, db.ErrArtifactStateValueTooLarge):
		h.artifactErr(w, r, http.StatusRequestEntityTooLarge, "value_too_large", "artifacts.state_value_too_large")
	case errors.Is(err, db.ErrArtifactNotFound):
		h.artifactErr(w, r, http.StatusNotFound, "not_found", "artifacts.not_found")
	default:
		h.artifactErr(w, r, http.StatusInternalServerError, "unavailable", "artifacts.unavailable")
	}
}

func (h *Hub) notifyArtifactStateSettled(op *artifactapp.Operation, ev assistantwire.ArtifactStateSettledEvent) {
	if op == nil || op.SourceManager() == "" {
		return
	}
	storedManager := op.SourceManager()
	if memberHubID, memberMgrID, relayed := parseArtifactPeerManagerKey(storedManager); relayed {
		if op.InteractionID() != "" {
			h.clearRelayedArtifactCard(storedManager, op.InteractionID(), time.Time{})
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = h.meshCall(ctx, memberHubID, meshMethodArtifactsStateSettled, meshArtifactStateSettled{
				ManagerID: memberMgrID,
				Event:     ev,
			}, nil)
		}()
		return
	}
	_ = h.notifyBus(storedManager, assistantwire.EventArtifactStateSettled, ev)
}

func (h *Hub) meshHandleArtifactsStateSettled(_ context.Context, from string, params json.RawMessage) (any, error) {
	if !h.isMember() || from == "" || from != h.centerID() {
		return nil, &rpc.Error{Code: "forbidden", Message: "unauthorized state settlement"}
	}
	var req meshArtifactStateSettled
	if err := json.Unmarshal(params, &req); err != nil || req.ManagerID == "" {
		return nil, &rpc.Error{Code: "invalid_request", Message: "invalid state settlement payload"}
	}
	_ = h.notifyBus(req.ManagerID, assistantwire.EventArtifactStateSettled, req.Event)
	return map[string]any{"ok": true}, nil
}
