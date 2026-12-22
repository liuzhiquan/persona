package artifactapp

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

func TestPendingConcurrentBindCancelAndTake(t *testing.T) {
	var pending Pending
	now := time.Now().UTC()
	const n = 40
	start := make(chan struct{})
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			op, err := pending.StageSet(now, n*2, "issuer", "owner", "manager",
				db.PublishedArtifact{ArtifactID: "art"}, assistantwire.ArtifactStateCaller{},
				fmt.Sprintf("key-%d", i), []byte(`{"v":1}`), nil)
			if err != nil {
				errs <- fmt.Errorf("stage %d: %w", i, err)
				return
			}
			interaction := fmt.Sprintf("interaction-%d", i)
			if err := pending.Bind(now, "issuer", "manager", op.pendingID, interaction, "question", "Confirm", "Decline"); err != nil {
				errs <- fmt.Errorf("bind %d: %w", i, err)
				return
			}
			if !pending.HasInteraction(now, "issuer", "manager", interaction) {
				errs <- fmt.Errorf("interaction %d missing", i)
				return
			}
			if _, ok := pending.Peek(now, "issuer", interaction); !ok {
				errs <- fmt.Errorf("peek %d missing", i)
				return
			}
			if i%2 == 0 {
				pending.CancelByInteraction("manager", interaction)
				if pending.HasInteraction(now, "issuer", "manager", interaction) {
					errs <- fmt.Errorf("cancel %d left interaction index", i)
				}
				return
			}
			taken, ok := pending.Take(now, "issuer", interaction, op.pendingID)
			if !ok || taken.PendingID() != op.pendingID {
				errs <- fmt.Errorf("take %d failed", i)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	pending.mu.Lock()
	defer pending.mu.Unlock()
	if len(pending.ops) != 0 || len(pending.byInteraction) != 0 {
		t.Fatalf("dual index leaked: %d operations, %d interactions", len(pending.ops), len(pending.byInteraction))
	}
}
