package recordingext

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/extensions/recording/capturelive"
	"github.com/nwverse/persona/server/extensions/recording/docwriter"
	"github.com/nwverse/persona/server/extensions/recording/sessionport"
)

type fakeStateDocs struct {
	fakeRecordingDocs
	mu             sync.Mutex
	meta           *docwriter.Meta
	live           docwriter.Live
	attendanceRole string
	room           *docwriter.RoomInfo
	private        *bool
	revs           map[string]int64
	children       []docwriter.LiveAsk
	liveCalls      int
}

func (f *fakeStateDocs) ReadRecordingState(_ context.Context, id string) (*docwriter.RecordingState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.meta == nil {
		return nil, docwriter.ErrNotFound
	}
	return &docwriter.RecordingState{
		Meta: f.meta, AttendanceRole: f.attendanceRole, Room: f.room,
		RoomMeeting: f.room != nil, Attending: f.attendanceRole != "off" && f.attendanceRole != "",
		Private: f.private, Revs: f.revs,
	}, nil
}

func (f *fakeStateDocs) ReadLiveDoc(context.Context, string) (docwriter.Live, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.liveCalls++
	return cloneLive(f.live), nil
}

func cloneLive(l docwriter.Live) docwriter.Live {
	out := l
	out.Asks = append([]docwriter.LiveAsk(nil), l.Asks...)
	out.Segments = append([]docwriter.LiveSegment(nil), l.Segments...)
	return out
}

func (f *fakeStateDocs) SetAsks(_ context.Context, _ string, asks []docwriter.LiveAsk) (docwriter.Live, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.live.Asks = append([]docwriter.LiveAsk(nil), asks...)
	f.live.AsksRev++
	return cloneLive(f.live), nil
}

func (f *fakeStateDocs) ReplaceAsk(_ context.Context, _ string, ask docwriter.LiveAsk) (docwriter.Live, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.live.Asks[:0]
	for _, a := range f.live.Asks {
		if !strings.EqualFold(a.ID, ask.ID) {
			out = append(out, a)
		}
	}
	f.live.Asks = append(out, ask)
	f.live.AsksRev++
	return cloneLive(f.live), nil
}

func (f *fakeStateDocs) UpdateAsk(_ context.Context, _ string, id string, fn func(*docwriter.LiveAsk) error) (docwriter.Live, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.live.Asks {
		if !strings.EqualFold(f.live.Asks[i].ID, id) {
			continue
		}
		if f.live.Asks[i].State != "pending" {
			return docwriter.Live{}, docwriter.ErrLiveStale
		}
		if err := fn(&f.live.Asks[i]); err != nil {
			return docwriter.Live{}, err
		}
		f.live.AsksRev++
		return cloneLive(f.live), nil
	}
	return docwriter.Live{}, docwriter.ErrLiveStale
}

func (f *fakeStateDocs) ReadMeta(context.Context, string) (*docwriter.Meta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.meta == nil {
		return nil, docwriter.ErrNotFound
	}
	return f.meta, nil
}

func (f *fakeStateDocs) ReadSegments(context.Context, string) ([]docwriter.Segment, error) {
	return nil, nil
}

type answerSessionServer struct {
	mu    sync.Mutex
	calls int
	gate  chan struct{}
	reply string
}

func startAnswerSessionServer(t *testing.T) (*sessionport.Client, *answerSessionServer) {
	t.Helper()
	srvImpl := &answerSessionServer{reply: `{"question":"","answer":"**We kept the cap.**","sources":[]}`}
	const token = "tok"
	path := filepath.Join(t.TempDir(), "s.sock")
	mux := http.NewServeMux()
	mux.HandleFunc("/session/assigned-model", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Slot string `json:"slot"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Slot != "answer" {
			t.Errorf("slot = %q, want answer", req.Slot)
		}
		srvImpl.mu.Lock()
		srvImpl.calls++
		gate := srvImpl.gate
		reply := srvImpl.reply
		srvImpl.mu.Unlock()
		if gate != nil {
			<-gate
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"text": reply, "model": "m", "stop_reason": "end_turn"})
	})
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	c, err := sessionport.NewClient(path, token, sessionport.WithCallTimeout(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, srvImpl
}

func newAskTestApp(docs *fakeStateDocs, client *sessionport.Client) *runtimeApp {
	return &runtimeApp{
		docs: docs, sessions: client, zone: time.UTC,
		ownerName: "Alex", askHold: 20 * time.Millisecond, askTimeout: 2 * time.Second,
		askLiveWait: 50 * time.Millisecond, askLivePoll: 5 * time.Millisecond,
	}
}

func postAsk(t *testing.T, app *runtimeApp, body string) *httptest.ResponseRecorder {
	t.Helper()
	handler := newRecordingAPI(app)
	req := httptest.NewRequest(http.MethodPost, recordingAPIPrefix+"/"+httpContractID+"/ask", strings.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestAskAnswersOnceAndReplaysSameID(t *testing.T) {
	client, srv := startAnswerSessionServer(t)
	docs := &fakeStateDocs{
		meta:           &docwriter.Meta{ID: docwriter.RecordID(httpContractID), Kind: "meeting", StartedAt: time.Now().Add(-time.Minute)},
		attendanceRole: "participant",
	}
	app := newAskTestApp(docs, client)
	askID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	body := `{"id":"` + askID + `","question":"What did we decide?","at":5}`
	rec := postAsk(t, app, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Ask askView `json:"ask"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Ask.State != "answered" || out.Ask.Answer != "We kept the cap." {
		t.Fatalf("ask = %+v", out.Ask)
	}
	// Replay with the same id and body returns the stored answer, no new call.
	rec = postAsk(t, app, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("replay status = %d body=%s", rec.Code, rec.Body.String())
	}
	srv.mu.Lock()
	calls := srv.calls
	srv.mu.Unlock()
	if calls != 1 {
		t.Fatalf("model calls = %d, want 1", calls)
	}
	// Same id with a different question conflicts.
	rec = postAsk(t, app, `{"id":"`+askID+`","question":"Another?","at":5}`)
	if rec.Code != http.StatusConflict || decodeAPIError(t, rec).Code != "op_id_reused" {
		t.Fatalf("conflict status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAskPendingThenAnsweredAndStaleSettled(t *testing.T) {
	client, srv := startAnswerSessionServer(t)
	gate := make(chan struct{})
	srv.mu.Lock()
	srv.gate = gate
	srv.mu.Unlock()
	staleID := "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	docs := &fakeStateDocs{
		meta:           &docwriter.Meta{ID: docwriter.RecordID(httpContractID), Kind: "meeting", StartedAt: time.Now().Add(-time.Minute)},
		attendanceRole: "participant",
		live: docwriter.Live{Asks: []docwriter.LiveAsk{{
			ID: staleID, QuestionSent: "old", QuestionSource: "typed", State: "pending",
			Sources: []docwriter.AskSource{}, AskedAt: time.Now().Add(-time.Hour),
		}}},
	}
	app := newAskTestApp(docs, client)
	askID := "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	rec := postAsk(t, app, `{"id":"`+askID+`","question":"Still there?","at":3}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("pending status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Ask askView `json:"ask"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Ask.State != "pending" {
		t.Fatalf("ask state = %q, want pending", out.Ask.State)
	}
	close(gate)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		docs.mu.Lock()
		var state string
		for _, a := range docs.live.Asks {
			if a.ID == askID {
				state = a.State
			}
		}
		docs.mu.Unlock()
		if state == "answered" {
			break
		}
		<-time.After(5 * time.Millisecond)
	}
	docs.mu.Lock()
	defer docs.mu.Unlock()
	var newState, oldState string
	for _, a := range docs.live.Asks {
		switch a.ID {
		case askID:
			newState = a.State
		case staleID:
			oldState = a.State
		}
	}
	if newState != "answered" {
		t.Fatalf("new ask state = %q, want answered", newState)
	}
	if oldState != "failed" {
		t.Fatalf("stale ask state = %q, want failed", oldState)
	}
}

func TestUploadAcceptsAttendingSessionPrivateAndRoomFields(t *testing.T) {
	docs := &fakeStateDocs{
		fakeRecordingDocs: fakeRecordingDocs{putOut: &docwriter.WriteOutcome{
			Status: docwriter.StatusStored, MetaRevision: 3, Attendance: "participant",
			Transcription: "device", Room: true,
		}},
		meta: &docwriter.Meta{
			ID: docwriter.RecordID(httpContractID), Name: "Weekly", Title: "Weekly", Revision: 3, Kind: "meeting",
		},
		room: &docwriter.RoomInfo{State: "none", Attendance: "notes"},
	}
	app := &runtimeApp{docs: docs, zone: time.UTC}
	handler := newRecordingAPI(app)
	body := `{"revision":3,"kind":"meeting","attendance":"participant",` +
		`"attending_session":{"machine_id":"m1","session_id":"s1"},"private":true,"room":{"attendance":"notes"}}`
	req := httptest.NewRequest(http.MethodPut, recordingAPIPrefix+"/"+httpContractID, strings.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if docs.putCalls != 1 {
		t.Fatalf("put calls = %d", docs.putCalls)
	}
	got := docs.putReq
	if got.AttendingSession == nil || string(got.AttendingSession.MachineID) != "m1" || string(got.AttendingSession.SessionID) != "s1" {
		t.Fatalf("attending session = %+v", got.AttendingSession)
	}
	if !got.PrivateSet || !got.Private {
		t.Fatalf("private = %v/%v", got.PrivateSet, got.Private)
	}
	if got.Room == nil || got.Room.Attendance != "notes" {
		t.Fatalf("room = %+v", got.Room)
	}
	var resp putRecordingResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Name != "Weekly" || resp.NameSource != "title" {
		t.Fatalf("name = %q source=%q", resp.Name, resp.NameSource)
	}
	if resp.Room == nil || resp.Room.State != "none" {
		t.Fatalf("room response = %+v", resp.Room)
	}
	if resp.Transcription != "device" {
		t.Fatalf("transcription = %q", resp.Transcription)
	}
}

func TestDrainAdmissionBlocksAndResumesOnTimeout(t *testing.T) {
	capSvc, err := capturelive.New()
	if err != nil {
		t.Fatal(err)
	}
	app := &runtimeApp{capture: capSvc}
	app.background = newBackgroundRunner(nil, nil)
	app.final = newFinalCoordinator(app, nil)
	gateway := newRecordingGateway()
	gateway.app.Store(app)

	release, err := app.gate.admit()
	if err != nil {
		t.Fatalf("admit: %v", err)
	}
	// A new write is refused while quiescing.
	result, derr := gateway.drainRPC(context.Background(), wire.DrainParams{Action: wire.DrainActionDrain, TimeoutMS: 20})
	if derr == nil {
		t.Fatal("drain with held admission should time out")
	}
	if result.Drained || result.SafeToCutover {
		t.Fatalf("drain result = %+v, want not drained", result)
	}
	// Canceled drain reopens admission on the same instance.
	if q, _ := app.gate.status(); q {
		t.Fatal("gate stayed quiescing after timed-out drain")
	}
	if paused, _ := app.background.status(); paused {
		t.Fatal("background stayed paused after timed-out drain")
	}
	if paused, _ := app.final.status(); paused {
		t.Fatal("final stayed paused after timed-out drain")
	}
	release()

	result, derr = gateway.drainRPC(context.Background(), wire.DrainParams{Action: wire.DrainActionDrain, TimeoutMS: 1000})
	if derr != nil {
		t.Fatalf("drain: %v", derr)
	}
	if !result.Drained || !result.SafeToCutover {
		t.Fatalf("drain result = %+v, want drained", result)
	}
	// Writes are refused while drained.
	if _, err := app.gate.admit(); err == nil {
		t.Fatal("admission succeeded while quiescing")
	}
	result, err = gateway.drainRPC(context.Background(), wire.DrainParams{Action: wire.DrainActionResume})
	if err != nil || !result.Resumed {
		t.Fatalf("resume = %+v err=%v", result, err)
	}
	if q, _ := app.gate.status(); q {
		t.Fatal("gate still quiescing after resume")
	}
}
