package assistant

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/savedplaces"
)

func placeDo(s *Service, role, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if role != "" {
		req.Header.Set(RoleHeader, role)
	}
	s.ServeHTTP(rec, req)
	return rec
}

type listedPlace struct {
	Address      string  `json:"address"`
	Latitude     float64 `json:"latitude"`
	RadiusMeters int     `json:"radius_meters"`
}

func listedPlaces(t *testing.T, s *Service) []listedPlace {
	t.Helper()
	rec := placeDo(s, "", "GET", "/api/v1/assistant/places", "")
	var out struct{ Places []listedPlace }
	placeRequire(t, rec.Code == 200 && json.Unmarshal(rec.Body.Bytes(), &out) == nil, "list: %d %s", rec.Code, rec.Body)
	return out.Places
}

func placeRequire(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Fatalf(format, args...)
	}
}

func TestPlacesNeedADatabase(t *testing.T) {
	s := newStorelessService(t, newFakeHub())
	_, err := runTool(s, "c1", "list_places", map[string]any{})
	placeRequire(t, err != nil, "list_places without a database says so")
}

// Routes and tools share the assembly's one component, so concurrent writes survive on its lock.
func TestSavedPlacesShareRoutesAndTools(t *testing.T) {
	s := newTestService(t, newFakeHub())
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			body, _ := json.Marshal(map[string]any{"name": fmt.Sprintf("route-%d", i), "address": "route", "latitude": 1, "longitude": 1})
			placeDo(s, "", "POST", "/api/v1/assistant/places", string(body))
		})
		wg.Go(func() {
			runTool(s, "c1", "save_place", map[string]any{"name": fmt.Sprintf("tool-%d", i), "address": "tool", "latitude": 1, "longitude": 1})
		})
	}
	wg.Wait()
	got := listedPlaces(t, s)
	routes, tools := len(slices.DeleteFunc(slices.Clone(got), func(p listedPlace) bool { return p.Address != "route" })), len(slices.DeleteFunc(slices.Clone(got), func(p listedPlace) bool { return p.Address != "tool" }))
	placeRequire(t, routes == 8 && tools == 8, "%d route and %d tool places survived, want 8 each", routes, tools)
}

func TestPlacesAreLimited(t *testing.T) {
	s := newTestService(t, newFakeHub())
	for i := range savedplaces.MaxPlacesForTest {
		body, _ := json.Marshal(map[string]any{"name": "p" + strings.Repeat("x", i%5) + string(rune('a'+i%26)) + string(rune('a'+i/26)), "latitude": 1, "longitude": 1})
		rec := placeDo(s, "", "POST", "/api/v1/assistant/places", string(body))
		placeRequire(t, rec.Code == 200, "place %d: %d %s", i, rec.Code, rec.Body)
	}
	_, err := runTool(s, "c1", "save_place", map[string]any{"name": "one more", "latitude": 1, "longitude": 1})
	placeRequire(t, err != nil, "save_place past the limit is refused")
}

func TestPlaceTools(t *testing.T) {
	s := newTestService(t, newFakeHub())
	out, err := runTool(s, "c1", "list_places", map[string]any{})
	placeRequire(t, err == nil && strings.Contains(out, "No saved places") && strings.Contains(out, "save_place"), "none yet: %q %v", out, err)
	out, err = runTool(s, "c1", "save_place", map[string]any{"name": "公司", "address": "3 Example Road", "latitude": 31.24, "longitude": 121.5})
	placeRequire(t, err == nil && strings.HasPrefix(out, "Saved") && strings.Contains(out, "radius 150 m"), "save: %q %v", out, err)
	out, err = runTool(s, "c1", "save_place", map[string]any{"name": " 公司 ", "latitude": 31.25, "longitude": 121.51, "radius_meters": 300})
	placeRequire(t, err == nil && strings.HasPrefix(out, "Changed"), "the same name changes it: %q %v", out, err)
	got := listedPlaces(t, s)
	placeRequire(t, len(got) == 1 && got[0].Latitude == 31.25 && got[0].RadiusMeters == 300 && got[0].Address == "", "one place, as last saved: %+v", got)
	out, err = runTool(s, "c1", "list_places", map[string]any{})
	var listed struct{ Places []map[string]any }
	placeRequire(t, err == nil && json.Unmarshal([]byte(out), &listed) == nil && len(listed.Places) == 1 && listed.Places[0]["name"] == "公司" &&
		listed.Places[0]["latitude"] == 31.25 && listed.Places[0]["radius_meters"] == float64(300) && listed.Places[0]["created_at"] == nil,
		"listed for the model, without the times: %q %v", out, err)
	_, err = runTool(s, "c1", "save_place", map[string]any{"name": "家"})
	placeRequire(t, err != nil && strings.Contains(err.Error(), "latitude"), "no coordinates is refused, in English: %v", err)
}
