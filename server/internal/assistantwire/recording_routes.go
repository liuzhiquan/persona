package assistantwire

import (
	"slices"
	"strings"

	"github.com/nwverse/persona/server/internal/extwire"
)

// RecordingAudioSocketRoute is the phone's live audio WebSocket. It is a socket route and a business route the
// recording module may serve once it declares the method and path.
const RecordingAudioSocketRoute = "GET /api/v1/recordings/{id}/audio"

// The meeting conversation writes whose Hub operation receipt is derived from the body's id.
const (
	RecordingJustMeRoute   = "POST /api/v1/recordings/{id}/just-me"
	RecordingFollowupRoute = "POST /api/v1/recordings/{id}/followup"
)

// residentRecordingRoutes are the phone sync entries the Manager owns while the recording feature is enabled. They
// stay in the public relay routes but are never transferred to a candidate extension: deletion and the collection
// projection read the Manager/KB authority, and the day-audio switch is Assistant settings. The trailing-slash
// registration is a distinct ServeMux pattern; route matching treats both forms as the same resident resource.
var residentRecordingRoutes = []string{
	"DELETE /api/v1/recordings/{id}",
	"GET /api/v1/recordings",
	"GET /api/v1/recordings/{$}",
	"PUT /api/v1/recordings/day-audio-upload",
}

// residentRecordingRelayRoutes are the resident entries the Hub relays.
var residentRecordingRelayRoutes = residentRecordingRoutes

// recordingBusinessRoutes are the recording module's own app API (the phone's meeting and photo writes).
// The knowledge base's stored-media reads and residentRecordingRoutes are not here: Core keeps them.
var recordingBusinessRoutes = []string{
	// The phone's uploads (kb_recordings.go there, docs/protocol/protocol.md "Recording sync").
	"PUT /api/v1/recordings/{id}",
	"POST /api/v1/recordings/{id}/minutes",
	"POST /api/v1/recordings/{id}/minutes/todos",
	// The owner's name from the web (#8877).
	"PUT /api/v1/recordings/{id}/title",
	// All-day recordings' appends (kb_day.go there, #4741).
	"POST /api/v1/recordings/{id}/segments",
	// Attending a meeting (meeting_live.go there, docs/assistant/meeting-minutes.md "Attending a meeting").
	"POST /api/v1/recordings/{id}/live",
	"GET /api/v1/recordings/{id}/live",
	"POST /api/v1/recordings/{id}/ask",
	// The meeting conversation (meeting_room.go there, docs/assistant/meeting-minutes.md "Meeting conversation (#3862)").
	"PUT /api/v1/recordings/{id}/private",
	RecordingJustMeRoute,
	RecordingFollowupRoute,
	// A meeting handed to an Agent after it (meeting_handoff.go there, #8852).
	"POST /api/v1/recordings/{id}/handoff",
	// Its photo writes (the read-only GETs are the knowledge base's own, kb_recordings.go).
	"POST /api/v1/recordings/{id}/photos",
	"DELETE /api/v1/recordings/{id}/photos/{n}",
	// Hub transcription's gap uploads (meeting_transcribe.go there, "Phase 5: hub transcription"); its audio socket
	// is RecordingAudioSocketRoute.
	"PUT /api/v1/recordings/{id}/audio",
}

func init() {
	Routes = append(Routes, recordingBusinessRoutes...)
	Routes = append(Routes, residentRecordingRelayRoutes...)
}

// MigratableRecordingRoutes are the recording business routes an extension may take over by declaring the same
// method and path. They never include the knowledge base's reserved history reads.
var MigratableRecordingRoutes = slices.Concat(
	recordingBusinessRoutes,
	recordingAudioRoutes,
	recordingSpeakerRoutes,
	recordingStopRoutes,
	[]string{RecordingAudioSocketRoute},
)

// MigratableRecordingRoute says whether a request is one of the recording module's transferable routes. A resident
// route (CoreReservedRecordingRoute) never is, though a business pattern such as PUT /{id} also matches its path.
func MigratableRecordingRoute(method, path string) bool {
	return !CoreReservedRecordingRoute(method, path) && extwire.MatchRoutePatterns(MigratableRecordingRoutes, method, path)
}

// literalRecordingRoutes are the transferable Core routes with no path parameter. The table is derived from the
// canonical route list so a future literal recording route cannot silently become capturable by a wildcard.
var literalRecordingRoutes = func() []string {
	var out []string
	for _, route := range MigratableRecordingRoutes {
		_, path, ok := strings.Cut(route, " ")
		if ok && !strings.ContainsAny(path, "{}") {
			out = append(out, route)
		}
	}
	return out
}()

// CoreLiteralRecordingRoute says whether a request is one of the recording module's literal routes, such as
// PUT /api/v1/recordings/day-audio-upload. ServeMux gives that registration priority over PUT /{id}; delegation must
// preserve the same specificity.
func CoreLiteralRecordingRoute(method, path string) bool {
	return extwire.MatchRoutePatterns(literalRecordingRoutes, method, path)
}

// MeetingReceiptRoute returns the declared meeting-conversation route matching an escaped request path. Matching is
// per decoded segment, so an escaped recording id remains one path segment during extension API delegation.
func MeetingReceiptRoute(method, path string) (string, bool) {
	for _, route := range []string{RecordingJustMeRoute, RecordingFollowupRoute} {
		if extwire.MatchRoutePatterns([]string{route}, method, path) {
			return route, true
		}
	}
	return "", false
}

// RecordingRouteDelegable says whether one API contribution may take a matched recording request. A narrowed item
// must name a literal Core route exactly: PUT /{id} does not explicitly delegate PUT /day-audio-upload. An item with
// no routes keeps the legacy whole-prefix behavior.
func RecordingRouteDelegable(prefix string, routes []string, method, path string) bool {
	if CoreReservedRecordingRoute(method, path) {
		return false
	}
	if len(routes) == 0 || !CoreLiteralRecordingRoute(method, path) {
		return true
	}
	// A wildcard declaration cannot explicitly take a Core literal route. Match the remaining literal declarations
	// through the same per-segment decoder as CoreLiteralRecordingRoute; comparing raw request text would let an
	// encoded spelling bypass this gate and fall through to a wildcard route.
	literals := make([]string, 0, len(routes))
	for _, route := range routes {
		_, declaredPath, ok := strings.Cut(route, " ")
		if ok && !strings.ContainsAny(declaredPath, "{}") {
			literals = append(literals, route)
		}
	}
	if len(literals) == 0 {
		return false
	}
	return (extwire.APIPrefix{Prefix: prefix, Routes: literals}).MatchesRoute(method, path)
}
