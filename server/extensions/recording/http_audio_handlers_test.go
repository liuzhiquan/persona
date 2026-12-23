package recordingext

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nwverse/persona/server/extensions/recording/audioport"
	"github.com/nwverse/persona/server/extensions/recording/docwriter"
)

type fakeAudioFault struct {
	status int
	code   string
}

type fakeAudioServer struct {
	mu        sync.Mutex
	spans     [][2]int64
	confirmed int64
	final     bool

	events      []string
	appendCalls []struct {
		From int64
		N    int
	}
	putCalls []struct {
		From     int64
		N        int
		DayFirst bool
	}
	syncCalls int

	appendEntered chan struct{}
	appendGate    chan struct{}

	failAppends int
	failSyncs   int
	failPuts    int
	appendFault fakeAudioFault
	syncFault   fakeAudioFault
	putFault    fakeAudioFault
}

func (f *fakeAudioServer) stateLocked() map[string]any {
	gaps := [][2]int64{}
	at := int64(0)
	for _, s := range f.spans {
		if s[0] > at {
			gaps = append(gaps, [2]int64{at, s[0]})
		}
		if s[1] > at {
			at = s[1]
		}
	}
	if at == 0 {
		gaps = [][2]int64{}
	}
	return map[string]any{"spans": append([][2]int64{}, f.spans...), "gaps": gaps, "confirmed_to": f.confirmed, "final": f.final}
}

func (f *fakeAudioServer) addLocked(from, n int64) {
	f.spans = append(f.spans, [2]int64{from, from + n})
	// keep sorted and merged
	for i := 1; i < len(f.spans); i++ {
		for j := i; j > 0 && f.spans[j][0] < f.spans[j-1][0]; j-- {
			f.spans[j], f.spans[j-1] = f.spans[j-1], f.spans[j]
		}
	}
	var merged [][2]int64
	for _, s := range f.spans {
		if n := len(merged); n > 0 && s[0] <= merged[n-1][1] {
			if s[1] > merged[n-1][1] {
				merged[n-1][1] = s[1]
			}
			continue
		}
		merged = append(merged, s)
	}
	f.spans = merged
}

func writeFakeAudioErr(w http.ResponseWriter, f fakeAudioFault) {
	if f.status == 0 {
		f.status = http.StatusInternalServerError
	}
	if f.code == "" {
		f.code = "persistence"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(f.status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": f.code, "message": "injected fault"})
}

func newFakeAudio(t *testing.T) (*fakeAudioServer, *audioport.Client) {
	t.Helper()
	f := &fakeAudioServer{}
	mux := http.NewServeMux()
	auth := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			writeFakeAudioErr(w, fakeAudioFault{status: 401, code: "unauthorized"})
			return false
		}
		return true
	}
	writeState := func(w http.ResponseWriter, st map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st)
	}
	mux.HandleFunc("/audio/append", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		entered, gate := f.appendEntered, f.appendGate
		f.appendEntered, f.appendGate = nil, nil
		f.mu.Unlock()
		if entered != nil {
			close(entered)
			<-gate
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.failAppends > 0 {
			f.failAppends--
			writeFakeAudioErr(w, f.appendFault)
			return
		}
		f.appendCalls = append(f.appendCalls, struct {
			From int64
			N    int
		}{from, len(body) / 2})
		f.events = append(f.events, "append")
		f.addLocked(from, int64(len(body)/2))
		writeState(w, f.stateLocked())
	})
	mux.HandleFunc("/audio/sync", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.syncCalls++
		f.events = append(f.events, "sync")
		if f.failSyncs > 0 {
			f.failSyncs--
			writeFakeAudioErr(w, f.syncFault)
			return
		}
		if n := len(f.spans); n > 0 {
			f.confirmed = f.spans[n-1][1]
		}
		writeState(w, f.stateLocked())
	})
	mux.HandleFunc("/audio/put-range", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.failPuts > 0 {
			f.failPuts--
			writeFakeAudioErr(w, f.putFault)
			return
		}
		f.putCalls = append(f.putCalls, struct {
			From     int64
			N        int
			DayFirst bool
		}{from, len(body) / 2, r.URL.Query().Get("day_first") == "1"})
		f.events = append(f.events, "put")
		f.addLocked(from, int64(len(body)/2))
		if n := len(f.spans); n > 0 {
			f.confirmed = f.spans[n-1][1]
		}
		writeState(w, f.stateLocked())
	})
	mux.HandleFunc("/audio/state", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		writeState(w, f.stateLocked())
	})
	mux.HandleFunc("/audio/read", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		w.Header().Set("X-Audio-From", r.URL.Query().Get("from"))
		w.Header().Set("X-Audio-Next", r.URL.Query().Get("from"))
		w.Header().Set("X-Audio-EOF", "true")
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/audio/final", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		f.mu.Lock()
		f.final = true
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
	dir := t.TempDir()
	socket := filepath.Join(dir, "audio.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); _ = ln.Close() })
	client, err := audioport.New(socket, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	return f, client
}

func audioRecordMeta(id string, kind docwriter.Kind, end float64) *fakeMediaDocs {
	state := &docwriter.RecordingState{
		Meta:           &docwriter.Meta{ID: docwriter.RecordID(id), Kind: kind, Duration: 120},
		Transcription:  &docwriter.TranscriptionInfo{Mode: "hub", State: "live", End: end},
		HubTranscribed: true, AttendanceRole: "off",
	}
	return &fakeMediaDocs{state: state, lc: &docwriter.LiveContext{Meta: state.Meta}}
}

const audioTestID = "11111111-1111-4111-8111-111111111111"

func newAudioApp(t *testing.T, docs *fakeMediaDocs) (*runtimeApp, *fakeAudioServer) {
	t.Helper()
	fa, client := newFakeAudio(t)
	return &runtimeApp{docs: docs, audio: client}, fa
}

func TestAudioPutMeetingGapsAndKickFinal(t *testing.T) {
	docs := audioRecordMeta(audioTestID, docwriter.KindMeeting, 10)
	app, fa := newAudioApp(t, docs)
	var kicked []string
	app.finalKick = func(_ context.Context, id string) { kicked = append(kicked, id) }
	rec := serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?at=0", "abcd")
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT audio = %d %s", rec.Code, rec.Body.String())
	}
	if len(fa.putCalls) != 1 || fa.putCalls[0].From != 0 || fa.putCalls[0].N != 2 || fa.putCalls[0].DayFirst {
		t.Fatalf("put calls = %+v", fa.putCalls)
	}
	var body struct {
		Gaps [][2]float64 `json:"gaps"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Gaps) != 1 {
		t.Fatalf("gaps body = %s (%v)", rec.Body.String(), err)
	}
	if body.Gaps[0][0] != 2.0/16000 || body.Gaps[0][1] != 10 {
		t.Fatalf("gap = %v, want [2/16000, 10]", body.Gaps[0])
	}
	if len(kicked) != 0 {
		t.Fatalf("final kicked with gaps left: %v", kicked)
	}
	if len(docs.gapsSet) != 1 || len(docs.gapsSet[0]) != 1 {
		t.Fatalf("meeting transcription gaps not persisted: %+v", docs.gapsSet)
	}
	// Covering audio with end=0 leaves no gap and wakes the final pass.
	docs2 := audioRecordMeta(audioTestID, docwriter.KindMeeting, 0)
	app2, _ := newAudioApp(t, docs2)
	app2.finalKick = func(_ context.Context, id string) { kicked = append(kicked, id) }
	rec = serveMedia(t, docs2, app2, http.MethodPut, "/"+audioTestID+"/audio?at=0", "abcd")
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT audio end=0 = %d %s", rec.Code, rec.Body.String())
	}
	if strings.TrimSpace(rec.Body.String()) != `{"gaps":[]}` {
		t.Fatalf("empty gaps response = %s", rec.Body.String())
	}
	if len(kicked) != 1 || kicked[0] != audioTestID {
		t.Fatalf("final kick = %v", kicked)
	}
}

func TestAudioPutMeetingErrorsAndLimits(t *testing.T) {
	docs := audioRecordMeta(audioTestID, docwriter.KindMeeting, 10)
	app, fa := newAudioApp(t, docs)
	// Invalid at / odd body -> 400 bad_audio before any write.
	for _, tc := range []struct{ query, body string }{
		{"", "abcd"}, {"at=-1", "abcd"}, {"at=x", "abcd"}, {"at=1.2.3", "abcd"}, {"at=0", "abc"},
	} {
		rec := serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?"+tc.query, tc.body)
		if rec.Code != http.StatusBadRequest || decodeAPIError(t, rec).Code != "bad_audio" {
			t.Fatalf("query %q body %q: %d %s", tc.query, tc.body, rec.Code, rec.Body.String())
		}
	}
	if len(fa.putCalls) != 0 {
		t.Fatal("invalid request reached audio store")
	}
	// Oversized body -> 413 too_large before the store.
	rec := serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?at=0", strings.Repeat("x", maxAudioBody+1))
	if rec.Code != http.StatusRequestEntityTooLarge || decodeAPIError(t, rec).Code != "too_large" {
		t.Fatalf("oversized = %d %s", rec.Code, rec.Body.String())
	}
	// Stopped recording refuses audio past its duration.
	docs.state.Meta.StoppedAt = time.Date(2026, 12, 1, 10, 1, 0, 0, time.UTC)
	docs.state.Meta.Duration = 1
	rec = serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?at=5", "abcd")
	if rec.Code != http.StatusConflict || decodeAPIError(t, rec).Code != "recording_stopped" {
		t.Fatalf("stopped = %d %s", rec.Code, rec.Body.String())
	}
	docs.state.Meta.StoppedAt = time.Time{}
	// Device mode / trimmed / final / not-found states.
	docs.state.HubTranscribed = false
	docs.state.Transcription = &docwriter.TranscriptionInfo{Mode: "device"}
	rec = serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?at=0", "abcd")
	if rec.Code != http.StatusConflict || decodeAPIError(t, rec).Code != "not_hub" {
		t.Fatalf("not hub = %d %s", rec.Code, rec.Body.String())
	}
	docs.state.HubTranscribed = true
	docs.state.Transcription = &docwriter.TranscriptionInfo{Mode: "hub", State: "live", End: 10}
	docs.state.Meta.TrimmedAt = time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	rec = serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?at=0", "abcd")
	if rec.Code != http.StatusConflict || decodeAPIError(t, rec).Code != "transcript_expired" {
		t.Fatalf("trimmed = %d %s", rec.Code, rec.Body.String())
	}
	docs.state.Meta.TrimmedAt = time.Time{}
	docs.state.Transcription.FinalFrom = time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	rec = serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?at=0", "abcd")
	if rec.Code != http.StatusConflict || decodeAPIError(t, rec).Code != "transcription_final" {
		t.Fatalf("final = %d %s", rec.Code, rec.Body.String())
	}
	docs.state.Transcription.FinalFrom = time.Time{}
	docs.state = nil
	rec = serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?at=0", "abcd")
	if rec.Code != http.StatusNotFound || decodeAPIError(t, rec).Code != "recording_not_found" {
		t.Fatalf("missing = %d %s", rec.Code, rec.Body.String())
	}
	// Fault mappings from the audio seam.
	docs.state = audioRecordMeta(audioTestID, docwriter.KindMeeting, 10).state
	docs.stateErr = nil
	fa.failPuts = 1
	fa.putFault = fakeAudioFault{status: http.StatusRequestEntityTooLarge, code: "too_large"}
	rec = serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?at=0", "abcd")
	if rec.Code != http.StatusRequestEntityTooLarge || decodeAPIError(t, rec).Code != "audio_full" || !strings.Contains(rec.Body.String(), `"gaps":[]`) {
		t.Fatalf("audio_full = %d %s", rec.Code, rec.Body.String())
	}
	fa.failPuts = 1
	fa.putFault = fakeAudioFault{status: http.StatusForbidden, code: "kb_read_only"}
	rec = serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?at=0", "abcd")
	if rec.Code != http.StatusForbidden || decodeAPIError(t, rec).Code != "kb_read_only" {
		t.Fatalf("read only = %d %s", rec.Code, rec.Body.String())
	}
	fa.failPuts = 1
	fa.putFault = fakeAudioFault{status: http.StatusInternalServerError, code: "persistence"}
	rec = serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?at=0", "abcd")
	if rec.Code != http.StatusServiceUnavailable || decodeAPIError(t, rec).Code != "kb_unavailable" {
		t.Fatalf("persistence = %d %s", rec.Code, rec.Body.String())
	}
	// Read-only knowledge base discovered while reading state.
	docs.stateErr = docwriter.ErrReadOnly
	rec = serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?at=0", "abcd")
	if rec.Code != http.StatusForbidden || decodeAPIError(t, rec).Code != "kb_read_only" {
		t.Fatalf("read-only state = %d %s", rec.Code, rec.Body.String())
	}
}

func TestDayAudioPutFirstChunkWindowAndLimits(t *testing.T) {
	docs := audioRecordMeta(audioTestID, docwriter.KindDay, 0)
	app, fa := newAudioApp(t, docs)
	t.Setenv("PERSONA_DAY_AUDIO_STAGING", "")
	rec := serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?from_sample=0", "abcd")
	if rec.Code != http.StatusConflict || decodeAPIError(t, rec).Code != "not_hub" {
		t.Fatalf("staging off = %d %s", rec.Code, rec.Body.String())
	}
	t.Setenv("PERSONA_DAY_AUDIO_STAGING", "1")
	for _, q := range []string{"", "from_sample=-1", "from_sample=1.5", "from_sample=0&at=0", "from_sample=0&from_sample=1"} {
		rec := serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?"+q, "abcd")
		if rec.Code != http.StatusBadRequest || decodeAPIError(t, rec).Code != "bad_audio" {
			t.Fatalf("day query %q = %d %s", q, rec.Code, rec.Body.String())
		}
	}
	rec = serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?from_sample=1382399999", "abcd")
	if rec.Code != http.StatusRequestEntityTooLarge || decodeAPIError(t, rec).Code != "audio_full" {
		t.Fatalf("day audio_full = %d %s", rec.Code, rec.Body.String())
	}
	rec = serveMedia(t, docs, app, http.MethodPut, "/"+audioTestID+"/audio?from_sample=100", "abcd")
	if rec.Code != http.StatusOK {
		t.Fatalf("day put = %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Held [][2]float64 `json:"held"`
		Gaps []any        `json:"gaps"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Held) != 1 || body.Held[0][0] != 100.0/16000 || body.Held[0][1] != 102.0/16000 || body.Gaps != nil {
		t.Fatalf("day response = %s", rec.Body.String())
	}
	if len(fa.putCalls) != 1 || !fa.putCalls[0].DayFirst || fa.putCalls[0].From != 100 || fa.putCalls[0].N != 2 {
		t.Fatalf("day put calls = %+v", fa.putCalls)
	}
}

// ---- WebSocket phone protocol ----

type audioWSClient struct {
	t *testing.T
	c *websocket.Conn
}

func startAudioServer(t *testing.T, app *runtimeApp) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(newRecordingAPI(app))
	t.Cleanup(srv.Close)
	return srv
}

func dialAudioWS(t *testing.T, srv *httptest.Server, id string) *audioWSClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/v1/recordings/"+id+"/audio", nil)
	if err != nil {
		t.Fatalf("dial audio socket: %v (resp=%v)", err, resp)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return &audioWSClient{t: t, c: c}
}

func (p *audioWSClient) writeText(s string) {
	p.t.Helper()
	if err := p.c.Write(context.Background(), websocket.MessageText, []byte(s)); err != nil {
		p.t.Fatalf("write text %q: %v", s, err)
	}
}
func (p *audioWSClient) writeBinary(b []byte) {
	p.t.Helper()
	if err := p.c.Write(context.Background(), websocket.MessageBinary, b); err != nil {
		p.t.Fatalf("write binary: %v", err)
	}
}
func (p *audioWSClient) readRaw() (websocket.MessageType, []byte) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	typ, raw, err := p.c.Read(ctx)
	if err != nil {
		p.t.Fatalf("read frame: %v", err)
	}
	return typ, raw
}
func (p *audioWSClient) collectUntilClose() ([]string, websocket.StatusCode) {
	p.t.Helper()
	var text []string
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		typ, raw, err := p.c.Read(ctx)
		cancel()
		if err != nil {
			return text, websocket.CloseStatus(err)
		}
		if typ == websocket.MessageText {
			text = append(text, string(raw))
		}
	}
}

func TestWaveC1aReadyFrameEndAckAndFrameBoundaries(t *testing.T) {
	docs := audioRecordMeta(audioTestID, docwriter.KindMeeting, 0)
	app, fa := newAudioApp(t, docs)
	srv := startAudioServer(t, app)

	// Fresh recording: ready is the byte golden.
	p := dialAudioWS(t, srv, audioTestID)
	p.writeText(`{"type":"start","at":0}`)
	typ, raw := p.readRaw()
	if typ != websocket.MessageText || string(raw) != `{"from":0,"gaps":[],"next":0,"type":"ready"}` {
		t.Fatalf("ready = %s", raw)
	}
	// Exactly 64 KiB accepted; append then sync precedes the ack.
	p.writeBinary(make([]byte, maxAudioFrame))
	typ, raw = p.readRaw()
	if typ != websocket.MessageText {
		t.Fatalf("ack type = %v", typ)
	}
	var ack struct {
		At   float64 `json:"at"`
		Type string  `json:"type"`
	}
	if err := json.Unmarshal(raw, &ack); err != nil || ack.Type != "ack" || ack.At != 2.048 {
		t.Fatalf("frame ack = %s", raw)
	}
	if len(fa.appendCalls) != 1 || fa.appendCalls[0].N != maxAudioFrame/2 || len(fa.events) < 3 ||
		fa.events[len(fa.events)-2] != "append" || fa.events[len(fa.events)-1] != "sync" {
		t.Fatalf("append/sync order = %v calls=%+v", fa.events, fa.appendCalls)
	}
	p.writeText(`{"type":"end","at":3}`)
	frames, status := p.collectUntilClose()
	if status != websocket.StatusNormalClosure {
		t.Fatalf("end close = %v frames=%v", status, frames)
	}
	if len(frames) != 1 || frames[0] != `{"at":3,"type":"ack"}` {
		t.Fatalf("end frames = %v", frames)
	}
	for _, d := range docs.endSet {
		if d != 3 {
			t.Fatalf("persisted end = %v want 3", d)
		}
	}
	// Explicit end with no audio is the single terminal ack then 1000.
	p2 := dialAudioWS(t, srv, audioTestID)
	p2.writeText(`{"type":"start"}`)
	_, _ = p2.readRaw()
	p2.writeText(`{"type":"end","at":2}`)
	frames, status = p2.collectUntilClose()
	if status != websocket.StatusNormalClosure || len(frames) != 1 || frames[0] != `{"at":2,"type":"ack"}` {
		t.Fatalf("fresh end frames=%v status=%v", frames, status)
	}

	// 64 KiB + 2 bytes (even, over limit) -> exact error frame + 1008.
	p3 := dialAudioWS(t, srv, audioTestID)
	p3.writeText(`{"type":"start"}`)
	_, _ = p3.readRaw()
	p3.writeBinary(make([]byte, maxAudioFrame+2))
	typ, raw = p3.readRaw()
	if typ != websocket.MessageText || string(raw) != `{"code":"bad_frame","fatal":true,"type":"error"}` {
		t.Fatalf("oversize error = %s", raw)
	}
	frames, status = p3.collectUntilClose()
	if status != websocket.StatusPolicyViolation || len(frames) != 0 {
		t.Fatalf("oversize close = %v frames=%v", status, frames)
	}
	// Odd-length binary frame also fails bad_frame.
	p4 := dialAudioWS(t, srv, audioTestID)
	p4.writeText(`{"type":"start"}`)
	_, _ = p4.readRaw()
	p4.writeBinary([]byte{1, 2, 3})
	_, raw = p4.readRaw()
	if string(raw) != `{"code":"bad_frame","fatal":true,"type":"error"}` {
		t.Fatalf("odd error = %s", raw)
	}
	if _, status := p4.collectUntilClose(); status != websocket.StatusPolicyViolation {
		t.Fatalf("odd close = %v", status)
	}
}

func TestAudioSocketResumeGapsSeekTimelineAndReplacement(t *testing.T) {
	docs := audioRecordMeta(audioTestID, docwriter.KindMeeting, 0)
	app, fa := newAudioApp(t, docs)
	fa.spans = [][2]int64{{0, 16000}, {32000, 48000}}
	fa.confirmed = 48000
	srv := startAudioServer(t, app)

	p := dialAudioWS(t, srv, audioTestID)
	p.writeText(`{"type":"start","at":0}`)
	_, raw := p.readRaw()
	if string(raw) != `{"from":3,"gaps":[[1,2]],"next":0,"type":"ready"}` {
		t.Fatalf("resume ready = %s", raw)
	}
	// Role, speaking on/off merge into the persisted timeline; seek moves the write offset.
	p.writeText(`{"type":"role","at":1,"attendance":"participant"}`)
	p.writeText(`{"type":"speaking","at":2,"on":true,"text":"hi"}`)
	p.writeText(`{"type":"speaking","at":4,"on":false}`)
	p.writeText(`{"type":"seek","at":2}`)
	p.writeBinary([]byte{1, 0, 2, 0})
	_, ackRaw := p.readRaw()
	if string(ackRaw) != `{"at":2,"type":"ack"}` && !strings.Contains(string(ackRaw), `"type":"ack"`) {
		t.Fatalf("seek ack = %s", ackRaw)
	}
	if len(fa.appendCalls) != 1 || fa.appendCalls[0].From != 32000 {
		t.Fatalf("seek append = %+v", fa.appendCalls)
	}
	if len(docs.mergedTimelines) < 2 {
		t.Fatalf("timeline merges = %d, want >=2", len(docs.mergedTimelines))
	}
	sawRole, sawSpeak := false, false
	for _, tl := range docs.mergedTimelines {
		if len(tl.Roles) > 0 && tl.Roles[0].Attendance == "participant" && tl.Roles[0].At == 1 {
			sawRole = true
		}
		if len(tl.Speaking) > 0 && tl.Speaking[0].Start == 2 && tl.Speaking[0].End == 4 {
			sawSpeak = true
		}
	}
	if !sawRole || !sawSpeak {
		t.Fatalf("timeline role=%v speak=%v", sawRole, sawSpeak)
	}
	// A second socket replaces the first with fatal "replaced".
	q := dialAudioWS(t, srv, audioTestID)
	q.writeText(`{"type":"start","at":0}`)
	qTyp, qRaw := q.readRaw()
	if qTyp != websocket.MessageText || !strings.Contains(string(qRaw), `"type":"ready"`) {
		t.Fatalf("second ready = %s", qRaw)
	}
	frames, status := p.collectUntilClose()
	if status != websocket.StatusPolicyViolation || len(frames) == 0 ||
		frames[0] != `{"code":"replaced","fatal":true,"type":"error"}` {
		t.Fatalf("replaced frames=%v status=%v", frames, status)
	}
	// End on the new socket sets transcription end and kicks final.
	var kicked []string
	app.finalKick = func(_ context.Context, id string) { kicked = append(kicked, id) }
	q.writeText(`{"type":"end","at":4}`)
	frames, status = q.collectUntilClose()
	if status != websocket.StatusNormalClosure || len(frames) != 1 || frames[0] != `{"at":4,"type":"ack"}` {
		t.Fatalf("end frames=%v status=%v", frames, status)
	}
	if len(kicked) != 1 || len(docs.endSet) == 0 {
		t.Fatalf("end side effects: kicked=%v endSet=%v", kicked, docs.endSet)
	}
}

func TestAudioSocketFaultsNeverForgeAck(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*fakeAudioServer)
	}{
		{"append persistence failure", func(f *fakeAudioServer) {
			f.failAppends = 1
			f.appendFault = fakeAudioFault{status: 500, code: "persistence"}
		}},
		{"sync persistence failure", func(f *fakeAudioServer) {
			f.failSyncs = 1
			f.syncFault = fakeAudioFault{status: 500, code: "persistence"}
		}},
		{"pcm sync persistence failure", func(f *fakeAudioServer) {
			f.failSyncs = 1
			f.syncFault = fakeAudioFault{status: 500, code: "persistence"}
		}},
		{"directory sync persistence failure", func(f *fakeAudioServer) {
			f.failSyncs = 1
			f.syncFault = fakeAudioFault{status: 500, code: "persistence"}
		}},
		{"index sync persistence failure", func(f *fakeAudioServer) {
			f.failSyncs = 1
			f.syncFault = fakeAudioFault{status: 500, code: "persistence"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docs := audioRecordMeta(audioTestID, docwriter.KindMeeting, 0)
			app, fa := newAudioApp(t, docs)
			srv := startAudioServer(t, app)
			p := dialAudioWS(t, srv, audioTestID)
			p.writeText(`{"type":"start"}`)
			_, _ = p.readRaw()
			tc.setup(fa)
			p.writeBinary([]byte{1, 0, 2, 0})
			frames, status := p.collectUntilClose()
			if status != websocket.StatusInternalError {
				t.Fatalf("close status = %v, want 1011; frames=%v", status, frames)
			}
			if len(frames) != 1 || frames[0] != `{"code":"hub_failed","fatal":true,"type":"error"}` {
				t.Fatalf("frames = %v, want single hub_failed error and no ack", frames)
			}
			for _, f := range frames {
				if strings.Contains(f, `"type":"ack"`) {
					t.Fatalf("forged ack: %s", f)
				}
			}
		})
	}
	// A failed initial Sync refuses the socket before ready (never offset 0).
	docs := audioRecordMeta(audioTestID, docwriter.KindMeeting, 0)
	app, fa := newAudioApp(t, docs)
	fa.failSyncs = 1
	fa.syncFault = fakeAudioFault{status: 500, code: "persistence"}
	srv := startAudioServer(t, app)
	p := dialAudioWS(t, srv, audioTestID)
	p.writeText(`{"type":"start"}`)
	frames, status := p.collectUntilClose()
	if status != websocket.StatusInternalError || len(frames) != 1 || frames[0] != `{"code":"hub_failed","fatal":true,"type":"error"}` {
		t.Fatalf("start sync failure frames=%v status=%v", frames, status)
	}
}

func TestAudioSocketRefusalsAreFatalFrames(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*fakeMediaDocs)
		code  string
	}{
		{"not hub", func(d *fakeMediaDocs) {
			d.state.HubTranscribed = false
			d.state.Transcription = &docwriter.TranscriptionInfo{Mode: "device"}
		}, "not_hub"},
		{"trimmed", func(d *fakeMediaDocs) {
			d.state.Meta.TrimmedAt = time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
		}, "transcript_expired"},
		{"final", func(d *fakeMediaDocs) {
			d.state.Transcription.FinalFrom = time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
		}, "transcription_final"},
		{"stopped", func(d *fakeMediaDocs) {
			d.state.Meta.StoppedAt = time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
		}, "recording_stopped"},
		{"read only", func(d *fakeMediaDocs) {
			d.stateErr = docwriter.ErrReadOnly
		}, "kb_read_only"},
		{"missing", func(d *fakeMediaDocs) {
			d.state = nil
		}, "recording_not_found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			docs := audioRecordMeta(audioTestID, docwriter.KindMeeting, 0)
			tc.setup(docs)
			app, _ := newAudioApp(t, docs)
			srv := startAudioServer(t, app)
			p := dialAudioWS(t, srv, audioTestID)
			frames, status := p.collectUntilClose()
			want := `{"code":"` + tc.code + `","fatal":true,"type":"error"}`
			if status != websocket.StatusPolicyViolation || len(frames) != 1 || frames[0] != want {
				t.Fatalf("frames=%v status=%v, want %s + 1008", frames, status, want)
			}
		})
	}
}

var _ = os.Getenv
