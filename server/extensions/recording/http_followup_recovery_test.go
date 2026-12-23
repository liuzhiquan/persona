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

	"github.com/nwverse/persona/server/extensions/recording/docwriter"
	"github.com/nwverse/persona/server/extensions/recording/meetingroom"
	"github.com/nwverse/persona/server/extensions/recording/sessionport"
)

type followupFakeDocs struct {
	fakeStateDocs
	fuMu     sync.Mutex
	followup *docwriter.MeetingFollowup
}

func (f *followupFakeDocs) Stop(context.Context, docwriter.StopRequest) (*docwriter.WriteOutcome, error) {
	return &docwriter.WriteOutcome{}, nil
}
func (f *followupFakeDocs) Speakers(context.Context, docwriter.SpeakersRequest) (*docwriter.SpeakersOutcome, error) {
	return &docwriter.SpeakersOutcome{}, nil
}
func (f *followupFakeDocs) ReadMeetingFollowup(context.Context, string) (*docwriter.MeetingFollowup, error) {
	f.fuMu.Lock()
	defer f.fuMu.Unlock()
	if f.followup == nil {
		return nil, nil
	}
	cp := *f.followup
	return &cp, nil
}
func (f *followupFakeDocs) WriteMeetingFollowup(_ context.Context, _ string, next *docwriter.MeetingFollowup) (*docwriter.WriteOutcome, error) {
	f.fuMu.Lock()
	defer f.fuMu.Unlock()
	if next == nil {
		f.followup = nil
	} else {
		cp := *next
		f.followup = &cp
	}
	return &docwriter.WriteOutcome{}, nil
}

type followupSessionServer struct {
	mu        sync.Mutex
	startErr  bool
	startHits int
	resolve   string
	sendHits  int
	sendMode  string
}

func startFollowupSessionServer(t *testing.T) (*sessionport.Client, *followupSessionServer) {
	t.Helper()
	impl := &followupSessionServer{resolve: "unknown"}
	path := filepath.Join(t.TempDir(), "f.sock")
	mux := http.NewServeMux()
	mux.HandleFunc("/session/bound/start", func(w http.ResponseWriter, r *http.Request) {
		impl.mu.Lock()
		impl.startHits++
		fail := impl.startErr
		impl.mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"backend_failed","message":"lost"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"machine_id": "m1", "session_id": "s-derived"})
	})
	mux.HandleFunc("/session/bound/resolve", func(w http.ResponseWriter, r *http.Request) {
		impl.mu.Lock()
		state := impl.resolve
		impl.mu.Unlock()
		if state == "found" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state": "found", "session": map[string]string{"machine_id": "m1", "session_id": "s-found"},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"state": state})
	})
	mux.HandleFunc("/session/bound/send", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Mode string `json:"mode"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		impl.mu.Lock()
		impl.sendHits++
		impl.sendMode = req.Mode
		impl.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]string{"state": "sent"})
	})
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	c, err := sessionport.NewClient(path, "tok", sessionport.WithCallTimeout(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, impl
}

func TestFollowupPendingRecoveryAcrossInterruptedResponses(t *testing.T) {
	client, impl := startFollowupSessionServer(t)
	impl.startErr = true
	meta := &docwriter.Meta{
		ID: docwriter.RecordID(httpContractID), Name: "Design review", Title: "Design review",
		Kind: "meeting", Chars: 42, StartedAt: time.Now().Add(-2 * time.Hour),
		EndedAt: time.Now().Add(-time.Hour), Complete: true, Updated: time.Now().Add(-2 * time.Hour),
	}
	docs := &followupFakeDocs{fakeStateDocs: fakeStateDocs{meta: meta, attendanceRole: "participant"}}
	app := &runtimeApp{
		docs: docs, sessions: client, zone: time.UTC,
		policySnapshot: func(context.Context, string) (sessionport.PolicySnapshot, error) {
			return sessionport.PolicySnapshot{
				Main: &sessionport.PolicySessionRef{MachineID: "m1", SessionID: "main"},
			}, nil
		},
	}
	agent := &sessionAgentPort{app: app}
	app.rooms = meetingroom.New(
		meetingroom.WithSessions(client),
		meetingroom.WithDocs(docs),
		meetingroom.WithAgents(agent),
		meetingroom.WithSettings(&sessionSettings{app: app}),
		meetingroom.WithFollowupFinder(&sessionFollowupFinder{app: app}),
	)
	handler := newRecordingAPI(app)
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, recordingAPIPrefix+"/"+httpContractID+"/followup", strings.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	msgID := "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	body := `{"id":"` + msgID + `","text":"What next?"}`

	// 1. Start attempt fails after the pending record was persisted.
	rec := post(body)
	if rec.Code == http.StatusOK {
		t.Fatalf("first followup unexpectedly succeeded: %s", rec.Body.String())
	}
	docs.fuMu.Lock()
	pending := docs.followup
	docs.fuMu.Unlock()
	if pending == nil || !pending.Pending || pending.OpID != msgID {
		t.Fatalf("pending record = %+v", pending)
	}

	// 2. Recovery lookup cannot tell: keep pending and start nothing again.
	impl.mu.Lock()
	impl.startErr = false
	impl.resolve = "unknown"
	impl.mu.Unlock()
	rec = post(body)
	if rec.Code == http.StatusOK {
		t.Fatalf("unknown resolve unexpectedly succeeded: %s", rec.Body.String())
	}
	impl.mu.Lock()
	starts := impl.startHits
	impl.mu.Unlock()
	if starts != 1 {
		t.Fatalf("StartBound calls = %d, want 1 (no blind retry)", starts)
	}
	docs.fuMu.Lock()
	pending = docs.followup
	docs.fuMu.Unlock()
	if pending == nil || !pending.Pending {
		t.Fatalf("pending cleared on unknown resolve: %+v", pending)
	}

	// 3. Authoritative resolve finds the conversation: settle without resending.
	impl.mu.Lock()
	impl.resolve = "found"
	impl.mu.Unlock()
	rec = post(body)
	if rec.Code != http.StatusOK {
		t.Fatalf("found replay status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Followup map[string]string `json:"followup"`
		Created  bool              `json:"created"`
		ClientID string            `json:"client_msg_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !out.Created || out.Followup["session_id"] != "s-found" || out.ClientID != "followup-"+msgID {
		t.Fatalf("followup response = %+v", out)
	}
	impl.mu.Lock()
	starts = impl.startHits
	impl.mu.Unlock()
	if starts != 1 {
		t.Fatalf("StartBound calls after recovery = %d, want 1", starts)
	}
	docs.fuMu.Lock()
	settled := docs.followup
	docs.fuMu.Unlock()
	if settled == nil || settled.Pending || settled.SessionID != "s-found" {
		t.Fatalf("settled record = %+v", settled)
	}

	// 4. A later message uses the existing follow-up conversation.
	otherID := "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	rec = post(`{"id":"` + otherID + `","text":"And then?"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("later followup status = %d body=%s", rec.Code, rec.Body.String())
	}
	out = struct {
		Followup map[string]string `json:"followup"`
		Created  bool              `json:"created"`
		ClientID string            `json:"client_msg_id"`
	}{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Created || out.Followup["session_id"] != "s-found" || out.ClientID != "followup-"+otherID {
		t.Fatalf("later response = %+v", out)
	}
	impl.mu.Lock()
	sends, mode := impl.sendHits, impl.sendMode
	impl.mu.Unlock()
	if sends != 1 || mode != "followup" {
		t.Fatalf("send hits/mode = %d/%q, want 1/followup", sends, mode)
	}
}
