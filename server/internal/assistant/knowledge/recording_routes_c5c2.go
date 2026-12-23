package knowledge

// Resident Manager endpoints of the phone's recording sync (Wave C5c2 PR-A). The old writer's handlers are kept only
// for the live ?now=1 projection; the stored collection, deletion and the day-audio setting belong to the Manager.
// They are registered only while the recording feature is on, preserving the module-off 404 for the phone's sync
// entries; the historical /api/v1/kb/recordings routes are independent and always available.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistant/settings"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/kb"
	"github.com/nwverse/persona/server/internal/recordingwire"
)

const (
	residentListPattern      = "GET /api/v1/recordings"
	residentListSlashPattern = "GET /api/v1/recordings/{$}"
	residentDeletePattern    = "DELETE /api/v1/recordings/{id}"
	residentUploadPattern    = "PUT /api/v1/recordings/{id}"
	residentDayAudioPattern  = "PUT /api/v1/recordings/day-audio-upload"

	// maxPhoneDays is the longest days GET says: phones take 1–365 there; forever and longer windows are said as 365.
	maxPhoneDays = 365
	// dayAudioUploadSettingKey pins the row the settings package owns; the value is checked by its own tests too.
	dayAudioUploadSettingKey = settings.RecordingDayAudioUploadKey
)

type residentDeletedResponse struct {
	Deleted bool `json:"deleted"`
}

type residentNowResponse struct {
	Now []struct{} `json:"now"`
}

type residentDayAudioUploadResponse struct {
	DayAudioUpload bool `json:"day_audio_upload"`
}

type residentRecordingListResponse struct {
	Days       int                            `json:"days"`
	AudioDays  int                            `json:"audio_days"`
	TextDays   int                            `json:"text_days"`
	Recordings []recordingwire.RecordingState `json:"recordings"`
	Deleted    []string                       `json:"deleted"`
}

type residentRecordingStagingListResponse struct {
	residentRecordingListResponse
	DayAudioStaging bool `json:"day_audio_staging"`
	DayAudioUpload  bool `json:"day_audio_upload"`
}

// ResidentSpaceHost is the track-recording part of the root assistant, injected through Options.
type ResidentSpaceHost interface {
	DeleteSpaceRecording(w http.ResponseWriter, r *http.Request, id string) bool
	SpaceRecordingStates(ctx context.Context) (kept []recordingwire.RecordingState, deleted []string)
}

// ResidentRecordingRoute keeps the three sync entries with the component and applies the per-id first-upload gate.
// A nil handler with handled=true means the component serves the pattern itself; otherwise the caller registers the
// returned wrapped handler. All other module routes are returned unchanged with handled=false.
func (c *Component) ResidentRecordingRoute(pattern string, fn http.HandlerFunc) (http.HandlerFunc, bool) {
	switch pattern {
	case residentListPattern, residentDeletePattern, residentDayAudioPattern:
		c.RememberLegacyRecordingHandler(pattern, fn)
		return nil, true
	case residentUploadPattern:
		return func(w http.ResponseWriter, r *http.Request) {
			c.SerializeRecordingUpload(r.PathValue("id"), fn)(w, r)
		}, true
	default:
		return fn, false
	}
}

// RememberLegacyRecordingHandler keeps the old writer's list handler for its active-socket ?now=1 projection. The
// other resident patterns are answered by this component and never reach the module's mux.
func (c *Component) RememberLegacyRecordingHandler(pattern string, fn http.HandlerFunc) {
	c.recordingResidentMu.Lock()
	if c.recordingLegacy == nil {
		c.recordingLegacy = map[string]http.HandlerFunc{}
	}
	c.recordingLegacy[pattern] = fn
	c.recordingResidentMu.Unlock()
}

func (c *Component) LegacyRecordingHandler(pattern string) http.HandlerFunc {
	c.recordingResidentMu.RLock()
	defer c.recordingResidentMu.RUnlock()
	return c.recordingLegacy[pattern]
}

// SerializeRecordingUpload holds one recording id's gate through the old handler's ownership check and first commit.
// A request forwarded by the Manager classifier already holds the same process-wide gate; the internal marker avoids
// a recursive deadlock without accepting the marker from an external caller.
func (c *Component) SerializeRecordingUpload(rawID string, next http.HandlerFunc) http.HandlerFunc {
	key := rawID
	if id, ok := kb.RecordingID(rawID); ok {
		key = id
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if kb.RecordingUploadLockPreheld(r) {
			next(w, r)
			return
		}
		unlock := kb.LockRecordingUpload(key)
		defer unlock()
		next(w, r)
	}
}

func (c *Component) lockRecordingUpload(key string) func() {
	c.recordingResidentMu.Lock()
	if c.recordingUploadGates == nil {
		c.recordingUploadGates = map[string]*recordingUploadGate{}
	}
	gate := c.recordingUploadGates[key]
	if gate == nil {
		gate = &recordingUploadGate{}
		c.recordingUploadGates[key] = gate
	}
	gate.refs++
	c.recordingResidentMu.Unlock()
	gate.mu.Lock()
	return func() {
		gate.mu.Unlock()
		c.recordingResidentMu.Lock()
		gate.refs--
		if gate.refs == 0 {
			delete(c.recordingUploadGates, key)
		}
		c.recordingResidentMu.Unlock()
	}
}

type recordingUploadGate struct {
	mu   sync.Mutex
	refs int
}

func (c *Component) recordingResidentRoutes(engine func(http.ResponseWriter, *http.Request) *kb.Engine) {
	if !c.host.RecordingOn() {
		return
	}
	c.route(residentListPattern, func(w http.ResponseWriter, r *http.Request) {
		c.recordingList(w, r, engine)
	})
	c.route(residentListSlashPattern, func(w http.ResponseWriter, r *http.Request) {
		c.recordingList(w, r, engine)
	})
	c.route(residentDeletePattern, func(w http.ResponseWriter, r *http.Request) {
		id, ok := recordingwire.RecordingID(r.PathValue("id"))
		if ok {
			if space := c.residentSpace; space != nil && space.DeleteSpaceRecording(w, r, id) {
				return
			}
		}
		e := engine(w, r)
		if e == nil {
			return
		}
		c.deleteRecording(w, r, e, r.PathValue("id"))
	})
	c.route(residentDayAudioPattern, func(w http.ResponseWriter, r *http.Request) {
		c.putDayAudioUpload(w, r, engine)
	})
}

// deleteRecording is the same KB deletion the historical /kb/recordings/{id} route performs: bad ids are 400,
// read-only was enforced by engine, and a real deletion sweeps rooms, sockets and jobs.
func (c *Component) deleteRecording(w http.ResponseWriter, r *http.Request, e *kb.Engine, rawID string) {
	deleted, err := e.DeleteRecording(rawID, time.Now())
	switch {
	case errors.Is(err, kb.ErrBadRecording):
		apierr.Write(w, http.StatusBadRequest, err)
		return
	case errors.Is(err, kb.ErrReadOnly):
		apierr.WriteCode(w, http.StatusForbidden, assistantwire.CodeKBReadOnly, i18n.Err("assistant-kb_routes.read_only"))
		return
	case err != nil:
		apierr.Write(w, http.StatusInternalServerError, err)
		return
	}
	if deleted {
		go c.host.MeetingRoomsSweep(context.WithoutCancel(r.Context()), e)
		c.host.HubSweep(e)
	}
	apierr.WriteJSON(w, residentDeletedResponse{Deleted: deleted})
}

func (c *Component) recordingList(w http.ResponseWriter, r *http.Request, engine func(http.ResponseWriter, *http.Request) *kb.Engine) {
	e := engine(w, r)
	if e == nil {
		return
	}
	if r.URL.Query().Get("now") == "1" {
		// The active writer owns the audio-socket fact and the live meeting view for this projection. Its access check
		// repeats this read-only lookup, as registering the old handler directly always did.
		if fn := c.LegacyRecordingHandler(residentListPattern); fn != nil {
			fn(w, r)
			return
		}
		apierr.WriteJSON(w, residentNowResponse{Now: []struct{}{}})
		return
	}
	kept, deletedIDs := e.RecordingSyncStates()
	deleted := make([]string, 0, len(deletedIDs))
	for _, id := range deletedIDs {
		deleted = append(deleted, string(id))
	}
	// Track recordings are listed too (with space), so the phone sends them no more than the others.
	if space := c.residentSpace; space != nil {
		more, gone := space.SpaceRecordingStates(r.Context())
		if len(more)+len(gone) > 0 {
			kept = append(kept, more...)
			deleted = append(deleted, gone...)
			slices.SortStableFunc(kept, func(a, b recordingwire.RecordingState) int { return b.StartedAt.Compare(a.StartedAt) })
			sort.Strings(deleted)
		}
	}
	audio := e.AudioDays()
	days := audio
	if days <= 0 || days > maxPhoneDays {
		days = maxPhoneDays
	}
	out := residentRecordingListResponse{
		Days: days, AudioDays: audio, TextDays: e.RecordingDays(),
		Recordings: kept, Deleted: deleted,
	}
	if os.Getenv("PERSONA_DAY_AUDIO_STAGING") != "1" {
		apierr.WriteJSON(w, out)
		return
	}
	uploadEnabled := false
	if st := c.host.Store(); st != nil {
		var err error
		uploadEnabled, err = settings.RecordingDayAudioUpload(r.Context(), st)
		if err != nil {
			c.host.Logf("read %s: %v", dayAudioUploadSettingKey, err)
			uploadEnabled = false
		}
	}
	apierr.WriteJSON(w, residentRecordingStagingListResponse{
		residentRecordingListResponse: out, DayAudioStaging: true, DayAudioUpload: uploadEnabled,
	})
}

func (c *Component) putDayAudioUpload(w http.ResponseWriter, r *http.Request, _ func(http.ResponseWriter, *http.Request) *kb.Engine) {
	if !c.full(r) {
		apierr.Write(w, http.StatusForbidden, i18n.Err("assistant-meeting.forbidden"))
		return
	}
	e, err := c.Get(r.Context())
	if err != nil {
		if errors.Is(err, ErrKBOff) {
			apierr.WriteCode(w, http.StatusServiceUnavailable, assistantwire.CodeKBDisabled, errKBRouteOff)
		} else {
			apierr.WriteCode(w, http.StatusServiceUnavailable, assistantwire.CodeKBUnavailable, errKBRouteNotOpen)
		}
		return
	}
	if c.ReadOnly(r.Context()) || e.Store.ReadOnly() {
		apierr.WriteCode(w, http.StatusForbidden, assistantwire.CodeKBReadOnly, i18n.Err("assistant-kb_routes.read_only"))
		return
	}
	raw, ok := residentMeetingBody(w, r, 4<<10, "4 KiB")
	if !ok {
		return
	}
	enabled, err := recordingwire.ParseDayAudioUploadEnabled(raw)
	if err != nil {
		apierr.Write(w, http.StatusBadRequest, err)
		return
	}
	if st := c.host.Store(); st != nil {
		if err := st.PutSetting(r.Context(), dayAudioUploadSettingKey, enabled); err != nil {
			apierr.Write(w, http.StatusInternalServerError, errors.New("the day-audio upload setting could not be saved"))
			return
		}
	}
	// The typed broadcast keeps the legacy event value for recording clients without adding another inline
	// map event. Embedders without a broadcast port (unit fakes) simply skip the notification.
	if publisher, ok := c.host.(interface {
		BroadcastEvent(ctx context.Context, ev any)
	}); ok {
		publisher.BroadcastEvent(r.Context(), assistantwire.SettingsChangedEvent{Type: assistantwire.RecordingDayAudioChangedEventType})
	}
	apierr.WriteJSON(w, residentDayAudioUploadResponse{DayAudioUpload: enabled})
}

// residentMeetingBody is the old recording route's bounded body read (its error text and 413 size wording).
func residentMeetingBody(w http.ResponseWriter, r *http.Request, most int64, size string) ([]byte, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, most+1))
	if err != nil {
		apierr.Write(w, http.StatusBadRequest, err)
		return nil, false
	}
	if int64(len(raw)) > most {
		apierr.Write(w, http.StatusRequestEntityTooLarge, i18n.Err("assistant-meeting.too_large", i18n.Args{"size": size}))
		return nil, false
	}
	return raw, true
}
