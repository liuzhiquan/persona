package rolepipeline

import (
	"errors"
	"net/http"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistant/requestrole"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

// ErrOff says the collaboration_roles Labs switch is off.
var ErrOff = errors.New("collaboration roles are off")

// WriteHTTPError writes the stable error code for a pipeline request failure.
func WriteHTTPError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrOff):
		apierr.WriteCode(w, http.StatusConflict, "collaboration_roles_off", err)
	case errors.Is(err, ErrNotFound):
		apierr.WriteCode(w, http.StatusNotFound, "pipeline_not_found", err)
	case errors.Is(err, ErrConflict):
		apierr.WriteCode(w, http.StatusConflict, "pipeline_conflict", err)
	case errors.Is(err, ErrInvalid):
		apierr.WriteCode(w, http.StatusBadRequest, "pipeline_invalid", err)
	default:
		apierr.Write(w, http.StatusServiceUnavailable, err)
	}
}

// DispatchDevice returns the originating device id for a personal-stage dispatch when the caller owns a full device.
func DispatchDevice(r *http.Request, sanitize func(string) string) string {
	if !requestrole.OwnFullDevice(r) {
		return ""
	}
	return sanitize(r.Header.Get(assistantwire.DeviceIDHeader))
}
