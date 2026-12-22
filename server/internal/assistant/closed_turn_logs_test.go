package assistant

import (
	"fmt"
	"strconv"
	"testing"
	"time"
)

func TestClosedTurnLogKeepsRecentEntriesWithinBound(t *testing.T) {
	var tasks tasksState
	done := time.Now()
	todo := Todo{ID: "todo_recent", DoneAt: &done}
	first := func(session string) bool {
		return tasks.firstClosedTurnLog(&todo, "box", session, ignoredClosedStart)
	}
	for i := range maxClosedTurnLogs {
		if !first(strconv.Itoa(i)) {
			t.Fatalf("new session %d was suppressed", i)
		}
	}
	if first("0") {
		t.Fatal("logged a repeated start")
	}
	if !first("new") || first("0") || !first("1") {
		t.Fatal("adding a new entry should evict the least recently seen diagnostic")
	}
	if n := len(tasks.closedTurnLogs); n != maxClosedTurnLogs {
		t.Fatalf("retained %d diagnostics, want %d", n, maxClosedTurnLogs)
	}
	todo.ID = "todo_other"
	if !first("0") {
		t.Fatal("suppressed a different task closed at the same instant")
	}
}

func TestClosedTurnLoggedCapBoundsMemory(t *testing.T) {
	s := withKnowledge(&Service{})
	now := time.Now().UTC()
	for i := 0; i < closedTurnLoggedCap+10; i++ {
		td := Todo{ID: fmt.Sprintf("todo_%04d", i), DoneAt: &now}
		if !s.shouldLogClosedTurn(td, "box", "s1", true) {
			t.Fatalf("first call for %s unexpectedly suppressed", td.ID)
		}
		if s.shouldLogClosedTurn(td, "box", "s1", true) {
			t.Fatalf("repeat call for %s was not suppressed", td.ID)
		}
	}
	s.tasks.mu.Lock()
	n := len(s.tasks.closedTurnLogged)
	s.tasks.mu.Unlock()
	if n > closedTurnLoggedCap {
		t.Fatalf("closedTurnLogged grew to %d > cap %d", n, closedTurnLoggedCap)
	}
}
