package proto

import (
	"encoding/json"

	"github.com/nwverse/persona/server/internal/wireids"
)

type SocketRecoveryCode string

const (
	SocketFrameUnavailable     SocketRecoveryCode = "ws_frame_unavailable"
	SocketItemsPageRequired    SocketRecoveryCode = "ws_items_page_required"
	SocketSessionsPageRequired SocketRecoveryCode = "ws_sessions_page_required"
	SocketHelloTooLarge        SocketRecoveryCode = "ws_hello_too_large"
)

type socketRecoveryEventType string

type SocketRecoveryHint struct {
	Code      SocketRecoveryCode      `json:"code"`
	EventSeq  int64                   `json:"event_seq,omitempty"`
	MachineID wireids.MachineID       `json:"machine_id,omitempty"`
	Retryable bool                    `json:"retryable"`
	SessionID wireids.SessionID       `json:"session_id,omitempty"`
	Type      socketRecoveryEventType `json:"type"`
}

func NewSocketRecoveryHint(code SocketRecoveryCode) SocketRecoveryHint {
	return SocketRecoveryHint{Type: "error", Code: code}
}

// SocketRecoveryCodeFor is what an app gets instead of a frame of type frameType too big to send: the page to read in
// its place (a session's items, or the session lists), a hello too large, or the frame simply unavailable.
func SocketRecoveryCodeFor(frameType string) SocketRecoveryCode {
	switch frameType {
	case "items", "item_delta", "delta", "revs":
		return SocketItemsPageRequired
	case "machines", "sessions", "sessions_delta", "sessions_list", "session":
		return SocketSessionsPageRequired
	case "hello":
		return SocketHelloTooLarge
	}
	return SocketFrameUnavailable
}

const (
	// FeatureSnapshotPages advertises that this client accepts a page-required recovery hint for an oversized snapshot.
	FeatureSnapshotPages = "ws_snapshot_pages_v1"
	SocketFrameBytes     = 4 << 20
)

// BoundedSocketFrame replaces an oversized snapshot with a recovery hint when the client can request the missing page.
func BoundedSocketFrame(frame []byte, paged bool) []byte {
	if len(frame) <= SocketFrameBytes || !paged {
		return frame
	}
	var meta struct {
		Type      string            `json:"type"`
		MachineID wireids.MachineID `json:"machine_id"`
		SessionID wireids.SessionID `json:"session_id"`
		EventSeq  int64             `json:"event_seq"`
	}
	hint := NewSocketRecoveryHint(SocketFrameUnavailable)
	if err := json.Unmarshal(frame, &meta); err == nil {
		hint.Code = SocketRecoveryCodeFor(meta.Type)
		if meta.MachineID != "" && len(meta.MachineID) <= 1024 {
			hint.MachineID = meta.MachineID
			if len(meta.SessionID) <= 4096 {
				hint.SessionID = meta.SessionID
			}
		}
		if meta.EventSeq > 0 {
			hint.EventSeq = meta.EventSeq
		}
	}
	encoded, _ := json.Marshal(hint)
	return encoded
}
