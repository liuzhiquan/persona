package capturelive

import (
	"context"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/extensions/recording/livealgo"
)

type recordingFinalRunner struct {
	froms []int64
}

func (r *recordingFinalRunner) RunAt(_ context.Context, _ string, fromSamples int64, _ []byte) ([]livealgo.FinalWindow, error) {
	r.froms = append(r.froms, fromSamples)
	return nil, nil
}

// TestFinalReplayFromPersistentPCMAndHubSegments verifies the final pass reads
// every held PCM span from the durable audio store at absolute sample offsets
// and merges against the persisted hub_segments reference rather than an
// in-memory live projection.
func TestFinalReplayFromPersistentPCMAndHubSegments(t *testing.T) {
	loader := func(context.Context, string) ([]livealgo.TranscriptSegment, error) {
		return []livealgo.TranscriptSegment{
			{Start: 2.2, End: 2.8, Text: "hub ref", Source: "hub"},
		}, nil
	}
	s, audio, _ := newTestService(t, WithHubSegments(loader))
	audio.data["rec-final"] = map[int64][]byte{
		0:     make([]byte, 32000), // 1s at 0..16000 samples
		32000: make([]byte, 32000), // 1s at 32000..48000 samples, with a hole before it
	}
	s.recMu.Lock()
	st := s.getLocked("rec-final", true, time.Now().UTC())
	st.live = []liveSegment{{Start: 0.2, End: 0.8, Text: "in-memory live"}}
	s.recMu.Unlock()

	runner := &recordingFinalRunner{}
	res, err := s.RunFinalPass(context.Background(), "rec-final", runner)
	if err != nil {
		t.Fatal(err)
	}
	if len(runner.froms) != 2 || runner.froms[0] != 0 || runner.froms[1] != 32000 {
		t.Fatalf("final replay offsets = %v, want [0 32000]", runner.froms)
	}
	if len(res.Segments) != 1 || res.Segments[0].Text != "hub ref" || res.Segments[0].Start != 2.2 {
		t.Fatalf("merged = %+v, want persisted hub reference", res.Segments)
	}
}

// TestSubscribeInterimLifecycle pins the phone socket's per-recording event
// subscription and the latest-caption state GET …/live reads.
func TestSubscribeInterimLifecycle(t *testing.T) {
	s, _, _ := newTestService(t)
	var got []FeedEvent
	unsub := s.Subscribe("rec-1", func(ev FeedEvent) { got = append(got, ev) })
	if in := s.Interim("rec-1"); in != nil {
		t.Fatalf("fresh interim = %+v", in)
	}
	s.setInterim("rec-1", 1.5, "hello")
	in := s.Interim("rec-1")
	if in == nil || in.Start != 1.5 || in.Text != "hello" || in.Rev <= 0 {
		t.Fatalf("interim = %+v", in)
	}
	firstRev := in.Rev
	s.setInterim("rec-1", 2.0, "hello again") // same millisecond still bumps monotonically
	if next := s.Interim("rec-1"); next == nil || next.Rev <= firstRev {
		t.Fatalf("interim rev did not advance: %+v", next)
	}
	s.broadcast("rec-1", feedEvent{Type: "interim", Start: 2.0, Text: "hello again"})
	if len(got) != 1 || got[0].Type != "interim" || got[0].Text != "hello again" {
		t.Fatalf("subscriber events = %+v", got)
	}
	unsub()
	unsub() // safe to call twice
	s.broadcast("rec-1", feedEvent{Type: "line", N: 1, Text: "ignored"})
	if len(got) != 1 {
		t.Fatalf("event delivered after unsubscribe: %+v", got)
	}
	s.ClearInterim("rec-1")
	if s.Interim("rec-1") != nil {
		t.Fatal("interim survived clear")
	}
}

// TestIngestPhoneAudioBroadcastsLineAndInterim verifies a phone PCM frame fed
// through the shared run reaches the transcriber and its sentences/captions
// reach subscribers (the phone audio socket).
func TestIngestPhoneAudioBroadcastsLineAndInterim(t *testing.T) {
	sess := &scriptedSession{frames: []wire.TranscriptionFrame{
		{Type: wire.TFInterim, Start: floatPtr2(0.5), Text: strPtr2("hel")},
		{Type: wire.TFSentence, Start: floatPtr2(0), End: floatPtr2(1), Text: strPtr2("hello")},
	}}
	s, _, _ := newTestService(t, WithTranscriber(&fakeTranscriber{session: sess}))
	events := make(chan FeedEvent, 16)
	unsub := s.Subscribe("rec-phone", func(ev FeedEvent) {
		select {
		case events <- ev:
		default:
		}
	})
	defer unsub()
	s.IngestPhoneAudio(context.Background(), "rec-phone", make([]byte, 3200))
	deadline := time.After(5 * time.Second)
	sawLine, sawInterim := false, false
	for !sawLine || !sawInterim {
		select {
		case ev := <-events:
			if ev.Type == "line" && ev.Text == "hello" {
				sawLine = true
			}
			if ev.Type == "interim" && ev.Text == "hel" {
				sawInterim = true
			}
		case <-deadline:
			t.Fatalf("missing events: line=%v interim=%v; events=%v", sawLine, sawInterim, events)
		}
	}
	if in := s.Interim("rec-phone"); in == nil || in.Text != "hel" {
		t.Fatalf("interim state = %+v", in)
	}
	sess.mu.Lock()
	sent := len(sess.sentAudio)
	sess.mu.Unlock()
	if sent != 1 {
		t.Fatalf("transcriber audio frames = %d, want 1", sent)
	}
}

func floatPtr2(v float64) *float64 { return &v }
func strPtr2(v string) *string     { return &v }
