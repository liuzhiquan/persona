package infoaccess

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// The space write boundary keeps the user's full device and an identified extension token, and refuses a scoped or
// answer-only role before any space route changes state. The hub separately enforces the spaces scope.
func TestSpacesWriter(t *testing.T) {
	cases := []struct {
		name       string
		role, ext  string
		want       bool
		wantStatus int
	}{
		{name: "full device", role: "full", want: true},
		{name: "test request without a role", want: true},
		{name: "identified extension", role: roleExtension, ext: "ext-1", want: true},
		{name: "extension role without an identity", role: roleExtension, wantStatus: http.StatusForbidden},
		{name: "readonly", role: "readonly", ext: "ext-1", wantStatus: http.StatusForbidden},
		{name: "answer only watch", role: "watch", wantStatus: http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPut, "/api/v1/assistant/tracks/space", nil)
			if tc.role != "" {
				r.Header.Set(assistantwire.RoleHeader, tc.role)
			}
			if tc.ext != "" {
				r.Header.Set(assistantwire.ExtensionHeader, tc.ext)
			}
			w := httptest.NewRecorder()
			if got := SpacesWriter(w, r); got != tc.want {
				t.Fatalf("SpacesWriter = %v, want %v (status %d)", got, tc.want, w.Code)
			}
			if !tc.want && w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", w.Code, tc.wantStatus)
			}
			if tc.want && w.Body.Len() != 0 {
				t.Fatalf("allowed request wrote an error: %s", w.Body.String())
			}
		})
	}
}
