package recordingwire

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// Deterministic legacy to-do ids for confirmed meeting-minutes and day-recap actions. The Core has always derived
// these from the recording, document version and action id; the private source-todo port claims an existing row with
// exactly this id instead of creating a second one. Deleted rows are never recreated.

// MinutesTodoID is the to-do an action of a version of a recording's minutes becomes.
func MinutesTodoID(recording string, version int, action string) string {
	return actionTodoID("todo_mtg_", recording, version, action)
}

// DayRecapTodoID is the to-do an action of a version of a day recording's recap becomes.
func DayRecapTodoID(recording string, version int, action string) string {
	return actionTodoID("todo_day_", recording, version, action)
}

func actionTodoID(prefix, recording string, version int, action string) string {
	h := sha256.Sum256([]byte(recording + "\x00" + strconv.Itoa(version) + "\x00" + action))
	return prefix + hex.EncodeToString(h[:8])
}
