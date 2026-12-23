//go:build !persona_without_recording && !persona_core_only

package all_test

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/nwverse/persona/server/extensions/recording/docwriter"
	"github.com/nwverse/persona/server/extensions/recording/kbport"
	"github.com/nwverse/persona/server/internal/assistant/meetingbook"
	"github.com/nwverse/persona/server/internal/kb/kbdocadapt"
	"github.com/nwverse/persona/server/internal/kbwire"
	"github.com/nwverse/persona/server/internal/recordingwire"
)

// TestRecordingC5c2OldWriterCandidateContinuationAndReadback drives the real
// knowledge-base files through the legacy writer first, the candidate document
// layer second and the legacy writer again on the same directory. The candidate
// writes live.json, meeting.json and speaker_turns.json through the shared KB
// commit journal and Aux SHA CAS; the old writer must read every file back and
// continue from the candidate's revisions.
func TestRecordingC5c2OldWriterCandidateContinuationAndReadback(t *testing.T) {
	ctx := context.Background()
	e, _ := hubEngine(t, nil)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, goldenZone)
	const recID = "6f1c2a3b-0000-4000-8000-000000005201"

	// 1. Old writer creates a hub meeting and its final turn-timed transcript.
	lines := []kbwire.RecordingSegment{
		{Start: 0, End: 35, Text: "Ada opened the design review for speaker timelines."},
		{Start: 36, End: 72, Text: "Grace proposed storing only anonymous numbers in turns."},
		{Start: 73, End: 110, Text: "Ada summarized the remaining integration tasks."},
	}
	u := recordingwire.RecordingUpload{
		Revision: 1, StartedAt: now.Add(-2 * time.Hour), Duration: 120, Language: "en-US",
		Device: "phone", Title: "Cross Writer", Complete: true, Kind: recordingwire.RecordingMeeting,
		Segments: lines,
	}
	u.SetTranscription(recordingwire.TranscriptionHub, nil)
	if p, err := e.PutRecording(recID, u, now); err != nil || p.Status != recordingwire.RecordingStored {
		t.Fatalf("old PutRecording = %+v, %v", p, err)
	}
	if _, err := e.HubTranscriptPutWithTiming(recID, recordingwire.HubPassFinal, recordingwire.TimingTurn, lines); err != nil {
		t.Fatalf("old HubTranscriptPut: %v", err)
	}

	// Start the candidate KB port over the same real store (the same private
	// session-UDS routes the extension process uses).
	adapter := kbdocadapt.New(e.Engine)
	dir := t.TempDir()
	socket := filepath.Join(dir, "kb.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	handler := meetingbook.NewSessionHandler(
		func(context.Context) (recordingwire.KBDocStore, error) { return adapter, nil },
		func(context.Context) (any, error) { return e.Engine.RecordingCore(), nil },
	)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer kb-grant" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); _ = ln.Close() })
	client, err := kbport.NewClient(socket, "kb-grant")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	svc := docwriter.New(client, docwriter.WithClock(func() time.Time { return now }))

	// 2. Candidate continues: atomic speaker timeline import, speaker edit and
	// private mark.
	req := docwriter.SpeakerTurnsImportRequest{
		Run: "candidate-run-1", Engine: "candidate-engine 1.0", Source: "hub",
		Covered: [][2]float64{{0, 120}},
		Turns: []docwriter.RawSpeakerTurn{
			{Start: 0, End: 35, Cluster: "c1"},
			{Start: 36, End: 72, Cluster: "c2"},
			{Start: 73, End: 110, Cluster: "c1"},
		},
	}
	if changed, err := svc.ImportSpeakerTurns(ctx, recID, req); err != nil || !changed {
		t.Fatalf("candidate import changed=%v err=%v", changed, err)
	}
	if _, err := svc.EditSpeakers(ctx, recID, docwriter.SpeakerEditRequest{
		Rev: 1,
		Ops: []docwriter.SpeakerEditOp{
			{Op: "name", ID: "s1", Name: "Ada"},
			{Op: "name", ID: "s2", Name: "Grace"},
		},
	}, ""); err != nil {
		t.Fatalf("candidate speaker edit: %v", err)
	}
	if changed, err := svc.SetPrivate(ctx, recID, false); err != nil || !changed {
		t.Fatalf("candidate SetPrivate = %v, %v", changed, err)
	}

	// Candidate projection agrees with Core's own SpeakerDetail on the same files.
	cand, err := svc.SpeakerDetail(ctx, recID)
	if err != nil || cand == nil {
		t.Fatalf("candidate SpeakerDetail = %+v, %v", cand, err)
	}
	core, err := e.SpeakerDetail(recID)
	if err != nil || core == nil {
		t.Fatalf("Core SpeakerDetail = %+v, %v", core, err)
	}
	if cand.Rev != core.Rev || cand.State != string(core.State) || len(cand.People) != len(core.People) {
		t.Fatalf("projection mismatch: candidate=%+v core=%+v", cand, core)
	}
	for i := range cand.People {
		if cand.People[i].Name != core.People[i].Name || cand.People[i].ID != docwriter.SpeakerID(core.People[i].ID) {
			t.Fatalf("projection person %d: candidate=%+v core=%+v", i, cand.People[i], core.People[i])
		}
	}

	// 3. Old writer reads the candidate-written directory back and continues it.
	meeting, _, err := e.MeetingRead(recID)
	if err != nil {
		t.Fatalf("old MeetingRead: %v", err)
	}
	if meeting.Private == nil || *meeting.Private != false {
		t.Fatalf("old writer did not read private=false: %+v", meeting.Private)
	}
	if meeting.Speakers == nil || meeting.Speakers.State != recordingwire.SpeakerStateReady ||
		meeting.Speakers.People[0].Name != "Ada" || meeting.Speakers.People[1].Name != "Grace" {
		t.Fatalf("old writer speakers = %+v", meeting.Speakers)
	}
	detail, err := e.Get(recordingwire.KindRecording, recID, 0)
	if err != nil {
		t.Fatalf("old Get: %v", err)
	}
	if detail.Speakers == nil || detail.Speakers.Rev != 2 || len(detail.Segments) != 3 {
		t.Fatalf("old detail speakers=%+v segments=%d", detail.Speakers, len(detail.Segments))
	}
	if detail.Segments[0].Speaker != "s1" || detail.Segments[1].Speaker != "s2" {
		t.Fatalf("old detail segment labels = %+v", detail.Segments)
	}
	// The old writer edits on top of the candidate revisions.
	if _, err := e.EditSpeakers(recID, detail.Speakers.Rev, []recordingwire.SpeakerEditOp{
		{Op: recordingwire.SpeakerOpName, ID: "s1", Name: "Ada Lovelace"},
	}, ""); err != nil {
		t.Fatalf("old writer edit after candidate: %v", err)
	}
	if d, err := svc.SpeakerDetail(ctx, recID); err != nil || d == nil || d.Rev != 3 || d.People[0].Name != "Ada Lovelace" {
		t.Fatalf("candidate readback after old edit = %+v, %v", d, err)
	}

	// 4. Device-mode live log: old writer -> candidate append -> old writer
	// read and continuation -> candidate read.
	const liveID = "6f1c2a3b-0000-4000-8000-000000005202"
	liveUpload := recordingwire.RecordingUpload{
		Revision: 1, StartedAt: now.Add(-time.Hour), Duration: 60, Language: "en-US",
		Device: "phone", Title: "Live Cross", Complete: false, Kind: recordingwire.RecordingMeeting,
		Attendance: recordingwire.AttendanceListener,
	}
	if p, err := e.PutRecording(liveID, liveUpload, now); err != nil || p.Status != recordingwire.RecordingStored {
		t.Fatalf("old live upload = %+v, %v", p, err)
	}
	if _, _, err := e.Writers.LiveAppend(liveID, 0, []recordingwire.LiveSegment{
		{Start: 0, End: 2, Text: "old line one"},
	}); err != nil {
		t.Fatalf("old LiveAppend: %v", err)
	}
	if _, err := svc.LiveAppend(ctx, liveID, 1, []docwriter.LiveSegment{
		{Start: 2, End: 4, Text: "candidate line two"},
	}); err != nil {
		t.Fatalf("candidate LiveAppend: %v", err)
	}
	oldLive, _, err := e.LiveRead(liveID)
	if err != nil {
		t.Fatalf("old LiveRead: %v", err)
	}
	if len(oldLive.Segments) != 2 || oldLive.Segments[1].Text != "candidate line two" {
		t.Fatalf("old writer read candidate live log = %+v", oldLive.Segments)
	}
	// Old writer continues from the candidate's log (positions 0..1 held).
	if _, _, err := e.Writers.LiveAppend(liveID, 2, []recordingwire.LiveSegment{
		{Start: 4, End: 6, Text: "old line three"},
	}); err != nil {
		t.Fatalf("old LiveAppend after candidate: %v", err)
	}
	candLive, err := svc.ReadLiveContext(ctx, liveID)
	if err != nil {
		t.Fatalf("candidate ReadLiveContext: %v", err)
	}
	if len(candLive.Live.Segments) != 3 || candLive.Live.Segments[2].Text != "old line three" {
		t.Fatalf("candidate read old continuation = %+v", candLive.Live.Segments)
	}
}
