package recordingext

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/extensions/recording/docwriter"
	"github.com/nwverse/persona/server/extensions/recording/sessionport"
)

type fakeMediaDocs struct {
	state       *docwriter.RecordingState
	lc          *docwriter.LiveContext
	detail      *docwriter.SpeakerDetail
	stateErr    error
	liveErr     error
	contextErr  error
	privateErr  error
	editErr     error
	importErr   error
	detailErr   error
	changed     bool
	speakersRev int64
	undo        []docwriter.SpeakerEditOp
	photosRev   int64
	artifacts   int64

	liveCalls []struct {
		From int
		Segs int
	}
	privateCalls    []bool
	editReq         *docwriter.SpeakerEditRequest
	ownerArg        string
	importReq       *docwriter.SpeakerTurnsImportRequest
	order           *[]string
	detailCalled    bool
	mergedTimelines []*docwriter.MeetingTimeline
	endSet          []float64
	gapsSet         [][][2]float64
}

func (f *fakeMediaDocs) mark(s string) {
	if f.order != nil {
		*f.order = append(*f.order, s)
	}
}
func (f *fakeMediaDocs) PutRecording(context.Context, docwriter.PutRecordingRequest) (*docwriter.WriteOutcome, error) {
	return &docwriter.WriteOutcome{}, nil
}
func (f *fakeMediaDocs) AppendDay(context.Context, docwriter.AppendDayRequest) (*docwriter.WriteOutcome, error) {
	return &docwriter.WriteOutcome{}, nil
}
func (f *fakeMediaDocs) Rename(context.Context, docwriter.RenameRequest) (*docwriter.WriteOutcome, error) {
	return &docwriter.WriteOutcome{}, nil
}
func (f *fakeMediaDocs) SetAttendance(context.Context, string, string) error { return nil }
func (f *fakeMediaDocs) AddPhoto(context.Context, string, docwriter.PhotoInput, bool) (*docwriter.PhotoOutcome, error) {
	return &docwriter.PhotoOutcome{}, nil
}
func (f *fakeMediaDocs) DeletePhoto(context.Context, string, int) (*docwriter.DeleteOutcome, error) {
	return &docwriter.DeleteOutcome{}, nil
}
func (f *fakeMediaDocs) AddArtifact(context.Context, string, docwriter.ArtifactInput) (*docwriter.ArtifactOutcome, error) {
	return &docwriter.ArtifactOutcome{}, nil
}
func (f *fakeMediaDocs) Stop(context.Context, docwriter.StopRequest) (*docwriter.WriteOutcome, error) {
	f.mark("stop")
	return &docwriter.WriteOutcome{Status: docwriter.StatusStored, Changed: true, Stopped: true, Complete: true}, nil
}
func (f *fakeMediaDocs) Speakers(context.Context, docwriter.SpeakersRequest) (*docwriter.SpeakersOutcome, error) {
	return &docwriter.SpeakersOutcome{}, nil
}

func (f *fakeMediaDocs) ReadRecordingState(context.Context, string) (*docwriter.RecordingState, error) {
	if f.stateErr != nil {
		return nil, f.stateErr
	}
	if f.state == nil {
		return nil, docwriter.ErrNotFound
	}
	return f.state, nil
}
func (f *fakeMediaDocs) ReadLiveContext(context.Context, string) (*docwriter.LiveContext, error) {
	if f.contextErr != nil {
		return nil, f.contextErr
	}
	if f.lc == nil {
		return nil, docwriter.ErrNotFound
	}
	cp := *f.lc
	return &cp, nil
}
func (f *fakeMediaDocs) LiveAppend(_ context.Context, _ string, from int, segs []docwriter.LiveSegment) (docwriter.Live, error) {
	f.liveCalls = append(f.liveCalls, struct {
		From int
		Segs int
	}{from, len(segs)})
	f.mark("write")
	if f.liveErr != nil {
		return docwriter.Live{}, f.liveErr
	}
	l := f.lc.Live
	l.Segments = append(append([]docwriter.LiveSegment{}, l.Segments...), segs...)
	l.Bytes += len(segs) * 4
	f.lc.Live = l
	return l, nil
}
func (f *fakeMediaDocs) SetPrivate(_ context.Context, _ string, private bool) (bool, error) {
	f.mark("write")
	f.privateCalls = append(f.privateCalls, private)
	if f.privateErr != nil {
		return false, f.privateErr
	}
	if f.state != nil {
		if f.state.Revs == nil {
			f.state.Revs = map[string]int64{}
		}
		f.state.Revs["private"]++
	}
	return f.changed, nil
}
func (f *fakeMediaDocs) EditSpeakers(_ context.Context, _ string, req docwriter.SpeakerEditRequest, owner string) (*docwriter.SpeakerEditOutcome, error) {
	f.mark("write")
	f.editReq = &req
	f.ownerArg = owner
	if f.editErr != nil {
		return nil, f.editErr
	}
	return &docwriter.SpeakerEditOutcome{Undo: f.undo, Changed: f.changed, SpeakersRev: f.speakersRev}, nil
}
func (f *fakeMediaDocs) ImportSpeakerTurns(_ context.Context, _ string, req docwriter.SpeakerTurnsImportRequest) (bool, error) {
	f.mark("write")
	f.importReq = &req
	if f.importErr != nil {
		return false, f.importErr
	}
	return f.changed, nil
}
func (f *fakeMediaDocs) SpeakerDetail(context.Context, string) (*docwriter.SpeakerDetail, error) {
	f.detailCalled = true
	if f.detailErr != nil {
		return nil, f.detailErr
	}
	return f.detail, nil
}
func (f *fakeMediaDocs) MediaRevs(context.Context, string) (int64, int64) {
	return f.photosRev, f.artifacts
}

func mediaTestState() *docwriter.RecordingState {
	return &docwriter.RecordingState{
		Meta: &docwriter.Meta{
			ID: "11111111-1111-4111-8111-111111111111", Kind: docwriter.KindMeeting,
			Attendance: "listener", AttendingSession: &docwriter.SessionRef{MachineID: "m1", SessionID: "s1"},
		},
		Attending: true, AttendanceRole: "listener", HubTranscribed: false, SpeakerSupported: false,
		Revs: map[string]int64{"speakers": 1},
	}
}

func mediaTestContext() *docwriter.LiveContext {
	priv := true
	return &docwriter.LiveContext{
		Meta: &docwriter.Meta{
			ID: "11111111-1111-4111-8111-111111111111", Kind: docwriter.KindMeeting,
			Attendance: "listener", AttendingSession: &docwriter.SessionRef{MachineID: "m1", SessionID: "s1"},
		},
		HasMeeting:    true,
		Private:       &priv,
		Room:          &docwriter.RoomInfo{Attendance: "listener", State: "ready", Started: true, MachineID: "m1", SessionID: "s1"},
		Transcription: &docwriter.TranscriptionInfo{Mode: "device"},
		Revs:          map[string]int64{"speakers": 1},
		Live: docwriter.Live{
			Segments: []docwriter.LiveSegment{
				{Start: 0, End: 1, Text: "first"},
				{Start: 1, End: 2, Text: "second"},
			},
			Bytes:     11,
			Fed:       1,
			Topics:    []docwriter.LiveTopic{{Title: "Topic", State: "open"}},
			TopicsRev: 2,
			Asks: []docwriter.LiveAsk{
				{ID: "a1", Question: "Answered?", State: "answered", Answer: "yes", QuestionSource: "typed",
					AskedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), Sources: []docwriter.AskSource{{Kind: "recordings", ID: "r", Name: "R"}}},
				{ID: "a2", Question: "Caption pending", State: "pending", Captions: true, QuestionSource: "typed",
					AskedAt: time.Date(2026, 12, 1, 10, 1, 0, 0, time.UTC)},
				{ID: "a3", Question: "Typed pending", State: "pending", QuestionSource: "typed",
					AskedAt: time.Date(2026, 12, 1, 10, 2, 0, 0, time.UTC)},
			},
			AsksRev: 3,
		},
	}
}

func serveMedia(t *testing.T, docs recordingDocs, app *runtimeApp, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	if app == nil {
		app = &runtimeApp{docs: docs}
	} else if app.docs == nil {
		app.docs = docs
	}
	handler := newRecordingAPI(app)
	req := httptest.NewRequest(method, recordingAPIPrefix+path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestLivePostPersistsBeforePublishingAndShape(t *testing.T) {
	order := []string{}
	docs := &fakeMediaDocs{state: mediaTestState(), lc: mediaTestContext(), order: &order}
	app := &runtimeApp{
		docs: docs,
		apiBroadcast: func(_ context.Context, event string, payload any) error {
			order = append(order, "event:"+event)
			return nil
		},
	}
	rec := serveMedia(t, docs, app, http.MethodPost, "/11111111-1111-4111-8111-111111111111/live",
		`{"from":2,"segments":[{"start":2,"end":3,"text":"third"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if len(order) != 2 || order[0] != "write" || order[1] != "event:meeting_live" {
		t.Fatalf("write/publish order = %v, want write before event", order)
	}
	if len(docs.liveCalls) != 1 || docs.liveCalls[0].From != 2 || docs.liveCalls[0].Segs != 1 {
		t.Fatalf("LiveAppend calls = %+v", docs.liveCalls)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["next"] != float64(3) || body["attendance"] != "listener" || body["fed"] != float64(1) {
		t.Fatalf("response = %v", body)
	}
	// A room meeting's own room attends it; legacy omits attending_session.
	if _, ok := body["attending_session"]; ok {
		t.Fatalf("room meeting must not carry attending_session: %v", body["attending_session"])
	}
	if body["private"] != true || body["room"] == nil {
		t.Fatalf("conv fields = %v", body)
	}
	if _, ok := body["asks"]; ok {
		t.Fatalf("POST live must not carry asks: %v", body)
	}
	if _, ok := body["revs"]; ok {
		t.Fatalf("POST live must not carry revs: %v", body)
	}
	// A non-room attended meeting reports its attending_session on POST too.
	docs.lc.Room = nil
	delete(docs.lc.Revs, "room")
	rec = serveMedia(t, docs, app, http.MethodPost, "/11111111-1111-4111-8111-111111111111/live",
		`{"from":2,"segments":[]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("non-room POST = %d %s", rec.Code, rec.Body.String())
	}
	body = map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	att, ok := body["attending_session"].(map[string]any)
	if !ok || att["machine_id"] != "m1" || att["session_id"] != "s1" {
		t.Fatalf("non-room attending_session = %v", body["attending_session"])
	}
}

func TestLivePostBodyLimitAndErrorMapping(t *testing.T) {
	docs := &fakeMediaDocs{state: mediaTestState(), lc: mediaTestContext()}
	// Oversized body is rejected before any write.
	rec := serveMedia(t, docs, nil, http.MethodPost, "/11111111-1111-4111-8111-111111111111/live",
		`{"from":0,"segments":[{"text":"`+strings.Repeat("x", maxLiveBody)+`"}]}`)
	if rec.Code != http.StatusRequestEntityTooLarge || decodeAPIError(t, rec).Code != "too_large" {
		t.Fatalf("oversized body: %d %s", rec.Code, rec.Body.String())
	}
	if len(docs.liveCalls) != 0 {
		t.Fatal("oversized body reached LiveAppend")
	}
	for _, tc := range []struct {
		body string
		code string
	}{
		{`{"from":-1,"segments":[]}`, "bad_from"},
		{`{"from":1.5,"segments":[]}`, "bad_from"},
		{`{"from":"0","segments":[]}`, "bad_from"},
		{`{bad`, "bad_json"},
		{`{"from":0,"segments":[{"start":"bad"}]}`, "bad_time"},
	} {
		rec := serveMedia(t, docs, nil, http.MethodPost, "/11111111-1111-4111-8111-111111111111/live", tc.body)
		if rec.Code != http.StatusBadRequest || decodeAPIError(t, rec).Code != tc.code {
			t.Fatalf("body %s: %d %s, want 400 %s", tc.body, rec.Code, rec.Body.String(), tc.code)
		}
	}
	// Gap error carries next.
	docs.liveErr = docwriter.LiveGapError{Next: 4}
	rec = serveMedia(t, docs, nil, http.MethodPost, "/11111111-1111-4111-8111-111111111111/live",
		`{"from":5,"segments":[]}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("gap status = %d", rec.Code)
	}
	var gapBody struct {
		Code string `json:"code"`
		Next int    `json:"next"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &gapBody)
	if gapBody.Code != "live_gap" || gapBody.Next != 4 {
		t.Fatalf("gap body = %s", rec.Body.String())
	}
	// live_full -> 413, not_attending -> 409, hub_transcribes -> 409, read-only -> 403.
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{docwriter.ErrLiveFull, http.StatusRequestEntityTooLarge, "live_full"},
		{docwriter.ErrNotAttending, http.StatusConflict, "not_attending"},
		{docwriter.ErrHubTranscribes, http.StatusConflict, "hub_transcribes"},
		{docwriter.ErrReadOnly, http.StatusForbidden, "kb_read_only"},
	} {
		docs.liveErr = tc.err
		rec := serveMedia(t, docs, nil, http.MethodPost, "/11111111-1111-4111-8111-111111111111/live",
			`{"from":0,"segments":[]}`)
		if rec.Code != tc.status || decodeAPIError(t, rec).Code != tc.code {
			t.Fatalf("%v: %d %s, want %d %s", tc.err, rec.Code, rec.Body.String(), tc.status, tc.code)
		}
	}
	// Missing recording -> 404 before parsing.
	docs.liveErr = nil
	docs.state = nil
	rec = serveMedia(t, docs, nil, http.MethodPost, "/11111111-1111-4111-8111-111111111111/live", `{bad`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing recording on malformed body = %d, want 404", rec.Code)
	}
}

func TestLiveGetPartsLinesAsksAndRevs(t *testing.T) {
	docs := &fakeMediaDocs{state: mediaTestState(), lc: mediaTestContext(), photosRev: 4, artifacts: 0}
	path := "/11111111-1111-4111-8111-111111111111/live"
	rec := serveMedia(t, docs, nil, http.MethodGet, path, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET live = %d %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	// Unanswered caption ask is filtered; answered and typed pending remain.
	asks := body["asks"].([]any)
	if len(asks) != 2 {
		t.Fatalf("asks = %v, want 2 (caption pending hidden)", asks)
	}
	first := asks[0].(map[string]any)
	if first["id"] != "a1" || first["answer"] != "yes" || len(first["sources"].([]any)) != 1 {
		t.Fatalf("answered ask = %v", first)
	}
	second := asks[1].(map[string]any)
	if second["id"] != "a3" || second["answer"] != "" {
		t.Fatalf("pending ask = %v", second)
	}
	revs := body["revs"].(map[string]any)
	if revs["photos"] != float64(4) || revs["lines"] != float64(2) || revs["speakers"] != float64(1) || revs["topics"] != float64(2) {
		t.Fatalf("revs = %v", revs)
	}
	// ?from= returns lines and more marker.
	rec = serveMedia(t, docs, nil, http.MethodGet, path+"?from=1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET lines = %d %s", rec.Code, rec.Body.String())
	}
	body = map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	lines := body["lines"].([]any)
	if len(lines) != 1 || lines[0].(map[string]any)["n"] != float64(1) || lines[0].(map[string]any)["text"] != "second" {
		t.Fatalf("lines = %v", lines)
	}
	if _, ok := body["more"]; ok {
		t.Fatalf("more should be absent at end: %v", body)
	}
	// ?parts=lines gives only lines + revs.lines.
	rec = serveMedia(t, docs, nil, http.MethodGet, path+"?from=0&parts=lines", "")
	var parts map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &parts)
	if len(parts) != 2 || parts["lines"] == nil || parts["revs"].(map[string]any)["lines"] != float64(2) {
		t.Fatalf("parts=lines = %s", rec.Body.String())
	}
	if _, ok := parts["asks"]; ok {
		t.Fatalf("parts=lines leaked asks: %v", parts)
	}
	// ?parts=speakers is the byte-stable revision-only golden.
	rec = serveMedia(t, docs, nil, http.MethodGet, path+"?parts=speakers", "")
	if got := strings.TrimSpace(rec.Body.String()); got != `{"revs":{"speakers":1}}` {
		t.Fatalf("parts=speakers = %s", got)
	}
	// Bad from returns 400 after the recording read.
	rec = serveMedia(t, docs, nil, http.MethodGet, path+"?from=x", "")
	if rec.Code != http.StatusBadRequest || decodeAPIError(t, rec).Code != "bad_from" {
		t.Fatalf("bad from = %d %s", rec.Code, rec.Body.String())
	}
	// Read-only KB still answers GET.
	docs.liveErr = nil
	rec = serveMedia(t, docs, nil, http.MethodGet, path+"?parts=speakers", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("read-only GET live = %d", rec.Code)
	}
}

func TestPrivateExplicitBoolAndErrors(t *testing.T) {
	order := []string{}
	docs := &fakeMediaDocs{state: mediaTestState(), lc: mediaTestContext(), changed: true, order: &order}
	app := &runtimeApp{
		docs: docs,
		apiBroadcast: func(context.Context, string, any) error {
			order = append(order, "event")
			return nil
		},
	}
	path := "/11111111-1111-4111-8111-111111111111/private"
	rec := serveMedia(t, docs, app, http.MethodPut, path, `{"private":false}`)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"private":false}` {
		t.Fatalf("private false = %d %s", rec.Code, rec.Body.String())
	}
	if len(docs.privateCalls) != 1 || docs.privateCalls[0] != false {
		t.Fatalf("private calls = %v", docs.privateCalls)
	}
	if len(order) != 2 || order[0] != "write" || order[1] != "event" {
		t.Fatalf("order = %v", order)
	}
	for _, body := range []string{`{}`, `{"private":null}`, `{"private":"false"}`, `{"private":1}`, `{bad`} {
		rec := serveMedia(t, docs, nil, http.MethodPut, path, body)
		if rec.Code != http.StatusBadRequest || decodeAPIError(t, rec).Code != "bad_private" {
			t.Fatalf("body %s = %d %s", body, rec.Code, rec.Body.String())
		}
	}
	docs.privateErr = docwriter.ErrNotMeeting
	rec = serveMedia(t, docs, nil, http.MethodPut, path, `{"private":true}`)
	if rec.Code != http.StatusConflict || decodeAPIError(t, rec).Code != "not_meeting" {
		t.Fatalf("not meeting = %d %s", rec.Code, rec.Body.String())
	}
}

func TestSpeakerHandlersSwitchValidationAndAtomicResponse(t *testing.T) {
	docs := &fakeMediaDocs{
		state: mediaTestState(), lc: mediaTestContext(),
		detail: &docwriter.SpeakerDetail{Rev: 1, State: "ready", People: []docwriter.SpeakerDetailPerson{{ID: "s1", Name: "Ada"}}},
	}
	path := "/11111111-1111-4111-8111-111111111111/speakers"
	turnsPath := path + "/turns"
	// Switch off -> plain 404 before reading the store.
	docs.changed = true
	rec := serveMedia(t, docs, &runtimeApp{docs: docs, policySnapshot: func(context.Context, string) (sessionport.PolicySnapshot, error) {
		return sessionport.PolicySnapshot{}, nil
	}}, http.MethodPut, turnsPath, `{"run":"r","engine":"e","source":"hub","covered":[[0,1]],"turns":[[0,1,"c1"]]}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("switch off = %d %s", rec.Code, rec.Body.String())
	}
	if docs.importReq != nil {
		t.Fatal("switch off reached ImportSpeakerTurns")
	}
	appOn := &runtimeApp{docs: docs, policySnapshot: func(context.Context, string) (sessionport.PolicySnapshot, error) {
		return sessionport.PolicySnapshot{DebugSpeakerImport: true}, nil
	}}
	// Oversized timeline body -> 413.
	big := `{"run":"r","engine":"e","source":"hub","controlled":` + strings.Repeat(" ", maxSpeakersTurns) + `}`
	rec = serveMedia(t, docs, appOn, http.MethodPut, turnsPath, big)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized turns = %d", rec.Code)
	}
	// Valid import returns Core-projection shape and publishes after write.
	order := []string{}
	docs.order = &order
	appOn.apiBroadcast = func(context.Context, string, any) error { order = append(order, "event"); return nil }
	valid := `{"run":"r","engine":"e","source":"hub","covered":[[0,10]],"turns":[[0,5,"c1"]]}`
	rec = serveMedia(t, docs, appOn, http.MethodPut, turnsPath, valid)
	if rec.Code != http.StatusOK {
		t.Fatalf("import = %d %s", rec.Code, rec.Body.String())
	}
	if len(order) != 2 || order[0] != "write" || order[1] != "event" {
		t.Fatalf("import order = %v", order)
	}
	if docs.importReq == nil || docs.importReq.Run != "r" {
		t.Fatalf("import request = %+v", docs.importReq)
	}
	var resp struct {
		Speakers *docwriter.SpeakerDetail `json:"speakers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Speakers == nil || resp.Speakers.Rev != 1 {
		t.Fatalf("import response = %s (%v)", rec.Body.String(), err)
	}
	// Error mappings: stale, cleared, bad, too many, reused.
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{docwriter.ErrSpeakersStale, http.StatusConflict, "speakers_stale"},
		{docwriter.ErrSpeakersCleared, http.StatusConflict, "speakers_cleared"},
		{docwriter.ErrBadSpeakers, http.StatusBadRequest, "bad_speakers"},
		{docwriter.ErrSpeakersTooLarge, http.StatusRequestEntityTooLarge, "too_many_speaker_turns"},
		{docwriter.ErrOpIDReused, http.StatusConflict, "op_id_reused"},
		{docwriter.ErrNotFound, http.StatusNotFound, "recording_not_found"},
	} {
		docs.importErr = tc.err
		rec := serveMedia(t, docs, appOn, http.MethodPut, turnsPath, valid)
		if rec.Code != tc.status || decodeAPIError(t, rec).Code != tc.code {
			t.Fatalf("%v: %d %s, want %d %s", tc.err, rec.Code, rec.Body.String(), tc.status, tc.code)
		}
	}
	// Speaker edit: malformed JSON, negative rev, and undo response.
	docs.importErr = nil
	for _, body := range []string{`{bad`, `"not an edit"`, `{"rev":-1,"ops":[]}`} {
		rec := serveMedia(t, docs, appOn, http.MethodPost, path, body)
		if rec.Code != http.StatusBadRequest || decodeAPIError(t, rec).Code != "bad_speakers" {
			t.Fatalf("edit body %s = %d %s", body, rec.Code, rec.Body.String())
		}
	}
	docs.undo = []docwriter.SpeakerEditOp{{Op: "unmerge", ID: "s3"}}
	docs.changed = true
	docs.speakersRev = 3
	rec = serveMedia(t, docs, appOn, http.MethodPost, path, `{"rev":2,"ops":[{"op":"name","id":"s1","name":"Ada"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("edit = %d %s", rec.Code, rec.Body.String())
	}
	var editResp struct {
		Speakers map[string]any            `json:"speakers"`
		Undo     []docwriter.SpeakerEditOp `json:"undo"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &editResp); err != nil {
		t.Fatal(err)
	}
	if editResp.Speakers["state"] != "ready" || len(editResp.Undo) != 1 || editResp.Undo[0].Op != "unmerge" {
		t.Fatalf("edit response = %s", rec.Body.String())
	}
	docs.editErr = docwriter.ErrSpeakersStale
	rec = serveMedia(t, docs, appOn, http.MethodPost, path, `{"rev":2,"ops":[{"op":"name","id":"s1","name":"Ada"}]}`)
	if rec.Code != http.StatusConflict || decodeAPIError(t, rec).Code != "speakers_stale" {
		t.Fatalf("stale edit = %d %s", rec.Code, rec.Body.String())
	}
	// Errors.Is wrapping (as Validate returns) maps too.
	docs.editErr = errors.Join(docwriter.ErrBadSpeakers, errors.New("detail"))
	rec = serveMedia(t, docs, appOn, http.MethodPost, path, `{"rev":2,"ops":[{"op":"bogus"}]}`)
	if rec.Code != http.StatusBadRequest || decodeAPIError(t, rec).Code != "bad_speakers" {
		t.Fatalf("wrapped bad = %d %s", rec.Code, rec.Body.String())
	}
}

func (f *fakeMediaDocs) MergeTranscriptionTimeline(_ context.Context, _ string, t *docwriter.MeetingTimeline) error {
	f.mergedTimelines = append(f.mergedTimelines, t)
	return nil
}

func (f *fakeMediaDocs) SetTranscriptionEnd(_ context.Context, _ string, at float64) error {
	f.endSet = append(f.endSet, at)
	return nil
}

func (f *fakeMediaDocs) SetTranscriptionGaps(_ context.Context, _ string, gaps [][2]float64) error {
	f.gapsSet = append(f.gapsSet, gaps)
	return nil
}
