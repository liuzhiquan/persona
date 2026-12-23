package docwriter_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/kbdoc"
	"github.com/nwverse/persona/server/extensions/recording/docwriter"
	"github.com/nwverse/persona/server/extensions/recording/materialalgo"
)

const hubSpeakerID = "6f1c2a3b-0000-4000-8000-000000005101"

type speakerSeedLine struct {
	Start, End float64
	Text       string
}

func seedHubSpeakerMeeting(t *testing.T, st *memKBStore, ctx context.Context, svc *docwriter.Service, id string, lines []speakerSeedLine) {
	t.Helper()
	u := meetingUpload()
	u.Segments = nil
	segs := make([]docwriter.Segment, 0, len(lines))
	for _, l := range lines {
		u.Segments = append(u.Segments, materialalgo.Segment{Start: l.Start, End: l.End, Text: l.Text})
		segs = append(segs, docwriter.Segment{Start: l.Start, End: l.End, Text: l.Text})
	}
	if _, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{
		ID: docwriter.RecordID(id), Upload: u, Duration: 120, Complete: true,
	}); err != nil {
		t.Fatalf("seed hub upload: %v", err)
	}
	meeting := map[string]any{
		"transcription": map[string]any{"mode": "hub", "state": "live"},
	}
	raw, _ := json.MarshalIndent(meeting, "", "  ")
	if _, err := st.Commit(ctx, kbdoc.Commit{
		DomainID: did(id), BaseRevision: 1,
		Docs: []kbdoc.DocPart{{Kind: kbdoc.DocMeeting, Content: append(raw, '\n'), Revision: 0}},
	}); err != nil {
		t.Fatalf("seed meeting: %v", err)
	}
	hub := map[string]any{"rev": 1, "pass": "final", "timing": "turn", "segments": []map[string]any{}}
	for _, l := range lines {
		hub["segments"] = append(hub["segments"].([]map[string]any), map[string]any{
			"start": l.Start, "end": l.End, "text": l.Text, "source": "hub",
		})
	}
	hubRaw, _ := json.MarshalIndent(hub, "", "  ")
	if _, _, err := st.AuxWrite(ctx, id, "hub_segments.json", append(hubRaw, '\n'), "", true); err != nil {
		t.Fatalf("seed hub segments: %v", err)
	}
}

func standardSpeakerLines() []speakerSeedLine {
	return []speakerSeedLine{
		{0, 35, "Ada opened the sprint review."},
		{36, 72, "Grace walked through the speaker API."},
		{73, 110, "Ada closed with the release checklist."},
	}
}

func standardImport(run string) docwriter.SpeakerTurnsImportRequest {
	return docwriter.SpeakerTurnsImportRequest{
		Run:     run,
		Engine:  "test-engine 1.0",
		Source:  "hub",
		Covered: [][2]float64{{0, 120}},
		Turns: []docwriter.RawSpeakerTurn{
			{Start: 0, End: 35, Cluster: "c1"},
			{Start: 36, End: 72, Cluster: "c2"},
			{Start: 73, End: 110, Cluster: "c1"},
		},
	}
}

func TestSpeakerImportIdempotencyReusePairingAndClear(t *testing.T) {
	ctx := context.Background()
	st, svc := newMemService(t)
	seedHubSpeakerMeeting(t, st, ctx, svc, hubSpeakerID, standardSpeakerLines())

	req := standardImport("run-alpha")
	changed, err := svc.ImportSpeakerTurns(ctx, hubSpeakerID, req)
	if err != nil || !changed {
		t.Fatalf("first import changed=%v err=%v", changed, err)
	}
	detail, err := svc.SpeakerDetail(ctx, hubSpeakerID)
	if err != nil || detail == nil {
		t.Fatalf("detail = %+v, %v", detail, err)
	}
	if detail.State != "ready" || detail.Quality != "ok" || detail.Rev != 1 {
		t.Fatalf("detail = %+v", detail)
	}
	if len(detail.People) != 2 || len(detail.Spans) != 3 || len(detail.Covered) != 1 {
		t.Fatalf("detail people/spans = %+v", detail)
	}
	if detail.People[0].Lines != 2 || detail.People[1].Lines != 1 {
		t.Fatalf("stats = %+v", detail.People)
	}
	// Idempotent retry: same run + same body stores nothing and keeps rev.
	changed, err = svc.ImportSpeakerTurns(ctx, hubSpeakerID, req)
	if err != nil || changed {
		t.Fatalf("idempotent import changed=%v err=%v", changed, err)
	}
	if d, _ := svc.SpeakerDetail(ctx, hubSpeakerID); d.Rev != 1 {
		t.Fatalf("idempotent import bumped rev to %d", d.Rev)
	}
	// Same run + different body is ErrOpIDReused.
	conflict := req
	conflict.Engine = "other-engine 2.0"
	if _, err := svc.ImportSpeakerTurns(ctx, hubSpeakerID, conflict); !errors.Is(err, docwriter.ErrOpIDReused) {
		t.Fatalf("same run different body = %v, want ErrOpIDReused", err)
	}
	// Name speakers, then pair a later run with swapped cluster labels.
	out, err := svc.EditSpeakers(ctx, hubSpeakerID, docwriter.SpeakerEditRequest{
		Rev: 1,
		Ops: []docwriter.SpeakerEditOp{
			{Op: "name", ID: "s1", Name: "Ada"},
			{Op: "name", ID: "s2", Name: "Grace"},
		},
	}, "")
	if err != nil || !out.Changed || out.SpeakersRev != 2 {
		t.Fatalf("edit = %+v, %v", out, err)
	}
	req2 := docwriter.SpeakerTurnsImportRequest{
		Run: "run-beta", Engine: "test-engine 1.1", Source: "hub",
		Covered: [][2]float64{{0, 120}},
		Turns: []docwriter.RawSpeakerTurn{
			{Start: 0, End: 35, Cluster: "c9"},
			{Start: 36, End: 72, Cluster: "c8"},
			{Start: 73, End: 110, Cluster: "c9"},
		},
	}
	if changed, err := svc.ImportSpeakerTurns(ctx, hubSpeakerID, req2); err != nil || !changed {
		t.Fatalf("pairing import changed=%v err=%v", changed, err)
	}
	paired, _ := svc.SpeakerDetail(ctx, hubSpeakerID)
	if paired.People[0].Name != "Ada" || paired.People[1].Name != "Grace" {
		t.Fatalf("pairing dropped names: %+v", paired.People)
	}
	// The stored timeline maps swapped clusters back to s1/s2.
	var stored docwriter.SpeakerTurnsFile
	_, raw, sha, err := st.AuxRead(ctx, hubSpeakerID, "speaker_turns.json")
	if err != nil || sha == "" {
		t.Fatalf("read turns: %v", err)
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Turns[0].Speaker != "s1" || stored.Turns[1].Speaker != "s2" || stored.Turns[2].Speaker != "s1" {
		t.Fatalf("paired turns = %+v", stored.Turns)
	}
	// Clear is final and removes speaker_turns.json in the same commit.
	cleared, err := svc.EditSpeakers(ctx, hubSpeakerID, docwriter.SpeakerEditRequest{
		Rev: pairRev(t, svc, hubSpeakerID), Ops: []docwriter.SpeakerEditOp{{Op: "clear"}},
	}, "")
	if err != nil || !cleared.Changed {
		t.Fatalf("clear = %+v, %v", cleared, err)
	}
	if found, _, _, _ := st.AuxRead(ctx, hubSpeakerID, "speaker_turns.json"); found {
		t.Fatal("speaker_turns.json survived clear")
	}
	afterClear, _ := svc.SpeakerDetail(ctx, hubSpeakerID)
	if afterClear.State != "cleared" || len(afterClear.People) != 0 || len(afterClear.Spans) != 0 {
		t.Fatalf("cleared detail = %+v", afterClear)
	}
	if _, err := svc.EditSpeakers(ctx, hubSpeakerID, docwriter.SpeakerEditRequest{
		Rev: afterClear.Rev + 1, Ops: []docwriter.SpeakerEditOp{{Op: "name", ID: "s1", Name: "Ada"}},
	}, ""); !errors.Is(err, docwriter.ErrSpeakersCleared) {
		t.Fatalf("edit after clear = %v, want ErrSpeakersCleared", err)
	}
	if _, err := svc.ImportSpeakerTurns(ctx, hubSpeakerID, docwriter.SpeakerTurnsImportRequest{
		Run: "after-clear", Engine: "e", Source: "hub", Covered: [][2]float64{{0, 120}},
		Turns: []docwriter.RawSpeakerTurn{{Start: 0, End: 35, Cluster: "c1"}},
	}); !errors.Is(err, docwriter.ErrSpeakersCleared) {
		t.Fatalf("import after clear = %v, want ErrSpeakersCleared", err)
	}
}

func pairRev(t *testing.T, svc *docwriter.Service, id string) int64 {
	t.Helper()
	d, err := svc.SpeakerDetail(context.Background(), id)
	if err != nil || d == nil {
		t.Fatalf("detail: %+v %v", d, err)
	}
	return d.Rev
}

func TestSpeakerEditMergeUndoAndValidation(t *testing.T) {
	ctx := context.Background()
	st, svc := newMemService(t)
	seedHubSpeakerMeeting(t, st, ctx, svc, hubSpeakerID, standardSpeakerLines())
	if _, err := svc.ImportSpeakerTurns(ctx, hubSpeakerID, docwriter.SpeakerTurnsImportRequest{
		Run: "run-edit", Engine: "e", Source: "hub", Covered: [][2]float64{{0, 120}},
		Turns: []docwriter.RawSpeakerTurn{
			{Start: 0, End: 35, Cluster: "c1"},
			{Start: 36, End: 72, Cluster: "c2"},
			{Start: 73, End: 110, Cluster: "c3"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Invalid ops.
	for _, tc := range []struct {
		name string
		rev  int64
		ops  []docwriter.SpeakerEditOp
	}{
		{"stale rev", 99, []docwriter.SpeakerEditOp{{Op: "name", ID: "s1", Name: "Ada"}}},
		{"unknown op", 1, []docwriter.SpeakerEditOp{{Op: "bogus", ID: "s1"}}},
		{"multiline name", 1, []docwriter.SpeakerEditOp{{Op: "name", ID: "s1", Name: "Ada\nLovelace"}}},
		{"unknown speaker", 1, []docwriter.SpeakerEditOp{{Op: "name", ID: "s99", Name: "Nobody"}}},
		{"empty ops", 1, nil},
		{"merge self", 1, []docwriter.SpeakerEditOp{{Op: "merge", From: "s1", Into: "s1"}}},
	} {
		_, err := svc.EditSpeakers(ctx, hubSpeakerID, docwriter.SpeakerEditRequest{Rev: tc.rev, Ops: tc.ops}, "")
		if err == nil {
			t.Fatalf("%s: expected error", tc.name)
		}
		if tc.name == "stale rev" && !errors.Is(err, docwriter.ErrSpeakersStale) {
			t.Fatalf("stale rev error = %v", err)
		}
	}
	out, err := svc.EditSpeakers(ctx, hubSpeakerID, docwriter.SpeakerEditRequest{
		Rev: 1, Ops: []docwriter.SpeakerEditOp{
			{Op: "name", ID: "s1", Name: "Ada"},
			{Op: "name", ID: "s2", Me: true},
		},
	}, "Grace")
	if err != nil || len(out.Undo) != 2 {
		t.Fatalf("name edit = %+v, %v", out, err)
	}
	d, _ := svc.SpeakerDetail(ctx, hubSpeakerID)
	if d.People[0].Name != "Ada" || d.People[1].Name != "Grace" || !d.People[1].Me {
		t.Fatalf("named people = %+v", d.People)
	}
	merged, err := svc.EditSpeakers(ctx, hubSpeakerID, docwriter.SpeakerEditRequest{
		Rev: d.Rev, Ops: []docwriter.SpeakerEditOp{{Op: "merge", From: "s3", Into: "s1"}},
	}, "")
	if err != nil || merged.SpeakersRev != d.Rev+1 {
		t.Fatalf("merge = %+v, %v", merged, err)
	}
	md, _ := svc.SpeakerDetail(ctx, hubSpeakerID)
	if md.People[2].MergedInto != "s1" || md.People[0].Lines != 2 {
		t.Fatalf("merged detail = %+v", md.People)
	}
	undo, err := svc.EditSpeakers(ctx, hubSpeakerID, docwriter.SpeakerEditRequest{Rev: md.Rev, Ops: merged.Undo}, "")
	if err != nil {
		t.Fatalf("undo = %v", err)
	}
	ud, _ := svc.SpeakerDetail(ctx, hubSpeakerID)
	if ud.People[2].MergedInto != "" || ud.People[0].Lines != 1 {
		t.Fatalf("undone detail = %+v (undo ops %+v)", ud.People, undo.Undo)
	}
}

func TestSpeakerImportCrashFaultLeavesGroupUntouched(t *testing.T) {
	ctx := context.Background()
	st, svc := newMemService(t)
	seedHubSpeakerMeeting(t, st, ctx, svc, hubSpeakerID, standardSpeakerLines())
	req := standardImport("run-fault")
	st.commitFailBeforeApply = errors.New("injected crash before apply")
	if _, err := svc.ImportSpeakerTurns(ctx, hubSpeakerID, req); err == nil {
		t.Fatal("import should fail with injected crash")
	}
	// Neither file moved after the failed group.
	if found, _, _, _ := st.AuxRead(ctx, hubSpeakerID, "speaker_turns.json"); found {
		t.Fatal("speaker_turns.json was written despite the failed commit group")
	}
	if d, _ := svc.SpeakerDetail(ctx, hubSpeakerID); d != nil {
		t.Fatalf("meeting speakers changed despite the failed group: %+v", d)
	}
	// Retrying after the fault commits both files atomically.
	changed, err := svc.ImportSpeakerTurns(ctx, hubSpeakerID, req)
	if err != nil || !changed {
		t.Fatalf("retry import changed=%v err=%v", changed, err)
	}
	if found, _, _, _ := st.AuxRead(ctx, hubSpeakerID, "speaker_turns.json"); !found {
		t.Fatal("speaker_turns.json missing after retry")
	}
	if d, _ := svc.SpeakerDetail(ctx, hubSpeakerID); d == nil || d.State != "ready" {
		t.Fatalf("detail after retry = %+v", d)
	}
}

func TestSpeakerImportConcurrentCompetition(t *testing.T) {
	ctx := context.Background()
	st, svc := newMemService(t)
	// Seed via the standard path first so both racers are later imports.
	seedHubSpeakerMeeting(t, st, ctx, svc, hubSpeakerID, standardSpeakerLines())
	if _, err := svc.ImportSpeakerTurns(ctx, hubSpeakerID, standardImport("run-a")); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, run := range []string{"run-b", "run-c"} {
		wg.Add(1)
		go func(i int, run string) {
			defer wg.Done()
			// Different bodies so the two racers cannot short-circuit as idempotent;
			// one wins and the other re-plans against the new digest/rev.
			req := docwriter.SpeakerTurnsImportRequest{
				Run: run, Engine: "engine-" + run, Source: "hub", Covered: [][2]float64{{0, 120}},
				Turns: []docwriter.RawSpeakerTurn{
					{Start: 0, End: 35, Cluster: "c1"},
					{Start: 36, End: 72, Cluster: "c2"},
					{Start: 73, End: 110, Cluster: "c1"},
				},
			}
			_, errs[i] = svc.ImportSpeakerTurns(ctx, hubSpeakerID, req)
		}(i, run)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("racer %d error: %v", i, err)
		}
	}
	// The stored timeline and meeting state agree with whichever run won last.
	var stored docwriter.SpeakerTurnsFile
	_, raw, _, err := st.AuxRead(ctx, hubSpeakerID, "speaker_turns.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Run != "run-b" && stored.Run != "run-c" {
		t.Fatalf("stored run = %q", stored.Run)
	}
	if d, _ := svc.SpeakerDetail(ctx, hubSpeakerID); d == nil || d.State != "ready" {
		t.Fatalf("detail = %+v", d)
	}
}

func TestSpeakerEditAfterTrimRefusesImport(t *testing.T) {
	ctx := context.Background()
	st, svc := newMemService(t)
	seedHubSpeakerMeeting(t, st, ctx, svc, hubSpeakerID, standardSpeakerLines())
	if _, err := svc.ImportSpeakerTurns(ctx, hubSpeakerID, standardImport("run-trim")); err != nil {
		t.Fatal(err)
	}
	// Mark the meta trimmed through a direct commit (old writer trim path).
	snap, err := st.ReadSnapshot(ctx, did(hubSpeakerID), kbdoc.DocMeta)
	if err != nil {
		t.Fatal(err)
	}
	var meta docwriter.Meta
	if err := json.Unmarshal(snap.Parts[0].Content, &meta); err != nil {
		t.Fatal(err)
	}
	meta.TrimmedAt = time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	raw, _ := json.Marshal(meta)
	if _, err := st.Commit(ctx, kbdoc.Commit{
		DomainID: did(hubSpeakerID), BaseRevision: snap.Revision,
		Docs: []kbdoc.DocPart{{Kind: kbdoc.DocMeta, Content: raw}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ImportSpeakerTurns(ctx, hubSpeakerID, docwriter.SpeakerTurnsImportRequest{
		Run: "late", Engine: "e", Source: "hub", Covered: [][2]float64{{0, 120}},
		Turns: []docwriter.RawSpeakerTurn{{Start: 0, End: 35, Cluster: "c1"}},
	}); !errors.Is(err, docwriter.ErrTranscriptExpired) {
		t.Fatalf("import after trim = %v, want ErrTranscriptExpired", err)
	}
}
