package artifactapp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/db"
)

type concurrentPageStore struct {
	OwnerPageStore
	mu          sync.Mutex
	revision    int64
	maxVersions int
	restored    int
}

func (s *concurrentPageStore) UpdateArtifactForOwner(_ context.Context, _, _, _ string, patch db.ArtifactUpdatePatch) (db.PublishedArtifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if patch.ExpectedRevision != s.revision {
		return db.PublishedArtifact{}, db.ErrArtifactRevisionConflict
	}
	s.revision++
	return db.PublishedArtifact{ArtifactID: "art", Revision: s.revision}, nil
}

func (s *concurrentPageStore) RestoreArtifactVersionForOwnerCred(_ context.Context, _, _, _ string, _ int, expectedRevision int64, _, _ string, maxVersions int, _ time.Time) (db.PublishedArtifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if expectedRevision != s.revision {
		return db.PublishedArtifact{}, db.ErrArtifactRevisionConflict
	}
	s.revision++
	s.restored++
	s.maxVersions = maxVersions
	return db.PublishedArtifact{ArtifactID: "art", Revision: s.revision}, nil
}

func TestOwnerPagesConcurrentUpdateAndRestoreOptimisticConcurrency(t *testing.T) {
	store := &concurrentPageStore{revision: 1}
	pages := NewOwnerPages(store, DraftOptions{MaxVersionsPerSite: 20})
	now := time.Now().UTC()
	const n = 12

	updateResults := make(chan error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := pages.Update(context.Background(), "issuer", "owner", "credential", "art", UpdateInput{ExpectedRevision: 1}, now)
			updateResults <- err
		}()
	}
	close(start)
	wg.Wait()
	close(updateResults)
	var updateWins, updateConflicts int
	for err := range updateResults {
		switch {
		case err == nil:
			updateWins++
		case errors.Is(err, db.ErrArtifactRevisionConflict):
			updateConflicts++
		default:
			t.Fatalf("unexpected update error: %v", err)
		}
	}
	if updateWins != 1 || updateConflicts != n-1 {
		t.Fatalf("updates: %d wins, %d conflicts", updateWins, updateConflicts)
	}

	restoreResults := make(chan error, n)
	start = make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := pages.Restore(context.Background(), "issuer", "owner", "credential", "art", 3, 2, now)
			restoreResults <- err
		}()
	}
	close(start)
	wg.Wait()
	close(restoreResults)
	var restoreWins, restoreConflicts int
	for err := range restoreResults {
		switch {
		case err == nil:
			restoreWins++
		case errors.Is(err, db.ErrArtifactRevisionConflict):
			restoreConflicts++
		default:
			t.Fatalf("unexpected restore error: %v", err)
		}
	}
	if restoreWins != 1 || restoreConflicts != n-1 {
		t.Fatalf("restores: %d wins, %d conflicts", restoreWins, restoreConflicts)
	}
	if store.restored != 1 || store.maxVersions != 20 {
		t.Fatalf("restore calls=%d maxVersions=%d", store.restored, store.maxVersions)
	}
}

type conflictDraftStore struct {
	OwnerDraftStore
	publish db.ArtifactPublishInput
}

func (s *conflictDraftStore) GetArtifactDraftForOwner(context.Context, string, string, string) (db.PublishedArtifactDraft, error) {
	return db.PublishedArtifactDraft{DraftID: "draft", SuggestedExpiryDays: 7}, nil
}

func (s *conflictDraftStore) PublishArtifactDraft(_ context.Context, in db.ArtifactPublishInput) (db.PublishedArtifact, error) {
	s.publish = in
	return db.PublishedArtifact{}, db.ErrArtifactRevisionConflict
}

func TestPublishDraftRevisionConflictPreservesInputAndReturnsNoURL(t *testing.T) {
	store := &conflictDraftStore{}
	opt := DraftOptions{
		MaxActivePerOwner:  10,
		MaxVersionsPerSite: 20,
		SealLink:           func(string) (string, error) { return "sealed", nil },
		PublicURL:          func(string) string { return "https://pages.example/s/raw/" },
	}
	_, art, url, err := PublishOwnerDraft(context.Background(), store, opt,
		"issuer", "owner", "credential", "draft", 7, " sha256-hex ", nil, false, time.Now().UTC())
	if !errors.Is(err, db.ErrArtifactRevisionConflict) {
		t.Fatalf("publish error = %v, want revision conflict", err)
	}
	if art.ArtifactID != "" || url != "" {
		t.Fatalf("failed publish returned art=%+v url=%q", art, url)
	}
	if store.publish.ExpectedRevision != 7 || store.publish.ContentSHA256 != " sha256-hex " {
		t.Fatalf("publish input changed: %+v", store.publish)
	}
}
