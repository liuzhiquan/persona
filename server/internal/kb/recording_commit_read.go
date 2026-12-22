package kb

// The read path of recording_commit.go: Core, with or without the recording module (docs/plans/plan-kb-recording-port.md,
// section 1; docs/architecture/core-and-modules.md "Recording").

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"
)

const recordingJournal = ".recording-undo.json"

var recordingFiles = [...]string{"meta.json", "segments.json", "transcript.md"}

// A durable undo snapshot precedes any replacement. Removing it commits all three
// files. One writable Store owns the directory; recFilesMu protects its readers.
// A pending journal is also a read overlay, so a failed rollback cannot expose
// rejected text. Writable open restores it before making the Store available.
type recordingUndo struct {
	Version int               `json:"version"`
	ID      string            `json:"id"`
	Files   map[string][]byte `json:"files"` // nil means the file did not exist
}

func (s *Store) recordingSnapshot(id string) (map[string][]byte, error) {
	if s.recordingReadWait != nil {
		s.recordingReadWait()
	}
	s.recFilesMu.RLock()
	defer s.recFilesMu.RUnlock()
	return s.recordingTripleLocked(id)
}

// Single-file readers avoid loading an entire transcript just to list metadata.
func (s *Store) recordingRead(id, name string) ([]byte, error) {
	if s.recordingReadWait != nil {
		s.recordingReadWait()
	}
	s.recFilesMu.RLock()
	defer s.recFilesMu.RUnlock()
	return s.recordingReadLocked(id, name)
}

// recordingReadLocked is recordingRead with the recFilesMu lock already held
// (read or write). Aggregations that must be one point-in-time snapshot take
// the lock once and call this for every file, so a meta read and a later
// parts/books/assets read cannot straddle a writer's rename.
func (s *Store) recordingReadLocked(id, name string) ([]byte, error) {
	groupUndo, err := s.readKBDocCommitUndo(id)
	if err != nil {
		return nil, err
	}
	if groupUndo != nil {
		if raw, ok := groupUndo.Files[name]; ok {
			return raw, nil
		}
	}
	undo, err := s.readRecordingUndo(id)
	if err != nil {
		return nil, err
	}
	if undo != nil {
		if raw, ok := undo.Files[name]; ok {
			return raw, nil
		}
	}
	raw, err := os.ReadFile(s.path(KindRecording, id, name))
	if os.IsNotExist(err) {
		return nil, nil
	}
	return raw, err
}

// recordingTripleLocked reads the core recording triple (meta.json,
// segments.json, transcript.md) under recFilesMu, overlaying any active or
// retained KBDoc commit-group journal and core undo journal.
func (s *Store) recordingTripleLocked(id string) (map[string][]byte, error) {
	groupUndo, err := s.readKBDocCommitUndo(id)
	if err != nil {
		return nil, err
	}
	undo, err := s.readRecordingUndo(id)
	if err != nil {
		return nil, err
	}
	files := make(map[string][]byte, len(recordingFiles))
	for _, name := range recordingFiles {
		if groupUndo != nil {
			if raw, ok := groupUndo.Files[name]; ok {
				files[name] = raw
				continue
			}
		}
		if undo != nil {
			if raw, ok := undo.Files[name]; ok {
				files[name] = raw
				continue
			}
		}
		raw, err := os.ReadFile(s.path(KindRecording, id, name))
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		files[name] = raw
	}
	return files, nil
}

// readMeetingViewLocked reads recording id's meeting.json under recFilesMu,
// honoring any pending KBDoc commit-group undo overlay.
func (s *Store) readMeetingViewLocked(id string) (*Meeting, error) {
	raw, err := s.recordingReadLocked(id, meetingFile)
	if err != nil || raw == nil {
		return nil, err
	}
	var m Meeting
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("meeting of %s: %w", id, err)
	}
	return &m, nil
}

func (s *Store) readEntityJSON(kind, id string, out any) (bool, error) {
	if kind != KindRecording {
		return readJSON(s.entityPath(kind, id), out)
	}
	raw, err := s.recordingRead(id, "meta.json")
	if err != nil || raw == nil {
		return false, err
	}
	return true, json.Unmarshal(raw, out)
}

// Freeze search metadata and rendered text together, one recording at a time. A response must not pair hits from
// one accepted revision with a name or revision from another. The lock is not held over the whole archive: a writer
// for one recording cannot block every other recording, and a canceled search stops between recordings instead of
// waiting behind a long recovery or commit section.
func (s *Store) recordingSearchView() map[string]map[string][]byte {
	return s.recordingSearchViewContext(context.Background())
}

// recordingSearchViewContext is recordingSearchView with cancellation while waiting for each recording's read lock.
// It returns the recordings frozen before the context ended; the caller checks ctx before treating the scan as complete.
func (s *Store) recordingSearchViewContext(ctx context.Context) map[string]map[string][]byte {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.recordingReadWait != nil {
		s.recordingReadWait()
	}
	view := map[string]map[string][]byte{}
	for _, id := range s.IDs(KindRecording) {
		if ctx.Err() != nil {
			return view
		}
		if !s.lockRecordingRead(ctx) {
			return view
		}
		files := s.recordingSearchFiles(id)
		s.recFilesMu.RUnlock()
		view[id] = files
	}
	return view
}

// recordingSearchSourceContext is the lazy form of recordingSearchViewContext: the search asks for a recording only
// when it reaches one of that recording's files. Repeated asks in one search share the read. A canceled wait returns
// no accepted text for that recording; the search checks its context and stops rather than treating it as absent.
func (s *Store) recordingSearchSourceContext(ctx context.Context) *recordingSearchCache {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.recordingReadWait != nil {
		s.recordingReadWait()
	}
	return &recordingSearchCache{store: s, ctx: ctx, loaded: map[string]map[string][]byte{}, loading: map[string]*recordingLoad{}}
}

type recordingSearchCache struct {
	store *Store
	ctx   context.Context

	mu      sync.Mutex
	loaded  map[string]map[string][]byte
	loading map[string]*recordingLoad
}

type recordingLoad struct {
	done  chan struct{}
	files map[string][]byte // written before done is closed
}

func (c *recordingSearchCache) get(id string) map[string][]byte {
	c.mu.Lock()
	if files, ok := c.loaded[id]; ok {
		c.mu.Unlock()
		return files
	}
	if call := c.loading[id]; call != nil {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.files
		case <-c.ctx.Done():
			return nil
		}
	}
	call := &recordingLoad{done: make(chan struct{})}
	c.loading[id] = call
	c.mu.Unlock()

	if c.ctx.Err() == nil && c.store.lockRecordingRead(c.ctx) {
		call.files = c.store.recordingSearchFiles(id)
		c.store.recFilesMu.RUnlock()
	}

	c.mu.Lock()
	c.loaded[id] = call.files
	delete(c.loading, id)
	c.mu.Unlock()
	close(call.done)
	return call.files
}

// lockRecordingRead acquires the recording read lock without allowing one writer to turn a canceled search into a
// wait for the caller's whole deadline. TryRLock also lets waiting writers acquire the lock between recordings.
func (s *Store) lockRecordingRead(ctx context.Context) bool {
	for {
		if s.recFilesMu.TryRLock() {
			return true
		}
		t := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-t.C:
		}
	}
}

// recordingSearchFiles reads one recording's accepted revision. The caller holds recFilesMu for reading.
func (s *Store) recordingSearchFiles(id string) map[string][]byte {
	groupUndo, undo, ok := s.recordingSearchOverlays(id)
	if !ok {
		return nil
	}
	readFile := func(name string) ([]byte, bool) {
		return s.acceptedRecordingFile(id, name, groupUndo, undo)
	}
	files := map[string][]byte{}
	for _, name := range []string{"meta.json", "transcript.md"} {
		if raw, ok := readFile(name); ok {
			files[name] = raw
		}
	}
	if len(files["transcript.md"]) > 0 && dateOnlyRecording(files["meta.json"]) != nil {
		// Use the same locked revision to rebuild legacy transcript clocks.
		if raw, ok := readFile("segments.json"); ok {
			files["segments.json"] = raw
		}
	}
	return files
}

// recordingSearchOverlays reads the pending commit journals that define the accepted revision. The caller holds
// recFilesMu for reading.
func (s *Store) recordingSearchOverlays(id string) (*kbdocCommitUndo, *recordingUndo, bool) {
	groupUndo, err := s.readKBDocCommitUndo(id)
	if err != nil {
		return nil, nil, false
	}
	undo, err := s.readRecordingUndo(id)
	if err != nil {
		return nil, nil, false
	}
	return groupUndo, undo, true
}

// acceptedRecordingFile returns name from the newest pending journal, else from disk. The caller holds recFilesMu.
func (s *Store) acceptedRecordingFile(id, name string, groupUndo *kbdocCommitUndo, undo *recordingUndo) ([]byte, bool) {
	if groupUndo != nil {
		if raw, ok := groupUndo.Files[name]; ok {
			return raw, raw != nil
		}
	}
	if undo != nil {
		if raw, ok := undo.Files[name]; ok {
			return raw, raw != nil
		}
	}
	raw, err := os.ReadFile(s.path(KindRecording, id, name))
	if err != nil {
		return nil, false
	}
	return raw, true
}

// metas freezes every recording's metadata for Find's entry list through the same cache the hit reads use. An
// unloaded recording is frozen whole by get, so its entry, matched text and hit metadata cannot come from different
// accepted revisions; later gets reuse exactly that snapshot.
func (c *recordingSearchCache) metas() map[string]*Recording {
	out := map[string]*Recording{}
	for _, id := range c.store.IDs(KindRecording) {
		if c.ctx.Err() != nil {
			break
		}
		raw := c.get(id)["meta.json"]
		if raw == nil {
			continue
		}
		var r Recording
		if json.Unmarshal(raw, &r) == nil {
			out[id] = &r
		}
	}
	return out
}

func (s *Store) recordingDiskSnapshot(id string) (map[string][]byte, error) {
	files := make(map[string][]byte, len(recordingFiles))
	for _, name := range recordingFiles {
		raw, err := os.ReadFile(s.path(KindRecording, id, name))
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		files[name] = raw
	}
	return files, nil
}

func (s *Store) readRecordingUndo(id string) (*recordingUndo, error) {
	var undo recordingUndo
	ok, err := readJSON(s.path(KindRecording, id, recordingJournal), &undo)
	if err != nil || !ok {
		return nil, err
	}
	if undo.Version != 1 || undo.ID != id || len(undo.Files) != len(recordingFiles) {
		return nil, fmt.Errorf("invalid recording recovery for %s", id)
	}
	for _, name := range recordingFiles {
		if _, ok := undo.Files[name]; !ok {
			return nil, fmt.Errorf("incomplete recording recovery for %s", id)
		}
	}
	return &undo, nil
}

// dateOnlyRecording avoids decoding native capture metadata during text scans.
func dateOnlyRecording(raw []byte) *Recording {
	var r Recording
	if !bytes.Contains(raw, []byte(`"writer"`)) || json.Unmarshal(raw, &r) != nil || r.DateOnly() == "" {
		return nil
	}
	return &r
}

// recordingSearchText is shared by ranked search and the matching lines opened
// from a hit. Keep the snapshot intact for identity, ordering and revision reads.
func (s *Store) recordingSearchText(files map[string][]byte, name string) []byte {
	raw := files[name]
	if len(raw) == 0 {
		return raw
	}
	switch name {
	case "meta.json":
		return PromptMeta(KindRecording, raw)
	case "transcript.md":
		if r := dateOnlyRecording(files["meta.json"]); r != nil {
			return []byte(s.renderTranscript(r, recordOf(files, nil, HubTranscript{})))
		}
	}
	return raw
}
