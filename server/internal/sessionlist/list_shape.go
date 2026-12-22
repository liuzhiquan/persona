package sessionlist

import (
	"bytes"
	"encoding/json"
	"strings"
)

// wholeListEnd ends every whole-list message: SessionsMessage writes "type" last, and the same message re-encoded
// for an older app or a scoped socket has its keys sorted, so "type" still comes last.
var wholeListEnd = []byte(`"type":"sessions"}`)

// WholeList: frame is a machine's whole session list (SessionsMessage), told apart from any other socket frame
// without decoding it.
func WholeList(frame []byte) bool { return bytes.HasSuffix(frame, wholeListEnd) }

// BiggestRow is the index of a whole list's biggest row (-1 for no rows) and that row's session, for a size warning.
func BiggestRow(rows []json.RawMessage) (int, string) {
	biggest := -1
	for i, row := range rows {
		if biggest < 0 || len(row) > len(rows[biggest]) {
			biggest = i
		}
	}
	if biggest < 0 {
		return -1, ""
	}
	var id struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(rows[biggest], &id)
	return biggest, id.SessionID
}

// BiggestField is the dotted path to what makes a row big, and its size: the row's biggest field, then that field's
// biggest field while it is an object and holds at least half of it, at most three keys deep. It names keys, never
// values, and a key that is not a plain identifier (a map keyed by data, such as file names) shows as "*".
func BiggestField(row json.RawMessage) (string, int) {
	var path []string
	size := 0
	for depth := 0; depth < 3; depth++ {
		var fields map[string]json.RawMessage
		if json.Unmarshal(row, &fields) != nil || len(fields) == 0 {
			break
		}
		key, value := "", json.RawMessage(nil)
		for k, v := range fields {
			if value == nil || len(v) > len(value) || len(v) == len(value) && k < key {
				key, value = k, v
			}
		}
		if depth > 0 && 2*len(value) < len(row) {
			break
		}
		if !plainKey(key) {
			path, size = append(path, "*"), len(value)
			break
		}
		path, size, row = append(path, key), len(value), value
	}
	return strings.Join(path, "."), size
}

// plainKey: k looks like a field name (a letter or underscore, then letters, digits or underscores, at most 40).
func plainKey(k string) bool {
	if k == "" || len(k) > 40 {
		return false
	}
	for i, r := range k {
		letter := r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
		if !letter && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return true
}
