package recordingext

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/kbdoc"
	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/extensions/recording/docwriter"
	"github.com/nwverse/persona/server/extensions/recording/livealgo"
	recwire "github.com/nwverse/persona/server/extensions/recording/materialalgo/wire"
)

const (
	maxRecordingJSON = 16 << 20
	maxSegmentsBody  = 1 << 20
)

// recordingDocs is the document operations used by the public HTTP API. The
// concrete docwriter.Service is assembled once in newRuntimeApp.
type recordingDocs interface {
	PutRecording(context.Context, docwriter.PutRecordingRequest) (*docwriter.WriteOutcome, error)
	AppendDay(context.Context, docwriter.AppendDayRequest) (*docwriter.WriteOutcome, error)
	Rename(context.Context, docwriter.RenameRequest) (*docwriter.WriteOutcome, error)
	SetAttendance(context.Context, string, string) error
	AddPhoto(context.Context, string, docwriter.PhotoInput, bool) (*docwriter.PhotoOutcome, error)
	DeletePhoto(context.Context, string, int) (*docwriter.DeleteOutcome, error)
}

type recordingAPI struct {
	app *runtimeApp
	mux *http.ServeMux
}

func newRecordingAPI(app *runtimeApp) http.Handler {
	api := &recordingAPI{app: app, mux: http.NewServeMux()}
	api.routes()
	return api.withAdmission(api.mux)
}

func (a *recordingAPI) routes() {
	const root = recordingAPIPrefix
	a.mux.HandleFunc("PUT "+root+"/{id}", a.handlePut)
	a.mux.HandleFunc("POST "+root+"/{id}/minutes", a.handleMinutes)
	a.mux.HandleFunc("POST "+root+"/{id}/minutes/todos", a.handleMinutesTodos)
	a.mux.HandleFunc("PUT "+root+"/{id}/title", a.handleRename)
	a.mux.HandleFunc("POST "+root+"/{id}/segments", a.handleAppend)
	a.mux.HandleFunc("POST "+root+"/{id}/live", a.handleLiveAppend)
	a.mux.HandleFunc("GET "+root+"/{id}/live", a.handleLiveGet)
	a.mux.HandleFunc("POST "+root+"/{id}/ask", a.handleAsk)
	a.mux.HandleFunc("PUT "+root+"/{id}/private", a.handlePrivate)
	a.mux.HandleFunc("POST "+root+"/{id}/just-me", a.handleJustMe)
	a.mux.HandleFunc("POST "+root+"/{id}/followup", a.handleFollowup)
	a.mux.HandleFunc("POST "+root+"/{id}/handoff", a.handleHandoff)
	a.mux.HandleFunc("POST "+root+"/{id}/photos", a.handlePhotoAdd)
	a.mux.HandleFunc("DELETE "+root+"/{id}/photos/{n}", a.handlePhotoDelete)
	a.mux.HandleFunc("POST "+root+"/{id}/speakers", a.handleSpeakersEdit)
	a.mux.HandleFunc("PUT "+root+"/{id}/speakers/turns", a.handleSpeakerTurnsImport)
	a.mux.HandleFunc("POST "+root+"/{id}/stop", a.handleStop)
	a.mux.HandleFunc("POST "+root+"/{id}/keep", a.handleKeep)
	a.mux.HandleFunc("PUT "+root+"/{id}/attendance", a.handleAttendance)
	a.registerAudioRoutes()
}

type recordingUploadWire struct {
	Revision         int64                        `json:"revision"`
	StartedAt        time.Time                    `json:"started_at"`
	EndedAt          *time.Time                   `json:"ended_at,omitempty"`
	Duration         float64                      `json:"duration"`
	Language         string                       `json:"language"`
	Device           string                       `json:"device"`
	Title            string                       `json:"title"`
	Bookmarks        []recwire.TranscriptBookmark `json:"bookmarks"`
	Segments         []recwire.Segment            `json:"segments"`
	Spoken           []recwire.SpokenSpan         `json:"spoken,omitempty"`
	Complete         bool                         `json:"complete"`
	Kind             docwriter.Kind               `json:"kind"`
	Calendar         *recwire.Calendar            `json:"calendar,omitempty"`
	Attendance       json.RawMessage              `json:"attendance,omitempty"`
	AttendingSession json.RawMessage              `json:"attending_session,omitempty"`
	Private          json.RawMessage              `json:"private,omitempty"`
	Room             json.RawMessage              `json:"room,omitempty"`
	Transcription    json.RawMessage              `json:"transcription,omitempty"`
	Timeline         json.RawMessage              `json:"timeline,omitempty"`
	Day              string                       `json:"day,omitempty"`
	TZ               string                       `json:"tz,omitempty"`
	Part             int                          `json:"part,omitempty"`
	Coverage         *recwire.Coverage            `json:"coverage,omitempty"`
	Space            string                       `json:"space,omitempty"`
}

type putRoomWire struct {
	State     string `json:"state"`
	MachineID string `json:"machine_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Problem   string `json:"problem,omitempty"`
}

type putRecordingResponse struct {
	ID                   string       `json:"id"`
	Revision             int64        `json:"revision"`
	Status               string       `json:"status"`
	Attendance           string       `json:"attendance"`
	Stop                 bool         `json:"stop,omitempty"`
	Base                 int64        `json:"base,omitempty"`
	Next                 int          `json:"next,omitempty"`
	AttendanceProblem    string       `json:"attendance_problem,omitempty"`
	Name                 string       `json:"name,omitempty"`
	NameSource           string       `json:"name_source,omitempty"`
	Transcription        string       `json:"transcription,omitempty"`
	TranscriptionProblem string       `json:"transcription_problem,omitempty"`
	Room                 *putRoomWire `json:"room,omitempty"`
}

func (a *recordingAPI) handlePut(w http.ResponseWriter, r *http.Request) {
	if strings.EqualFold(strings.TrimSpace(r.PathValue("id")), "day-audio-upload") {
		// The day-audio setting is a resident Core route, never PUT /{id}.
		writeAPIError(w, http.StatusNotFound, "recording_http_not_declared", "recording_http_not_declared")
		return
	}
	var in recordingUploadWire
	if !decodeRecordingJSON(w, r, &in, maxRecordingJSON) {
		return
	}
	if strings.TrimSpace(in.Space) != "" {
		// Track uploads are routed by the Manager before the extension; a
		// direct space body is refused here as an invalid request.
		writeAPIError(w, http.StatusBadRequest, "bad_recording_request", "space uploads belong to the recording track writer")
		return
	}
	var endedAt time.Time
	if in.EndedAt != nil {
		endedAt = *in.EndedAt
	}
	attendance, attendanceBad := uploadAttendance(in.Attendance)
	attendingSession, attendingSessionBad := uploadAttendingSession(in.AttendingSession)
	privateSet, private := uploadPrivate(in.Private)
	roomUpload := uploadRoom(in.Room)
	transcription := uploadTranscription(in.Transcription)
	out, err := a.app.docs.PutRecording(r.Context(), docwriter.PutRecordingRequest{
		ID:                  docwriter.RecordID(r.PathValue("id")),
		Duration:            in.Duration,
		EndedAt:             endedAt,
		Complete:            in.Complete,
		Attendance:          attendance,
		AttendanceBad:       attendanceBad,
		AttendingSession:    attendingSession,
		AttendingSessionBad: attendingSessionBad,
		PrivateSet:          privateSet,
		Private:             private,
		Room:                roomUpload,
		Transcription:       transcription,
		Upload: recwire.Upload{
			Revision: in.Revision, StartedAt: in.StartedAt, Device: in.Device,
			Kind: recwire.UploadKind(in.Kind), Segments: in.Segments,
			Bookmarks: in.Bookmarks, Spoken: in.Spoken, Title: in.Title,
			Language: in.Language, Calendar: in.Calendar, Day: in.Day, TZ: in.TZ,
			Part: in.Part, Coverage: in.Coverage,
		},
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	if err != nil {
		writeRecordingError(w, err)
		return
	}
	if tl, ok := docwriter.ParseTimeline(in.Timeline); ok {
		if writer, ok := a.app.docs.(audioTranscriptionWriter); ok && writer != nil {
			_ = writer.MergeTranscriptionTimeline(r.Context(), r.PathValue("id"), &tl)
		}
	}
	if out.MinutesDue || out.TitleDue || out.DayRecapDue {
		if a.app.background != nil {
			a.app.background.wakeUp()
		}
	}
	if out.Complete {
		a.app.kickFinal(r.Context(), r.PathValue("id"))
	}
	response := putRecordingResponse{
		ID: r.PathValue("id"), Revision: out.MetaRevision, Status: string(out.Status),
		Attendance: out.Attendance, AttendanceProblem: out.AttendanceProblem,
		Stop: out.Stopped, Base: out.Base, Next: out.Next,
		Transcription: out.Transcription, TranscriptionProblem: out.TranscriptionProblem,
	}
	if st, serr := a.app.recordingState(r.Context(), r.PathValue("id")); serr == nil && st != nil && st.Meta != nil {
		if src := docwriter.NameSourceOf(st.Meta); src != "" {
			response.Name = st.Meta.Name
			response.NameSource = src
		}
		if out.Room {
			room := &putRoomWire{State: "none"}
			if st.Room != nil {
				room.State = st.Room.State
				if room.State == "" {
					room.State = "none"
				}
				if room.State == "unavailable" {
					room.Problem = st.Room.Problem
				}
				if room.State != "none" && room.State != "deleted" && st.Room.Started && st.Room.SessionID != "" {
					room.MachineID, room.SessionID = st.Room.MachineID, st.Room.SessionID
				}
			}
			response.Room = room
		}
	}
	kind := strings.ToLower(strings.TrimSpace(string(in.Kind)))
	if kind == "meeting" || response.TranscriptionProblem != "" {
		if response.Transcription == "" {
			response.Transcription = "device"
		}
	} else {
		response.Transcription = ""
	}
	writeJSON(w, http.StatusOK, response)
}

func uploadAttendance(raw json.RawMessage) (string, bool) {
	if !givenJSON(raw) {
		return "", false
	}
	var role string
	if err := json.Unmarshal(raw, &role); err != nil {
		return "", true
	}
	return role, false
}

func uploadAttendingSession(raw json.RawMessage) (*docwriter.SessionRef, bool) {
	if !givenJSON(raw) {
		return nil, false
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) != nil || keys == nil {
		return nil, true
	}
	ref := &docwriter.SessionRef{}
	for key, dst := range map[string]*string{"machine_id": (*string)(&ref.MachineID), "session_id": (*string)(&ref.SessionID)} {
		if v, ok := keys[key]; ok && givenJSON(v) {
			if json.Unmarshal(v, dst) != nil {
				return nil, true
			}
		}
	}
	return ref, false
}

func uploadPrivate(raw json.RawMessage) (bool, bool) {
	if !givenJSON(raw) {
		return false, false
	}
	var b bool
	if json.Unmarshal(raw, &b) != nil {
		return false, false
	}
	return true, b
}

func uploadRoom(raw json.RawMessage) *docwriter.RoomUpload {
	if !givenJSON(raw) {
		return nil
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) != nil || keys == nil {
		return nil
	}
	ru := &docwriter.RoomUpload{}
	if v, ok := keys["attendance"]; ok && givenJSON(v) {
		if json.Unmarshal(v, &ru.Attendance) != nil {
			ru.Bad = true
		}
	}
	return ru
}

func uploadTranscription(raw json.RawMessage) string {
	if !givenJSON(raw) {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

type renameRequest struct {
	Title *string `json:"title"`
}

func (a *recordingAPI) handleRename(w http.ResponseWriter, r *http.Request) {
	if !requireFullCaller(w, r) {
		return
	}
	var in renameRequest
	if !decodeRecordingJSON(w, r, &in, 64<<10) {
		return
	}
	if in.Title == nil {
		writeAPIError(w, http.StatusBadRequest, "bad_title", "title is required")
		return
	}
	out, err := a.app.docs.Rename(r.Context(), docwriter.RenameRequest{
		ID: docwriter.RecordID(r.PathValue("id")), Title: *in.Title,
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	if err != nil {
		writeRecordingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ID       string `json:"id"`
		Revision int64  `json:"revision"`
	}{ID: r.PathValue("id"), Revision: out.Revision})
}

type appendRecordingRequest struct {
	Base      int64                         `json:"base"`
	Revision  int64                         `json:"revision"`
	From      json.RawMessage               `json:"from"`
	Segments  []recwire.Segment             `json:"segments"`
	Duration  *float64                      `json:"duration,omitempty"`
	EndedAt   *time.Time                    `json:"ended_at,omitempty"`
	Title     *string                       `json:"title,omitempty"`
	Bookmarks *[]recwire.TranscriptBookmark `json:"bookmarks,omitempty"`
	Coverage  *recwire.Coverage             `json:"coverage,omitempty"`
	Complete  *bool                         `json:"complete,omitempty"`
}

func (a *recordingAPI) handleAppend(w http.ResponseWriter, r *http.Request) {
	if !requireFullCaller(w, r) {
		return
	}
	var in appendRecordingRequest
	if !decodeRecordingJSON(w, r, &in, maxSegmentsBody) {
		return
	}
	var from *int
	if in.From != nil {
		value, ok := livealgo.WholeNumber(in.From)
		if !ok || value < 0 || value > 1<<31 {
			writeAPIError(w, http.StatusBadRequest, "bad_from", "from must be a whole number from 0 through 2147483648")
			return
		}
		n := int(value)
		from = &n
	}
	var endedAt time.Time
	if in.EndedAt != nil {
		endedAt = *in.EndedAt
	}
	complete := false
	if in.Complete != nil {
		complete = *in.Complete
	}
	out, err := a.app.docs.AppendDay(r.Context(), docwriter.AppendDayRequest{
		ID: docwriter.RecordID(r.PathValue("id")), EndedAt: endedAt,
		Title: in.Title, Complete: complete,
		Append: recwire.Append{
			Base: in.Base, Revision: in.Revision, From: from, Segments: in.Segments,
			Duration: in.Duration, Bookmarks: in.Bookmarks, Coverage: in.Coverage,
		},
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	if err != nil {
		writeRecordingError(w, err)
		return
	}
	if out.DayRecapDue {
		if a.app.background != nil {
			a.app.background.wakeUp()
		}
	}
	writeJSON(w, http.StatusOK, struct {
		ID       string `json:"id"`
		Revision int64  `json:"revision"`
		Next     int    `json:"next"`
		Status   string `json:"status"`
	}{ID: r.PathValue("id"), Revision: out.MetaRevision, Next: out.Next, Status: string(out.Status)})
}

func (a *recordingAPI) handlePhotoAdd(w http.ResponseWriter, r *http.Request) {
	if !requireFullCaller(w, r) {
		return
	}
	var in photoUploadRequest
	if !decodeRecordingJSON(w, r, &in, 2<<20) {
		return
	}
	id := r.PathValue("id")
	var state *docwriter.RecordingState
	if reader, ok := a.app.docs.(interface {
		ReadRecordingState(context.Context, string) (*docwriter.RecordingState, error)
	}); ok && reader != nil {
		st, serr := reader.ReadRecordingState(r.Context(), id)
		if serr != nil {
			writeRecordingError(w, serr)
			return
		}
		state = st
	}
	photo, err := parsePhotoUpload(in)
	if err != nil {
		var bad *photoParseError
		if errors.As(err, &bad) {
			writeAPIError(w, http.StatusBadRequest, bad.code, bad.Error())
			return
		}
		writeRecordingError(w, err)
		return
	}
	queued := photoQueuedForRoom(state, time.Now())
	out, err := a.app.docs.AddPhoto(r.Context(), id, photo, queued)
	if err != nil {
		writeRecordingError(w, err)
		return
	}
	if out.Created {
		revs := map[string]int64{}
		if photos, _ := a.app.mediaRevs(r.Context(), id); photos > 0 {
			revs["photos"] = photos
		}
		a.app.publishLiveEvent(id, []string{"photos"}, revs)
		if a.app.background != nil {
			a.app.background.wakeUp()
		}
		if queued {
			a.app.goPhotoForward(id)
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Photo recwire.Photo `json:"photo"`
	}{Photo: out.Photo})
}

func (a *recordingAPI) handlePhotoDelete(w http.ResponseWriter, r *http.Request) {
	if !requireFullCaller(w, r) {
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 {
		writeAPIError(w, http.StatusBadRequest, "bad_photo_number", "photo number must be a positive integer")
		return
	}
	id := r.PathValue("id")
	out, err := a.app.docs.DeletePhoto(r.Context(), id, n)
	if err != nil {
		writeRecordingError(w, err)
		return
	}
	if out.Deleted {
		revs := map[string]int64{}
		if photos, _ := a.app.mediaRevs(r.Context(), id); photos > 0 {
			revs["photos"] = photos
		}
		a.app.publishLiveEvent(id, []string{"photos"}, revs)
		if a.app.background != nil {
			a.app.background.wakeUp()
		}
		a.app.goPhotoForward(id)
	}
	writeJSON(w, http.StatusOK, struct {
		Deleted bool `json:"deleted"`
	}{Deleted: out.Deleted})
}

// photoQueuedForRoom mirrors legacy photoQueued: a room meeting whose role is
// not off and whose room has not ended before the meeting's end queues the
// photo for room forwarding.
func photoQueuedForRoom(state *docwriter.RecordingState, now time.Time) bool {
	if state == nil || state.Meta == nil || !state.RoomMeeting || state.AttendanceRole == "off" {
		return false
	}
	if state.Room != nil && (state.Room.State == "ended" || state.Room.State == "deleted") {
		return false
	}
	m := state.Meta
	if m.Trimmed() || m.Complete || !m.EndedAt.IsZero() || m.Stopped() {
		return false
	}
	return true
}

func decodeRecordingJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(dst); err != nil {
		writeJSONDecodeError(w, err)
		return false
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			writeJSONDecodeError(w, err)
		} else {
			writeAPIError(w, http.StatusBadRequest, "bad_json", "request body must contain exactly one JSON value")
		}
		return false
	}
	return true
}

func writeJSONDecodeError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "too_large", "request body exceeds the route's size limit")
		return
	}
	writeAPIError(w, http.StatusBadRequest, "bad_json", "request body must be valid JSON within the size limit")
}

type recordingAPIError struct {
	Code    string `json:"code"`
	Error   string `json:"error"`
	Message string `json:"message"`
	Field   string `json:"field,omitempty"`
	Base    int64  `json:"base,omitempty"`
	Next    int    `json:"next,omitempty"`
}

func newRecordingAPIError(code, message string) recordingAPIError {
	return recordingAPIError{Code: code, Error: code, Message: message}
}

func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, newRecordingAPIError(code, message))
}

func writeRecordingError(w http.ResponseWriter, err error) {
	var baseChanged docwriter.BaseChangedError
	var gap docwriter.SegmentsGapError
	var full docwriter.DayFullError
	switch {
	case errors.As(err, &baseChanged):
		body := newRecordingAPIError("base_changed", err.Error())
		body.Base, body.Next = baseChanged.Base, baseChanged.Next
		writeJSON(w, http.StatusConflict, body)
	case errors.As(err, &gap):
		body := newRecordingAPIError("segments_gap", err.Error())
		body.Next = gap.Next
		writeJSON(w, http.StatusConflict, body)
	case errors.As(err, &full):
		body := newRecordingAPIError("day_full", err.Error())
		body.Next = full.Next
		writeJSON(w, http.StatusRequestEntityTooLarge, body)
	case errors.Is(err, docwriter.ErrRecordingDeleted), docwriter.IsRecordingDeleted(err):
		writeAPIError(w, http.StatusGone, "recording_deleted", "recording was deleted")
	case errors.Is(err, docwriter.ErrNotFound), kbdoc.ErrorCodeOf(err) == kbdoc.CodeNotFound:
		writeAPIError(w, http.StatusNotFound, "recording_not_found", "recording was not found")
	case errors.Is(err, docwriter.ErrTranscriptExpired):
		writeAPIError(w, http.StatusConflict, "transcript_expired", "recording transcript has expired")
	case errors.Is(err, docwriter.ErrNotMeeting):
		writeAPIError(w, http.StatusConflict, "not_meeting", "this recording is not a meeting")
	case errors.Is(err, docwriter.ErrPhotoDeleted):
		writeAPIError(w, http.StatusGone, "photo_deleted", "this photo was deleted")
	case errors.Is(err, docwriter.ErrOpIDReused), errors.Is(err, docwriter.ErrIdempotencyConflict):
		writeAPIError(w, http.StatusConflict, "op_id_reused", "operation id was reused with different content")
	case errors.Is(err, docwriter.ErrPhotosFull):
		writeAPIError(w, http.StatusRequestEntityTooLarge, "photos_full", "this meeting has reached its photo limit")
	case errors.Is(err, docwriter.ErrKindChanged), errors.Is(err, docwriter.ErrNotDay):
		writeAPIError(w, http.StatusConflict, "kind_changed", "recording kind does not allow this operation")
	case errors.Is(err, docwriter.ErrBadTitle), errors.Is(err, docwriter.ErrInvalidRequest),
		kbdoc.ErrorCodeOf(err) == kbdoc.CodeInvalidParams:
		writeAPIError(w, http.StatusBadRequest, "bad_recording_request", "recording request was rejected")
	case kbdoc.ErrorCodeOf(err) == kbdoc.CodeConflict, errors.Is(err, docwriter.ErrConflictExhausted):
		var typed *kbdoc.Error
		field := ""
		if errors.As(err, &typed) {
			field = typed.Field
		}
		body := newRecordingAPIError("recording_conflict", "recording revision or idempotency key conflict")
		body.Field = field
		writeJSON(w, http.StatusConflict, body)
	case kbdoc.ErrorCodeOf(err) == kbdoc.CodeUnavailable:
		writeAPIError(w, http.StatusServiceUnavailable, "kb_unavailable", "knowledge base is read-only or unavailable")
	default:
		writeAPIError(w, http.StatusInternalServerError, "recording_write_failed", "recording operation failed")
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeJSONValue(w http.ResponseWriter, value any) error {
	return json.NewEncoder(w).Encode(value)
}

// ---- Live projection (POST/GET /{id}/live) ----

const (
	maxLiveBody      = 1 << 20
	maxPrivateBody   = 1 << 10
	maxSpeakersEdit  = 64 << 10
	maxSpeakersTurns = 2 << 20
)

type liveDocumentStore interface {
	ReadRecordingState(context.Context, string) (*docwriter.RecordingState, error)
	ReadLiveContext(context.Context, string) (*docwriter.LiveContext, error)
	LiveAppend(context.Context, string, int, []docwriter.LiveSegment) (docwriter.Live, error)
}

type privateDocumentStore interface {
	SetPrivate(context.Context, string, bool) (bool, error)
}

type speakerDocumentStore interface {
	EditSpeakers(context.Context, string, docwriter.SpeakerEditRequest, string) (*docwriter.SpeakerEditOutcome, error)
	ImportSpeakerTurns(context.Context, string, docwriter.SpeakerTurnsImportRequest) (bool, error)
	SpeakerDetail(context.Context, string) (*docwriter.SpeakerDetail, error)
}

type mediaRevisionReader interface {
	MediaRevs(context.Context, string) (photos, artifacts int64)
}

func (a *recordingAPI) liveDocStore(w http.ResponseWriter) (liveDocumentStore, bool) {
	store, ok := a.app.docs.(liveDocumentStore)
	if !ok || store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "recording_doc_store_unavailable",
			"the recording document store is not configured for live state")
		return nil, false
	}
	return store, true
}

func (a *recordingAPI) speakerDocStore(w http.ResponseWriter) (speakerDocumentStore, bool) {
	store, ok := a.app.docs.(speakerDocumentStore)
	if !ok || store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "recording_doc_store_unavailable",
			"the recording document store is not configured for speakers")
		return nil, false
	}
	return store, true
}

// readRawBody reads the request body up to limit bytes in the legacy order.
func readRawBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", "request body could not be read")
		return nil, false
	}
	if int64(len(raw)) > limit {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "too_large", "request body exceeds the route's size limit")
		return nil, false
	}
	return raw, true
}

type attendeeView struct {
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id"`
	Main      bool   `json:"main,omitempty"`
}

type liveLine struct {
	N      int     `json:"n"`
	Start  float64 `json:"start"`
	End    float64 `json:"end"`
	Text   string  `json:"text"`
	Source string  `json:"source,omitempty"`
}

type interimView struct {
	Start float64 `json:"start"`
	Text  string  `json:"text"`
}

type askView struct {
	ID             string                  `json:"id"`
	Question       string                  `json:"question"`
	QuestionSource string                  `json:"question_source"`
	At             *float64                `json:"at,omitempty"`
	State          string                  `json:"state"`
	Answer         string                  `json:"answer"`
	Lang           string                  `json:"lang"`
	Speak          bool                    `json:"speak"`
	Sources        []docwriter.AskSource   `json:"sources"`
	Error          string                  `json:"error,omitempty"`
	AskedAt        time.Time               `json:"asked_at"`
	AnsweredAt     *time.Time              `json:"answered_at,omitempty"`
	Via            string                  `json:"via,omitempty"`
	Heard          []docwriter.LiveSegment `json:"heard,omitempty"`
}

func viewAsk(a docwriter.LiveAsk) askView {
	v := askView{
		ID: a.ID, Question: a.Question, QuestionSource: a.QuestionSource, At: a.At,
		State: a.State, Lang: a.Lang, Speak: a.Speak, Sources: []docwriter.AskSource{},
		AskedAt: a.AskedAt.UTC(), Via: a.Via, Heard: a.Heard,
	}
	switch a.State {
	case "answered":
		v.Answer = a.Answer
		v.Sources = append(v.Sources, a.Sources...)
		v.AnsweredAt = a.AnsweredAt
	case "failed":
		v.Error = a.Error
	}
	return v
}

type liveResponse struct {
	Next             int                          `json:"next"`
	Attendance       string                       `json:"attendance"`
	AttendingSession *attendeeView                `json:"attending_session,omitempty"`
	Fed              int                          `json:"fed"`
	Problem          string                       `json:"problem,omitempty"`
	Asks             *[]askView                   `json:"asks,omitempty"`
	Private          *bool                        `json:"private,omitempty"`
	Room             *docwriter.RoomView          `json:"room,omitempty"`
	Followup         *docwriter.FollowupView      `json:"followup,omitempty"`
	Revs             map[string]int64             `json:"revs,omitempty"`
	Lines            *[]liveLine                  `json:"lines,omitempty"`
	More             bool                         `json:"more,omitempty"`
	Topics           *[]docwriter.LiveTopic       `json:"topics,omitempty"`
	TopicsAt         *time.Time                   `json:"topics_at,omitempty"`
	Highlights       *[]docwriter.LiveHighlight   `json:"highlights,omitempty"`
	HighlightsAt     *time.Time                   `json:"highlights_at,omitempty"`
	Transcription    *docwriter.TranscriptionView `json:"transcription,omitempty"`
	Interim          *interimView                 `json:"interim,omitempty"`
	CanSpeak         bool                         `json:"can_speak,omitempty"`
	SpeakUnavailable string                       `json:"speak_unavailable,omitempty"`
}

// buildLiveResponse mirrors the legacy liveView for one read model.
func (a *recordingAPI) buildLiveResponse(ctx context.Context, id string, lc *docwriter.LiveContext, get bool,
	asks []askView, from int, hasFrom bool) liveResponse {
	info := lc.ViewInfo()
	out := liveResponse{
		Next: len(lc.Live.Segments), Attendance: info.Attendance, Fed: info.Fed,
		Private: info.Private, Room: info.Room, Followup: info.Followup,
		Transcription: info.Transcription,
	}
	if get {
		out.AttendingSession = a.attendingSession(ctx, lc, info)
		out.Revs = map[string]int64{}
		for k, v := range info.Revs {
			out.Revs[k] = v
		}
		if reader, ok := a.app.docs.(mediaRevisionReader); ok {
			photos, artifacts := reader.MediaRevs(ctx, id)
			if photos > 0 {
				out.Revs["photos"] = photos
			}
			if artifacts > 0 {
				out.Revs["artifacts"] = artifacts
			}
		}
		asksCopy := asks
		if asksCopy == nil {
			asksCopy = []askView{}
		}
		out.Asks = &asksCopy
		topics := lc.Live.Topics
		if topics == nil {
			topics = []docwriter.LiveTopic{}
		}
		out.Topics = &topics
		if !lc.Live.TopicsAt.IsZero() {
			at := lc.Live.TopicsAt
			out.TopicsAt = &at
		}
		highlights := lc.Live.Highlights
		if highlights == nil {
			highlights = []docwriter.LiveHighlight{}
		}
		out.Highlights = &highlights
		if !lc.Live.HighlightsAt.IsZero() {
			at := lc.Live.HighlightsAt
			out.HighlightsAt = &at
		}
		if lc.Transcription != nil && lc.Transcription.Mode == "hub" && a.app.capture != nil {
			if in := a.app.capture.Interim(id); in != nil && time.Since(in.At) <= 10*time.Second {
				out.Interim = &interimView{Start: in.Start, Text: in.Text}
				if in.Rev > 0 {
					out.Revs["interim"] = in.Rev
				}
			}
		}
		if hasFrom {
			segs := make([]livealgo.Segment, len(lc.Live.Segments))
			for i, sg := range lc.Live.Segments {
				segs[i] = livealgo.Segment{Start: sg.Start, End: sg.End, Text: sg.Text, Source: sg.Source}
			}
			got, more := livealgo.LiveLines(segs, from)
			lines := make([]liveLine, len(got))
			for i, ln := range got {
				lines[i] = liveLine{N: ln.N, Start: ln.Start, End: ln.End, Text: ln.Text, Source: ln.Source}
			}
			out.Lines, out.More = &lines, more
		}
	} else {
		// POST …/live still reports the attending session, but carries no asks
		// or revisions (legacy liveView asks == nil).
		out.AttendingSession = a.attendingSession(ctx, lc, info)
	}
	switch {
	case info.RoomMeeting:
		if lc.Live.Full {
			out.Problem = "live_full"
		}
	case !info.Attending:
	case lc.Live.Full:
		out.Problem = "live_full"
	default:
		out.Problem = lc.Live.Problem
	}
	return out
}

func (a *recordingAPI) attendingSession(ctx context.Context, lc *docwriter.LiveContext, info docwriter.LiveViewInfo) *attendeeView {
	if info.RoomMeeting || !info.Attending || lc.Meta == nil {
		return nil
	}
	read := a.app.policySnapshot
	if read == nil && a.app.sessions != nil {
		read = a.app.sessions.PolicySnapshot
	}
	var mainMachine, mainSession string
	if read != nil {
		if snap, err := read(ctx, string(lc.Meta.ID)); err == nil && snap.Main != nil {
			mainMachine, mainSession = snap.Main.MachineID, snap.Main.SessionID
		}
	}
	if s := lc.Meta.AttendingSession; s != nil {
		v := &attendeeView{MachineID: string(s.MachineID), SessionID: string(s.SessionID)}
		if mainMachine != "" && mainMachine == v.MachineID && mainSession == v.SessionID {
			v.Main = true
		}
		return v
	}
	if mainMachine != "" && mainSession != "" {
		return &attendeeView{MachineID: mainMachine, SessionID: mainSession, Main: true}
	}
	return nil
}

// filterLiveResponse implements GET …/live?parts= (legacy meetingLiveView.only).
func filterLiveResponse(view liveResponse, parts []string) map[string]any {
	out := map[string]any{}
	revs := map[string]int64{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		switch p {
		case "asks":
			if view.Asks != nil {
				out[p] = *view.Asks
			}
		case "room":
			if view.Room != nil {
				out[p] = view.Room
			}
			if view.Attendance != "" {
				out["attendance"] = view.Attendance
			}
			if view.CanSpeak {
				out["can_speak"] = true
			}
			if view.SpeakUnavailable != "" {
				out["speak_unavailable"] = view.SpeakUnavailable
			}
		case "private":
			if view.Private != nil {
				out[p] = *view.Private
			}
		case "followup":
			if view.Followup != nil {
				out[p] = view.Followup
			}
		case "photos", "artifacts", "speakers":
			// revision only
		case "lines":
			if view.Lines != nil {
				out[p] = *view.Lines
				if view.More {
					out["more"] = true
				}
			}
		case "topics":
			if view.Topics != nil {
				out[p] = *view.Topics
			}
			if view.TopicsAt != nil {
				out["topics_at"] = view.TopicsAt
			}
		case "highlights":
			if view.Highlights != nil {
				out[p] = *view.Highlights
			}
			if view.HighlightsAt != nil {
				out["highlights_at"] = view.HighlightsAt
			}
		case "transcription":
			if view.Transcription != nil {
				out[p] = view.Transcription
			}
		case "interim":
			if view.Interim != nil {
				out[p] = view.Interim
			}
		default:
			continue
		}
		if rev, ok := view.Revs[p]; ok {
			revs[p] = rev
		}
	}
	out["revs"] = revs
	return out
}

func parseLiveBody(raw []byte) (int, []docwriter.LiveSegment, *recordingAPIError) {
	var in struct {
		From     json.RawMessage   `json:"from"`
		Segments []json.RawMessage `json:"segments"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		body := newRecordingAPIError("bad_json", "bad_json: "+err.Error())
		return 0, nil, &body
	}
	from, ok := livealgo.WholeNumber(in.From)
	if !ok || from < 0 {
		body := newRecordingAPIError("bad_from", "from must be a whole number of 0 or more")
		return 0, nil, &body
	}
	if len(in.Segments) > docwriter.MaxLiveRequest {
		body := newRecordingAPIError("too_many_segments", "too_many_segments: too many sentences in one request")
		return 0, nil, &body
	}
	segs := make([]docwriter.LiveSegment, len(in.Segments))
	for i, rawSeg := range in.Segments {
		var sg struct {
			Start json.RawMessage `json:"start"`
			End   json.RawMessage `json:"end"`
			Text  json.RawMessage `json:"text"`
		}
		if err := json.Unmarshal(rawSeg, &sg); err != nil {
			body := newRecordingAPIError("bad_json", "bad_json: "+err.Error())
			return 0, nil, &body
		}
		for _, t := range []struct {
			raw json.RawMessage
			to  *float64
		}{{sg.Start, &segs[i].Start}, {sg.End, &segs[i].End}} {
			if len(t.raw) != 0 && json.Unmarshal(t.raw, t.to) != nil {
				body := newRecordingAPIError("bad_time", "sentence start/end must be numbers")
				return 0, nil, &body
			}
		}
		_ = json.Unmarshal(sg.Text, &segs[i].Text)
	}
	return int(from), segs, nil
}

func (a *recordingAPI) handleLiveAppend(w http.ResponseWriter, r *http.Request) {
	if !requireFullCaller(w, r) {
		return
	}
	store, ok := a.liveDocStore(w)
	if !ok {
		return
	}
	raw, ok := readRawBody(w, r, maxLiveBody)
	if !ok {
		return
	}
	id := r.PathValue("id")
	state, err := store.ReadRecordingState(r.Context(), id)
	if err != nil {
		writeMeetingRouteError(w, err)
		return
	}
	if state == nil {
		writeAPIError(w, http.StatusNotFound, "recording_not_found", "recording was not found")
		return
	}
	from, segs, bad := parseLiveBody(raw)
	if bad != nil {
		writeJSON(w, http.StatusBadRequest, bad)
		return
	}
	l, err := store.LiveAppend(r.Context(), id, from, segs)
	if err != nil {
		var gap *docwriter.LiveGapError
		if errors.As(err, &gap) {
			body := newRecordingAPIError("live_gap", err.Error())
			body.Next = gap.Next
			writeJSON(w, http.StatusConflict, body)
			return
		}
		writeMeetingRouteError(w, err)
		return
	}
	// Publish the projection only after the durable Aux CAS write succeeded.
	a.app.publishLiveEvent(id, []string{"lines"}, map[string]int64{"lines": int64(len(l.Segments))})
	lc, err := store.ReadLiveContext(r.Context(), id)
	if err != nil {
		writeMeetingRouteError(w, err)
		return
	}
	lc.Live = l
	view := a.buildLiveResponse(r.Context(), id, lc, false, nil, 0, false)
	writeJSON(w, http.StatusOK, view)
}

func (a *recordingAPI) handleLiveGet(w http.ResponseWriter, r *http.Request) {
	if !requireFullCaller(w, r) {
		return
	}
	store, ok := a.liveDocStore(w)
	if !ok {
		return
	}
	id := r.PathValue("id")
	lc, err := store.ReadLiveContext(r.Context(), id)
	if err != nil {
		writeMeetingRouteError(w, err)
		return
	}
	vals, has := r.URL.Query()["from"]
	from, given, fromOK := livealgo.ParseLiveFrom(vals, has)
	if !fromOK {
		writeAPIError(w, http.StatusBadRequest, "bad_from", "from must be a whole number from 0 through 2147483648")
		return
	}
	if a.settleStaleAsks(r.Context(), id, &lc.Live) {
		if l, lerr := a.app.setAsks(r.Context(), id, lc.Live.Asks); lerr == nil {
			lc.Live = l
		}
	}
	asks := make([]askView, 0, len(lc.Live.Asks))
	for _, ask := range lc.Live.Asks {
		if ask.Captions && ask.State != "answered" {
			continue // a caption question shows only once answered
		}
		asks = append(asks, viewAsk(ask))
	}
	view := a.buildLiveResponse(r.Context(), id, lc, true, asks, from, given)
	if parts := r.URL.Query().Get("parts"); parts != "" {
		writeJSON(w, http.StatusOK, filterLiveResponse(view, strings.Split(parts, ",")))
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// writeMeetingRouteError maps the live/private/speaker document failures to the
// legacy HTTP contract.
func writeMeetingRouteError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	var kbErr interface {
		Code() string
	}
	switch {
	case errors.As(err, &kbErr) && kbErr.Code() == "kb_read_only":
		writeAPIError(w, http.StatusForbidden, "kb_read_only", "knowledge base is read-only")
		return
	case strings.Contains(strings.ToLower(err.Error()), "read-only"):
		writeAPIError(w, http.StatusForbidden, "kb_read_only", "knowledge base is read-only")
		return
	}
	switch {
	case errors.Is(err, docwriter.ErrRecordingDeleted), docwriter.IsRecordingDeleted(err):
		writeAPIError(w, http.StatusGone, "recording_deleted", "recording was deleted")
	case errors.Is(err, docwriter.ErrNotFound), kbdoc.ErrorCodeOf(err) == kbdoc.CodeNotFound:
		writeAPIError(w, http.StatusNotFound, "recording_not_found", "recording was not found")
	case errors.Is(err, docwriter.ErrTranscriptExpired):
		writeAPIError(w, http.StatusConflict, "transcript_expired", "recording transcript has expired")
	case errors.Is(err, docwriter.ErrNotMeeting):
		writeAPIError(w, http.StatusConflict, "not_meeting", "this recording is not a meeting")
	case errors.Is(err, docwriter.ErrNotAttending):
		writeAPIError(w, http.StatusConflict, "not_attending", "Persona does not attend this recording")
	case errors.Is(err, docwriter.ErrHubTranscribes):
		writeAPIError(w, http.StatusConflict, "hub_transcribes", "the hub transcribes this meeting")
	case errors.Is(err, docwriter.ErrNotHub):
		writeAPIError(w, http.StatusConflict, "not_hub", "this recording is not transcribed on the hub")
	case errors.Is(err, docwriter.ErrTranscriptionFinal):
		writeAPIError(w, http.StatusConflict, "transcription_final", "the final pass has started")
	case errors.Is(err, docwriter.ErrRecordingStopped):
		writeAPIError(w, http.StatusConflict, "recording_stopped", "the recording was stopped by the hub")
	case errors.Is(err, docwriter.ErrReadOnly):
		writeAPIError(w, http.StatusForbidden, "kb_read_only", "knowledge base is read-only")
	case errors.Is(err, docwriter.ErrLiveFull):
		writeAPIError(w, http.StatusRequestEntityTooLarge, "live_full", "the live log of this recording is full")
	case errors.Is(err, docwriter.ErrBadLive):
		writeAPIError(w, http.StatusBadRequest, "bad_recording_request", "invalid live request")
	case errors.Is(err, docwriter.ErrSpeakersStale):
		writeAPIError(w, http.StatusConflict, "speakers_stale", "speakers changed; reload and try again")
	case errors.Is(err, docwriter.ErrSpeakersCleared):
		writeAPIError(w, http.StatusConflict, "speakers_cleared", "speakers were cleared for this meeting")
	case errors.Is(err, docwriter.ErrSpeakersTooLarge):
		writeAPIError(w, http.StatusRequestEntityTooLarge, "too_many_speaker_turns", "too many speaker turns")
	case errors.Is(err, docwriter.ErrBadSpeakers):
		writeAPIError(w, http.StatusBadRequest, "bad_speakers", "invalid speaker request")
	case errors.Is(err, docwriter.ErrOpIDReused), errors.Is(err, docwriter.ErrIdempotencyConflict):
		writeAPIError(w, http.StatusConflict, "op_id_reused", "operation id was reused with different content")
	case kbdoc.ErrorCodeOf(err) == kbdoc.CodeConflict, errors.Is(err, docwriter.ErrConflictExhausted):
		writeAPIError(w, http.StatusConflict, "recording_conflict", "recording revision conflict")
	case kbdoc.ErrorCodeOf(err) == kbdoc.CodeUnavailable:
		writeAPIError(w, http.StatusServiceUnavailable, "kb_unavailable", "knowledge base is read-only or unavailable")
	case kbdoc.ErrorCodeOf(err) == kbdoc.CodeInvalidParams:
		writeAPIError(w, http.StatusBadRequest, "bad_recording_request", "recording request was rejected")
	default:
		writeAPIError(w, http.StatusInternalServerError, "recording_write_failed", "recording operation failed")
	}
}

// ---- PUT /{id}/private ----

func (a *recordingAPI) handlePrivate(w http.ResponseWriter, r *http.Request) {
	if !requireFullCaller(w, r) {
		return
	}
	raw, ok := readRawBody(w, r, maxPrivateBody)
	if !ok {
		return
	}
	privStore, ok := a.app.docs.(privateDocumentStore)
	if !ok || privStore == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "recording_doc_store_unavailable", "the recording document store is not configured for private state")
		return
	}
	id := r.PathValue("id")
	if store, ok := a.app.docs.(liveDocumentStore); ok && store != nil {
		if _, err := store.ReadRecordingState(r.Context(), id); err != nil {
			writeMeetingRouteError(w, err)
			return
		}
	}
	var in struct {
		Private json.RawMessage `json:"private"`
	}
	var private bool
	if json.Unmarshal(raw, &in) != nil || !givenJSON(in.Private) || json.Unmarshal(in.Private, &private) != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_private", "private is required and must be true or false")
		return
	}
	changed, err := privStore.SetPrivate(r.Context(), id, private)
	if err != nil {
		if errors.Is(err, docwriter.ErrNotMeeting) {
			writeAPIError(w, http.StatusConflict, "not_meeting", "this recording is not a meeting")
			return
		}
		writeMeetingRouteError(w, err)
		return
	}
	if changed {
		revs := map[string]int64{}
		if store, ok := a.app.docs.(liveDocumentStore); ok && store != nil {
			if st, err := store.ReadRecordingState(r.Context(), id); err == nil && st != nil {
				revs["private"] = st.Revs["private"]
			}
		}
		a.app.publishLiveEvent(id, []string{"private"}, revs)
	}
	writeJSON(w, http.StatusOK, struct {
		Private bool `json:"private"`
	}{Private: private})
}

// ---- Speaker routes ----

func (a *recordingAPI) ownerName(ctx context.Context) string {
	if a.app.hub == nil {
		return ""
	}
	owner, err := a.app.hub.KBOwner(ctx)
	if err != nil {
		return ""
	}
	return owner.Name
}

func (a *recordingAPI) speakerDetailJSON(ctx context.Context, id string) (any, error) {
	if a.app.hub != nil {
		res, err := a.app.hub.KBGet(ctx, wire.KBGetParams{Kind: "recordings", ID: id})
		if err != nil {
			return nil, err
		}
		if res.Detail.Speakers != nil {
			return res.Detail.Speakers, nil
		}
	}
	if store, ok := a.app.docs.(speakerDocumentStore); ok && store != nil {
		return store.SpeakerDetail(ctx, id)
	}
	return nil, nil
}

func (a *recordingAPI) publishSpeakersChanged(ctx context.Context, id string, rev int64) {
	if a.app.apiBroadcast == nil && a.app.hub == nil {
		return
	}
	if rev <= 0 {
		if detail, err := a.speakerDetailJSON(ctx, id); err == nil {
			switch d := detail.(type) {
			case *wire.KBDetailSpeakers:
				if d != nil {
					rev = d.Rev
				}
			case *docwriter.SpeakerDetail:
				if d != nil {
					rev = d.Rev
				}
			}
		}
	}
	revs := map[string]int64{}
	if rev > 0 {
		revs["speakers"] = rev
	}
	a.app.publishLiveEvent(id, []string{"speakers"}, revs)
}

func (a *recordingAPI) handleSpeakersEdit(w http.ResponseWriter, r *http.Request) {
	if !requireFullCaller(w, r) {
		return
	}
	raw, ok := readRawBody(w, r, maxSpeakersEdit)
	if !ok {
		return
	}
	store, ok := a.speakerDocStore(w)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if _, err := store.SpeakerDetail(r.Context(), id); err != nil && !errors.Is(err, docwriter.ErrNotFound) {
		writeMeetingRouteError(w, err)
		return
	}
	var req docwriter.SpeakerEditRequest
	if err := json.Unmarshal(raw, &req); err != nil || req.Rev < 0 {
		writeAPIError(w, http.StatusBadRequest, "bad_speakers", "speaker edit request is malformed")
		return
	}
	out, err := store.EditSpeakers(r.Context(), id, req, a.ownerName(r.Context()))
	if err != nil {
		writeMeetingRouteError(w, err)
		return
	}
	if out.Changed {
		a.publishSpeakersChanged(r.Context(), id, out.SpeakersRev)
	}
	speakers, err := a.speakerDetailJSON(r.Context(), id)
	if err != nil {
		writeMeetingRouteError(w, err)
		return
	}
	undo := out.Undo
	if undo == nil {
		undo = []docwriter.SpeakerEditOp{}
	}
	writeJSON(w, http.StatusOK, struct {
		Speakers any                       `json:"speakers"`
		Undo     []docwriter.SpeakerEditOp `json:"undo"`
	}{Speakers: speakers, Undo: undo})
}

func (a *recordingAPI) speakerImportEnabled(ctx context.Context, id string) bool {
	read := a.app.policySnapshot
	if read == nil && a.app.sessions != nil {
		read = a.app.sessions.PolicySnapshot
	}
	if read == nil {
		return false
	}
	snap, err := read(ctx, id)
	if err != nil {
		return false
	}
	return snap.DebugSpeakerImport
}

func (a *recordingAPI) handleSpeakerTurnsImport(w http.ResponseWriter, r *http.Request) {
	if !requireFullCaller(w, r) {
		return
	}
	id := r.PathValue("id")
	if !a.speakerImportEnabled(r.Context(), id) {
		http.NotFound(w, r)
		return
	}
	raw, ok := readRawBody(w, r, maxSpeakersTurns)
	if !ok {
		return
	}
	store, ok := a.speakerDocStore(w)
	if !ok {
		return
	}
	if stateStore, ok := a.app.docs.(liveDocumentStore); ok && stateStore != nil {
		if _, err := stateStore.ReadRecordingState(r.Context(), id); err != nil {
			writeMeetingRouteError(w, err)
			return
		}
	}
	var req docwriter.SpeakerTurnsImportRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_speakers", "speaker timeline request is malformed")
		return
	}
	changed, err := store.ImportSpeakerTurns(r.Context(), id, req)
	if err != nil {
		writeMeetingRouteError(w, err)
		return
	}
	if changed {
		a.publishSpeakersChanged(r.Context(), id, 0)
	}
	speakers, err := a.speakerDetailJSON(r.Context(), id)
	if err != nil {
		writeMeetingRouteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Speakers any `json:"speakers"`
	}{Speakers: speakers})
}
