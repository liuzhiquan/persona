package extwire

import "testing"

// The sample scope must open raw samples alone. A dataset parameter cannot widen it because intake and strength use
// different registered patterns that deliberately have no extension scope.
func TestHealthHistoryScopesStayOnTheirDatasets(t *testing.T) {
	for _, route := range []string{
		"GET /api/v1/assistant/health/history/samples",
		"GET /api/v1/assistant/health/history/samples/export",
	} {
		if got := RouteScopes[route]; got != ScopeHealthArchiveRead {
			t.Errorf("%s scope = %q, want %q", route, got, ScopeHealthArchiveRead)
		}
	}
	for _, route := range []string{
		"GET /api/v1/assistant/health/history/intake",
		"GET /api/v1/assistant/health/history/intake/export",
		"GET /api/v1/assistant/health/history/strength",
		"GET /api/v1/assistant/health/history/strength/export",
	} {
		if got, ok := RouteScopes[route]; ok {
			t.Errorf("%s must stay full-credential-only, got scope %q", route, got)
		}
	}
}
