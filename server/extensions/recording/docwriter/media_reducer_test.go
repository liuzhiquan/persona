package docwriter_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/nwverse/persona/sdk/go/kbdoc"
	"github.com/nwverse/persona/server/extensions/recording/docwriter"
	"github.com/nwverse/persona/server/extensions/recording/kbport"
	"github.com/nwverse/persona/server/extensions/recording/materialalgo"
)

func seedLiveMeeting(t *testing.T, st *memKBStore, ctx context.Context, svc *docwriter.Service, id string, meeting map[string]any) {
	t.Helper()
	u := meetingUpload()
	if _, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{
		ID: docwriter.RecordID(id), Upload: u, Attendance: "listener",
	}); err != nil {
		t.Fatalf("seed upload: %v", err)
	}
	raw, err := json.MarshalIndent(meeting, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Commit(ctx, kbdoc.Commit{
		DomainID: did(id), BaseRevision: 1,
		Docs: []kbdoc.DocPart{{Kind: kbdoc.DocMeeting, Content: append(raw, '\n'), Revision: 0}},
	}); err != nil {
		t.Fatalf("seed meeting doc: %v", err)
	}
}

func TestLiveAppendPersistsAndPreservesExistingFields(t *testing.T) {
	ctx := context.Background()
	st, svc := newMemService(t)
	seedLiveMeeting(t, st, ctx, svc, testDomain, map[string]any{
		"transcription": map[string]any{"mode": "device"},
		"private":       true,
		"topics":        []any{},
	})
	// Pre-existing live fields (asks/topics/feed markers) must survive appends.
	seed := `{"segments":[],"bytes":0,"fed":0,"topics":[{"title":"Old","state":"open"}],"topics_rev":2,"asks":[],"asks_rev":1,"full":false}` + "\n"
	if _, _, err := st.AuxWrite(ctx, testDomain, "live.json", []byte(seed), "", true); err != nil {
		t.Fatal(err)
	}
	l, err := svc.LiveAppend(ctx, testDomain, 0, []docwriter.LiveSegment{
		{Start: -1, End: 0.5, Text: "  Hello \n  world  ", Source: "device"},
		{Start: 2, End: 3, Text: "Second line"},
	})
	if err != nil {
		t.Fatalf("LiveAppend: %v", err)
	}
	if len(l.Segments) != 2 || l.Segments[0].Start != 0 || l.Segments[0].Text != "Hello world" {
		t.Fatalf("cleaned segments = %+v", l.Segments)
	}
	if l.Bytes != len("Hello world")+len("Second line") {
		t.Fatalf("bytes = %d", l.Bytes)
	}
	if len(l.Topics) != 1 || l.Topics[0].Title != "Old" || l.TopicsRev != 2 || l.AsksRev != 1 {
		t.Fatalf("existing fields lost: %+v", l)
	}
	// Replaying held positions stores nothing twice.
	again, err := svc.LiveAppend(ctx, testDomain, 0, []docwriter.LiveSegment{{Start: 0, End: 1, Text: "duplicate"}})
	if err != nil || len(again.Segments) != 2 || again.Bytes != l.Bytes {
		t.Fatalf("replay changed log: %+v %v", again, err)
	}
	// A gap reports the held count and changes nothing.
	_, err = svc.LiveAppend(ctx, testDomain, 5, []docwriter.LiveSegment{{Start: 5, End: 6, Text: "x"}})
	var gap *docwriter.LiveGapError
	if !errors.As(err, &gap) || gap.Next != 2 {
		t.Fatalf("gap error = %#v, want next 2", err)
	}
	// Persisted live.json is readable with the appended positions.
	found, raw, _, err := st.AuxRead(ctx, testDomain, "live.json")
	if err != nil || !found {
		t.Fatalf("read live.json: %v found=%v", err, found)
	}
	var stored docwriter.Live
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Segments) != 2 || stored.TopicsRev != 2 {
		t.Fatalf("stored live = %+v", stored)
	}
}

func TestLiveAppendRefusalsAndFull(t *testing.T) {
	ctx := context.Background()
	st, svc := newMemService(t)
	seedLiveMeeting(t, st, ctx, svc, testDomain, map[string]any{
		"transcription": map[string]any{"mode": "device"},
	})
	// Hub-transcribed meeting cannot take phone live appends.
	hubID := "00000000-0000-4000-8000-000000000002"
	seedLiveMeeting(t, st, ctx, svc, hubID, map[string]any{
		"transcription": map[string]any{"mode": "hub"},
	})
	if _, err := svc.LiveAppend(ctx, hubID, 0, []docwriter.LiveSegment{{Text: "x"}}); !errors.Is(err, docwriter.ErrHubTranscribes) {
		t.Fatalf("hub live append error = %v, want ErrHubTranscribes", err)
	}
	// Attendance off refuses appends.
	offID := "00000000-0000-4000-8000-000000000003"
	u := meetingUpload()
	if _, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{ID: docwriter.RecordID(offID), Upload: u, Attendance: "off"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.LiveAppend(ctx, offID, 0, []docwriter.LiveSegment{{Text: "x"}}); !errors.Is(err, docwriter.ErrNotAttending) {
		t.Fatalf("off live append error = %v, want ErrNotAttending", err)
	}
	// Full log refuses and persists full=true without storing anything.
	fullRaw, _ := json.Marshal(docwriter.Live{
		Segments: make([]docwriter.LiveSegment, 20000),
		Bytes:    docwriter.MaxLiveRequest,
	})
	if _, _, err := st.AuxWrite(ctx, testDomain, "live.json", append(fullRaw, '\n'), "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.LiveAppend(ctx, testDomain, 20000, []docwriter.LiveSegment{{Start: 1, End: 2, Text: "extra"}}); !errors.Is(err, docwriter.ErrLiveFull) {
		t.Fatalf("full append error = %v, want ErrLiveFull", err)
	}
	_, rawLive, _, err := st.AuxRead(ctx, testDomain, "live.json")
	if err != nil {
		t.Fatal(err)
	}
	var stored docwriter.Live
	if err := json.Unmarshal(rawLive, &stored); err != nil {
		t.Fatal(err)
	}
	if !stored.Full || len(stored.Segments) != 20000 {
		t.Fatalf("full log = full:%v segments:%d", stored.Full, len(stored.Segments))
	}
}

func TestLiveContextViewAndPrivateExplicitFalse(t *testing.T) {
	ctx := context.Background()
	st, svc := newMemService(t)
	seedLiveMeeting(t, st, ctx, svc, testDomain, map[string]any{
		"transcription": map[string]any{"mode": "hub", "state": "live"},
		"room":          map[string]any{"attendance": "listener", "state": "ready", "started": true, "machine_id": "m1", "session_id": "s1"},
	})
	if _, err := svc.LiveAppend(ctx, testDomain, 0, nil); !errors.Is(err, docwriter.ErrHubTranscribes) && !errors.Is(err, docwriter.ErrNotAttending) {
		// hub room meetings have notes/listener attendance; LiveAppend refuses them as hub-transcribed.
		t.Fatalf("unexpected: %v", err)
	}
	changed, err := svc.SetPrivate(ctx, testDomain, false)
	if err != nil || !changed {
		t.Fatalf("SetPrivate(false) = %v, %v; want changed", changed, err)
	}
	raw := st.meetingBytes(did(testDomain))
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if string(doc["private"]) != "false" {
		t.Fatalf("private persisted = %q, want false", doc["private"])
	}
	changed, err = svc.SetPrivate(ctx, testDomain, false)
	if err != nil || changed {
		t.Fatalf("repeated SetPrivate = %v, %v; want no-op", changed, err)
	}
	lc, err := svc.ReadLiveContext(ctx, testDomain)
	if err != nil {
		t.Fatal(err)
	}
	info := lc.ViewInfo()
	if info.Room == nil || info.Room.State != "ready" || info.Room.SessionID != "s1" {
		t.Fatalf("room view = %+v", info.Room)
	}
	if info.Private == nil || *info.Private != false {
		t.Fatalf("private view = %v", info.Private)
	}
	if info.Transcription == nil || info.Transcription.Mode != "hub" || info.Transcription.Gaps == nil || len(*info.Transcription.Gaps) != 0 {
		t.Fatalf("transcription view = %+v", info.Transcription)
	}
	if info.Attendance != "listener" {
		t.Fatalf("attendance = %q", info.Attendance)
	}
	// A note cannot be private.
	noteID := "00000000-0000-4000-8000-000000000004"
	note := meetingUpload()
	note.Kind = materialalgo.KindNote
	if _, err := svc.PutRecording(ctx, docwriter.PutRecordingRequest{ID: docwriter.RecordID(noteID), Upload: note}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetPrivate(ctx, noteID, true); !errors.Is(err, docwriter.ErrNotMeeting) {
		t.Fatalf("note private error = %v, want ErrNotMeeting", err)
	}
}

// Keep kbport import used by test helpers for aux change constants.
var _ = kbport.AuxKindSpeakerTurns

// TestLiveAppendConcurrentCASMerges races several writers for the same next
// position; the SHA CAS retry re-reads the winning write and treats the rest as
// an idempotent replay, so exactly one sentence is stored and no write errors.
func TestLiveAppendConcurrentCASMerges(t *testing.T) {
	ctx := context.Background()
	st, svc := newMemService(t)
	seedLiveMeeting(t, st, ctx, svc, testDomain, map[string]any{
		"transcription": map[string]any{"mode": "device"},
	})
	first, err := svc.LiveAppend(ctx, testDomain, 0, []docwriter.LiveSegment{{Start: 0, End: 0.5, Text: "first"}})
	if err != nil || len(first.Segments) != 1 {
		t.Fatalf("seed append = %+v, %v", first, err)
	}
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	texts := make([]string, workers)
	for i := 0; i < workers; i++ {
		texts[i] = "worker-" + string(rune('a'+i))
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = svc.LiveAppend(ctx, testDomain, 1, []docwriter.LiveSegment{
				{Start: 1, End: 2, Text: texts[i]},
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("worker %d error: %v", i, err)
		}
	}
	lc, err := svc.ReadLiveContext(ctx, testDomain)
	if err != nil {
		t.Fatal(err)
	}
	if len(lc.Live.Segments) != 2 || lc.Live.Segments[0].Text != "first" {
		t.Fatalf("merged live = %+v", lc.Live.Segments)
	}
	winner := lc.Live.Segments[1].Text
	found := false
	for _, text := range texts {
		if text == winner {
			found = true
		}
	}
	if !found {
		t.Fatalf("winner %q is not one of the racing writers %v", winner, texts)
	}
}
