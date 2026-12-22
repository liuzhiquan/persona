package artifactapp

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
)

type concurrentDraftSubmitStore struct {
	SubmitStore
	mu       sync.Mutex
	drafts   map[string]int64
	previews map[string]string
}

func (s *concurrentDraftSubmitStore) CreateArtifactDraft(_ context.Context, in db.ArtifactDraftInput, _ int) (db.PublishedArtifactDraft, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.drafts == nil {
		s.drafts = map[string]int64{}
	}
	revision := int64(len(s.drafts) + 1)
	id := fmt.Sprintf("draft-%d", revision)
	s.drafts[id] = revision
	return db.PublishedArtifactDraft{
		DraftID:             id,
		Revision:            revision,
		ContentSHA256:       in.ContentSHA256,
		Title:               in.Title,
		Summary:             in.Summary,
		NetworkLevel:        in.NetworkLevel,
		AllowDownloads:      in.AllowDownloads,
		SuggestedExpiryDays: in.SuggestedExpiryDays,
		FileCount:           in.FileCount,
		TotalBytes:          in.TotalBytes,
	}, nil
}

func (s *concurrentDraftSubmitStore) CreateArtifactPreview(_ context.Context, in db.PublishedArtifactPreview) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.previews == nil {
		s.previews = map[string]string{}
	}
	if _, exists := s.previews[in.TokenHash]; exists {
		return fmt.Errorf("duplicate preview token")
	}
	s.previews[in.TokenHash] = in.TargetID
	return nil
}

func TestSubmitDraftConcurrentCreatesIndependentDraftsAndPreviews(t *testing.T) {
	store := &concurrentDraftSubmitStore{}
	blobs := &Blobs{}
	now := time.Now().UTC()
	content := []byte("<!doctype html><title>concurrent drafts</title>")
	sha, err := blobs.Put(context.Background(), "", nil, content, 0, now)
	if err != nil {
		t.Fatalf("put blob: %v", err)
	}
	opt := DraftOptions{
		BundleLimits:             artifactrules.NewLimits(1<<20, 1<<20, 10),
		MaxPendingDraftsPerOwner: 100,
		MaxVersionsPerSite:       20,
		DefaultNetwork:           artifactrules.CSPStandard,
		ResolveOrigin: func(_, _, machineName, sessionTitle string) (string, string) {
			return machineName, sessionTitle
		},
		PreviewURL: func(rawToken string) string {
			return "https://pages.example/preview/" + rawToken
		},
	}
	params := assistantwire.ArtifactDraftSubmitParams{
		MachineID:      "machine",
		ConversationID: "conversation",
		Interactive:    true,
		Title:          "Concurrent draft",
		Files: []assistantwire.ArtifactFileEntry{{
			Path:        "index.html",
			SHA256:      sha,
			SizeBytes:   int64(len(content)),
			ContentType: "text/html; charset=utf-8",
		}},
	}

	const n = 32
	start := make(chan struct{})
	results := make(chan assistantwire.ArtifactDraftSubmitResult, n)
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			result, err := SubmitDraft(context.Background(), store, blobs, opt,
				"issuer", "owner", "manager", now, params)
			if err != nil {
				errs <- err
				return
			}
			results <- result
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Errorf("concurrent submit: %v", err)
	}

	ids := map[assistantwire.ArtifactDraftID]bool{}
	for result := range results {
		if result.Status != assistantwire.ArtifactSubmitPendingConfirmation {
			t.Errorf("status = %q, want pending confirmation", result.Status)
		}
		if result.DraftID == "" || result.Revision == 0 || result.PreviewURL == "" {
			t.Errorf("incomplete result: %+v", result)
		}
		if ids[result.DraftID] {
			t.Errorf("duplicate draft ID %q", result.DraftID)
		}
		ids[result.DraftID] = true
	}
	if len(ids) != n || len(store.drafts) != n || len(store.previews) != n {
		t.Fatalf("drafts=%d unique IDs=%d previews=%d, want %d each", len(store.drafts), len(ids), len(store.previews), n)
	}
}
