package kb

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/recordingwire"
)

func newDayAudioRangeStore(t *testing.T, id string) *Store {
	t.Helper()
	st := newAudioRangeTestStoreFor(t, id)
	raw := []byte(`{"kind":"day"}` + "\n")
	if err := os.WriteFile(st.Path(KindRecording, id, "meta.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return st
}

func readDayDeadline(t *testing.T, st *Store, id string) (time.Time, []byte) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(st.dayAudioDir(recordingwire.ID(id)), recordingwire.DayAudioDeadlineFile))
	if err != nil {
		t.Fatal(err)
	}
	due, err := time.Parse(time.RFC3339Nano, string(raw))
	if err != nil {
		t.Fatalf("deadline %q: %v", raw, err)
	}
	return due, raw
}

func TestAudioDayFirstChunkCreatesAndReuses36HourWindow(t *testing.T) {
	st := newDayAudioRangeStore(t, audioRangeTestID)
	id := audioRangeTestID
	now := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)

	state, err := st.AudioPutRangeDayFirstChunk(id, 0, audioPCM(0, 40), now)
	if err != nil {
		t.Fatalf("first chunk: %v", err)
	}
	if len(state.Spans()) != 1 || state.Spans()[0] != [2]int64{0, 40} || state.ConfirmedTo() != 40 {
		t.Fatalf("first chunk state = %+v", state)
	}
	due, marker := readDayDeadline(t, st, id)
	if want := now.Add(36 * time.Hour); !due.Equal(want) {
		t.Fatalf("deadline = %s, want %s", due, want)
	}

	// A retry/later chunk at a different time never extends the deadline.
	later := now.Add(6 * time.Hour)
	if _, err := st.AudioAppendDayFirstChunk(id, 40, audioPCM(40, 10), later); err != nil {
		t.Fatalf("second chunk: %v", err)
	}
	_, again := readDayDeadline(t, st, id)
	if string(again) != string(marker) {
		t.Fatalf("deadline changed from %q to %q", marker, again)
	}

	// The persisted marker also governs a fresh Store/range process.
	reopened, err := NewStore(st.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.AudioPutRangeDayFirstChunk(id, 50, audioPCM(50, 10), now.Add(12*time.Hour)); err != nil {
		t.Fatalf("write after reopen: %v", err)
	}
	_, afterReopen := readDayDeadline(t, reopened, id)
	if string(afterReopen) != string(marker) {
		t.Fatalf("deadline after reopen changed from %q to %q", marker, afterReopen)
	}
}

func TestAudioDayFirstChunkOnlyOptInForEmptyDay(t *testing.T) {
	t.Run("meeting refused", func(t *testing.T) {
		st := newAudioRangeTestStore(t)
		before := time.Now().UTC()
		if _, err := st.AudioAppendDayFirstChunk(audioRangeTestID, 0, audioPCM(0, 10), before); !errors.Is(err, recordingwire.ErrNotHub) {
			t.Fatalf("meeting first chunk = %v, want ErrNotHub", err)
		}
		if _, err := os.Stat(st.audioRangeDir(audioRangeTestID)); !os.IsNotExist(err) {
			t.Fatalf("meeting audio directory was created: %v", err)
		}
		if _, err := os.Stat(filepath.Join(st.dayAudioDir(recordingwire.ID(audioRangeTestID)), recordingwire.DayAudioDeadlineFile)); !os.IsNotExist(err) {
			t.Fatalf("meeting deadline was created: %v", err)
		}
	})

	t.Run("missing recording refused", func(t *testing.T) {
		st, err := NewStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		_, err = st.AudioAppendDayFirstChunk(audioRangeTestID, 0, audioPCM(0, 10), time.Now())
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing recording = %v, want ErrNotFound", err)
		}
	})

	t.Run("empty body rejected before marker", func(t *testing.T) {
		st := newDayAudioRangeStore(t, audioRangeTestID)
		if _, err := st.AudioPutRangeDayFirstChunk(audioRangeTestID, 0, nil, time.Now()); !errors.Is(err, recordingwire.ErrBadAudio) {
			t.Fatalf("empty first chunk = %v, want ErrBadAudio", err)
		}
		if _, err := os.Stat(st.dayAudioDir(recordingwire.ID(audioRangeTestID))); !os.IsNotExist(err) {
			t.Fatalf("empty upload created day directory: %v", err)
		}
	})
}

func TestAudioDayFirstChunkDoesNotReviveOrExtendOldState(t *testing.T) {
	now := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)

	t.Run("orphan chunks without marker stay fail closed", func(t *testing.T) {
		st := newDayAudioRangeStore(t, audioRangeTestID)
		id := audioRangeTestID
		// The ordinary range path can leave PCM with no day marker. Simulate the
		// crash residue explicitly so no valid deadline is ever created.
		if _, err := st.AudioPutRange(id, 0, audioPCM(0, 20)); err != nil {
			t.Fatal(err)
		}
		chunk := audioChunkBytes(t, st, id, 0)
		if _, err := st.AudioAppendDayFirstChunk(id, 20, audioPCM(20, 10), now); !errors.Is(err, recordingwire.ErrTranscriptionFinal) {
			t.Fatalf("orphan first chunk = %v, want final", err)
		}
		if got := audioChunkBytes(t, st, id, 0); string(got) != string(chunk) {
			t.Fatal("orphan chunk was modified")
		}
		if _, err := os.Stat(filepath.Join(st.dayAudioDir(recordingwire.ID(id)), recordingwire.DayAudioDeadlineFile)); !os.IsNotExist(err) {
			t.Fatalf("orphan state gained a marker: %v", err)
		}
	})

	t.Run("expired marker is not extended", func(t *testing.T) {
		st := newDayAudioRangeStore(t, audioRangeTestID)
		id := audioRangeTestID
		if err := os.MkdirAll(st.dayAudioDir(recordingwire.ID(id)), 0o700); err != nil {
			t.Fatal(err)
		}
		expired := now.Add(-time.Hour).UTC().Format(time.RFC3339Nano)
		markerPath := filepath.Join(st.dayAudioDir(recordingwire.ID(id)), recordingwire.DayAudioDeadlineFile)
		if err := os.WriteFile(markerPath, []byte(expired), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AudioPutRangeDayFirstChunk(id, 0, audioPCM(0, 10), now); !errors.Is(err, recordingwire.ErrTranscriptionFinal) {
			t.Fatalf("expired first chunk = %v, want final", err)
		}
		if got, err := os.ReadFile(markerPath); err != nil || string(got) != expired {
			t.Fatalf("expired marker changed to %q err=%v", got, err)
		}
	})

	t.Run("sealed marker stays closed", func(t *testing.T) {
		st := newDayAudioRangeStore(t, audioRangeTestID)
		id := audioRangeTestID
		if _, err := st.AudioPutRangeDayFirstChunk(id, 0, audioPCM(0, 20), now); err != nil {
			t.Fatal(err)
		}
		if err := st.closeDayAudioLocked(recordingwire.ID(id)); err != nil {
			t.Fatal(err)
		}
		// close removes PCM and leaves "closed"; the range authority must refuse
		// before recreating chunks or replacing the marker.
		if _, err := st.AudioAppendDayFirstChunk(id, 20, audioPCM(20, 10), now.Add(time.Hour)); !errors.Is(err, recordingwire.ErrTranscriptionFinal) {
			t.Fatalf("sealed first chunk = %v, want final", err)
		}
		if got, err := os.ReadFile(filepath.Join(st.dayAudioDir(recordingwire.ID(id)), recordingwire.DayAudioDeadlineFile)); err != nil || string(got) != "closed" {
			t.Fatalf("closed marker = %q err=%v", got, err)
		}
	})
}

// TestAudioDayFirstChunkSyncFaultKeepsDeadline proves a durability failure is
// not acknowledged and does not lose or restart the staging window: the marker
// is written with the first chunk before PCM sync, survives the error, and a
// retry at a later time reuses it byte-for-byte.
func TestAudioDayFirstChunkSyncFaultKeepsDeadline(t *testing.T) {
	st := newDayAudioRangeStore(t, audioRangeTestID)
	id := audioRangeTestID
	now := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	pcmFault := errors.New("injected pcm sync fault")
	st.audioRangeSyncPCM = func(*os.File) error { return pcmFault }
	if _, err := st.AudioPutRangeDayFirstChunk(id, 0, audioPCM(0, 20), now); !errors.Is(err, pcmFault) {
		t.Fatalf("first chunk with sync fault = %v, want %v", err, pcmFault)
	}
	due, marker := readDayDeadline(t, st, id)
	if want := now.Add(36 * time.Hour); !due.Equal(want) {
		t.Fatalf("deadline after failed sync = %s, want %s", due, want)
	}
	st.audioRangeSyncPCM = nil
	if _, err := st.AudioPutRangeDayFirstChunk(id, 0, audioPCM(0, 20), now.Add(9*time.Hour)); err != nil {
		t.Fatalf("retry after fault cleared: %v", err)
	}
	_, after := readDayDeadline(t, st, id)
	if string(after) != string(marker) {
		t.Fatalf("retry restarted deadline: %q -> %q", marker, after)
	}
}
