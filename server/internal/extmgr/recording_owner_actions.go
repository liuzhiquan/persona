package extmgr

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/db"
)

// Recording owner-selected Agent handoffs (Wave C5c2). The public handoff route is called by the owner's app; the
// Manager authenticates that principal and mints a one-time opaque ref bound to this recording, the selected Agent,
// the installed recording package and its current UDS grant generation. The extension presents the ref on the private
// session port, where the Assistant consumes it atomically before sending. The raw ref is only shown to the selected
// extension process in a trusted forwarding header and its SHA-256 hash is stored.

const (
	recordingOwnerActionTTL     = 5 * time.Minute
	recordingHandoffPathSuffix  = "/handoff"
	recordingHandoffBodyMost    = 64 << 10
	recordingOwnerActionPurpose = "handoff"
	recordingOwnerActionHeader  = "X-Persona-Recording-Owner-Action"
)

type recordingHandoffBody struct {
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id"`
}

// c5c2RunBinding returns the installed storage key and the current per-run session grant generation. "" generation
// means no live grant; issuance then deliberately does not happen.
func (h *Manager) c5c2RunBinding(extID string) (storageKey, generation string) {
	storageKey = extID
	if h == nil || h.extensions == nil {
		return storageKey, ""
	}
	h.extensions.mu.Lock()
	reg := h.extensions.reg
	h.extensions.mu.Unlock()
	if reg != nil {
		if snap := reg.Snapshot(extID); snap != nil {
			storageKey = snap.Record.StorageKey()
		}
	}
	if h.sessionBridge == nil {
		return storageKey, ""
	}
	return storageKey, h.sessionBridge.generationOf(extID)
}

func (h *Manager) recordingOwnerActionStore() c5c2OwnerActions {
	if h == nil || h.store == nil {
		return nil
	}
	store, _ := h.store.(c5c2OwnerActions)
	return store
}

// issueRecordingHandoffRef runs only for an owner-authenticated POST /recordings/{id}/handoff proxied to the selected
// recording extension. It never rejects the legacy path: when no durable store/run binding exists the request simply
// continues without a ref and Agent-mode private sends stay fail-closed.
func (h *Manager) issueRecordingHandoffRef(r *http.Request, hp *hubExtension) *http.Request {
	if hp == nil || hp.id != recordingExtensionID || r.Method != http.MethodPost ||
		!strings.HasSuffix(r.URL.Path, recordingHandoffPathSuffix) {
		return r
	}
	principal := principalOf(r.Context())
	if principal.Role != roleFull || principal.Extension != "" || principal.ID == "" {
		return r
	}
	store := h.recordingOwnerActionStore()
	if store == nil {
		return r
	}
	extKey, generation := h.c5c2RunBinding(recordingExtensionID)
	if generation == "" {
		return r
	}
	if r.Body == nil {
		return r
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, recordingHandoffBodyMost+1))
	// Restore the unread remainder as well: this inspection must not truncate an oversized body before the writer's
	// own validation reports it.
	r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw), r.Body))
	if err != nil || len(raw) > recordingHandoffBodyMost {
		return r
	}
	var in recordingHandoffBody
	if json.Unmarshal(raw, &in) != nil {
		return r // the extension/legacy handler reports its normal 400
	}
	in.MachineID, in.SessionID = strings.TrimSpace(in.MachineID), strings.TrimSpace(in.SessionID)
	recordingID := recordingIDFromHandoffPath(r.URL.Path)
	if recordingID == "" || in.MachineID == "" || in.SessionID == "" {
		return r
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return r
	}
	ref := hex.EncodeToString(nonce[:])
	err = store.PutOwnerActionGrant(r.Context(), ref, db.RecordingOwnerAction{
		RecordingID: recordingID, Purpose: recordingOwnerActionPurpose,
		MachineID: in.MachineID, SessionID: in.SessionID, ApproverDevice: principal.ID,
		ExtensionKey: extKey, Generation: generation, ExpiresAt: time.Now().UTC().Add(recordingOwnerActionTTL),
	})
	if err != nil {
		h.logf("recording owner action: issue: %v", err)
		return r
	}
	r = r.Clone(r.Context())
	r.Header.Set(recordingOwnerActionHeader, ref)
	return r
}

// recordingIDFromHandoffPath extracts the single {id} segment from /api/v1/recordings/{id}/handoff. Escaped slashes
// are not accepted: the route classifiers keep an encoded slash inside one segment.
func recordingIDFromHandoffPath(path string) string {
	const prefix = "/api/v1/recordings/"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, recordingHandoffPathSuffix) {
		return ""
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, prefix), recordingHandoffPathSuffix)
	id = strings.TrimSuffix(id, "/")
	if id == "" || strings.ContainsAny(id, "/") {
		return ""
	}
	return id
}
