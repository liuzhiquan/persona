package codexrewrite

import (
	"context"
	"testing"
)

func TestLsofBatchCompleteIgnoresExitedPID(t *testing.T) {
	ids := []string{"101", "202"}
	seen := map[int]bool{101: true}
	exited := func(pid int) bool { return false }
	if !lsofBatchComplete(nil, 1, nil, seen, ids, exited) {
		t.Fatal("a disappeared process made an otherwise readable lsof batch incomplete")
	}
}

func TestLsofBatchCompleteFailsForUnreadableLivePID(t *testing.T) {
	ids := []string{"101", "202"}
	seen := map[int]bool{101: true}
	alive := func(pid int) bool { return pid == 202 }
	if lsofBatchComplete(nil, 1, nil, seen, ids, alive) {
		t.Fatal("an omitted live process was treated as a complete lsof batch")
	}
}

func TestLsofBatchCompleteFailsOnDiagnostic(t *testing.T) {
	ids := []string{"101"}
	if lsofBatchComplete(nil, 1, []byte("permission denied"), map[int]bool{}, ids, func(int) bool { return false }) {
		t.Fatal("lsof diagnostics were treated as an exited process")
	}
}

func TestLsofBatchCompleteAcceptsSuccessWithoutProcessProbe(t *testing.T) {
	called := false
	if !lsofBatchComplete(nil, 0, nil, nil, []string{"101"}, func(int) bool {
		called = true
		return true
	}) {
		t.Fatal("successful lsof batch was rejected")
	}
	if called {
		t.Fatal("successful lsof batch probed process liveness")
	}
}

func TestLsofBatchCompleteRejectsTimeout(t *testing.T) {
	if lsofBatchComplete(context.DeadlineExceeded, 1, nil, map[int]bool{101: true}, []string{"101"}, func(int) bool { return false }) {
		t.Fatal("a timed out lsof command was treated as complete")
	}
}

func TestLsofBatchCompleteRejectsSignalAbort(t *testing.T) {
	if lsofBatchComplete(context.Canceled, 1, nil, map[int]bool{101: true}, []string{"101"}, func(int) bool { return false }) {
		t.Fatal("a signal-aborted lsof command was treated as complete")
	}
}

func TestLsofBatchCompleteRejectsNonOneExit(t *testing.T) {
	if lsofBatchComplete(nil, 2, nil, map[int]bool{101: true}, []string{"101"}, func(int) bool { return false }) {
		t.Fatal("a non-one lsof exit was treated as a disappeared process")
	}
}
