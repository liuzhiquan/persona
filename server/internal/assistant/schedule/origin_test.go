package schedule

import "testing"

func TestOriginSessionsGroupsByRef(t *testing.T) {
	runs := []ScheduleRun{
		{RefID: "t1", OriginSessionID: "lead"},
		{RefID: "t1", OriginSessionID: "lead"},
		{RefID: "t2", OriginSessionID: "fresh-9"},
		{RefID: "t3"},
	}
	got := OriginSessions(runs)
	if len(got["t1"]) != 2 || got["t1"][0] != "lead" {
		t.Fatalf("t1 origins = %v", got["t1"])
	}
	if len(got["t2"]) != 1 || got["t2"][0] != "fresh-9" {
		t.Fatalf("t2 origins = %v", got["t2"])
	}
	if _, ok := got["t3"]; ok {
		t.Fatalf("empty origin must be omitted: %v", got["t3"])
	}
}

// A conversation is a task's own when the task ran in it: its current run, or a run in the history, unless some
// task sends into that conversation (the user's). The current run's task wins over an older run's.
func TestOwnConversationsLeaveOutTheUsers(t *testing.T) {
	tasks := []Task{
		{ID: "t1", RunSessionID: "run-now"},
		{ID: "t2", SessionID: "users-chat"},
		{ID: "t3"},
	}
	runs := []ScheduleRun{
		{RefID: "t1", SessionID: "run-old"},
		{RefID: "t2", SessionID: "users-chat"},
		{RefID: "t9", SessionID: "run-now"},
		{RefID: "t3"},
	}
	got := ownConversations(tasks, runs)
	want := map[string]string{"run-now": "t1", "run-old": "t1"}
	if len(got) != len(want) || got["run-now"] != "t1" || got["run-old"] != "t1" {
		t.Fatalf("own conversations = %v, want %v", got, want)
	}
	if got := ownConversations(nil, nil); got == nil || len(got) != 0 {
		t.Fatalf("no tasks: %v, want an empty map", got)
	}
}
