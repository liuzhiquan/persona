package savedplaces

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/kernel/seam"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/domainkit/defect"
)

// kernelPorts serves the registered routes on its mux and ignores the other ports, which these tests do not use.
type kernelPorts struct{ mux *http.ServeMux }

func (p kernelPorts) Install(r seam.Route)                           { r.Accept(p) }
func (p kernelPorts) VisitRoute(pattern string, fn http.HandlerFunc) { p.mux.HandleFunc(pattern, fn) }
func (kernelPorts) Full(*http.Request) bool                          { return true }
func (kernelPorts) Write(http.ResponseWriter, error, error)          {}
func (kernelPorts) Report(*http.Request, defect.Defect)              {}

// serve registers c through a seam registry, as assistant.New does, and serves its routes.
func serve(c *Component) http.Handler {
	mux := http.NewServeMux()
	p := kernelPorts{mux: mux}
	reg := seam.NewRegistry(p, p, p, p)
	reg.Register(c)
	reg.Seal()
	return mux
}

// served is the saved places' routes on b, behind a mux as the assistant serves them (the path's id included).
func served(b *platformtest.FakeBase) http.Handler {
	return serve(New(b.Store))
}

// placeDo sends one request to s, the routes, with role as its device's role ("" for full).
func placeDo(s http.Handler, role, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if role != "" {
		req.Header.Set(assistantwire.RoleHeader, role)
	}
	s.ServeHTTP(rec, req)
	return rec
}

func listedPlaces(t *testing.T, s http.Handler) []place {
	t.Helper()
	rec := placeDo(s, "", "GET", "/api/v1/assistant/places", "")
	var out struct{ Places []place }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	return out.Places
}

// The user adds, changes and deletes saved places from the app; names are unique, coordinates are checked and the
// radius gets the reminders' default and limits.
func TestPlaceRoutes(t *testing.T) {
	s := served(platformtest.NewBase(t))
	if rec := placeDo(s, "", "GET", "/api/v1/assistant/places", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"places":[]`) {
		t.Fatalf("none yet is an empty list: %d %s", rec.Code, rec.Body)
	}
	rec := placeDo(s, "", "POST", "/api/v1/assistant/places", `{"name":" 家 ","address":"1 Example Road","latitude":31.2304,"longitude":121.4737}`)
	var created struct{ Place place }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &created) != nil {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	home := created.Place
	if home.ID == "" || home.Name != "家" || home.RadiusMeters != placeRadiusDefault || home.CreatedAt.IsZero() {
		t.Fatalf("trimmed, with an id and the default radius: %+v", home)
	}
	rec = placeDo(s, "", "POST", "/api/v1/assistant/places", `{"name":"公司","latitude":31.24,"longitude":121.5,"radius_meters":5000}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"radius_meters":2000`) {
		t.Fatalf("a radius over the limit is clamped: %d %s", rec.Code, rec.Body)
	}
	for _, bad := range []struct{ body, why string }{
		{`{"name":"家","latitude":1,"longitude":1}`, "a name another place has"},
		{`{"name":"","latitude":1,"longitude":1}`, "no name"},
		{`{"name":"a\nb","latitude":1,"longitude":1}`, "a name on two lines"},
		{`{"name":"` + strings.Repeat("长", placeNameMax+1) + `","latitude":1,"longitude":1}`, "a name too long"},
		{`{"name":"x","latitude":91,"longitude":1}`, "a latitude off the Earth"},
		{`{"name":"x","latitude":1,"longitude":-181}`, "a longitude off the Earth"},
		{`{"name":"x","latitude":1}`, "no longitude"},
		{`{"name":"x"`, "broken JSON"},
	} {
		if rec := placeDo(s, "", "POST", "/api/v1/assistant/places", bad.body); rec.Code < 400 {
			t.Errorf("%s is refused: %d %s", bad.why, rec.Code, rec.Body)
		}
	}
	if rec := placeDo(s, "", "POST", "/api/v1/assistant/places", `{"name":"家","latitude":1,"longitude":1}`); rec.Code != 409 {
		t.Fatalf("the same name twice is a conflict: %d", rec.Code)
	}
	if got := listedPlaces(t, s); len(got) != 2 || got[0].Name != "家" || got[1].Name != "公司" {
		t.Fatalf("kept in the order added: %+v", got)
	}

	rec = placeDo(s, "", "PUT", "/api/v1/assistant/places/"+home.ID, `{"name":"家","address":"2 Example Road","latitude":31.2,"longitude":121.4,"radius_meters":50}`)
	var changed struct{ Place place }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &changed) != nil {
		t.Fatalf("change: %d %s", rec.Code, rec.Body)
	}
	if p := changed.Place; p.ID != home.ID || p.Address != "2 Example Road" || p.Latitude != 31.2 || p.RadiusMeters != placeRadiusMin ||
		!p.CreatedAt.Equal(home.CreatedAt) {
		t.Fatalf("changed in place, a small radius raised to the minimum: %+v", p)
	}
	if rec := placeDo(s, "", "PUT", "/api/v1/assistant/places/"+home.ID, `{"name":"公司","latitude":1,"longitude":1}`); rec.Code != 409 {
		t.Fatalf("renaming to another place's name is a conflict: %d", rec.Code)
	}
	if rec := placeDo(s, "", "PUT", "/api/v1/assistant/places/nope", `{"name":"x","latitude":1,"longitude":1}`); rec.Code != 404 {
		t.Fatalf("changing a place that is not there: %d", rec.Code)
	}

	for _, req := range [][3]string{{"POST", "/api/v1/assistant/places", `{"name":"x","latitude":1,"longitude":1}`},
		{"PUT", "/api/v1/assistant/places/" + home.ID, `{"name":"x","latitude":1,"longitude":1}`}, {"DELETE", "/api/v1/assistant/places/" + home.ID, ""}} {
		if rec := placeDo(s, "read", req[0], req[1], req[2]); rec.Code != 403 {
			t.Errorf("a read-only device cannot %s: %d", req[0], rec.Code)
		}
	}
	if rec := placeDo(s, "read", "GET", "/api/v1/assistant/places", ""); rec.Code != 200 {
		t.Fatalf("a read-only device sees them: %d", rec.Code)
	}

	if rec := placeDo(s, "", "DELETE", "/api/v1/assistant/places/"+home.ID, ""); rec.Code != 200 {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := placeDo(s, "", "DELETE", "/api/v1/assistant/places/"+home.ID, ""); rec.Code != 200 {
		t.Fatalf("deleting twice is fine: %d", rec.Code)
	}
	if got := listedPlaces(t, s); len(got) != 1 || got[0].Name != "公司" {
		t.Fatalf("after delete: %+v", got)
	}
}

func TestPlacesNeedADatabase(t *testing.T) {
	b := platformtest.NewBase(t)
	b.SetStore(nil)
	s := served(b)
	if rec := placeDo(s, "", "GET", "/api/v1/assistant/places", ""); rec.Code != 503 {
		t.Fatalf("list without a database: %d", rec.Code)
	}
	if rec := placeDo(s, "", "POST", "/api/v1/assistant/places", `{"name":"家","latitude":1,"longitude":1}`); rec.Code != 503 {
		t.Fatalf("add without a database: %d", rec.Code)
	}
}

func TestPlacesAreLimited(t *testing.T) {
	s := served(platformtest.NewBase(t))
	for i := range placesMax {
		body, _ := json.Marshal(map[string]any{"name": "p" + strings.Repeat("x", i%5) + string(rune('a'+i%26)) + string(rune('a'+i/26)), "latitude": 1, "longitude": 1})
		if rec := placeDo(s, "", "POST", "/api/v1/assistant/places", string(body)); rec.Code != 200 {
			t.Fatalf("place %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	if rec := placeDo(s, "", "POST", "/api/v1/assistant/places", `{"name":"one more","latitude":1,"longitude":1}`); rec.Code != 400 {
		t.Fatalf("past the limit: %d %s", rec.Code, rec.Body)
	}
}

// heldStore is the fake's store, counting the reads of the places and those made while the component's lock was free.
type heldStore struct {
	*platformtest.MemStore
	mu            *sync.Mutex
	reads, unheld int
}

func (s *heldStore) Setting(ctx context.Context, key string, out any) (bool, error) {
	if key == placesKey {
		s.reads++
		if s.mu.TryLock() {
			s.unheld++
			s.mu.Unlock()
		}
	}
	return s.MemStore.Setting(ctx, key, out)
}

// One component serializes every change through its own lock: each change reads, changes and writes the places while
// holding it, whether the caller is a route or a tool.
func TestChangesHoldTheLock(t *testing.T) {
	b := platformtest.NewBase(t)
	st := &heldStore{MemStore: b.MemStore()}
	b.SetStore(st)
	c := New(b.Store)
	st.mu = &c.mu
	ctx := t.Context()
	home, err := c.addPlace(ctx, place{Name: "home", Latitude: 1, Longitude: 1, RadiusMeters: placeRadiusDefault})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.updatePlace(ctx, home.ID, place{Name: "home", Latitude: 2, Longitude: 2, RadiusMeters: placeRadiusMin}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SaveTool(ctx, json.RawMessage(`{"name":"office","latitude":3,"longitude":3}`)); err != nil {
		t.Fatal(err)
	}
	if err := c.deletePlace(ctx, home.ID); err != nil {
		t.Fatal(err)
	}
	if st.reads != 4 || st.unheld != 0 {
		t.Fatalf("%d of %d changes read the places without holding the lock, want 0 of 4", st.unheld, st.reads)
	}
	if got := listedPlaces(t, serve(c)); len(got) != 1 || got[0].Name != "office" {
		t.Fatalf("after the four changes: %+v", got)
	}
}
