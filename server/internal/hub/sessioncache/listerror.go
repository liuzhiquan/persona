package sessioncache

import (
	"errors"
	"net/http"

	"github.com/nwverse/persona/server/internal/sessionlist"
)

// ListErrorVerdict maps a session-list query error to its HTTP status and stable error code. Unknown errors are the
// ordinary malformed query; an expired cursor or frozen revision conflicts with what the client holds. The hub root
// only adds the localized message and writes the response.
func ListErrorVerdict(err error) (code string, status int) {
	code, status = "invalid_query", http.StatusBadRequest
	var typed *sessionlist.Error
	if errors.As(err, &typed) {
		code = typed.Code
		if code == "cursor_expired" || code == "revision_expired" {
			status = http.StatusConflict
		}
	}
	return code, status
}

// CatalogAsked reports whether the request asks for the catalog projection. sessionlist.Parse has already validated
// the selector as a boolean on this path, so only the true spellings select it.
func CatalogAsked(value string) bool {
	return value == "1" || value == "true"
}
