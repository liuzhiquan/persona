package hub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
	artifactapp "github.com/nwverse/persona/server/internal/hub/artifacts/app"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/wireids"
)

func (h *Hub) artifactRoutes(api *http.ServeMux) {
	api.HandleFunc("GET /api/v1/artifacts/config", h.getArtifactsConfig)
	api.HandleFunc("GET /api/v1/artifacts", h.listArtifacts)
	api.HandleFunc("GET /api/v1/artifact-drafts", h.listArtifactDrafts)
	api.HandleFunc("POST /api/v1/artifact-drafts", h.createArtifactDraft)
	api.HandleFunc("GET /api/v1/artifact-drafts/{draft_id}", h.getArtifactDraft)
	api.HandleFunc("POST /api/v1/artifact-drafts/{draft_id}/publish", h.publishArtifactDraft)
	api.HandleFunc("POST /api/v1/artifact-drafts/{draft_id}/decline", h.declineArtifactDraft)
	api.HandleFunc("GET /api/v1/artifacts/{id}", h.getArtifact)
	api.HandleFunc("GET /api/v1/artifacts/{id}/link", h.getArtifactLink)
	api.HandleFunc("GET /api/v1/artifacts/{id}/versions", h.listArtifactVersions)
	api.HandleFunc("POST /api/v1/artifacts/{id}/restore", h.restoreArtifactVersion)
	api.HandleFunc("PATCH /api/v1/artifacts/{id}", h.updateArtifact)
	api.HandleFunc("DELETE /api/v1/artifacts/{id}", h.revokeArtifact)
	api.HandleFunc("POST /api/v1/artifacts/{id}/permanent-delete", h.permanentDeleteArtifact)
	api.HandleFunc("POST /api/v1/artifacts/{id}/republish", h.republishArtifact)
	api.HandleFunc("POST /api/v1/artifacts/{id}/preview-token", h.mintArtifactPreviewToken)
	h.artifactStateRoutes(api)
}

func (h *Hub) artifactErr(w http.ResponseWriter, r *http.Request, status int, code, key string) {
	w.Header().Set("Cache-Control", "no-store")
	writeErrCode(routeLanguageWriter{ResponseWriter: w, language: h.requestLang(r)}, status, code, i18n.Err(key))
}

// admitArtifactHumanOwner enforces live Postgres human-only interactive device admission
// for every owner artifact endpoint (no master token, no node/link, no manager/assistant,
// no extension, no watch/scoped/readonly/pair tokens, on both single-user and registered hubs).
func (h *Hub) admitArtifactHumanOwner(r *http.Request) (db.ArtifactHumanCaller, *db.DB, error) {
	if h.isMember() || forwardedLocal(r) {
		return db.ArtifactHumanCaller{}, nil, db.ErrOwnerAdmission
	}
	p, ok := r.Context().Value(principalKey{}).(principal)
	if !ok || !p.registeredDevice || p.ID == "" || p.Role != roleFull || p.PairHash != "" || p.Extension != "" || p.Machine != "" {
		return db.ArtifactHumanCaller{}, nil, db.ErrOwnerAdmission
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") || len(r.Header.Values("Authorization")) != 1 || r.URL.Query().Has("token") {
		return db.ArtifactHumanCaller{}, nil, db.ErrOwnerAdmission
	}
	rawTok := strings.TrimPrefix(auth, "Bearer ")
	if rawTok == "" {
		return db.ArtifactHumanCaller{}, nil, db.ErrOwnerAdmission
	}
	issuer := h.hubID()
	s, ok := h.artifactStore()
	if !ok || issuer == "" {
		return db.ArtifactHumanCaller{}, nil, errors.New("artifacts store unavailable")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tokenHash := hashToken(rawTok)
	caller, err := s.AdmitArtifactHumanOwner(ctx, issuer, p.ID, tokenHash)
	if errors.Is(err, db.ErrArtifactOwnerEnrollmentRequired) {
		if enrollErr := h.enrollArtifactOwnerDevice(ctx, s, tokenHash); enrollErr != nil {
			return db.ArtifactHumanCaller{}, nil, enrollErr // unavailable, not "needs approval"
		}
		// Admit again whether or not this request bound the device: a concurrent first request from the same device
		// may have bound it first (enrollment then does nothing here), and the credential may have changed meanwhile.
		caller, err = s.AdmitArtifactHumanOwner(ctx, issuer, p.ID, tokenHash)
	}
	if err != nil {
		return db.ArtifactHumanCaller{}, nil, err
	}
	return caller, s, nil
}

// enrollArtifactOwnerDevice binds an interactive owner device that no owner has enrolled yet to the sole owner of a
// single-owner hub on its first owner artifact request (#27892), as its first share would (publicshare/sharing_site.go,
// enrollOnFirstShare): AutoEnrollArtifactOwnerDevice runs the same transaction, checks and audit, and never creates
// an owner. Hubs with two or more owners still need an administrator to approve each new device.
func (h *Hub) enrollArtifactOwnerDevice(ctx context.Context, s *db.DB, tokenHash string) error {
	res, err := s.AutoEnrollArtifactOwnerDevice(ctx, h.hubID(), tokenHash)
	if err != nil {
		h.logf("artifacts: owner device enrollment: %v", err)
		return err
	}
	if res != nil {
		h.logf("artifacts: device %s joined the hub's owner on its first published pages request (audited)", res.Binding.CredentialID)
	}
	return nil
}

func (h *Hub) admitArtifactHumanOrWriteErr(w http.ResponseWriter, r *http.Request) (db.ArtifactHumanCaller, *db.DB, bool) {
	caller, s, err := h.admitArtifactHumanOwner(r)
	if err != nil {
		h.writeArtifactAdmissionErr(w, r, err)
		return db.ArtifactHumanCaller{}, nil, false
	}
	return caller, s, true
}

// writeArtifactAdmissionErr answers a refused owner artifact request: an interactive device that still needs an
// owner's enrollment (on a hub with two or more owners, an administrator approves it) is told so in plain words;
// any other credential is not an owner device.
func (h *Hub) writeArtifactAdmissionErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, db.ErrArtifactOwnerEnrollmentRequired):
		h.artifactErr(w, r, http.StatusForbidden, "owner_enrollment_required", "artifacts.owner_enrollment_required")
	case errors.Is(err, db.ErrOwnerAdmission):
		h.artifactErr(w, r, http.StatusForbidden, "human_owner_required", "artifacts.human_owner_required")
	default:
		h.artifactErr(w, r, http.StatusServiceUnavailable, "unavailable", "artifacts.unavailable")
	}
}

func (h *Hub) artifactPublicURL(rawToken string) string {
	origin := h.artifactsOrigin()
	if origin == "" || rawToken == "" {
		return ""
	}
	return origin + "/s/" + rawToken + "/"
}

func (h *Hub) artifactPreviewURL(rawToken string) string {
	origin := h.artifactsOrigin()
	if origin == "" || rawToken == "" {
		return ""
	}
	return origin + "/p/" + rawToken + "/"
}

func (h *Hub) resolveArtifactOriginDisplay(machineID, sessionID, storedMachineName, storedSessionTitle string) (string, string) {
	machineName := strings.TrimSpace(storedMachineName)
	sessionTitle := strings.TrimSpace(storedSessionTitle)
	if h == nil || machineID == "" {
		return machineName, sessionTitle
	}
	if m := h.localMachine(machineID); m != nil {
		if name := strings.TrimSpace(m.name()); name != "" {
			machineName = name
		}
		if sessionID != "" {
			if sess, ok := m.session(sessionID); ok {
				if title := strings.TrimSpace(sess.Title); title != "" {
					sessionTitle = title
				}
			}
		}
	}
	return machineName, sessionTitle
}

func (h *Hub) artifactPresenter() *artifactapp.Presenter {
	return artifactapp.NewPresenter(h.resolveArtifactOriginDisplay, h.openArtifactLinkToken, h.artifactPublicURL)
}

type artifactDTO = artifactapp.ArtifactDTO

type artifactDraftDTO = artifactapp.DraftDTO

type artifactConfigResponse struct {
	Enabled               bool                  `json:"enabled"`
	PublicOrigin          string                `json:"public_origin"`
	Mode                  string                `json:"mode"`
	DefaultNetwork        string                `json:"default_network"`
	DefaultAllowDownloads bool                  `json:"default_allow_downloads"`
	DefaultExpiryDays     int                   `json:"default_expiry_days"`
	GloballyPaused        bool                  `json:"globally_paused"`
	Limits                ArtifactsLimitsConfig `json:"limits"`
}

type artifactListResponse struct {
	Artifacts      []artifactDTO `json:"artifacts"`
	GloballyPaused bool          `json:"globally_paused"`
}

type artifactSingleResponse struct {
	Artifact artifactDTO `json:"artifact"`
}

type artifactPermanentDeleteResponse struct {
	ArtifactID string `json:"artifact_id"`
	Deleted    bool   `json:"deleted"`
	AuditID    string `json:"audit_id"`
}

type artifactLinkResponse struct {
	URL string `json:"url"`
}

type artifactVersionDTO = artifactapp.VersionDTO

type artifactVersionsResponse struct {
	Versions []artifactVersionDTO `json:"versions"`
}

type artifactPreviewTokenResponse struct {
	PreviewURL string    `json:"preview_url"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type artifactDraftListResponse struct {
	Drafts []artifactDraftDTO `json:"drafts"`
}

type artifactDraftDetailResponse struct {
	Draft      artifactDraftDTO `json:"draft"`
	PreviewURL string           `json:"preview_url"`
}

type artifactDraftSingleResponse struct {
	Draft artifactDraftDTO `json:"draft"`
}

type artifactInteractionResolveResponse struct {
	OK         bool   `json:"ok"`
	Status     string `json:"status"`
	DraftID    string `json:"draft_id"`
	ArtifactID string `json:"artifact_id,omitempty"`
	Version    int    `json:"version,omitempty"`
	AutoUpdate bool   `json:"auto_update,omitempty"`
	URL        string `json:"url,omitempty"`
}

func (h *Hub) getArtifactsConfig(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.admitArtifactHumanOrWriteErr(w, r); !ok {
		return
	}
	origin := h.artifactsOrigin()
	limits := h.artifactLimits()
	var mode, defNet string
	var defDL bool
	if h.cfg != nil && h.cfg.Artifacts != nil {
		mode = h.cfg.Artifacts.effectiveMode()
		defNet = h.cfg.Artifacts.effectiveDefaultNetwork()
		defDL = h.cfg.Artifacts.DefaultAllowDownloads
	} else {
		mode = artifactModePath
		defNet = artifactNetStandard
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactConfigResponse{
		Enabled:               origin != "",
		PublicOrigin:          origin,
		Mode:                  mode,
		DefaultNetwork:        defNet,
		DefaultAllowDownloads: defDL,
		DefaultExpiryDays:     7,
		GloballyPaused:        h.artifacts.paused.Load(),
		Limits:                limits,
	})
}

func (h *Hub) listArtifacts(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	rows, err := s.ListArtifactsForOwner(ctx, caller.Issuer, caller.OwnerSubject)
	if err != nil {
		h.artifactErr(w, r, http.StatusInternalServerError, "unavailable", "artifacts.unavailable")
		return
	}
	now := time.Now().UTC()
	usages, _ := s.ArtifactStateUsagesForOwner(ctx, caller.Issuer, caller.OwnerSubject)
	out := make([]artifactDTO, 0, len(rows))
	for _, a := range rows {
		dto := h.artifactPresenter().Artifact(a, false, now)
		if u, ok := usages[a.ArtifactID]; ok {
			dto.StateBytes, dto.StateKeyCount = u.TotalBytes(), u.TotalKeys()
		}
		out = append(out, dto)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactListResponse{
		Artifacts:      out,
		GloballyPaused: h.artifacts.paused.Load(),
	})
}

func (h *Hub) getArtifact(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	art, err := s.GetArtifactForOwner(ctx, caller.Issuer, caller.OwnerSubject, r.PathValue("id"))
	if errors.Is(err, db.ErrArtifactNotFound) {
		h.artifactErr(w, r, http.StatusNotFound, "not_found", "artifacts.not_found")
		return
	}
	if err != nil {
		h.artifactErr(w, r, http.StatusInternalServerError, "unavailable", "artifacts.unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactSingleResponse{Artifact: h.withArtifactStateUsage(ctx, s, art, h.artifactPresenter().Artifact(art, true, time.Now().UTC()))})
}

func (h *Hub) getArtifactLink(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	art, err := s.GetArtifactForOwner(ctx, caller.Issuer, caller.OwnerSubject, r.PathValue("id"))
	if errors.Is(err, db.ErrArtifactNotFound) {
		h.artifactErr(w, r, http.StatusNotFound, "not_found", "artifacts.not_found")
		return
	}
	if err != nil {
		h.artifactErr(w, r, http.StatusInternalServerError, "unavailable", "artifacts.unavailable")
		return
	}
	now := time.Now().UTC()
	if art.Status != "active" || (art.ExpiresAt != nil && !art.ExpiresAt.After(now)) {
		h.artifactErr(w, r, http.StatusConflict, "not_active", "artifacts.not_active")
		return
	}
	rawTok, err := h.openArtifactLinkToken(art.TokenSealed)
	if err != nil {
		h.artifactErr(w, r, http.StatusConflict, "link_key_unavailable", "artifacts.link_key_unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactLinkResponse{URL: h.artifactPublicURL(rawTok)})
}

func (h *Hub) listArtifactVersions(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	out, err := artifactapp.NewOwnerPages(s, h.artifactDraftOptions()).ListVersions(ctx, caller.Issuer, caller.OwnerSubject, r.PathValue("id"))
	if errors.Is(err, db.ErrArtifactNotFound) {
		h.artifactErr(w, r, http.StatusNotFound, "not_found", "artifacts.not_found")
		return
	}
	if err != nil {
		h.artifactErr(w, r, http.StatusInternalServerError, "unavailable", "artifacts.unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactVersionsResponse{Versions: out})
}

func (h *Hub) restoreArtifactVersion(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	var in struct {
		Version          int   `json:"version"`
		ExpectedRevision int64 `json:"expected_revision"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil || in.Version <= 0 || in.ExpectedRevision <= 0 {
		h.artifactErr(w, r, http.StatusBadRequest, "invalid_request", "artifacts.invalid_request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC()
	art, err := artifactapp.NewOwnerPages(s, h.artifactDraftOptions()).Restore(ctx,
		caller.Issuer, caller.OwnerSubject, caller.CredentialID, r.PathValue("id"), in.Version, in.ExpectedRevision, now)
	if err != nil {
		h.writeArtifactMutationErr(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactSingleResponse{Artifact: h.withArtifactStateUsage(ctx, s, art, h.artifactPresenter().Artifact(art, false, now))})
}

func (h *Hub) updateArtifact(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	var in artifactapp.UpdateInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		h.artifactErr(w, r, http.StatusBadRequest, "invalid_request", "artifacts.invalid_request")
		return
	}
	now := time.Now().UTC()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	art, err := artifactapp.NewOwnerPages(s, h.artifactDraftOptions()).Update(ctx,
		caller.Issuer, caller.OwnerSubject, caller.CredentialID, r.PathValue("id"), in, now)
	if err != nil {
		h.writeArtifactMutationErr(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactSingleResponse{Artifact: h.withArtifactStateUsage(ctx, s, art, h.artifactPresenter().Artifact(art, false, now))})
}

func (h *Hub) revokeArtifact(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	var in struct {
		ExpectedRevision int64 `json:"expected_revision"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil {
		h.artifactErr(w, r, http.StatusBadRequest, "invalid_request", "artifacts.invalid_request")
		return
	}
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			h.artifactErr(w, r, http.StatusBadRequest, "invalid_request", "artifacts.invalid_request")
			return
		}
	}
	if in.ExpectedRevision <= 0 {
		if q := r.URL.Query().Get("expected_revision"); q != "" {
			if n, err := strconv.ParseInt(q, 10, 64); err == nil {
				in.ExpectedRevision = n
			}
		}
	}
	if in.ExpectedRevision <= 0 {
		h.artifactErr(w, r, http.StatusBadRequest, "invalid_request", "artifacts.invalid_request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC()
	art, err := artifactapp.NewOwnerPages(s, h.artifactDraftOptions()).Revoke(ctx,
		caller.Issuer, caller.OwnerSubject, caller.CredentialID, r.PathValue("id"), in.ExpectedRevision, now)
	if err != nil {
		h.writeArtifactMutationErr(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactSingleResponse{Artifact: h.withArtifactStateUsage(ctx, s, art, h.artifactPresenter().Artifact(art, false, now))})
}

func (h *Hub) permanentDeleteArtifact(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	var in struct {
		ExpectedRevision int64 `json:"expected_revision"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil || in.ExpectedRevision <= 0 {
		h.artifactErr(w, r, http.StatusBadRequest, "invalid_request", "artifacts.invalid_request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC()
	res, err := artifactapp.NewOwnerPages(s, h.artifactDraftOptions()).PermanentDelete(ctx,
		caller.Issuer, caller.OwnerSubject, caller.CredentialID, r.PathValue("id"), in.ExpectedRevision, now)
	if err != nil {
		h.writeArtifactMutationErr(w, r, err)
		return
	}
	h.artifacts.views.Clear(res.ArtifactID)
	for _, draft := range res.RevokedDrafts {
		h.notifyArtifactDraftSettled(draft, "withdrawn", "", 0, false, "", nil)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactPermanentDeleteResponse{
		ArtifactID: res.ArtifactID,
		Deleted:    true,
		AuditID:    strconv.FormatInt(res.AuditID, 10),
	})
}

func (h *Hub) republishArtifact(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	if h.artifactsOrigin() == "" {
		h.artifactErr(w, r, http.StatusConflict, "disabled", "artifacts.disabled")
		return
	}
	var in struct {
		ExpectedRevision int64 `json:"expected_revision"`
		ExpiresInDays    *int  `json:"expires_in_days,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil || in.ExpectedRevision <= 0 {
		h.artifactErr(w, r, http.StatusBadRequest, "invalid_request", "artifacts.invalid_request")
		return
	}
	days := 7
	if in.ExpiresInDays != nil {
		days = *in.ExpiresInDays
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC()
	art, publicURL, err := artifactapp.NewOwnerPages(s, h.artifactDraftOptions()).Republish(ctx,
		caller.Issuer, caller.OwnerSubject, caller.CredentialID, r.PathValue("id"), in.ExpectedRevision, days, now)
	if err != nil {
		h.writeArtifactMutationErr(w, r, err)
		return
	}
	dto := h.withArtifactStateUsage(ctx, s, art, h.artifactPresenter().Artifact(art, false, now))
	dto.URL = publicURL
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactSingleResponse{Artifact: dto})
}

func (h *Hub) mintArtifactPreviewToken(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	if h.artifactsOrigin() == "" {
		h.artifactErr(w, r, http.StatusConflict, "disabled", "artifacts.disabled")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC()
	previewURL, err := artifactapp.NewOwnerPages(s, h.artifactDraftOptions()).Preview(ctx, caller.Issuer, caller.OwnerSubject, r.PathValue("id"), now)
	if err != nil {
		h.writeArtifactMutationErr(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactPreviewTokenResponse{PreviewURL: previewURL, ExpiresAt: now.Add(artifactapp.ArtifactPreviewTTL)})
}

func (h *Hub) listArtifactDrafts(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	out, err := artifactapp.ListOwnerDrafts(ctx, s, h.artifactPresenter(), caller.Issuer, caller.OwnerSubject, time.Now().UTC())
	if err != nil {
		h.artifactErr(w, r, http.StatusInternalServerError, "unavailable", "artifacts.unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactDraftListResponse{Drafts: out})
}

func (h *Hub) getArtifactDraft(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	dto, previewURL, err := artifactapp.GetOwnerDraft(ctx, s, h.artifactPresenter(), h.artifactDraftOptions(),
		caller.Issuer, caller.OwnerSubject, r.PathValue("draft_id"), time.Now().UTC())
	if errors.Is(err, db.ErrArtifactNotFound) {
		h.artifactErr(w, r, http.StatusNotFound, "not_found", "artifacts.not_found")
		return
	}
	if err != nil {
		h.artifactErr(w, r, http.StatusInternalServerError, "unavailable", "artifacts.unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactDraftDetailResponse{Draft: dto, PreviewURL: previewURL})
}

func (h *Hub) createArtifactDraft(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	if h.artifactsOrigin() == "" {
		h.artifactErr(w, r, http.StatusConflict, "disabled", "artifacts.disabled")
		return
	}
	limits := h.artifactLimits()
	maxBody := limits.MaxSiteBytes + (1 << 20)
	ct := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))

	q := r.URL.Query()
	reuseDraftID := strings.TrimSpace(q.Get("draft_id"))
	title := strings.TrimSpace(q.Get("title"))
	hasSummary := q.Has("summary")
	summary := strings.TrimSpace(q.Get("summary"))
	netLevel := strings.ToLower(strings.TrimSpace(q.Get("network")))
	targetID := strings.TrimSpace(q.Get("target_artifact_id"))
	allowDL := h.cfg != nil && h.cfg.Artifacts != nil && h.cfg.Artifacts.DefaultAllowDownloads
	hasAllowDL := false
	if rawDL := strings.TrimSpace(q.Get("allow_downloads")); rawDL != "" {
		if parsed, err := strconv.ParseBool(rawDL); err == nil {
			allowDL = parsed
			hasAllowDL = true
		}
	}
	suggestedDays := 7
	hasExpiry := false
	if rawDays := strings.TrimSpace(q.Get("expires_in_days")); rawDays != "" {
		if n, err := strconv.Atoi(rawDays); err == nil {
			suggestedDays = n
			hasExpiry = true
		}
	}

	var files []artifactrules.File
	switch ct {
	case "application/zip", "application/x-zip-compressed":
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			h.artifactErr(w, r, http.StatusRequestEntityTooLarge, "site_too_large", "artifacts.site_too_large")
			return
		}
		files, err = artifactrules.ExtractZip(raw, artifactBundleLimits(limits))
		if err != nil {
			writeErrCode(w, http.StatusBadRequest, "invalid_bundle", err)
			return
		}
	case "text/html":
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limits.MaxFileBytes+1))
		if err != nil || int64(len(raw)) > limits.MaxFileBytes {
			h.artifactErr(w, r, http.StatusRequestEntityTooLarge, "file_too_large", "artifacts.file_too_large")
			return
		}
		files = []artifactrules.File{artifactrules.NewFile("index.html", "", raw)}
	case "application/json", "":
		var in struct {
			DraftID             string  `json:"draft_id"`
			Title               string  `json:"title"`
			Summary             *string `json:"summary"`
			NetworkLevel        string  `json:"network_level"`
			AllowDownloads      *bool   `json:"allow_downloads"`
			TargetArtifactID    string  `json:"target_artifact_id"`
			SuggestedExpiryDays *int    `json:"suggested_expiry_days"`
			HTML                string  `json:"html"`
			Files               []struct {
				Path          string `json:"path"`
				ContentBase64 string `json:"content_base64"`
				ContentText   string `json:"content_text"`
			} `json:"files"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody*2)).Decode(&in); err != nil {
			h.artifactErr(w, r, http.StatusBadRequest, "invalid_request", "artifacts.invalid_request")
			return
		}
		if strings.TrimSpace(in.DraftID) != "" {
			reuseDraftID = strings.TrimSpace(in.DraftID)
		}
		if strings.TrimSpace(in.Title) != "" {
			title = strings.TrimSpace(in.Title)
		}
		if in.Summary != nil {
			summary = strings.TrimSpace(*in.Summary)
			hasSummary = true
		}
		if strings.TrimSpace(in.NetworkLevel) != "" {
			netLevel = strings.ToLower(strings.TrimSpace(in.NetworkLevel))
		}
		if in.AllowDownloads != nil {
			allowDL = *in.AllowDownloads
			hasAllowDL = true
		}
		if strings.TrimSpace(in.TargetArtifactID) != "" {
			targetID = strings.TrimSpace(in.TargetArtifactID)
		}
		if in.SuggestedExpiryDays != nil {
			suggestedDays = *in.SuggestedExpiryDays
			hasExpiry = true
		}
		if len(in.Files) > 0 {
			for _, f := range in.Files {
				var data []byte
				if f.ContentBase64 != "" {
					var err error
					data, err = base64.StdEncoding.DecodeString(f.ContentBase64)
					if err != nil {
						h.artifactErr(w, r, http.StatusBadRequest, "invalid_request", "artifacts.invalid_request")
						return
					}
				} else {
					data = []byte(f.ContentText)
				}
				files = append(files, artifactrules.NewFile(f.Path, "", data))
			}
		} else if in.HTML != "" {
			files = []artifactrules.File{artifactrules.NewFile("index.html", "", []byte(in.HTML))}
		}
	default:
		h.artifactErr(w, r, http.StatusUnsupportedMediaType, "invalid_request", "artifacts.invalid_request")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	now := time.Now().UTC()
	draft, target, previewURL, updated, err := artifactapp.CreateOwnerDraft(
		ctx, s, s, &h.artifacts.blobs, h.artifactPresenter(), h.artifactDraftOptions(),
		caller.Issuer, caller.OwnerSubject, caller.CredentialID,
		artifactapp.OwnerDraftInput{
			DraftID:             reuseDraftID,
			TargetArtifactID:    targetID,
			Title:               title,
			Summary:             summary,
			NetworkLevel:        netLevel,
			AllowDownloads:      allowDL,
			SuggestedExpiryDays: suggestedDays,
			HasSummary:          hasSummary,
			HasAllowDownloads:   hasAllowDL,
			HasExpiry:           hasExpiry,
			Files:               files,
		}, now)
	if err != nil {
		h.writeArtifactMutationErr(w, r, err)
		return
	}
	dto := h.artifactPresenter().Draft(draft, true)
	if target != nil {
		if target.ExpiresAt != nil {
			dto.CurrentExpiresAt = *target.ExpiresAt
		}
		dto.CurrentExpiryLongTerm = target.ExpiresAt == nil
	}
	statusCode := http.StatusCreated
	if updated {
		statusCode = http.StatusOK
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(artifactDraftDetailResponse{Draft: dto, PreviewURL: previewURL})
}

func (h *Hub) publishArtifactDraft(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	if h.artifactsOrigin() == "" {
		h.artifactErr(w, r, http.StatusConflict, "disabled", "artifacts.disabled")
		return
	}
	var in struct {
		ExpectedRevision int64  `json:"expected_revision"`
		ContentSHA256    string `json:"content_sha256"`
		Confirmed        bool   `json:"confirmed"`
		ExpiresInDays    *int   `json:"expires_in_days,omitempty"`
		AutoUpdate       bool   `json:"auto_update"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil ||
		!in.Confirmed || in.ExpectedRevision <= 0 || strings.TrimSpace(in.ContentSHA256) == "" {
		h.artifactErr(w, r, http.StatusBadRequest, "invalid_request", "artifacts.invalid_request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	now := time.Now().UTC()
	draftBefore, art, publicURL, err := artifactapp.PublishOwnerDraft(ctx, s, h.artifactDraftOptions(),
		caller.Issuer, caller.OwnerSubject, caller.CredentialID, r.PathValue("draft_id"),
		in.ExpectedRevision, in.ContentSHA256, in.ExpiresInDays, in.AutoUpdate, now)
	if err != nil {
		h.writeArtifactMutationErr(w, r, err)
		return
	}
	dto := h.withArtifactStateUsage(ctx, s, art, h.artifactPresenter().Artifact(art, false, now))
	if publicURL != "" {
		dto.URL = publicURL
	}
	h.notifyArtifactDraftSettled(draftBefore, "published", art.ArtifactID, art.CurrentVersion, art.AutoUpdateEnabled, dto.URL, art.ExpiresAt)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactSingleResponse{Artifact: dto})
}

func (h *Hub) declineArtifactDraft(w http.ResponseWriter, r *http.Request) {
	caller, s, ok := h.admitArtifactHumanOrWriteErr(w, r)
	if !ok {
		return
	}
	var in struct {
		ExpectedRevision int64 `json:"expected_revision"`
	}
	raw, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			h.artifactErr(w, r, http.StatusBadRequest, "invalid_request", "artifacts.invalid_request")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC()
	draft, err := s.DeclineArtifactDraftForOwner(ctx, caller.Issuer, caller.OwnerSubject, r.PathValue("draft_id"), in.ExpectedRevision, caller.CredentialID, now)
	if err != nil {
		h.writeArtifactMutationErr(w, r, err)
		return
	}
	h.notifyArtifactDraftSettled(draft, "declined", "", 0, false, "", nil)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactDraftSingleResponse{Draft: h.artifactPresenter().Draft(draft, false)})
}

func (h *Hub) notifyArtifactDraftSettled(draft db.PublishedArtifactDraft, status, artifactID string, version int, autoUpdate bool, url string, expiresAt *time.Time) {
	if draft.SourceManager == "" {
		return
	}
	var expTime time.Time
	if expiresAt != nil {
		expTime = *expiresAt
	}
	ev := assistantwire.ArtifactDraftSettledEvent{
		DraftID:        assistantwire.ArtifactDraftID(draft.DraftID),
		InteractionID:  wireids.InteractionID(draft.InteractionID),
		ConversationID: wireids.ConversationID(draft.SourceConversation),
		Status:         assistantwire.ArtifactDraftStatus(status),
		ArtifactID:     assistantwire.ArtifactID(artifactID),
		Version:        version,
		AutoUpdate:     autoUpdate,
		URL:            url,
		ExpiresAt:      expTime,
	}
	if memberHubID, memberMgrID, relayed := parseArtifactPeerManagerKey(draft.SourceManager); relayed {
		if draft.InteractionID != "" {
			h.clearRelayedArtifactCard(draft.SourceManager, draft.InteractionID, time.Time{})
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = h.meshCall(ctx, memberHubID, meshMethodArtifactsDraftSettled, meshArtifactDraftSettled{
				ManagerID: memberMgrID,
				Event:     ev,
			}, nil)
		}()
		return
	}
	_ = h.notifyBus(draft.SourceManager, assistantwire.EventArtifactDraftSettled, ev)
}

func (h *Hub) writeArtifactMutationErr(w http.ResponseWriter, r *http.Request, err error) {
	if bundleErr, ok := artifactapp.BundleValidation(err); ok {
		writeErrCode(w, http.StatusBadRequest, "invalid_bundle", bundleErr)
		return
	}
	switch {
	case errors.Is(err, artifactapp.ErrInvalidRequest):
		h.artifactErr(w, r, http.StatusBadRequest, "invalid_request", "artifacts.invalid_request")
	case errors.Is(err, artifactapp.ErrInvalidExpiry):
		h.artifactErr(w, r, http.StatusBadRequest, "invalid_expiry", "artifacts.invalid_expiry")
	case errors.Is(err, db.ErrOwnerAdmission):
		h.artifactErr(w, r, http.StatusForbidden, "human_owner_required", "artifacts.human_owner_required")
	case errors.Is(err, db.ErrArtifactNotFound):
		h.artifactErr(w, r, http.StatusNotFound, "not_found", "artifacts.not_found")
	case errors.Is(err, db.ErrArtifactDraftChanged):
		h.artifactErr(w, r, http.StatusConflict, "draft_changed", "artifacts.draft_changed")
	case errors.Is(err, db.ErrArtifactRevisionConflict):
		h.artifactErr(w, r, http.StatusConflict, "revision_conflict", "artifacts.revision_conflict")
	case errors.Is(err, db.ErrArtifactQuotaExceeded):
		h.artifactErr(w, r, http.StatusConflict, "quota_exceeded", "artifacts.quota_exceeded")
	case errors.Is(err, db.ErrArtifactNotActive):
		h.artifactErr(w, r, http.StatusConflict, "not_active", "artifacts.not_active")
	case errors.Is(err, db.ErrArtifactInvalidState):
		h.artifactErr(w, r, http.StatusConflict, "invalid_state", "artifacts.invalid_state")
	case errors.Is(err, db.ErrArtifactNotRevoked):
		h.artifactErr(w, r, http.StatusConflict, "not_revoked", "artifacts.not_revoked")
	default:
		h.artifactErr(w, r, http.StatusInternalServerError, "unavailable", "artifacts.unavailable")
	}
}

// artifactInteractionGate intercepts POST /api/v1/interactions/{id}/resolve when id
// corresponds to a Hub-tracked web publishing confirmation card (IxQuestion).
//
// This allows iPhone (with zero iOS changes) and Web to confirm or decline a draft
// using the standard question card while enforcing strictly human-only interactive
// device credentials, owner-subject isolation, and draft revision + content_sha256
// verification directly on the center Hub (zero bus publish RPC).
//
// Returns handled=true if this function has already written the HTTP response.
func (h *Hub) artifactInteractionGate(w http.ResponseWriter, r *http.Request, interactionID string, res proto.Resolution) bool {
	if interactionID == "" {
		return false
	}
	s, ok := h.artifactStore()
	if !ok || h.hubID() == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	draft, err := s.GetPendingArtifactDraftByInteraction(ctx, h.hubID(), interactionID)
	if errors.Is(err, db.ErrArtifactNotFound) {
		return h.artifactStateInteractionGate(w, r, interactionID, res)
	}
	if err != nil {
		h.artifactErr(w, r, http.StatusServiceUnavailable, "unavailable", "artifacts.unavailable")
		return true
	}

	caller, _, admitErr := h.admitArtifactHumanOwner(r)
	if admitErr != nil {
		h.writeArtifactAdmissionErr(w, r, admitErr)
		return true
	}
	if caller.OwnerSubject != draft.OwnerSubject {
		h.artifactErr(w, r, http.StatusForbidden, "human_owner_required", "artifacts.human_owner_required")
		return true
	}

	var binding db.ArtifactInteractionBinding
	if err := json.Unmarshal(draft.InteractionBindingJSON, &binding); err != nil ||
		binding.Revision != draft.Revision || binding.ContentSHA256 != draft.ContentSHA256 {
		h.artifactErr(w, r, http.StatusConflict, "draft_changed", "artifacts.draft_changed")
		return true
	}

	// Determine owner's explicit choice from the IxQuestion resolution.
	var action string // "publish" | "publish_auto" | "decline"
	if res.Cancel || res.Dismiss {
		action = "decline"
	} else if len(res.Answers) == 1 {
		var chosen string
		for q, a := range res.Answers {
			if binding.QuestionText == "" || q == binding.QuestionText {
				chosen = a
			}
		}
		switch {
		case chosen != "" && chosen == binding.PublishLabel:
			action = "publish"
		case chosen != "" && binding.PublishAutoLabel != "" && chosen == binding.PublishAutoLabel:
			action = "publish_auto"
		case chosen != "" && chosen == binding.DeclineLabel:
			action = "decline"
		}
	}
	if action == "" {
		h.artifactErr(w, r, http.StatusBadRequest, "invalid_request", "artifacts.invalid_request")
		return true
	}

	now := time.Now().UTC()
	var settledStatus, artifactID, publishedURL string
	var publishedVer int
	var autoUpdate bool
	var expiresAt *time.Time

	if action == "decline" {
		updated, err := s.DeclineArtifactDraftForOwner(ctx, caller.Issuer, caller.OwnerSubject, draft.DraftID, binding.Revision, caller.CredentialID, now)
		if err != nil {
			h.writeArtifactMutationErr(w, r, err)
			return true
		}
		settledStatus = updated.Status
	} else {
		if h.artifactsOrigin() == "" {
			h.artifactErr(w, r, http.StatusConflict, "disabled", "artifacts.disabled")
			return true
		}
		var exp *time.Time
		var expSet bool
		if draft.TargetArtifactID != "" && draft.SuggestedExpiryDays == assistantwire.ArtifactExpiryKeepCurrent {
			// Preserve the target page's current expiry when the update draft did not request a change.
		} else {
			parsed, valid := artifactrules.ParseExpiryDays(draft.SuggestedExpiryDays, now)
			if !valid {
				if draft.TargetArtifactID == "" {
					parsed, _ = artifactrules.ParseExpiryDays(7, now)
					exp = parsed
					expSet = true
				}
			} else {
				exp = parsed
				expSet = true
			}
		}
		rawTok, tokHash, err := newArtifactToken()
		if err != nil {
			h.artifactErr(w, r, http.StatusInternalServerError, "unavailable", "artifacts.unavailable")
			return true
		}
		sealed, err := h.sealArtifactLinkToken(rawTok)
		if err != nil {
			h.artifactErr(w, r, http.StatusInternalServerError, "unavailable", "artifacts.unavailable")
			return true
		}
		limits := h.artifactLimits()
		art, err := s.PublishArtifactDraft(ctx, db.ArtifactPublishInput{
			DraftID:          draft.DraftID,
			Issuer:           caller.Issuer,
			OwnerSubject:     caller.OwnerSubject,
			ExpectedRevision: binding.Revision,
			ContentSHA256:    binding.ContentSHA256,
			TokenHash:        tokHash,
			TokenSealed:      sealed,
			ExpiresAt:        exp,
			ExpiresAtSet:     expSet,
			AutoUpdate:       action == "publish_auto",
			ByActor:          caller.CredentialID,
			ByCredentialID:   caller.CredentialID,
			MaxActivePerUser: limits.MaxActivePerOwner,
			MaxVersions:      limits.MaxVersionsPerSite,
			Now:              now,
		})
		if err != nil {
			h.writeArtifactMutationErr(w, r, err)
			return true
		}
		settledStatus = "published"
		artifactID = art.ArtifactID
		publishedVer = art.CurrentVersion
		autoUpdate = art.AutoUpdateEnabled
		expiresAt = art.ExpiresAt
		if draft.TargetArtifactID == "" {
			publishedURL = h.artifactPublicURL(rawTok)
		} else if tok, err := h.openArtifactLinkToken(art.TokenSealed); err == nil {
			publishedURL = h.artifactPublicURL(tok)
		}
	}

	h.notifyArtifactDraftSettled(draft, settledStatus, artifactID, publishedVer, autoUpdate, publishedURL, expiresAt)

	// If the interaction is currently tracked in fleetCache and its manager is online,
	// let fleet_link.go forward the resolution so the waiting question card resolves cleanly.
	_, pending := h.pendingInteraction(interactionID)
	if pending && draft.SourceManager != "" && h.busConnOf(draft.SourceManager) != nil {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, artifactInteractionResolveResponse{
		OK:         true,
		Status:     settledStatus,
		DraftID:    draft.DraftID,
		ArtifactID: artifactID,
		Version:    publishedVer,
		AutoUpdate: autoUpdate,
		URL:        publishedURL,
	})
	return true
}
