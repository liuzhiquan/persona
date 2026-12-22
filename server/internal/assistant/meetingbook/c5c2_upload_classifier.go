package meetingbook

import (
	"bytes"
	"context"
	"encoding/json"
)

// recordingUploadFields is only the small part of the upload body the ownership classifier reads. Unknown fields and
// the remaining payload are never interpreted here; the selected writer keeps its existing validation and response.
// The two presence decoders distinguish an absent field from an explicit null without retaining raw JSON.
type recordingUploadFields struct {
	Space            recordingUploadSpace    `json:"space"`
	AttendingSession recordingUploadPresence `json:"attending_session"`
	Private          recordingUploadPresence `json:"private"`
}

// recordingUploadPresence records a present non-null value even when its shape is not the legacy string or boolean.
type recordingUploadPresence struct{ nonNull bool }

func (p *recordingUploadPresence) UnmarshalJSON(data []byte) error {
	p.nonNull = !bytes.Equal(bytes.TrimSpace(data), []byte("null"))
	return nil
}

// recordingUploadSpace records the values that send an upload to the track writer: a non-empty string or any shape
// the legacy decoder rejects or interprets as a space. Null and the empty string leave the KB path eligible.
type recordingUploadSpace struct{ legacy bool }

func (s *recordingUploadSpace) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		s.legacy = false
		return nil
	}
	var space string
	if err := json.Unmarshal(trimmed, &space); err != nil || space != "" {
		s.legacy = true
	} else {
		s.legacy = false
	}
	return nil
}

// ClassifyRecordingUpload reports whether PUT /recordings/{id} must stay on the legacy Core/space writer. The rules
// are deliberately bounded:
//
//   - an existing track row (including its tombstone) always wins, even when this upload omits space;
//   - a new id naming a space goes to the track writer, whose own KB-hold check returns the established conflict;
//   - attending_session/private (including malformed shapes the legacy decoder treats leniently) keep the old path;
//   - malformed JSON is left to the legacy handler's established 400/KB-unavailable order.
//
// Everything else may go to the selected recording writer. The Manager holds the per-id gate across both paths so two
// simultaneous first uploads cannot create a track and a KB recording for the same id.
func (p *Ports) ClassifyUpload(ctx context.Context, id string, body []byte) bool {
	if p == nil || p.c5c2 == nil {
		return true // no authoritative ownership read: preserve the legacy path
	}
	a, ok := p.c5c2.(interface {
		InSpaceRecording(ctx context.Context, rawID string) bool
	})
	if !ok {
		return true
	}
	if a.InSpaceRecording(ctx, id) {
		return true
	}
	var fields recordingUploadFields
	if err := json.Unmarshal(body, &fields); err != nil {
		return true
	}
	if fields.Space.legacy || fields.AttendingSession.nonNull || fields.Private.nonNull {
		return true
	}
	return false
}
