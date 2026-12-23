package db

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Recording owner-action grants are the durable proof behind the opaque ref the recording extension presents for an
// owner-selected Agent session (Wave C5c2, Tracking #36339). The Hub/Manager issues a grant only after authenticating
// the owner's request for the exact public handoff route; the Assistant consumes it once for the same recording,
// purpose, target, extension installation and run generation. There is deliberately no general-purpose token API.

var (
	// ErrRecordingOwnerActionInvalid covers an unknown, expired, consumed or differently bound grant. The caller
	// reports one fail-closed classification and must not retry the same ref for a send.
	ErrRecordingOwnerActionInvalid = errors.New("recording owner action grant is invalid")
)

// RecordingOwnerActionPurposeHandoff is the only owner-confirmed action the recording runtime can request.
const RecordingOwnerActionPurposeHandoff = "handoff"

func recordingOwnerActionPurposeAllowed(purpose string) bool {
	switch purpose {
	case RecordingOwnerActionPurposeHandoff:
		return true
	default:
		return false
	}
}

// RecordingOwnerAction is one issued grant. Generation is the Manager's per-run grant sequence as decimal text; the
// installation identity is the registry storage key, never a display name.
type RecordingOwnerAction struct {
	RecordingID    string
	Purpose        string
	MachineID      string
	SessionID      string
	ApproverDevice string
	ExtensionKey   string
	Generation     string
	ExpiresAt      time.Time
}

// RecordingOwnerActionClaim is the accepted grant's binding, returned only by a successful atomic consume.
type RecordingOwnerActionClaim struct {
	RecordingID    string
	Purpose        string
	MachineID      string
	SessionID      string
	ApproverDevice string
}

func recordingOwnerActionHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// PutOwnerActionGrant stores a newly minted opaque ref's hash. The raw token is never persisted or logged.
func (d *DB) PutOwnerActionGrant(ctx context.Context, raw string, action RecordingOwnerAction) error {
	if !recordingOwnerActionPurposeAllowed(action.Purpose) {
		return errors.New("unsupported recording owner action purpose")
	}
	if strings.TrimSpace(raw) == "" || action.RecordingID == "" || action.Purpose == "" ||
		action.ApproverDevice == "" || action.ExtensionKey == "" || action.Generation == "" || action.ExpiresAt.IsZero() {
		return errors.New("incomplete recording owner action")
	}
	_, err := d.pool.Exec(ctx, `INSERT INTO recording_owner_actions
        (token_hash, recording_id, purpose, machine_id, session_id, approver_device, extension_key, generation, expires_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		recordingOwnerActionHash(raw), action.RecordingID, action.Purpose, action.MachineID, action.SessionID,
		action.ApproverDevice, action.ExtensionKey, action.Generation, action.ExpiresAt)
	if err != nil {
		return err
	}
	_, err = d.pool.Exec(ctx, `DELETE FROM recording_owner_actions WHERE expires_at < now() - interval '1 day'`)
	return err
}

// ConsumeOwnerActionGrant atomically claims raw for exactly the expected binding. The UPDATE predicate checks
// expiry, first use and every binding column; a replay, a second concurrent consumer or any mismatch affects zero
// rows. An empty expected machine/session means the caller starts a new bound conversation and accepts the target
// recorded in the grant, which is returned in the claim. The returned claim is non-zero only on success.
func (d *DB) ConsumeOwnerActionGrant(ctx context.Context, raw, recordingID, purpose, machineID, sessionID,
	extensionKey, generation string, now time.Time) (RecordingOwnerActionClaim, error) {
	var claim RecordingOwnerActionClaim
	if raw == "" || !recordingOwnerActionPurposeAllowed(purpose) {
		return claim, ErrRecordingOwnerActionInvalid
	}
	err := d.Transaction(ctx, func(tx pgx.Tx) error {
		var gotMachine, gotSession, gotApprover string
		err := tx.QueryRow(ctx, `UPDATE recording_owner_actions SET consumed_at = $2
            WHERE token_hash = $1 AND consumed_at IS NULL AND expires_at > $2
              AND recording_id = $3 AND purpose = $4
              AND ($5 = '' OR machine_id = $5) AND ($6 = '' OR session_id = $6)
              AND extension_key = $7 AND generation = $8
            RETURNING machine_id, session_id, approver_device`,
			recordingOwnerActionHash(raw), now.UTC(), recordingID, purpose, machineID, sessionID,
			extensionKey, generation).Scan(&gotMachine, &gotSession, &gotApprover)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRecordingOwnerActionInvalid
		}
		if err != nil {
			return err
		}
		claim = RecordingOwnerActionClaim{RecordingID: recordingID, Purpose: purpose,
			MachineID: gotMachine, SessionID: gotSession, ApproverDevice: gotApprover}
		return nil
	})
	if err != nil {
		return RecordingOwnerActionClaim{}, err
	}
	return claim, nil
}
