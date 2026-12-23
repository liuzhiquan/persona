package recordingext

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/extensions/recording/capturelive"
	"github.com/nwverse/persona/server/extensions/recording/docwriter"
	"github.com/nwverse/persona/server/extensions/recording/meetingroom"
	"github.com/nwverse/persona/server/extensions/recording/sessionport"
)

func TestTombstoneRoutesReturn410RecordingDeleted(t *testing.T) {
	docs := &fakeMediaDocs{
		state:     mediaTestState(),
		lc:        mediaTestContext(),
		stateErr:  docwriter.ErrRecordingDeleted,
		detailErr: docwriter.ErrRecordingDeleted,
	}
	app := &runtimeApp{docs: docs}
	path := "/11111111-1111-4111-8111-111111111111"
	for _, tc := range []struct {
		name, method, url, body string
		app                     *runtimeApp
	}{
		{"live post", http.MethodPost, path + "/live", `{"from":0,"segments":[]}`, app},
		{"live get", http.MethodGet, path + "/live", "", func() *runtimeApp {
			d := *docs
			d.stateErr = nil
			d.contextErr = docwriter.ErrRecordingDeleted
			return &runtimeApp{docs: &d}
		}()},
		{"private", http.MethodPut, path + "/private", `{"private":false}`, app},
		{"speaker edit", http.MethodPost, path + "/speakers", `{"rev":0,"ops":[{"op":"clear"}]}`, func() *runtimeApp {
			d := *docs
			d.stateErr = nil
			return &runtimeApp{docs: &d}
		}()},
		{"speaker import", http.MethodPut, path + "/speakers/turns", `{"run":"r","engine":"e","source":"hub","covered":[[0,1]],"turns":[[0,1,"c1"]]}`, func() *runtimeApp {
			d := *docs
			return &runtimeApp{docs: &d, policySnapshot: func(context.Context, string) (sessionport.PolicySnapshot, error) {
				return sessionport.PolicySnapshot{DebugSpeakerImport: true}, nil
			}}
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := serveMedia(t, tc.app.docs, tc.app, tc.method, tc.url, tc.body)
			if rec.Code != http.StatusGone {
				t.Fatalf("status = %d, body=%s; want 410", rec.Code, rec.Body.String())
			}
			body := decodeAPIError(t, rec)
			if body.Code != "recording_deleted" || body.Error != "recording_deleted" {
				t.Fatalf("code/error = %q/%q, want recording_deleted", body.Code, body.Error)
			}
		})
	}
	// Audio upload maps the deletion sentinel too.
	audioDocs := audioRecordMeta(audioTestID, docwriter.KindMeeting, 0)
	audioDocs.stateErr = docwriter.ErrRecordingDeleted
	audioApp, _ := newAudioApp(t, audioDocs)
	rec := serveMedia(t, audioDocs, audioApp, http.MethodPut, "/"+audioTestID+"/audio?at=0", "abcd")
	if rec.Code != http.StatusGone || decodeAPIError(t, rec).Code != "recording_deleted" {
		t.Fatalf("audio put tombstone = %d %s", rec.Code, rec.Body.String())
	}
	// Connected audio socket reports the fatal frame instead of 404.
	wsDocs := audioRecordMeta(audioTestID, docwriter.KindMeeting, 0)
	wsDocs.stateErr = docwriter.ErrRecordingDeleted
	wsApp, _ := newAudioApp(t, wsDocs)
	srv := startAudioServer(t, wsApp)
	p := dialAudioWS(t, srv, audioTestID)
	frames, status := p.collectUntilClose()
	want := `{"code":"recording_deleted","fatal":true,"type":"error"}`
	if status != websocket.StatusPolicyViolation || len(frames) != 1 || frames[0] != want {
		t.Fatalf("frames=%v status=%v, want %s + 1008", frames, status, want)
	}
	// Defensive: checking Error identity still works for wrapped sentinels.
	if !docwriter.IsRecordingDeleted(errors.Join(errors.New("ctx"), docwriter.ErrRecordingDeleted)) {
		t.Fatal("wrapped deletion sentinel not recognized")
	}
}

func TestStopRouteClosesConnectedAudioSocketAndRefusesWrites(t *testing.T) {
	docs := audioRecordMeta(audioTestID, docwriter.KindMeeting, 0)
	fa, client := newFakeAudio(t)
	app := &runtimeApp{
		docs: docs, audio: client,
		rooms: meetingroom.New(meetingroom.WithDocs(docs)),
	}
	srv := startAudioServer(t, app)
	p := dialAudioWS(t, srv, audioTestID)
	p.writeText(`{"type":"start"}`)
	if _, raw := p.readRaw(); !strings.Contains(string(raw), `"type":"ready"`) {
		t.Fatalf("ready = %s", raw)
	}
	p.writeBinary([]byte{1, 0, 2, 0})
	if _, raw := p.readRaw(); !strings.Contains(string(raw), `"type":"ack"`) {
		t.Fatalf("ack = %s", raw)
	}
	// POST /{id}/stop ends the meeting and must immediately close the socket.
	resp, err := http.Post(srv.URL+"/api/v1/recordings/"+audioTestID+"/stop", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"ended"`) {
		t.Fatalf("stop = %d %s", resp.StatusCode, body)
	}
	frames, status := p.collectUntilClose()
	if status != websocket.StatusPolicyViolation {
		t.Fatalf("stop close status = %v, frames=%v; want 1008", status, frames)
	}
	sawStopped := false
	for _, f := range frames {
		if f == `{"code":"recording_stopped","fatal":true,"type":"error"}` {
			sawStopped = true
		}
	}
	if !sawStopped {
		t.Fatalf("stop frames = %v, want recording_stopped fatal", frames)
	}
	before := len(fa.appendCalls)
	// Any late client write cannot reach the durable store after stop.
	_ = p.c.Write(context.Background(), websocket.MessageBinary, []byte{1, 0, 2, 0})
	if after := len(fa.appendCalls); after != before {
		t.Fatalf("appends after stop = %d, want %d", after, before)
	}
}

// reviewTranscriptionSession is a deterministic duplex session: each
// SendAudio asks the read pump to emit one interim caption labelled by label.
type reviewTranscriptionSession struct {
	mu     sync.Mutex
	label  string
	frames chan wire.TranscriptionFrame
	sent   int
}

func newReviewTranscriptionSession() *reviewTranscriptionSession {
	return &reviewTranscriptionSession{frames: make(chan wire.TranscriptionFrame, 16)}
}

func (s *reviewTranscriptionSession) setLabel(v string) {
	s.mu.Lock()
	s.label = v
	s.mu.Unlock()
}

func (s *reviewTranscriptionSession) Send(context.Context, wire.TranscriptionFrame) error { return nil }

func (s *reviewTranscriptionSession) SendAudio(_ context.Context, _ []byte) error {
	s.mu.Lock()
	s.sent++
	label := s.label
	s.mu.Unlock()
	select {
	case s.frames <- wire.TranscriptionFrame{Type: wire.TFInterim, Start: wire.F(0.0), Text: wire.F(label)}:
	default:
	}
	return nil
}

func (s *reviewTranscriptionSession) Read(ctx context.Context) (wire.TranscriptionFrame, error) {
	select {
	case f := <-s.frames:
		return f, nil
	case <-ctx.Done():
		return wire.TranscriptionFrame{}, ctx.Err()
	}
}

func (s *reviewTranscriptionSession) Close() error { return nil }

func (s *reviewTranscriptionSession) sentCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sent
}

type reviewTranscriber struct{ session *reviewTranscriptionSession }

func (r *reviewTranscriber) Dial(context.Context) (capturelive.TranscriptionSession, error) {
	return r.session, nil
}

func newReviewCapture(t *testing.T, docs *fakeMediaDocs, session *reviewTranscriptionSession) *capturelive.Service {
	t.Helper()
	cap, err := capturelive.New(
		capturelive.WithToken("review-token"),
		capturelive.WithTranscriber(&reviewTranscriber{session: session}),
		capturelive.WithDocWriter(docs),
	)
	if err != nil {
		t.Fatal(err)
	}
	return cap
}

func TestStopSerializesWithInFlightPCMWrite(t *testing.T) {
	docs := audioRecordMeta(audioTestID, docwriter.KindMeeting, 0)
	fa, client := newFakeAudio(t)
	session := newReviewTranscriptionSession()
	session.setLabel("one")
	cap := newReviewCapture(t, docs, session)
	app := &runtimeApp{docs: docs, audio: client, capture: cap}
	srv := startAudioServer(t, app)
	p := dialAudioWS(t, srv, audioTestID)
	p.writeText(`{"type":"start"}`)
	_, _ = p.readRaw()

	entered := make(chan struct{})
	gate := make(chan struct{})
	fa.mu.Lock()
	fa.appendEntered, fa.appendGate = entered, gate
	fa.mu.Unlock()
	writeDone := make(chan error, 1)
	go func() {
		writeDone <- p.c.Write(context.Background(), websocket.MessageBinary, []byte{1, 0, 2, 0})
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("append never entered the store")
	}
	stopDone := make(chan struct{})
	go func() {
		app.stopPhoneAudio(audioTestID, "recording_stopped")
		close(stopDone)
	}()
	// Release the in-flight write; stop must wait for it and then refuse more.
	close(gate)
	select {
	case <-stopDone:
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not finish after in-flight append")
	}
	if err := <-writeDone; err != nil {
		t.Fatalf("in-flight client write: %v", err)
	}
	fa.mu.Lock()
	appendsAtStop := len(fa.appendCalls)
	fa.mu.Unlock()
	sentAtStop := session.sentCount()
	if appendsAtStop != 1 || sentAtStop != 1 {
		t.Fatalf("at stop appends=%d sent=%d, want 1/1 (in-flight frame completed before stop)", appendsAtStop, sentAtStop)
	}
	// A frame racing in after stop must not write PCM or feed live transcription.
	_ = p.c.Write(context.Background(), websocket.MessageBinary, []byte{3, 0, 4, 0})
	_, _ = p.collectUntilClose()
	fa.mu.Lock()
	appendsAfter := len(fa.appendCalls)
	fa.mu.Unlock()
	if appendsAfter != appendsAtStop || session.sentCount() != sentAtStop {
		t.Fatalf("post-stop work: appends %d→%d sent %d→%d", appendsAtStop, appendsAfter, sentAtStop, session.sentCount())
	}
}

func TestReplacedSocketLateDetachKeepsNewInterim(t *testing.T) {
	docs := audioRecordMeta(audioTestID, docwriter.KindMeeting, 0)
	_, client := newFakeAudio(t)
	session := newReviewTranscriptionSession()
	session.setLabel("old")
	cap := newReviewCapture(t, docs, session)
	app := &runtimeApp{docs: docs, audio: client, capture: cap}
	srv := startAudioServer(t, app)

	events := make(chan string, 8)
	unsub := cap.Subscribe(audioTestID, func(ev capturelive.FeedEvent) {
		if ev.Type == "interim" {
			select {
			case events <- ev.Text:
			default:
			}
		}
	})
	defer unsub()
	waitInterim := func(want string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case got := <-events:
				if got == want {
					return
				}
			case <-deadline:
				t.Fatalf("no interim %q event", want)
			}
		}
	}

	p := dialAudioWS(t, srv, audioTestID)
	p.writeText(`{"type":"start"}`)
	_, _ = p.readRaw()
	p.writeBinary([]byte{1, 0, 2, 0})
	_, _ = p.readRaw()
	waitInterim("old")
	if in := cap.Interim(audioTestID); in == nil || in.Text != "old" {
		t.Fatalf("old interim = %+v", in)
	}
	app.phoneMu.Lock()
	oldP := app.phones[audioTestID]
	app.phoneMu.Unlock()
	if oldP == nil {
		t.Fatal("first socket was not attached")
	}

	q := dialAudioWS(t, srv, audioTestID)
	q.writeText(`{"type":"start"}`)
	_, _ = q.readRaw()
	app.phoneMu.Lock()
	newP := app.phones[audioTestID]
	app.phoneMu.Unlock()
	if newP == nil || newP == oldP {
		t.Fatal("replacement socket did not take the phone slot")
	}
	session.setLabel("new")
	q.writeBinary([]byte{5, 0, 6, 0})
	_, _ = q.readRaw()
	waitInterim("new")
	if in := cap.Interim(audioTestID); in == nil || in.Text != "new" {
		t.Fatalf("new interim = %+v", in)
	}
	// Simulate the old socket's late handler exit; it must not clear the new
	// connection's caption or remove the new socket.
	(&recordingAPI{app: app}).detachPhone(audioTestID, oldP)
	app.phoneMu.Lock()
	current := app.phones[audioTestID]
	app.phoneMu.Unlock()
	if current != newP {
		t.Fatal("late detach removed the replacement socket")
	}
	if in := cap.Interim(audioTestID); in == nil || in.Text != "new" {
		t.Fatalf("late detach cleared replacement interim: %+v", in)
	}
}

func TestReadLoopRechecksStopBeforeWritingPCM(t *testing.T) {
	docs := audioRecordMeta(audioTestID, docwriter.KindMeeting, 0)
	fa, client := newFakeAudio(t)
	session := newReviewTranscriptionSession()
	cap := newReviewCapture(t, docs, session)
	app := &runtimeApp{docs: docs, audio: client, capture: cap}
	srv := startAudioServer(t, app)
	p := dialAudioWS(t, srv, audioTestID)
	p.writeText(`{"type":"start"}`)
	_, _ = p.readRaw()
	// Another writer/process marks the recording stopped; the connected socket
	// must recheck before the next PCM frame and refuse it without writing.
	docs.state.Meta.StoppedAt = time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	docs.state.Stopped = true
	p.writeBinary([]byte{1, 0, 2, 0})
	frames, status := p.collectUntilClose()
	want := `{"code":"recording_stopped","fatal":true,"type":"error"}`
	if status != websocket.StatusPolicyViolation || len(frames) != 1 || frames[0] != want {
		t.Fatalf("frames=%v status=%v, want %s + 1008", frames, status, want)
	}
	fa.mu.Lock()
	appends := len(fa.appendCalls)
	fa.mu.Unlock()
	if appends != 0 || session.sentCount() != 0 {
		t.Fatalf("stopped socket wrote PCM=%d ingest=%d, want 0/0", appends, session.sentCount())
	}
}

func TestChangedEventCheckStopsConnectedAudioSocket(t *testing.T) {
	docs := audioRecordMeta(audioTestID, docwriter.KindMeeting, 0)
	_, client := newFakeAudio(t)
	app := &runtimeApp{docs: docs, audio: client}
	srv := startAudioServer(t, app)
	p := dialAudioWS(t, srv, audioTestID)
	p.writeText(`{"type":"start"}`)
	_, _ = p.readRaw()
	docs.state.Meta.StoppedAt = time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	docs.state.Stopped = true
	// A kb.changed metadata notification from the old writer or another
	// process closes the attached phone socket.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	app.checkPhoneStopped(ctx, audioTestID)
	frames, status := p.collectUntilClose()
	want := `{"code":"recording_stopped","fatal":true,"type":"error"}`
	if status != websocket.StatusPolicyViolation || len(frames) != 1 || frames[0] != want {
		t.Fatalf("frames=%v status=%v, want %s + 1008", frames, status, want)
	}
}
