package platformtest

import (
	"encoding/json"
	"testing"
)

// JSON marshals v for a test, failing the test when v cannot be represented as JSON.
func JSON(t testing.TB, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
