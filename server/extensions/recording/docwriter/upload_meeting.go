package docwriter

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/server/extensions/recording/materialalgo"
	matwire "github.com/nwverse/persona/server/extensions/recording/materialalgo/wire"
)

// Attendance problem codes mirrored from recordingwire.
const (
	AttendanceUnknownRole = "unknown_role"
	AttendanceNotMeeting  = "not_meeting"
	AttendanceBadSession  = "bad_session"

	maxSessionIDRunes = 200
)

// Transcription problem codes mirrored from recordingwire.
const (
	TranscriptionUnavailable = "unavailable"
	TranscriptionNotMeeting  = "not_meeting"
	TranscriptionDevice      = "device"
	TranscriptionHub         = "hub"
)

func normalizeTranscriptionMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case TranscriptionDevice:
		return TranscriptionDevice
	case TranscriptionHub:
		return TranscriptionHub
	}
	return ""
}

// normalizeUploadAttendance settles the upload's attendance, attending session
// and room role exactly as the legacy writer does. roomPresent reports whether
// the meeting already has a room block or this upload carries one; when true
// the top-level attendance fields are cleared and ignored.
func normalizeUploadAttendanceFull(u materialalgo.Upload, req *PutRecordingRequest, roomPresent bool) (role, problem string, session *SessionRef) {
	rawRole := strings.ToLower(strings.TrimSpace(req.Attendance))
	rawSession := req.AttendingSession
	switch {
	case req.AttendanceBad:
		problem = AttendanceUnknownRole
	case rawRole == "" || rawRole == "off":
		problem = ""
	case rawRole != "listener" && rawRole != "participant":
		problem = AttendanceUnknownRole
	case u.Kind != materialalgo.KindMeeting:
		problem = AttendanceNotMeeting
	case req.AttendingSessionBad:
		problem = AttendanceBadSession
	}
	if problem != "" {
		if roomPresent {
			return "", problem, nil
		}
		return "", problem, nil
	}
	if rawRole == "" || rawRole == "off" {
		if roomPresent {
			return "", problem, nil
		}
		return "", problem, nil
	}
	if rawSession != nil {
		ref := SessionRef{MachineID: matwire.MachineID(strings.TrimSpace(string(rawSession.MachineID))), SessionID: matwire.SessionID(strings.TrimSpace(string(rawSession.SessionID)))}
		switch {
		case (ref.MachineID == "") != (ref.SessionID == ""),
			utf8.RuneCountInString(string(ref.MachineID)) > maxSessionIDRunes,
			utf8.RuneCountInString(string(ref.SessionID)) > maxSessionIDRunes:
			if roomPresent {
				return "", AttendanceBadSession, nil
			}
			return "", AttendanceBadSession, nil
		case ref.MachineID != "":
			session = &ref
		}
	}
	if roomPresent {
		return "", problem, nil
	}
	return rawRole, problem, session
}

// uploadRoomRole normalizes req.Room's attendance (notes allowed besides
// participant/listener/off), mirroring uploadRoomRole.
func uploadRoomRole(req *PutRecordingRequest, kind materialalgo.UploadKind) (role, problem string) {
	if req.Room == nil {
		return "", ""
	}
	if req.Room.Bad {
		return "", AttendanceUnknownRole
	}
	raw := strings.ToLower(strings.TrimSpace(req.Room.Attendance))
	switch {
	case raw == "" || raw == "off":
		return "", ""
	case raw != "notes" && raw != "listener" && raw != "participant":
		return "", AttendanceUnknownRole
	case kind != materialalgo.KindMeeting:
		return "", AttendanceNotMeeting
	}
	return raw, ""
}

// applyUploadMeeting mutates meeting.json's raw map for the upload's room,
// first private mark and transcription block. It returns whether the document
// changed and the bumped part names.
func applyUploadMeeting(meet *rawMeeting, req *PutRecordingRequest, u materialalgo.Upload, now time.Time) (changed bool, parts []string, room bool, roomProblem, transMode, transProblem string) {
	meet.meeting = ensureMeetingMap(meet.meeting)
	existingRoom, _ := meet.room()
	room = existingRoom != nil || req.Room != nil
	if req.Room != nil {
		role, problem := uploadRoomRole(req, u.Kind)
		roomProblem = problem
		rawRoom, ok := meet.meeting["room"]
		obj := map[string]json.RawMessage{}
		if ok && len(rawRoom) > 0 && string(rawRoom) != "null" {
			_ = json.Unmarshal(rawRoom, &obj)
		}
		if obj == nil {
			obj = map[string]json.RawMessage{}
		}
		if _, ok := obj["state"]; !ok {
			obj["state"] = json.RawMessage(`"none"`)
		}
		before, _ := json.Marshal(obj["attendance"])
		if b, err := json.Marshal(role); err == nil && string(before) != string(b) {
			obj["attendance"] = b
			changed = true
			parts = append(parts, partRoom)
		}
		if !ok || string(rawRoom) == "null" {
			changed = true
			if !containsPart(parts, partRoom) {
				parts = append(parts, partRoom)
			}
		}
		if changed {
			if raw, err := json.Marshal(obj); err == nil {
				meet.meeting["room"] = raw
			}
		}
	} else if existingRoom != nil {
		rawRoom := meet.meeting["room"]
		obj := map[string]json.RawMessage{}
		_ = json.Unmarshal(rawRoom, &obj)
		if obj != nil {
			before, _ := json.Marshal(obj["attendance"])
			if string(before) != `""` && string(before) != "null" {
				obj["attendance"] = json.RawMessage(`""`)
				if raw, err := json.Marshal(obj); err == nil {
					meet.meeting["room"] = raw
					changed = true
					parts = append(parts, partRoom)
				}
			}
		}
	}
	if req.PrivateSet && u.Kind == materialalgo.KindMeeting {
		cur, _ := meet.private()
		if cur == nil {
			raw, _ := json.Marshal(req.Private)
			meet.meeting["private"] = raw
			changed = true
			parts = append(parts, partPrivate)
		}
	}
	transMode, transProblem = applyUploadTranscription(meet, req, u, now, &changed, &parts)
	return changed, parts, room, roomProblem, transMode, transProblem
}

func applyUploadTranscription(meet *rawMeeting, req *PutRecordingRequest, u materialalgo.Upload, now time.Time, changed *bool, parts *[]string) (string, string) {
	asked := normalizeTranscriptionMode(req.Transcription)
	cur, _ := meet.transcription()
	mode := TranscriptionDevice
	if cur != nil && cur.Mode != "" {
		mode = cur.Mode
	}
	if u.Kind != materialalgo.KindMeeting {
		if asked == TranscriptionHub && (cur == nil || cur.Mode == "") {
			return mode, TranscriptionNotMeeting
		}
		return mode, ""
	}
	if cur == nil || cur.Mode == "" {
		if asked == "" {
			return mode, ""
		}
		next := &transcriptionInfo{Mode: asked}
		if ask := transModeRequested(asked); ask != "" {
			mode = ask
		}
		next.Mode = mode
		applyTranscriptionUploadFields(next, req, u, now)
		if raw, err := json.Marshal(next); err == nil {
			meet.meeting["transcription"] = raw
			*changed = true
			*parts = append(*parts, partTranscription)
		}
		return mode, ""
	}
	problem := ""
	if asked == TranscriptionHub && cur.Mode != TranscriptionHub {
		problem = TranscriptionUnavailable
	}
	if cur.Mode == TranscriptionHub {
		before, _ := json.Marshal(cur)
		applyTranscriptionUploadFields(cur, req, u, now)
		after, _ := json.Marshal(cur)
		if string(before) != string(after) {
			if raw, err := json.Marshal(cur); err == nil {
				meet.meeting["transcription"] = raw
				*changed = true
				*parts = append(*parts, partTranscription)
			}
		}
	}
	return mode, problem
}

func transModeRequested(raw string) string { return raw }

func applyTranscriptionUploadFields(t *transcriptionInfo, req *PutRecordingRequest, u materialalgo.Upload, now time.Time) {
	if req.Complete {
		if t.CompleteAt.IsZero() {
			t.CompleteAt = now.UTC()
		}
		if t.End == 0 && req.Duration > 0 {
			t.End = req.Duration
		}
	}
}

func ensureMeetingMap(m map[string]json.RawMessage) map[string]json.RawMessage {
	if m == nil {
		return map[string]json.RawMessage{}
	}
	return m
}

func containsPart(parts []string, want string) bool {
	for _, p := range parts {
		if p == want {
			return true
		}
	}
	return false
}
