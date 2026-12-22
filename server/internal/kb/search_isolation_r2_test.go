package kb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIndexFilesWalkDoesNotTakeSearchWalkLock(t *testing.T) {
	dir := t.TempDir()
	for i := range 40 {
		path := filepath.Join(dir, "docs", "page-"+string(rune('a'+i%26))+"-"+time.Unix(int64(i), 0).Format("150405")+".md")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("indexed text\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e := &Engine{Store: &Store{Dir: dir}}
	u := &indexUpdate{e: e}

	e.find.walkMu.Lock()
	defer e.find.walkMu.Unlock()
	done := make(chan struct {
		n   int
		bad string
		err error
	}, 1)
	go func() {
		ents, err := u.indexFiles(context.Background())
		bad := ""
		for _, ent := range ents {
			if !strings.HasPrefix(ent.rel, "docs/") || strings.Contains(ent.rel, ".md/") {
				bad = ent.rel
				break
			}
		}
		done <- struct {
			n   int
			bad string
			err error
		}{len(ents), bad, err}
	}()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("indexFiles: %v", got.err)
		}
		if got.n != 40 {
			t.Fatalf("indexFiles returned %d files, want 40", got.n)
		}
		if got.bad != "" {
			t.Fatalf("indexFiles built a malformed relative path %q", got.bad)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("indexFiles blocked behind the foreground directory-walk lock")
	}
}

func TestIndexFilesCancellationStopsTheWalk(t *testing.T) {
	e := &Engine{Store: &Store{Dir: t.TempDir()}}
	u := &indexUpdate{e: e}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := u.indexFiles(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("indexFiles error = %v, want context.Canceled", err)
	}
}

func TestFindRecordingEntryAndHitsShareOneFrozenRevision(t *testing.T) {
	dir := t.TempDir()
	rec := filepath.Join(dir, KindRecording, "r1")
	if err := os.MkdirAll(rec, 0o700); err != nil {
		t.Fatal(err)
	}
	metaPath := filepath.Join(rec, "meta.json")
	textPath := filepath.Join(rec, "transcript.md")
	if err := os.WriteFile(metaPath, []byte(`{"id":"r1","title":"Frozen title"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(textPath, []byte("frozen transcript\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cache := (&Store{Dir: dir}).recordingSearchSourceContext(context.Background())
	metas := cache.metas()
	if len(metas) != 1 || metas["r1"] == nil || metas["r1"].Title != "Frozen title" {
		t.Fatalf("frozen metas = %+v", metas)
	}

	// A later committed revision changes both files. The Find cache must keep serving the revision its entry list
	// used, not read the new transcript for the hit.
	if err := os.WriteFile(metaPath, []byte(`{"id":"r1","title":"Changed title"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(textPath, []byte("changed transcript\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	files := cache.get("r1")
	if string(files["meta.json"]) == `{"id":"r1","title":"Changed title"}` || string(files["transcript.md"]) != "frozen transcript\n" {
		t.Fatalf("hit snapshot changed after the entry snapshot: %+v", files)
	}
}

func TestExtraDirsWalkStopsImmediatelyOnCancellation(t *testing.T) {
	primary := t.TempDir()
	extra := t.TempDir()
	for dir := range 8 {
		for file := range 12 {
			path := filepath.Join(extra, fmt.Sprintf("sub-%02d", dir), fmt.Sprintf("note-%02d.md", file))
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("external note without the query\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	e := &Engine{Store: &Store{Dir: primary}, ExtraDirs: []string{extra}}

	for _, mode := range []string{"filtered", "tiered"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var visits atomic.Int64
			oldHook := extraDirWalkHook
			extraDirWalkHook = func(path string) {
				visits.Add(1)
				if strings.HasSuffix(path, ".md") {
					cancel() // cancel after entering a subdirectory, not at the root
				}
			}
			t.Cleanup(func() { extraDirWalkHook = oldHook })

			switch mode {
			case "filtered":
				if _, err := e.SearchFilteredContext(ctx, "needle", false, 10, nil); err != nil {
					t.Fatal(err)
				}
			case "tiered":
				_, _, _, _, _, partial, err := e.SearchCoverageContext(ctx, "needle", "", false, 10, nil)
				if err != nil {
					t.Fatal(err)
				}
				if !partial {
					t.Fatal("canceled tiered external-directory search was not partial")
				}
			}
			if got := visits.Load(); got > 6 {
				t.Fatalf("WalkDir visited %d entries after cancellation; SkipAll did not stop the whole walk", got)
			}
		})
	}
}

func TestUpdateSearchIndexFollowsSymlinkedDataRoot(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "data")
	path := filepath.Join(realDir, "docs", "symlink-root.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("needle behind a linked data directory\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "data-link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	e := &Engine{Store: &Store{Dir: link}}
	stats, err := e.UpdateSearchIndex(context.Background())
	if err != nil {
		t.Fatalf("UpdateSearchIndex through a symlinked root: %v", err)
	}
	if stats.Files != 1 || stats.Read != 1 {
		t.Fatalf("indexed %d files and read %d through the link, want 1 and 1 (%+v)", stats.Files, stats.Read, stats)
	}
	if !e.Store.SearchIndexReady() {
		t.Fatal("the linked archive's index was not marked complete")
	}
}

func TestFindContextCancellationReleasesTheSlotWithoutPublishingKnown(t *testing.T) {
	dir := t.TempDir()
	e := &Engine{Store: &Store{Dir: dir}}
	chat := &Chat{ID: "c1", Source: "synthetic", SourceID: "c1", Kind: "dm", Name: "Synthetic Chat"}
	if err := e.Store.PutChat(chat); err != nil {
		t.Fatal(err)
	}
	day := filepath.Join(dir, "chats", "c1", "messages", "2026-01-01.md")
	if err := os.MkdirAll(filepath.Dir(day), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(day, []byte("needle in the first day\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	var once atomic.Bool
	oldHook := findReadHook
	findReadHook = func(string) {
		if once.CompareAndSwap(false, true) {
			cancel()
		}
	}
	t.Cleanup(func() { findReadHook = oldHook })

	if got := e.FindContext(ctx, "needle", 10); got != nil {
		t.Fatalf("canceled Find returned %+v, want nil", got)
	}
	if e.SearchActive() {
		t.Fatal("canceled Find still holds a global search slot")
	}

	var cache findCache
	canceled, stop := context.WithCancel(context.Background())
	stop()
	published := cache.entriesContext(canceled, nil, func() map[string]Entry {
		return map[string]Entry{"docs/partial": {Kind: KindDoc, ID: "partial"}}
	})
	if len(published) != 1 {
		t.Fatal("the canceled entry builder lost its local result")
	}
	cache.mu.Lock()
	known := cache.known
	cache.mu.Unlock()
	if known != nil {
		t.Fatal("canceled entriesContext published a partial known map into findCache")
	}
}

func TestFindRecordingEntryAndHitsStayOnOneRevisionDuringCommits(t *testing.T) {
	dir := t.TempDir()
	rec := filepath.Join(dir, KindRecording, "r1")
	if err := os.MkdirAll(rec, 0o700); err != nil {
		t.Fatal(err)
	}
	metaPath := filepath.Join(rec, "meta.json")
	textPath := filepath.Join(rec, "transcript.md")
	st := &Store{Dir: dir}
	e := &Engine{Store: st}
	writeRevision := func(n int) error {
		raw, err := json.Marshal(Recording{ID: "r1", Name: fmt.Sprintf("Revision %d", n)})
		if err != nil {
			return err
		}
		if err := os.WriteFile(metaPath, raw, 0o600); err != nil {
			return err
		}
		return os.WriteFile(textPath, []byte(fmt.Sprintf("frozenmarker revision-%d\n", n)), 0o600)
	}
	if err := writeRevision(0); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	writeErr := make(chan error, 1)
	turn := make(chan struct{})
	var writer sync.WaitGroup
	writer.Add(1)
	go func() {
		defer writer.Done()
		for n := 1; ; n++ {
			st.recFilesMu.Lock()
			err := writeRevision(n)
			st.recFilesMu.Unlock()
			if err != nil {
				writeErr <- err
				return
			}
			select {
			case turn <- struct{}{}:
			case <-stop:
				return
			}
		}
	}()
	defer func() {
		close(stop)
		writer.Wait()
	}()

	for range 30 {
		select {
		case <-turn: // allow at most one committed revision ahead of the next Find
		case err := <-writeErr:
			t.Fatalf("writer: %v", err)
		}
		results := e.Find("frozenmarker", 10)
		found := false
		for _, r := range results {
			if r.Entry.Kind != KindRecording || r.Entry.ID != "r1" {
				continue
			}
			found = true
			var n int
			if _, err := fmt.Sscanf(r.Entry.Name, "Revision %d", &n); err != nil {
				t.Fatalf("recording entry name %q has no revision: %v", r.Entry.Name, err)
			}
			wantLine := fmt.Sprintf("revision-%d", n)
			if len(r.Hits) == 0 {
				t.Fatalf("recording %q has no matching transcript hit", r.Entry.Name)
			}
			for _, h := range r.Hits {
				if !strings.Contains(h.Line, wantLine) {
					t.Fatalf("entry %q paired with hit %q from another revision", r.Entry.Name, h.Line)
				}
			}
		}
		if !found {
			t.Fatal("Find returned no recording result for a committed transcript")
		}
	}
}
