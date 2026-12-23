package extwire

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// ValidDeviceRelayChannel matches ^[a-z0-9][a-z0-9_-]{0,31}$.
func ValidDeviceRelayChannel(s string) bool {
	if len(s) == 0 || len(s) > 32 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || (i > 0 && (c == '_' || c == '-'))
		if !ok {
			return false
		}
	}
	return true
}

// NormalizeDeviceRelayObject accepts only a JSON object within maxBytes. Empty or null becomes {} when defaultEmpty.
func NormalizeDeviceRelayObject(raw json.RawMessage, maxBytes int, defaultEmpty bool) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		if defaultEmpty {
			return json.RawMessage("{}"), nil
		}
		return nil, nil
	}
	if len(trimmed) > maxBytes {
		return nil, errors.New("JSON object exceeds size limit")
	}
	if trimmed[0] != '{' {
		return nil, errors.New("must be a JSON object")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, err
	}
	return bytes.Clone(trimmed), nil
}

// DecodeStrictDeviceRelayJSON decodes one JSON object and rejects unknown fields and trailing data.
func DecodeStrictDeviceRelayJSON(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return errors.New("params must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}
