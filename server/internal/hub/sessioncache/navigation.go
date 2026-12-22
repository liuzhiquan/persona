package sessioncache

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/nwverse/persona/server/internal/proto"
)

// Navigation phase values for NavigationQuery.Phase. They are untyped ints (this library has no named-primitive
// budget); the hub only compares them with these constants.
const (
	// NavigationNone is an ordinary items read: no preview/around_seq view was asked for.
	NavigationNone = iota
	// NavigationInvalid rejects the request before the hub reads from the node.
	NavigationInvalid
	// NavigationPreview asks for the inputs a preview references.
	NavigationPreview
	// NavigationWindow asks for a sequence window around one item.
	NavigationWindow
)

// navigationQuery is the validated first phase: the selected view and its history filter. The fields are exported
// through the alias, as with the other library request records.
type navigationQuery struct {
	Phase   int
	History string
}

// NavigationQuery is the exported alias the hub root names.
type NavigationQuery = navigationQuery

// ParseNavigationQuery applies the navigation-only query rules that run before the hub starts a node read. queryErr
// is the ordinary items parser's error: a malformed ordinary parameter is still this handler's bad request only when
// the raw query names a navigation key. The caller keeps the later preview/window value checks after its response
// headers and telemetry, exactly as the handler always ordered them.
func ParseNavigationQuery(q url.Values, rawQuery string, queryErr error) NavigationQuery {
	if queryErr != nil && HasNavigationQuery(rawQuery) {
		return NavigationQuery{Phase: NavigationInvalid}
	}
	preview, around := q.Has("preview"), q.Has("around_seq")
	badHighlights := q.Has("highlights") && (len(q["highlights"]) != 1 || q.Get("highlights") != "1" ||
		(!preview && (len(q["user_inputs"]) != 1 || q.Get("user_inputs") != "1")))
	if q.Has("meta_only") && (len(q["meta_only"]) != 1 || q.Get("meta_only") != "1" ||
		len(q["user_inputs"]) != 1 || q.Get("user_inputs") != "1") ||
		badHighlights || q.Has("radius") && !around || preview && around {
		return NavigationQuery{Phase: NavigationInvalid}
	}
	if !preview && !around {
		return NavigationQuery{Phase: NavigationNone}
	}
	for _, key := range []string{"user_inputs", "meta_only", "before_seq", "after_seq", "from_seq", "through_seq", "limit", "turns", "strict", "fold_work", "fold_background", "timeline_meta", "fold_classes"} {
		if q.Has(key) {
			return NavigationQuery{Phase: NavigationInvalid}
		}
	}
	if around && q.Has("highlights") {
		return NavigationQuery{Phase: NavigationInvalid}
	}
	history := q.Get("history")
	if len(q["history"]) > 1 || (q.Has("history") && history == "") || len(history) > proto.MaxNavigationHistory {
		return NavigationQuery{Phase: NavigationInvalid}
	}
	if preview {
		return NavigationQuery{Phase: NavigationPreview, History: history}
	}
	return NavigationQuery{Phase: NavigationWindow, History: history}
}

// BuildInputPreview parses and validates one preview request's positions. It runs after the hub has marked the read
// like a navigation request; false means bad_request.
func BuildInputPreview(q url.Values, sid, history string) (proto.InputPreviewRequest, bool) {
	p := proto.InputPreviewRequest{SessionID: proto.NavigationSessionID(sid), History: history, Highlights: q.Get("highlights") == "1"}
	if len(q["preview"]) > proto.MaxInputPreviews {
		return p, false
	}
	for _, value := range q["preview"] {
		seq, id, _ := strings.Cut(value, ":")
		p.Positions = append(p.Positions, proto.UserInputRef{Seq: NavigationNumber(seq), ID: proto.UserInputItemID(id)})
	}
	return p, p.Valid()
}

// BuildItemsWindow parses and validates an around_seq window. target is the sequence the caller centers on.
func BuildItemsWindow(q url.Values, sid, history string) (p proto.ItemsWindowRequest, target int, ok bool) {
	seq, radius := NavigationNumber(q.Get("around_seq")), proto.DefaultWindowRadius
	if q.Has("radius") {
		radius = NavigationNumber(q.Get("radius"))
	}
	if len(q["around_seq"]) != 1 || seq < 1 || seq > proto.MaxNavigationSeq ||
		len(q["radius"]) > 1 || radius < 0 || radius > proto.MaxWindowRadius {
		return p, 0, false
	}
	p = proto.ItemsWindowRequest{SessionID: proto.NavigationSessionID(sid), History: history,
		FromSeq: max(1, seq-radius), ThroughSeq: seq + min(radius, proto.MaxNavigationSeq-seq)}
	return p, seq, true
}

// HasNavigationQuery reports whether the raw query names one of the navigation-only keys. It inspects the raw form
// because the ordinary items parser may have failed before url.Values was complete.
func HasNavigationQuery(raw string) bool {
	for part := range strings.SplitSeq(raw, "&") {
		key, _, _ := strings.Cut(part, "=")
		key, _ = url.QueryUnescape(key)
		switch key {
		case "meta_only", "highlights", "preview", "around_seq", "radius":
			return true
		}
	}
	return false
}

// NavigationNumber parses a non-negative sequence/radius integer, returning -1 for anything outside int31.
func NavigationNumber(s string) int {
	n, err := strconv.ParseUint(s, 10, 31)
	if err != nil {
		return -1
	}
	return int(n)
}
