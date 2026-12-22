package sessionlist

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWholeListKnowsTheWholeListMessageOnly(t *testing.T) {
	whole := SessionsMessage("m", 1, func(int) []byte { return []byte(`{"session_id":"s"}`) })
	var decoded map[string]any
	if err := json.Unmarshal(whole, &decoded); err != nil {
		t.Fatal(err)
	}
	reencoded, _ := json.Marshal(decoded) // an older app's projection: keys sorted
	for _, frame := range [][]byte{whole, reencoded} {
		if !WholeList(frame) {
			t.Fatalf("a whole list was not recognised: %s", frame)
		}
	}
	for _, frame := range []string{string(DeltaMessage("m", nil, []string{"s"})), `{"type":"sessions_list"}`, `{"type":"items"}`} {
		if WholeList([]byte(frame)) {
			t.Fatalf("not a whole list, but recognised as one: %s", frame)
		}
	}
}

// The warning says which row and which field make a list big, by key only: a value, or a key that is data, never shows.
func TestBiggestRowAndFieldNameKeysOnly(t *testing.T) {
	const secret = "PRIVATE_TEXT_DO_NOT_LOG"
	rows := []json.RawMessage{}
	for _, row := range []map[string]any{
		{"session_id": "s-1", "last_text": secret},
		{"session_id": "s-big", "title": secret, "meta": map[string]any{"small": 1, "plan": map[string]any{"steps": strings.Repeat("y", 4000)}}},
		{"session_id": "s-3", "files": map[string]any{"/Users/someone/" + secret + ".txt": strings.Repeat("z", 3000)}},
	} {
		raw, _ := json.Marshal(row)
		rows = append(rows, raw)
	}
	i, session := BiggestRow(rows)
	path, size := BiggestField(rows[i])
	if i != 1 || session != "s-big" || path != "meta.plan.steps" || size != 4002 {
		t.Fatalf("biggest row %d %q, field %q %d bytes", i, session, path, size)
	}
	if path, size = BiggestField(rows[2]); path != "files.*" || size != 3002 || strings.Contains(path, secret) {
		t.Fatalf("a data key must show as *: %q %d", path, size)
	}
	if path, _ = BiggestField(rows[0]); path != "last_text" {
		t.Fatalf("a flat row names its biggest field: %q", path)
	}
	if i, session = BiggestRow(nil); i != -1 || session != "" {
		t.Fatalf("no rows: %d %q", i, session)
	}
	if path, size = BiggestField(nil); path != "" || size != 0 {
		t.Fatalf("no row: %q %d", path, size)
	}
}
