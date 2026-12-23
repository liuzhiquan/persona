package assistantwire

import (
	"net/http"
	"slices"
	"strings"

	"github.com/nwverse/persona/server/internal/extwire"
)

const coreKBRecordingDeleteRoute = "DELETE /api/v1/kb/recordings/{id}"

// coreRecordingMediaPaths are stored photos and shared meeting artifacts the knowledge base answers even with the
// recording module off (assistant/knowledge/kb_recording_media.go). ServeMux lets GET handlers answer HEAD too, but
// the delegation matcher matches methods exactly, so the reserved table names both.
var coreRecordingMediaPaths = []string{
	"/api/v1/recordings/{id}/photos",
	"/api/v1/recordings/{id}/photos/{n}",
	"/api/v1/recordings/{id}/artifacts",
	"/api/v1/recordings/{id}/artifacts/{n}",
}

func coreRecordingMediaRoutes(method string) []string {
	routes := make([]string, 0, len(coreRecordingMediaPaths))
	for _, path := range coreRecordingMediaPaths {
		routes = append(routes, method+" "+path)
	}
	return routes
}

var coreRecordingMediaGET = coreRecordingMediaRoutes(http.MethodGet)
var coreRecordingMediaHEAD = coreRecordingMediaRoutes(http.MethodHead)

// kbRecordingRoutes are the knowledge base's own routes for a stored recording (the assistant's
// kb_recording_routes.go): they answer with or without the recording module.
var kbRecordingRoutes = slices.Concat([]string{coreKBRecordingDeleteRoute}, coreRecordingMediaGET)

// CoreReservedRecordingReadRoutes stay with Core no matter what an extension declares under /recordings. The KB
// delete is reserved with them: it removes the stored knowledge record, not the module's phone recording.
var CoreReservedRecordingReadRoutes = slices.Concat(
	[]string{coreKBRecordingDeleteRoute},
	coreRecordingMediaGET,
	coreRecordingMediaHEAD,
)

// CoreReservedRecordingRoutes stay with the Manager no matter what an extension declares under /recordings. The KB
// delete removes the stored knowledge record; the three resident phone-sync entries share that authority or the
// Assistant's settings. The collection's trailing-slash form is matched explicitly (and by the same per-segment
// decoder as every other route).
var CoreReservedRecordingRoutes = slices.Concat(
	CoreReservedRecordingReadRoutes,
	residentRecordingRoutes,
)

// CoreReservedRecordingRoute says whether a request is one of the permanent recording routes.
func CoreReservedRecordingRoute(method, path string) bool {
	// Every reserved route is below a recordings segment; keep this guard cheap for unrelated Hub traffic.
	if !strings.Contains(path, "/recordings") {
		return false
	}
	// ServeMux's exact-root marker spells the collection's trailing slash. The route matcher compares path segments
	// and treats the empty final segment differently, so name this one form explicitly rather than letting the
	// trailing-slash subtree reserve every recording child.
	if method == http.MethodGet && path == "/api/v1/recordings/" {
		return true
	}
	routes := slices.DeleteFunc(slices.Clone(CoreReservedRecordingRoutes), func(route string) bool {
		return strings.Contains(route, "{$}")
	})
	return extwire.MatchRoutePatterns(routes, method, path)
}

// recordingAudioRoutes are the finished-part seal served by the recording module (meeting_audio.go). The all-day
// upload switch is in residentRecordingRoutes: the Assistant owns that setting even while the candidate is active.
var recordingAudioRoutes = []string{
	"POST /api/v1/recordings/{id}/audio/complete",
}

func init() {
	Routes = append(Routes, kbRecordingRoutes...)
	Routes = append(Routes, recordingAudioRoutes...)
}
