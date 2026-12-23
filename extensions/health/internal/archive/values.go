package archive

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"
)

// TimeLayout is how an archive instant is written: UTC with milliseconds.
const TimeLayout = "2006-01-02T15:04:05.000Z07:00"

// Time is an archive instant. Its zero value means no time and is written as
// null (or omitted with omitzero).
type Time time.Time

// At returns t as an archive time in UTC.
func At(t time.Time) Time {
	if t.IsZero() {
		return Time{}
	}
	return Time(t.UTC())
}

// Time returns the instant.
func (t Time) Time() time.Time { return time.Time(t) }

// IsZero reports whether t means no time.
func (t Time) IsZero() bool { return time.Time(t).IsZero() }

// MarshalJSON writes the UTC instant with milliseconds, or null.
func (t Time) MarshalJSON() ([]byte, error) {
	if t.IsZero() {
		return []byte("null"), nil
	}
	return json.Marshal(time.Time(t).UTC().Format(TimeLayout))
}

// UnmarshalJSON reads any RFC 3339 instant, or null, and keeps it in UTC.
func (t *Time) UnmarshalJSON(b []byte) error {
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		*t = Time{}
		return nil
	}
	var raw string
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return err
	}
	*t = At(parsed)
	return nil
}

// Metadata is a HealthKit metadata dictionary exactly as supplied. An empty
// value marshals as {}.
type Metadata []byte

// MarshalJSON writes the stored object; no metadata is {}.
func (m Metadata) MarshalJSON() ([]byte, error) {
	if len(m) == 0 {
		return []byte("{}"), nil
	}
	return m, nil
}

// UnmarshalJSON keeps a JSON object verbatim; null means none.
func (m *Metadata) UnmarshalJSON(b []byte) error {
	raw, err := rawObject(b)
	*m = raw
	return err
}

// Extra is a sample class's own properties, as a JSON object. An empty value
// marshals as null.
type Extra []byte

// MarshalJSON writes the stored object; no extra is null.
func (e Extra) MarshalJSON() ([]byte, error) {
	if len(e) == 0 {
		return []byte("null"), nil
	}
	return e, nil
}

// UnmarshalJSON keeps a JSON object verbatim; null means none.
func (e *Extra) UnmarshalJSON(b []byte) error {
	raw, err := rawObject(b)
	*e = raw
	return err
}

var errNotObject = errors.New("health archive: expected a JSON object or null")

// rawObject validates and compacts a JSON object while preserving its key
// order, number spelling and values. null is the empty representation.
func rawObject(b []byte) ([]byte, error) {
	b = bytes.TrimSpace(b)
	if bytes.Equal(b, []byte("null")) {
		return nil, nil
	}
	if len(b) == 0 || b[0] != '{' || !json.Valid(b) {
		return nil, errNotObject
	}
	var out bytes.Buffer
	if err := json.Compact(&out, b); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// validStoredObject reports whether raw is absent or a JSON object.
func validStoredObject(raw []byte) bool {
	if len(bytes.TrimSpace(raw)) == 0 {
		return true
	}
	_, err := rawObject(raw)
	return err == nil
}

// canonicalObject compacts a validated object. An absent value stays absent;
// an explicit null also becomes absent, matching the wire types' decoders.
func canonicalObject(raw []byte) []byte {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	compacted, err := rawObject(raw)
	if err != nil {
		return append([]byte(nil), raw...)
	}
	return compacted
}
