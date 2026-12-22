package extmgr

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/kb"
)

// recordingUploadClassifier is implemented by the Assistant's recording Ports. It reports whether a PUT upload must
// use the legacy track/KB writer. The Manager only classifies; it never parses or stores recording business data.
type uploadOwnershipClassifier interface {
	ClassifyUpload(ctx context.Context, id string, body []byte) bool
}

// recordingHostRaw returns the current independent host provider, falling back to the legacy Capture for embedders
// that only supply that.
func (h *Manager) recordingHostRaw() any {
	if h == nil {
		return nil
	}
	if h.opts.RecordingBridge != nil {
		return h.opts.RecordingBridge()
	}
	if h.opts.RecordingCapture != nil {
		return h.opts.RecordingCapture()
	}
	return nil
}

func (h *Manager) uploadClassifier() uploadOwnershipClassifier {
	raw := h.recordingHostRaw()
	if classifier, ok := raw.(uploadOwnershipClassifier); ok {
		return classifier
	}
	if dedicated, ok := raw.(c5c2Provider); ok {
		if classifier, ok := dedicated.HostC5c2Port().(uploadOwnershipClassifier); ok {
			return classifier
		}
	}
	return nil
}

// classifyUploadOwnership applies the bounded ownership rules to a selected recording-extension PUT. The body is
// restored for the selected writer on a pass-through. A nil classifier keeps the historical extension behavior.
func (h *Manager) classifyUploadOwnership(r *http.Request, hp *hubExtension) (legacy bool, body []byte) {
	if hp == nil || hp.id != recordingExtensionID || r.Method != http.MethodPut {
		return false, nil
	}
	id := recordingUploadID(r.URL.EscapedPath())
	if id == "" || r.Body == nil {
		return false, nil
	}
	classifier := h.uploadClassifier()
	if classifier == nil {
		return false, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16<<20+1))
	if err != nil {
		return false, nil
	}
	r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw), r.Body))
	if decoded, err := url.PathUnescape(id); err == nil {
		id = decoded
	}
	return classifier.ClassifyUpload(r.Context(), id, raw), raw
}

// recordingUploadID extracts the single id segment of /api/v1/recordings/{id}. The resident day-audio setting never
// reaches this point because it is excluded from migratable routes.
func recordingUploadID(path string) string {
	const prefix = "/api/v1/recordings/"
	if !strings.HasPrefix(path, prefix) {
		return ""
	}
	id := strings.TrimPrefix(path, prefix)
	if id == "" || strings.ContainsAny(id, "/") {
		return ""
	}
	return id
}

// lockRecordingUploadForRequest acquires the process-wide first-upload gate for a recording PUT. The bool is false
// for other methods, literal resident routes and malformed/escaped ids, which need no ownership serialization.
func lockUploadForRequest(r *http.Request) (func(), bool) {
	if r.Method != http.MethodPut {
		return func() {}, false
	}
	id := recordingUploadID(r.URL.EscapedPath())
	if id == "" {
		return func() {}, false
	}
	if decoded, err := url.PathUnescape(id); err == nil {
		id = decoded
	}
	key := id
	if canonical, ok := kb.RecordingID(id); ok {
		key = canonical
	}
	return kb.LockRecordingUpload(key), true
}

// forwardRecordingUploadToAssistant replays a legacy-owned upload through the existing authenticated Assistant bus
// path. The caller holds the same process-wide first-upload gate the Assistant wrapper uses; the internal marker
// prevents a recursive lock. The response is replayed verbatim so the old status codes and fields (including lenient
// attendance/private handling) are preserved.
func (h *Manager) forwardRecordingUploadToAssistant(w http.ResponseWriter, r *http.Request, id string, body []byte) {
	header := map[string][]string{}
	if ct := r.Header.Get("Content-Type"); ct != "" {
		header["Content-Type"] = []string{ct}
	}
	principal := principalOf(r.Context())
	if principal.Role != "" {
		header[assistantwire.RoleHeader] = []string{principal.Role}
	}
	if principal.Extension != "" {
		header[assistantwire.ExtensionHeader] = []string{principal.Extension}
	}
	kb.MarkRecordingUploadLockHeld(header)
	path := r.URL.EscapedPath()
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	var out assistantwire.HTTPResponse
	err := h.callAssistant(r.Context(), assistantwire.MethodHTTP, assistantwire.HTTPRequest{
		Method: http.MethodPut, Path: path, Header: header, Body: body,
	}, &out)
	if err != nil {
		writeErrCode(w, http.StatusServiceUnavailable, assistantwire.CodeAssistantOffline, errAssistantOffline)
		return
	}
	for k, values := range out.Header {
		for _, value := range values {
			w.Header().Add(k, value)
		}
	}
	w.WriteHeader(out.Status)
	_, _ = w.Write(out.Body)
}
