package httpauth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	recoveryops "github.com/nwverse/persona/server/internal/operations/recovery"
)

func TestWriteRecoveryErrorMapsFailuresWithoutLeakingDetails(t *testing.T) {
	const secret = "postgres://synthetic:secret@example.test/private?password=secret"
	tests := []struct {
		name   string
		err    error
		status int
	}{
		{name: "invalid bundle id", err: recoveryops.ErrInvalidBundleID, status: http.StatusBadRequest},
		{name: "busy", err: recoveryops.ErrBusy, status: http.StatusConflict},
		{name: "bundle not found", err: recoveryops.ErrBundleNotFound, status: http.StatusNotFound},
		{name: "operational details stay hidden", err: errors.New(secret), status: http.StatusServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			writeRecoveryError(w, tt.err)
			if w.Code != tt.status {
				t.Fatalf("status = %d, want %d; body %s", w.Code, tt.status, w.Body.String())
			}
			if strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "example.test") {
				t.Fatalf("recovery error leaked operational details: %s", w.Body.String())
			}
		})
	}
}
