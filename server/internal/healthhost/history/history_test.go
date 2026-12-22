package history

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

type fakeHistoryStore struct {
	intake   []assistantwire.HealthIntakeRow
	strength []assistantwire.HealthStrengthHistoryRow
	samples  []assistantwire.HealthArchiveSample
	fail     bool
}

func (f *fakeHistoryStore) HealthIntakeChanges(_ context.Context, after int64, limit int) ([]assistantwire.HealthIntakeRow, error) {
	if f.fail {
		return nil, errors.New("synthetic read failure")
	}
	return filterSeq(f.intake, after, limit, func(v assistantwire.HealthIntakeRow) int64 { return v.Seq }), nil
}

func (f *fakeHistoryStore) HealthStrengthHistory(_ context.Context, after int64, limit int) ([]assistantwire.HealthStrengthHistoryRow, error) {
	if f.fail {
		return nil, errors.New("synthetic read failure")
	}
	return filterSeq(f.strength, after, limit, func(v assistantwire.HealthStrengthHistoryRow) int64 { return v.Seq }), nil
}

func (f *fakeHistoryStore) HealthArchiveChanges(_ context.Context, after assistantwire.HealthArchiveSeq, limit int, types []assistantwire.HealthArchiveSampleType) (assistantwire.HealthArchiveChanges, error) {
	if f.fail {
		return assistantwire.HealthArchiveChanges{}, errors.New("synthetic read failure")
	}
	filtered := []assistantwire.HealthArchiveSample{}
	for _, sample := range f.samples {
		if int64(sample.Seq) <= int64(after) {
			continue
		}
		if len(types) > 0 && !containsType(types, sample.Of) {
			continue
		}
		filtered = append(filtered, sample)
	}
	high := int64(0)
	if len(f.samples) > 0 {
		high = int64(f.samples[len(f.samples)-1].Seq)
	}
	more := len(filtered) > limit
	if more {
		filtered = filtered[:limit]
	}
	next := high
	if more {
		next = int64(filtered[len(filtered)-1].Seq)
	}
	return assistantwire.HealthArchiveChanges{Changes: filtered, Next: fmt.Sprint(next), HasMore: more, HighWater: fmt.Sprint(high)}, nil
}

func filterSeq[T any](rows []T, after int64, limit int, seq func(T) int64) []T {
	out := []T{}
	for _, row := range rows {
		if seq(row) > after {
			out = append(out, row)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func containsType(types []assistantwire.HealthArchiveSampleType, of assistantwire.HealthArchiveSampleType) bool {
	for _, want := range types {
		if want == of {
			return true
		}
	}
	return false
}

func historyMux(store any) *http.ServeMux {
	mux := http.NewServeMux()
	Routes(func(pattern string, handler http.HandlerFunc) { mux.HandleFunc(pattern, handler) }, func() any { return store })
	return mux
}

func historyRequest(mux http.Handler, method, target, role string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if role != "" {
		req.Header.Set(assistantwire.RoleHeader, role)
	}
	if role == "extension" {
		req.Header.Set(assistantwire.ExtensionHeader, "health-reader")
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func TestHistoryDatasetRoles(t *testing.T) {
	st := &fakeHistoryStore{}
	mux := historyMux(st)
	for _, path := range []string{
		"/api/v1/assistant/health/history/intake",
		"/api/v1/assistant/health/history/intake/export",
		"/api/v1/assistant/health/history/strength",
		"/api/v1/assistant/health/history/strength/export",
	} {
		for _, tc := range []struct {
			role string
			want int
		}{{"", 200}, {"full", 200}, {"answer", 403}, {"readonly", 403}, {"scoped", 403}, {"extension", 403}} {
			if w := historyRequest(mux, http.MethodGet, path, tc.role); w.Code != tc.want {
				t.Errorf("%s role %q = %d, want %d: %s", path, tc.role, w.Code, tc.want, w.Body)
			}
		}
	}
	for _, path := range []string{
		"/api/v1/assistant/health/history/samples",
		"/api/v1/assistant/health/history/samples/export",
	} {
		for _, tc := range []struct {
			role string
			want int
		}{{"", 200}, {"full", 200}, {"scoped", 200}, {"extension", 200}, {"answer", 403}, {"readonly", 403}} {
			if w := historyRequest(mux, http.MethodGet, path, tc.role); w.Code != tc.want {
				t.Errorf("%s role %q = %d, want %d: %s", path, tc.role, w.Code, tc.want, w.Body)
			}
		}
	}
}

func TestHistoryPagesAndNDJSONExport(t *testing.T) {
	st := &fakeHistoryStore{}
	for i := int64(1); i <= 5; i++ {
		st.intake = append(st.intake, assistantwire.HealthIntakeRow{ID: fmt.Sprintf("id-%d", i), Seq: i})
		st.strength = append(st.strength, assistantwire.HealthStrengthHistoryRow{StrengthSet: assistantwire.StrengthSet{ID: fmt.Sprintf("set-%d", i), Seq: i}})
		st.samples = append(st.samples, assistantwire.HealthArchiveSample{UUID: assistantwire.HealthArchiveSampleUUID(fmt.Sprintf("sample-%d", i)), Seq: assistantwire.HealthArchiveSeq(i), Of: "heart_rate"})
	}
	mux := historyMux(st)
	for _, dataset := range []string{"intake", "strength", "samples"} {
		t.Run(dataset, func(t *testing.T) {
			path := "/api/v1/assistant/health/history/" + dataset
			w := historyRequest(mux, http.MethodGet, path+"?limit=2", "full")
			if w.Code != 200 {
				t.Fatalf("first page: %d %s", w.Code, w.Body)
			}
			var first pageBody[json.RawMessage]
			if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil {
				t.Fatal(err)
			}
			if len(first.Changes) != 2 || !first.HasMore || first.Next != "2" {
				t.Fatalf("first page: %+v", first)
			}
			w = historyRequest(mux, http.MethodGet, path+"?limit=2&after="+first.Next, "full")
			if w.Code != 200 {
				t.Fatalf("second page: %d %s", w.Code, w.Body)
			}
			var second pageBody[json.RawMessage]
			if err := json.Unmarshal(w.Body.Bytes(), &second); err != nil {
				t.Fatal(err)
			}
			if len(second.Changes) != 2 || !second.HasMore || second.Next != "4" {
				t.Fatalf("second page: %+v", second)
			}
			w = historyRequest(mux, http.MethodGet, path+"/export?limit=2", "full")
			if w.Code != 200 {
				t.Fatalf("export: %d %s", w.Code, w.Body)
			}
			if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/x-ndjson") {
				t.Fatalf("content type = %q", got)
			}
			if got := w.Header().Get("Content-Disposition"); !strings.Contains(got, "health-"+dataset+"-history.ndjson") {
				t.Fatalf("content disposition = %q", got)
			}
			lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
			if len(lines) != 5 {
				t.Fatalf("export lines = %d, body %s", len(lines), w.Body)
			}
			for i, line := range lines {
				var record struct {
					Seq int64 `json:"seq"`
				}
				if err := json.Unmarshal([]byte(line), &record); err != nil {
					t.Fatalf("line %d: %v", i+1, err)
				}
				if record.Seq != int64(i+1) {
					t.Fatalf("line %d has seq %d", i+1, record.Seq)
				}
			}
		})
	}
}

func TestStrengthWorkoutWindowIsOptionalTimeNotPointer(t *testing.T) {
	withoutWorkout, err := json.Marshal(assistantwire.HealthStrengthHistoryRow{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(withoutWorkout), "workout_start") || strings.Contains(string(withoutWorkout), "workout_end") {
		t.Fatalf("zero workout window must be omitted: %s", withoutWorkout)
	}
	at := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	withWorkout, err := json.Marshal(assistantwire.HealthStrengthHistoryRow{WorkoutStart: at, WorkoutEnd: at.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(withWorkout, &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"workout_start", "workout_end"} {
		if got := string(fields[name]); !strings.HasPrefix(got, `"2026-12-22T`) || strings.Contains(got, "null") {
			t.Fatalf("%s = %s in %s", name, got, withWorkout)
		}
	}
}

func TestHistoryRejectsBadQueriesAndMissingStore(t *testing.T) {
	mux := historyMux(&fakeHistoryStore{})
	for _, target := range []string{
		"/api/v1/assistant/health/history/intake?after=-1",
		"/api/v1/assistant/health/history/intake?after=x",
		"/api/v1/assistant/health/history/strength?limit=0",
		"/api/v1/assistant/health/history/strength?limit=1001",
		"/api/v1/assistant/health/history/samples?types=",
		"/api/v1/assistant/health/history/samples?types=not%20a%20type",
	} {
		if w := historyRequest(mux, http.MethodGet, target, "full"); w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400: %s", target, w.Code, w.Body)
		}
	}
	if w := historyRequest(historyMux(nil), http.MethodGet, "/api/v1/assistant/health/history/intake", "full"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing store = %d, want 503: %s", w.Code, w.Body)
	}
	failing := historyMux(&fakeHistoryStore{fail: true})
	if w := historyRequest(failing, http.MethodGet, "/api/v1/assistant/health/history/intake/export", "full"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("first export failure = %d, want 503: %s", w.Code, w.Body)
	}
}
