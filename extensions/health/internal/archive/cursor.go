package archive

import (
	"encoding/base64"
	"strings"
	"time"
)

// CursorAt returns the samples cursor after the sample at start with id.
func CursorAt(start time.Time, id SampleUUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(start.UTC().Format(time.RFC3339Nano) + "|" + string(id)))
}

// ParseCursor reads a cursor issued by CursorAt. Anything else is invalid.
func ParseCursor(cursor string) (time.Time, SampleUUID, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, "", false
	}
	at, id, ok := strings.Cut(string(raw), "|")
	parsed, err := time.Parse(time.RFC3339Nano, at)
	if !ok || err != nil || id == "" {
		return time.Time{}, "", false
	}
	return parsed.UTC(), SampleUUID(id), true
}
