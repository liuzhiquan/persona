package recordingext

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/nwverse/persona/sdk/go/kbdoc"
	"github.com/nwverse/persona/server/extensions/recording/audioport"
	"github.com/nwverse/persona/server/extensions/recording/capturelive"
	"github.com/nwverse/persona/server/extensions/recording/docwriter"
)

const (
	maxAudioFrame   = 64 << 10
	maxAudioText    = 8704 << 10
	audioReadMost   = 9 << 20
	maxAudioBody    = 10 << 20
	audioRate       = 16000
	maxAudioSeconds = 24 * 3600
	audioSilentMost = 60 * time.Second
	audioStartWait  = 10 * time.Second
	audioPingEvery  = 30 * time.Second
)

func (a *recordingAPI) registerAudioRoutes() {
	const root = recordingAPIPrefix
	a.mux.HandleFunc("PUT "+root+"/{id}/audio", a.handleAudioPut)
	a.mux.HandleFunc("PUT "+root+"/day-audio-upload", capabilityUnavailable("day_audio_upload_setting"))
	a.mux.HandleFunc("POST "+root+"/{id}/audio/complete", a.handleDayAudioComplete)
	a.mux.HandleFunc("GET "+root+"/{id}/audio", a.handleAudioSocket)
}

func (a *recordingAPI) handleDayAudioComplete(w http.ResponseWriter, r *http.Request) {
	result, err := a.app.kb.DayAudioSeal(r.Context(), r.PathValue("id"))
	if err != nil {
		writeDayAudioError(w, err)
		return
	}
	held := result.Held
	if held == nil {
		held = [][2]float64{}
	}
	writeJSON(w, http.StatusOK, struct {
		Held                [][2]float64 `json:"held"`
		AudioUploadComplete bool         `json:"audio_upload_complete"`
		AudioSealedAt       string       `json:"audio_sealed_at,omitempty"`
		AudioUntil          string       `json:"audio_until,omitempty"`
	}{
		Held: held, AudioUploadComplete: true,
		AudioSealedAt: formatRecordingTime(result.Meta.SealedAt),
		AudioUntil:    formatRecordingTime(result.Meta.Until),
	})
}

func formatRecordingTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func writeDayAudioError(w http.ResponseWriter, err error) {
	var bridge interface{ Code() string }
	if !errors.As(err, &bridge) {
		writeRecordingError(w, err)
		return
	}
	switch bridge.Code() {
	case "not_found":
		writeAPIError(w, http.StatusNotFound, "recording_not_found", "recording was not found")
	case "no_day_audio":
		writeAPIError(w, http.StatusNotFound, "no_day_audio", "recording has no active day-audio window")
	case "audio_changed":
		writeAPIError(w, http.StatusConflict, "audio_changed", "day-audio spans changed since they were read")
	case "final":
		writeAPIError(w, http.StatusConflict, "final", "day-audio window is already final")
	case "expired":
		writeAPIError(w, http.StatusGone, "expired", "recording has expired")
	case "kb_read_only":
		writeAPIError(w, http.StatusForbidden, "kb_read_only", "knowledge base is read-only")
	default:
		writeAPIError(w, http.StatusServiceUnavailable, "kb_unavailable", "day-audio state is unavailable")
	}
}

// ---- audio read model ----

type audioTranscription struct {
	Mode        string       `json:"mode"`
	State       string       `json:"state,omitempty"`
	Problem     string       `json:"problem,omitempty"`
	End         float64      `json:"end,omitempty"`
	FullFrom    time.Time    `json:"-"`
	FinalFrom   time.Time    `json:"final_from,omitzero"`
	AudioGoneAt time.Time    `json:"audio_gone_at,omitzero"`
	Gaps        [][2]float64 `json:"gaps,omitempty"`
	FinalAt     time.Time    `json:"final_at,omitzero"`
}

func (t *audioTranscription) hub() bool { return t != nil && t.Mode == "hub" }

func (t *audioTranscription) done() bool {
	return t != nil && (t.State == "final" || t.State == "failed")
}

func (t *audioTranscription) audioClosed() bool {
	return t != nil && (!t.FinalFrom.IsZero() || t.done() || !t.AudioGoneAt.IsZero())
}

type audioRecordState struct {
	meta           *docwriter.Meta
	transcription  *audioTranscription
	hubTranscribed bool
	trimmed        bool
	stopped        bool
	readOnlySeen   bool
}

func audioTranscriptionFromDoc(t *docwriter.TranscriptionView, meta *docwriter.Meta) *audioTranscription {
	if t == nil {
		return nil
	}
	return &audioTranscription{Mode: t.Mode, State: t.State, Problem: t.Problem, Gaps: nil}
}

func (app *runtimeApp) readAudioRecord(ctx context.Context, id string) (*audioRecordState, error) {
	return (&recordingAPI{app: app}).readAudioRecord(ctx, id)
}

// readAudioRecord loads meta.json, meeting.json's transcription block and the
// hub-transcription fact. It prefers the document store and falls back to a
// direct KB snapshot read.
func (a *recordingAPI) readAudioRecord(ctx context.Context, id string) (*audioRecordState, error) {
	if store, ok := a.app.docs.(liveDocumentStore); ok && store != nil {
		st, err := store.ReadRecordingState(ctx, id)
		if err != nil {
			return nil, err
		}
		if st == nil || st.Meta == nil {
			return nil, docwriter.ErrNotFound
		}
		out := &audioRecordState{
			meta: st.Meta, hubTranscribed: st.HubTranscribed,
			trimmed: st.Trimmed || st.Meta.Trimmed(), stopped: st.Stopped || st.Meta.Stopped(),
		}
		if tr := st.Transcription; tr != nil {
			out.transcription = &audioTranscription{
				Mode: tr.Mode, State: tr.State, Problem: tr.Problem, End: tr.End,
				FinalFrom: tr.FinalFrom, AudioGoneAt: tr.AudioGoneAt, Gaps: tr.Gaps, FinalAt: tr.FinalAt,
			}
		}
		return out, nil
	}
	if a.app.kb == nil {
		return nil, docwriter.ErrNotFound
	}
	did := kbdoc.DomainID(id)
	snap, err := a.app.kb.ReadSnapshot(ctx, did, kbdoc.DocMeta, kbdoc.DocMeeting)
	if err != nil {
		if docwriter.IsRecordingDeleted(err) {
			return nil, docwriter.ErrRecordingDeleted
		}
		if kbdoc.ErrorCodeOf(err) == kbdoc.CodeNotFound {
			return nil, docwriter.ErrNotFound
		}
		return nil, err
	}
	meta := &docwriter.Meta{ID: docwriter.RecordID(id)}
	out := &audioRecordState{meta: meta}
	for _, p := range snap.Parts {
		switch p.Kind {
		case kbdoc.DocMeta:
			if len(p.Content) > 0 {
				if err := json.Unmarshal(p.Content, meta); err != nil {
					return nil, err
				}
			}
			out.meta.ID = docwriter.RecordID(id)
			out.trimmed = meta.Trimmed()
			out.stopped = meta.Stopped()
		case kbdoc.DocMeeting:
			var m struct {
				Transcription *audioTranscription `json:"transcription"`
			}
			if len(p.Content) > 0 && json.Unmarshal(p.Content, &m) == nil {
				out.transcription = m.Transcription
			}
		}
	}
	out.hubTranscribed = out.transcription.hub()
	return out, nil
}

// ---- audio math helpers ----

func finiteAudioTime(t float64) bool {
	return !math.IsNaN(t) && !math.IsInf(t, 0) && t >= 0
}

func sampleToSeconds(n int64) float64 { return float64(n) / audioRate }

func seekAudioSample(at float64) int64 {
	if at >= float64(maxAudioSeconds+1) {
		return int64(maxAudioSeconds)*audioRate + 1
	}
	return int64(math.Round(at * audioRate))
}

func checkedAudioSample(at float64) (int64, bool) {
	if !finiteAudioTime(at) {
		return -1, false
	}
	return seekAudioSample(at), true
}

func spansToSeconds(spans [][2]int64) [][2]float64 {
	if len(spans) == 0 {
		return nil
	}
	out := make([][2]float64, len(spans))
	for i, s := range spans {
		out[i] = [2]float64{sampleToSeconds(s[0]), sampleToSeconds(s[1])}
	}
	return out
}

func unionAudioSpans(spans [][2]float64) [][2]float64 {
	var out [][2]float64
	for _, s := range spans {
		if finiteAudioTime(s[0]) && finiteAudioTime(s[1]) && s[0] <= s[1] {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	// insertion/simple sort to keep standard library only
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && (out[j][0] < out[j-1][0] || (out[j][0] == out[j-1][0] && out[j][1] < out[j-1][1])); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	merged := out[:1]
	for _, s := range out[1:] {
		last := &merged[len(merged)-1]
		if s[0] <= last[1] {
			if s[1] > last[1] {
				last[1] = s[1]
			}
			continue
		}
		merged = append(merged, s)
	}
	return merged
}

func gapsInAudioSpans(held [][2]float64, from, to float64) [][2]float64 {
	if !finiteAudioTime(from) || !finiteAudioTime(to) || to <= from {
		return nil
	}
	var gaps [][2]float64
	at := from
	for _, s := range unionAudioSpans(held) {
		if s[1] <= at {
			continue
		}
		if s[0] >= to {
			break
		}
		if s[0] > at {
			gaps = append(gaps, [2]float64{at, s[0]})
		}
		at = max(at, s[1])
	}
	if at < to {
		gaps = append(gaps, [2]float64{at, to})
	}
	out := gaps[:0]
	for _, g := range gaps {
		if g[1]-g[0] < 0.5/audioRate {
			continue
		}
		if n := len(out); n > 0 && g[0]-out[n-1][1] < 0.1 {
			out[n-1][1] = g[1]
			continue
		}
		out = append(out, g)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func audioGapsTo(held [][2]float64, end float64) float64 {
	if end > 0 {
		if math.IsInf(end, 0) || end >= float64(maxAudioSeconds) {
			return float64(maxAudioSeconds)
		}
		return sampleToSeconds(int64(math.Round(end * audioRate)))
	}
	if n := len(held); n > 0 {
		return held[n-1][1]
	}
	return 0
}

func audioAt(v string) (float64, bool) {
	if v == "" || strings.Trim(v, "0123456789.") != "" || strings.Count(v, ".") > 1 || v == "." {
		return 0, false
	}
	at, err := strconv.ParseFloat(v, 64)
	return at, err == nil && finiteAudioTime(at)
}

// ---- PUT /{id}/audio ----

func (a *recordingAPI) handleAudioPut(w http.ResponseWriter, r *http.Request) {
	if a.app.audio == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "kb_unavailable", "audio storage is unavailable")
		return
	}
	raw, ok := readRawBody(w, r, maxAudioBody)
	if !ok {
		return
	}
	id := r.PathValue("id")
	state, err := a.readAudioRecord(r.Context(), id)
	if err != nil {
		writeMeetingRouteError(w, err)
		return
	}
	query := r.URL.Query()
	if state.meta.Kind == docwriter.KindDay {
		a.handleDayAudioPut(w, r, id, state, query, raw)
		return
	}
	at, ok := audioAt(query.Get("at"))
	if !ok || len(raw)%2 != 0 {
		writeAPIError(w, http.StatusBadRequest, "bad_audio", "audio must be whole 16-bit samples")
		return
	}
	if state.meta.Trimmed() {
		writeAPIError(w, http.StatusConflict, "transcript_expired", "recording transcript has expired")
		return
	}
	if !state.hubTranscribed {
		writeAPIError(w, http.StatusConflict, "not_hub", "this recording is not transcribed on the hub")
		return
	}
	if state.transcription != nil && state.transcription.audioClosed() {
		writeAPIError(w, http.StatusConflict, "transcription_final", "the final pass has started")
		return
	}
	if state.stopped {
		most := int(max(0, math.Floor((state.meta.Duration-at)*audioRate))) * 2
		if most == 0 {
			writeAPIError(w, http.StatusConflict, "recording_stopped", "the recording was stopped by the hub")
			return
		}
		raw = raw[:min(len(raw), most)]
	}
	fromSample, _ := checkedAudioSample(at)
	st, err := a.app.audio.PutRange(r.Context(), id, fromSample, raw)
	if err != nil {
		ae := audioport.AsError(err)
		if ae != nil && (ae.Code() == "too_large" || ae.Status() == http.StatusRequestEntityTooLarge) {
			writeJSON(w, http.StatusRequestEntityTooLarge, struct {
				recordingAPIError
				Gaps [][2]float64 `json:"gaps"`
			}{recordingAPIError: newRecordingAPIError("audio_full", "the hub holds the most audio a recording may have"), Gaps: [][2]float64{}})
			return
		}
		writeAudioPutError(w, err)
		return
	}
	held := spansToSeconds(st.Spans())
	end := 0.0
	if state.transcription != nil {
		end = state.transcription.End
	}
	gaps := gapsInAudioSpans(held, 0, audioGapsTo(held, end))
	if gaps == nil {
		gaps = [][2]float64{}
	}
	// Keep meeting.json's transcription gaps current (best effort, as legacy
	// refreshGaps computes them even if the meeting write fails).
	if writer, ok := a.app.docs.(audioTranscriptionWriter); ok && writer != nil {
		_ = writer.SetTranscriptionGaps(r.Context(), id, gaps)
	}
	if len(gaps) == 0 {
		a.app.kickFinal(r.Context(), id)
	}
	writeJSON(w, http.StatusOK, struct {
		Gaps [][2]float64 `json:"gaps"`
	}{Gaps: gaps})
}

func (a *recordingAPI) handleDayAudioPut(w http.ResponseWriter, r *http.Request, id string, state *audioRecordState,
	query map[string][]string, raw []byte) {
	if state.meta.Trimmed() {
		writeAPIError(w, http.StatusConflict, "transcript_expired", "recording transcript has expired")
		return
	}
	vals := query["from_sample"]
	if len(vals) != 1 || len(query["at"]) > 0 {
		writeAPIError(w, http.StatusBadRequest, "bad_audio", "from_sample is required")
		return
	}
	from, err := strconv.ParseUint(vals[0], 10, 63)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_audio", "from_sample must be a non-negative integer")
		return
	}
	if os.Getenv("PERSONA_DAY_AUDIO_STAGING") != "1" {
		writeAPIError(w, http.StatusConflict, "not_hub", "this recording is not transcribed on the hub")
		return
	}
	if len(raw) == 0 || len(raw)%2 != 0 {
		writeAPIError(w, http.StatusBadRequest, "bad_audio", "audio must be whole 16-bit samples")
		return
	}
	const audioMost = int64(maxAudioSeconds) * audioRate
	n := int64(len(raw) / 2)
	if int64(from) >= audioMost || n > audioMost-int64(from) {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "audio_full", "the hub holds the most audio a recording may have")
		return
	}
	st, err := a.app.audio.PutRangeDayFirstChunk(r.Context(), id, int64(from), raw)
	if err != nil {
		writeAudioPutError(w, err)
		return
	}
	held := spansToSeconds(st.Spans())
	if held == nil {
		held = [][2]float64{}
	}
	writeJSON(w, http.StatusOK, struct {
		Held [][2]float64 `json:"held"`
	}{Held: held})
}

func writeAudioPutError(w http.ResponseWriter, err error) {
	ae := audioport.AsError(err)
	if ae == nil {
		writeMeetingRouteError(w, err)
		return
	}
	switch {
	case ae.ReadOnly():
		writeAPIError(w, http.StatusForbidden, "kb_read_only", "knowledge base is read-only")
	case ae.Final():
		writeAPIError(w, http.StatusConflict, "transcription_final", "the final pass has started")
	case ae.Expired():
		writeAPIError(w, http.StatusConflict, "transcript_expired", "recording transcript has expired")
	case ae.Deleted():
		writeAPIError(w, http.StatusGone, "recording_deleted", "recording was deleted")
	case ae.Code() == "not_found" || ae.Status() == http.StatusNotFound:
		writeAPIError(w, http.StatusNotFound, "recording_not_found", "recording was not found")
	case ae.Code() == "too_large" || ae.Status() == http.StatusRequestEntityTooLarge:
		writeAPIError(w, http.StatusRequestEntityTooLarge, "audio_full", "the hub holds the most audio a recording may have")
	case ae.Code() == "bad_audio" || ae.Code() == "invalid_request" || ae.Status() == http.StatusBadRequest:
		writeAPIError(w, http.StatusBadRequest, "bad_audio", "audio must be whole 16-bit samples")
	default:
		writeAPIError(w, http.StatusServiceUnavailable, "kb_unavailable", "audio storage is unavailable")
	}
}

type audioTranscriptionWriter interface {
	MergeTranscriptionTimeline(context.Context, string, *docwriter.MeetingTimeline) error
	SetTranscriptionEnd(context.Context, string, float64) error
	SetTranscriptionGaps(context.Context, string, [][2]float64) error
}

// ---- GET /{id}/audio (phone WebSocket) ----

type audioPhoneFrame struct {
	Type       string          `json:"type"`
	At         *float64        `json:"at"`
	Attendance string          `json:"attendance"`
	On         *bool           `json:"on"`
	Text       string          `json:"text"`
	Timeline   json.RawMessage `json:"timeline"`
}

type audioReadyWire struct {
	From float64      `json:"from"`
	Gaps [][2]float64 `json:"gaps"`
	Next int          `json:"next"`
	Type string       `json:"type"`
}

type phoneAudioSocket struct {
	conn      *websocket.Conn
	ctx       context.Context
	cancel    context.CancelFunc
	writeMu   sync.Mutex
	closeOnce sync.Once
	failOnce  sync.Once
	closed    bool
	stopMu    sync.Mutex
	stopCode  string
	lastHeard atomic.Int64
}

func (p *phoneAudioSocket) markStopped(code string) {
	p.stopMu.Lock()
	if p.stopCode == "" {
		p.stopCode = code
	}
	p.stopMu.Unlock()
}

func (p *phoneAudioSocket) stoppedCode() string {
	p.stopMu.Lock()
	defer p.stopMu.Unlock()
	return p.stopCode
}

func newPhoneAudioSocket(conn *websocket.Conn, ctx context.Context) *phoneAudioSocket {
	c, cancel := context.WithCancel(ctx)
	p := &phoneAudioSocket{conn: conn, ctx: c, cancel: cancel}
	p.lastHeard.Store(time.Now().UnixNano())
	return p
}

func (p *phoneAudioSocket) noteHeard() { p.lastHeard.Store(time.Now().UnixNano()) }

func (p *phoneAudioSocket) writeJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.closed {
		return io.ErrClosedPipe
	}
	ctx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
	defer cancel()
	return p.conn.Write(ctx, websocket.MessageText, raw)
}

func (p *phoneAudioSocket) fail(code string) {
	p.failOnce.Do(func() {
		_ = p.writeJSON(map[string]any{"type": "error", "code": code, "fatal": true})
		status := websocket.StatusPolicyViolation
		if code == "hub_failed" {
			status = websocket.StatusInternalError
		}
		p.closeWith(status)
	})
}

func (p *phoneAudioSocket) failBadFrame() { p.fail("bad_frame") }

func (p *phoneAudioSocket) closeWith(status websocket.StatusCode) {
	p.closeOnce.Do(func() {
		p.writeMu.Lock()
		p.closed = true
		p.writeMu.Unlock()
		_ = p.conn.Close(status, "")
		p.cancel()
	})
}

func (p *phoneAudioSocket) closeNow() {
	p.closeOnce.Do(func() {
		p.writeMu.Lock()
		p.closed = true
		p.writeMu.Unlock()
		_ = p.conn.CloseNow()
		p.cancel()
	})
}

func audioSocketOpenCode(ae *audioport.Error) string {
	if ae == nil {
		return "hub_failed"
	}
	switch {
	case ae.Deleted():
		return "recording_deleted"
	case ae.Code() == "not_found" || ae.Status() == http.StatusNotFound:
		return "recording_not_found"
	case ae.ReadOnly():
		return "kb_read_only"
	case ae.Expired():
		return "transcript_expired"
	case ae.Final():
		return "transcription_final"
	}
	return "hub_failed"
}

func audioSocketWriteCode(ae *audioport.Error) string {
	if ae == nil {
		return "hub_failed"
	}
	switch {
	case ae.Deleted(), ae.Code() == "not_found" || ae.Status() == http.StatusNotFound:
		return "recording_deleted"
	case ae.ReadOnly():
		return "kb_read_only"
	case ae.Expired():
		return "transcript_expired"
	case ae.Final():
		return "transcription_final"
	case ae.Code() == "too_large" || ae.Status() == http.StatusRequestEntityTooLarge:
		return "audio_full"
	case ae.Code() == "bad_audio" || ae.Code() == "invalid_request" || ae.Status() == http.StatusBadRequest:
		return "bad_frame"
	}
	return "hub_failed"
}

func audioSocketWriteErrorCode(err error) string {
	return audioSocketWriteCode(audioport.AsError(err))
}

// audioStateRefusalCode classifies the durable recording state into the phone
// socket's fatal error code, or "" when audio may be accepted. stoppedFirst is
// true for an already-connected socket, where a hub stop must win over other
// later states.
func audioStateRefusalCode(state *audioRecordState, err error, stoppedFirst bool) string {
	if err != nil {
		switch {
		case errors.Is(err, docwriter.ErrRecordingDeleted):
			return "recording_deleted"
		case errors.Is(err, docwriter.ErrNotFound):
			return "recording_not_found"
		case errors.Is(err, docwriter.ErrReadOnly), strings.Contains(strings.ToLower(err.Error()), "read-only"):
			return "kb_read_only"
		}
		return "hub_failed"
	}
	if state == nil {
		return "recording_not_found"
	}
	if stoppedFirst && state.stopped {
		return "recording_stopped"
	}
	switch {
	case !state.hubTranscribed:
		return "not_hub"
	case state.trimmed:
		return "transcript_expired"
	case state.transcription != nil && state.transcription.audioClosed():
		return "transcription_final"
	case state.stopped:
		return "recording_stopped"
	}
	return ""
}

// stopPhoneAudio closes the recording's current phone audio socket for a hub
// stop and waits (through the per-recording guard) until any in-flight PCM
// write finished, so no frame or live feed starts after stop returns.
func (app *runtimeApp) stopPhoneAudio(id, code string) {
	unlock := app.lockPhoneID(id)
	app.phoneMu.Lock()
	p := app.phones[id]
	if p != nil {
		delete(app.phones, id)
	}
	app.phoneMu.Unlock()
	if p != nil {
		p.markStopped(code)
		if app.capture != nil {
			app.capture.ClearInterim(id)
		}
	}
	unlock()
	if p != nil {
		go p.fail(code)
	}
}

// checkPhoneStopped re-reads the recording after a kb.changed event and stops
// an attached phone socket if the recording reached a refusal state (for
// example a stop written by the old writer or another process).
func (app *runtimeApp) checkPhoneStopped(ctx context.Context, id string) {
	unlock := app.lockPhoneID(id)
	app.phoneMu.Lock()
	p := app.phones[id]
	app.phoneMu.Unlock()
	if p == nil {
		unlock()
		return
	}
	state, err := app.readAudioRecord(ctx, id)
	code := audioStateRefusalCode(state, err, true)
	if code == "" {
		unlock()
		return
	}
	p.markStopped(code)
	app.phoneMu.Lock()
	if app.phones[id] == p {
		delete(app.phones, id)
	}
	app.phoneMu.Unlock()
	if app.capture != nil {
		app.capture.ClearInterim(id)
	}
	unlock()
	go p.fail(code)
}

func (a *recordingAPI) handleAudioSocket(w http.ResponseWriter, r *http.Request) {
	if a.app.audio == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "kb_unavailable", "audio storage is unavailable")
		return
	}
	heard := &atomic.Int64{}
	note := func() { heard.Store(time.Now().UnixNano()) }
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
		OnPingReceived:     func(context.Context, []byte) bool { note(); return true },
		OnPongReceived:     func(context.Context, []byte) { note() },
	})
	if err != nil {
		return
	}
	note()
	conn.SetReadLimit(audioReadMost)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	p := newPhoneAudioSocket(conn, ctx)
	p.lastHeard.Store(heard.Load())
	defer p.closeWith(websocket.StatusNormalClosure)

	id := r.PathValue("id")
	// Refusals are discovered after upgrade and reported as the first fatal
	// error frame, matching the legacy phone socket.
	state, err := a.readAudioRecord(ctx, id)
	if code := audioStateRefusalCode(state, err, false); code != "" {
		if code == "recording_not_found" {
			// The audio range store still distinguishes a tombstoned/deleted
			// recording from one that never existed.
			if _, serr := a.app.audio.State(ctx, id); serr != nil {
				if ae := audioport.AsError(serr); ae != nil && ae.Deleted() {
					p.fail("recording_deleted")
					return
				}
			}
		}
		p.fail(code)
		return
	}
	// Attach: a newer valid socket replaces an older one with fatal "replaced".
	a.attachPhone(id, p)
	defer a.detachPhone(id, p)

	// The start frame comes before ready. A non-start text frame is ignored;
	// anything malformed or binary fails the socket.
	startCtx, startCancel := context.WithTimeout(ctx, audioStartWait)
	var start audioPhoneFrame
	for {
		typ, raw, err := conn.Read(startCtx)
		if err != nil {
			startCancel()
			if startCtx.Err() != nil && ctx.Err() == nil {
				p.failBadFrame()
			}
			return
		}
		p.noteHeard()
		note()
		if typ != websocket.MessageText || len(raw) > maxAudioText || json.Unmarshal(raw, &start) != nil {
			startCancel()
			p.failBadFrame()
			return
		}
		if start.Type == "start" {
			break
		}
	}
	startCancel()

	// Sync first: never advertise offset 0 when durable state is unreadable.
	st, err := a.app.audio.Sync(ctx, id)
	if err != nil {
		p.fail(audioSocketWriteErrorCode(err))
		return
	}
	fromSamples := st.ConfirmedTo()
	if fromSamples <= 0 {
		if spans := st.Spans(); len(spans) > 0 {
			fromSamples = spans[len(spans)-1][1]
		}
	}
	fromSec := sampleToSeconds(fromSamples)
	held := spansToSeconds(st.Spans())
	gaps := gapsInAudioSpans(held, 0, fromSec)
	if gaps == nil {
		gaps = [][2]float64{}
	}
	next := a.liveSegmentsCount(ctx, id)
	if err := p.writeJSON(audioReadyWire{From: fromSec, Gaps: gaps, Next: next, Type: "ready"}); err != nil {
		return
	}
	if tl, ok := docwriter.ParseTimeline(start.Timeline); ok {
		if writer, ok := a.app.docs.(audioTranscriptionWriter); ok && writer != nil {
			_ = writer.MergeTranscriptionTimeline(ctx, id, &tl)
		}
	}
	if state.transcription != nil && state.transcription.Problem != "" {
		_ = p.writeJSON(map[string]any{"type": "problem", "code": state.transcription.Problem})
	}

	// Forward live transcription events (interim/line/problem) to the phone.
	var unsub func()
	if a.app.capture != nil {
		unsub = a.app.capture.Subscribe(id, func(ev capturelive.FeedEvent) {
			switch ev.Type {
			case "interim":
				_ = p.writeJSON(map[string]any{"type": "interim", "start": ev.Start, "text": ev.Text})
			case "line":
				_ = p.writeJSON(map[string]any{"type": "line", "n": ev.N, "start": ev.Start, "end": ev.End, "text": ev.Text})
			case "problem":
				var code any
				if ev.Code != "" {
					code = ev.Code
				}
				_ = p.writeJSON(map[string]any{"type": "problem", "code": code})
			}
		})
		defer unsub()
	}

	// Keepalive pings and silent-socket closure.
	keepDone := make(chan struct{})
	var keepWG sync.WaitGroup
	keepWG.Add(1)
	go func() {
		defer keepWG.Done()
		ticker := time.NewTicker(audioPingEvery)
		defer ticker.Stop()
		for {
			select {
			case <-keepDone:
				return
			case <-p.ctx.Done():
				return
			case <-ticker.C:
			}
			if time.Since(time.Unix(0, p.lastHeard.Load())) >= audioSilentMost {
				p.closeNow()
				return
			}
			pingCtx, pingCancel := context.WithTimeout(p.ctx, 10*time.Second)
			err := conn.Ping(pingCtx)
			pingCancel()
			if err != nil {
				return
			}
		}
	}()
	defer func() {
		close(keepDone)
		keepWG.Wait()
	}()

	pos := fromSamples
	var openFrom *float64
	openText := ""
	mergeTimeline := func(tl *docwriter.MeetingTimeline) {
		if writer, ok := a.app.docs.(audioTranscriptionWriter); ok && writer != nil {
			_ = writer.MergeTranscriptionTimeline(ctx, id, tl)
		}
	}
	for {
		typ, raw, err := conn.Read(ctx)
		if err != nil {
			return
		}
		p.noteHeard()
		note()
		if typ == websocket.MessageBinary {
			if len(raw)%2 != 0 || len(raw) > maxAudioFrame {
				p.failBadFrame()
				return
			}
			if len(raw) == 0 {
				continue
			}
			// Serialize the stop check, durable write and live ingestion with
			// the stop path: once stop returns, no further PCM is stored or fed.
			unlock := a.app.lockPhoneID(id)
			if code := p.stoppedCode(); code != "" {
				unlock()
				p.fail(code)
				return
			}
			latest, rerr := a.app.readAudioRecord(ctx, id)
			if code := audioStateRefusalCode(latest, rerr, true); code != "" {
				unlock()
				p.fail(code)
				return
			}
			if _, err := a.app.audio.Append(ctx, id, pos, raw); err != nil {
				unlock()
				p.fail(audioSocketWriteErrorCode(err))
				return
			}
			synced, err := a.app.audio.Sync(ctx, id)
			if err != nil {
				unlock()
				p.fail(audioSocketWriteErrorCode(err))
				return
			}
			pos += int64(len(raw) / 2)
			// Ack the durably confirmed end: the end of the held span that
			// contains the written sample, else the confirmed high-water.
			ackSamples := synced.ConfirmedTo()
			for _, sp := range synced.Spans() {
				if sp[0] <= pos && pos <= sp[1] {
					ackSamples = sp[1]
					break
				}
			}
			// Keep meeting.json's transcription gaps current when the durable
			// sync changed held coverage (legacy refreshGaps on writer sync).
			if writer, ok := a.app.docs.(audioTranscriptionWriter); ok && writer != nil {
				end := 0.0
				if latest.transcription != nil {
					end = latest.transcription.End
				}
				heldNow := spansToSeconds(synced.Spans())
				gapsNow := gapsInAudioSpans(heldNow, 0, audioGapsTo(heldNow, end))
				if gapsNow == nil {
					gapsNow = [][2]float64{}
				}
				_ = writer.SetTranscriptionGaps(ctx, id, gapsNow)
			}
			if a.app.capture != nil {
				a.app.capture.IngestPhoneAudio(ctx, id, raw)
			}
			unlock()
			if err := p.writeJSON(map[string]any{"type": "ack", "at": sampleToSeconds(ackSamples)}); err != nil {
				return
			}
			continue
		}
		if len(raw) > maxAudioText {
			p.failBadFrame()
			return
		}
		var f audioPhoneFrame
		if json.Unmarshal(raw, &f) != nil {
			p.failBadFrame()
			return
		}
		if code := p.stoppedCode(); code != "" {
			p.fail(code)
			return
		}
		at, hasAt := -1.0, f.At != nil && finiteAudioTime(*f.At)
		if hasAt {
			at = *f.At
		}
		switch f.Type {
		case "seek":
			if !hasAt {
				p.failBadFrame()
				return
			}
			pos = seekAudioSample(at)
		case "role":
			if hasAt {
				mergeTimeline(&docwriter.MeetingTimeline{Roles: []docwriter.TimelineRole{{At: at, Attendance: f.Attendance}}})
			}
		case "speaking":
			if hasAt && f.On != nil {
				if *f.On {
					if openFrom != nil && at > *openFrom+1.0/audioRate {
						mergeTimeline(&docwriter.MeetingTimeline{Speaking: []docwriter.SpokenSpan{{Start: *openFrom, End: at, Text: openText}}})
						openFrom = nil
					}
					if openFrom == nil {
						openFrom = &at
						openText = f.Text
						if a.app.capture != nil {
							a.app.capture.ClearInterim(id)
						}
					}
				} else if openFrom != nil {
					if f.Text != "" {
						openText = f.Text
					}
					mergeTimeline(&docwriter.MeetingTimeline{Speaking: []docwriter.SpokenSpan{{Start: *openFrom, End: max(at, *openFrom), Text: openText}}})
					openFrom = nil
					openText = ""
				}
			}
		case "end":
			if !hasAt {
				at = sampleToSeconds(pos)
			}
			if writer, ok := a.app.docs.(audioTranscriptionWriter); ok && writer != nil {
				_ = writer.SetTranscriptionEnd(ctx, id, at)
			}
			if _, err := a.app.audio.Sync(ctx, id); err != nil {
				p.fail(audioSocketWriteErrorCode(err))
				return
			}
			_ = p.writeJSON(map[string]any{"type": "ack", "at": at})
			a.app.kickFinal(ctx, id)
			p.closeWith(websocket.StatusNormalClosure)
			return
		}
	}
}

func (a *recordingAPI) attachPhone(id string, p *phoneAudioSocket) {
	a.app.phoneMu.Lock()
	if a.app.phones == nil {
		a.app.phones = map[string]*phoneAudioSocket{}
	}
	old := a.app.phones[id]
	a.app.phones[id] = p
	replaced := old != nil && old != p
	if replaced && a.app.capture != nil {
		// The new socket takes over the recording's caption state; the old
		// socket's detach must not clear it.
		a.app.capture.ClearInterim(id)
	}
	a.app.phoneMu.Unlock()
	if replaced {
		// Closing a coder/websocket connection waits for the peer's close
		// acknowledgement; never block the replacement socket's admission on
		// the old peer draining its error frame.
		go old.fail("replaced")
	}
}

func (a *recordingAPI) detachPhone(id string, p *phoneAudioSocket) {
	a.app.phoneMu.Lock()
	if a.app.phones[id] == p {
		delete(a.app.phones, id)
		if a.app.capture != nil {
			a.app.capture.ClearInterim(id)
		}
	}
	a.app.phoneMu.Unlock()
}

func (a *recordingAPI) liveSegmentsCount(ctx context.Context, id string) int {
	if a.app.kb != nil {
		found, raw, _, err := a.app.kb.AuxRead(ctx, id, "live.json")
		if err == nil && found && len(raw) > 0 {
			var l struct {
				Segments []json.RawMessage `json:"segments"`
			}
			if json.Unmarshal(raw, &l) == nil {
				return len(l.Segments)
			}
		}
	}
	if store, ok := a.app.docs.(liveDocumentStore); ok && store != nil {
		if lc, err := store.ReadLiveContext(ctx, id); err == nil && lc != nil {
			return len(lc.Live.Segments)
		}
	}
	return 0
}

var _ = capturelive.FeedEvent{}
var _ = errors.Is
var _ = io.ErrClosedPipe
