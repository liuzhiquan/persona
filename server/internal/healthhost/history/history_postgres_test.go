package history

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/dbpools/pooltest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Main(m)) }

func historyPostgresID(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// This runs against a fresh manager schema with no Health module and no plugin installation. The same read path
// therefore covers an omitted build, an uninstalled module and retained data: none of those states participates in
// the query. The db package's test separately asserts that the legacy strength read works with zero plugin rows.
func TestPostgresHistoryWithoutAnyInstallation(t *testing.T) {
	if os.Getenv(dbtest.Env) == "" {
		t.Skip(dbtest.Env + " not set")
	}
	url := pooltest.Migrated(t, db.ManagerSet, false)
	d, err := db.Open(t.Context(), url, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	ctx := t.Context()
	at := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	for i := 1; i <= 2; i++ {
		row := assistantwire.HealthIntakeRow{ID: historyPostgresID(fmt.Sprintf("intake-%d", i)), Kind: "water", Amount: 250, At: at}
		if _, _, err := d.HealthIntakeAdd(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	exerciseID := historyPostgresID("exercise")
	if _, _, err := d.HealthStrengthExerciseSave(ctx, assistantwire.StrengthExercise{ID: exerciseID, Name: "History press"}); err != nil {
		t.Fatal(err)
	}
	setID := historyPostgresID("set")
	otherSetID := historyPostgresID("set-other")
	if _, err := d.HealthStrengthSetAdd(ctx, []assistantwire.StrengthSet{
		{ID: setID, ExerciseID: exerciseID, Weight: 40, Reps: 10, At: at},
		{ID: otherSetID, ExerciseID: exerciseID, Weight: 35, Reps: 12, At: at.Add(time.Minute)},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.HealthStrengthSetUndo(ctx, setID); err != nil {
		t.Fatal(err)
	}
	samples := make([]assistantwire.HealthArchiveUploadSample, 0, 2)
	for i := 1; i <= 2; i++ {
		value := float64(60 + i)
		samples = append(samples, assistantwire.HealthArchiveUploadSample{
			UUID:  assistantwire.HealthArchiveSampleUUID(historyPostgresID(fmt.Sprintf("sample-%d", i))),
			Start: assistantwire.HealthArchiveAt(at), End: assistantwire.HealthArchiveAt(at),
			Value: &value, Unit: "count/min", Metadata: assistantwire.HealthArchiveMetadata(`{}`),
		})
	}
	batch := assistantwire.HealthArchiveBatch{
		V: 1, Batch: assistantwire.HealthArchiveBatchID(historyPostgresID("batch")),
		Stream:  assistantwire.HealthArchiveStream{Install: "history-stream"},
		Trigger: assistantwire.HealthArchiveTriggerForeground,
		Of:      "heart_rate", Class: assistantwire.HealthArchiveKindQuantity, Phase: assistantwire.HealthArchiveIncremental,
		Samples: samples,
	}
	if _, err := d.HealthArchiveWrite(ctx, batch, at); err != nil {
		t.Fatal(err)
	}

	mux := historyMux(d)
	for _, dataset := range []string{"intake", "strength", "samples"} {
		t.Run(dataset, func(t *testing.T) {
			path := "/api/v1/assistant/health/history/" + dataset
			first := historyRequest(mux, http.MethodGet, path+"?limit=1", "full")
			if first.Code != http.StatusOK {
				t.Fatalf("first page: %d %s", first.Code, first.Body)
			}
			var page pageBody[json.RawMessage]
			if err := json.Unmarshal(first.Body.Bytes(), &page); err != nil {
				t.Fatal(err)
			}
			if len(page.Changes) != 1 || !page.HasMore || page.Next == "" {
				t.Fatalf("first page: %+v", page)
			}
			second := historyRequest(mux, http.MethodGet, path+"?limit=1&after="+page.Next, "full")
			if second.Code != http.StatusOK {
				t.Fatalf("second page: %d %s", second.Code, second.Body)
			}
			if err := json.Unmarshal(second.Body.Bytes(), &page); err != nil || len(page.Changes) != 1 || page.HasMore {
				t.Fatalf("second page: %+v %v", page, err)
			}
			export := historyRequest(mux, http.MethodGet, path+"/export?limit=1", "full")
			if export.Code != http.StatusOK {
				t.Fatalf("export: %d %s", export.Code, export.Body)
			}
			lines := strings.Split(strings.TrimSpace(export.Body.String()), "\n")
			if len(lines) != 2 {
				t.Fatalf("export lines = %d, body %s", len(lines), export.Body)
			}
		})
	}
	if w := historyRequest(mux, http.MethodGet, "/api/v1/assistant/health/history/intake", "scoped"); w.Code != http.StatusForbidden {
		t.Fatalf("scoped credential read intake: %d %s", w.Code, w.Body)
	}
	if w := historyRequest(mux, http.MethodGet, "/api/v1/assistant/health/history/strength", "extension"); w.Code != http.StatusForbidden {
		t.Fatalf("extension read strength: %d %s", w.Code, w.Body)
	}
	for _, role := range []string{"scoped", "extension"} {
		if w := historyRequest(mux, http.MethodGet, "/api/v1/assistant/health/history/samples", role); w.Code != http.StatusOK {
			t.Fatalf("%s credential read samples: %d %s", role, w.Code, w.Body)
		}
	}
}
