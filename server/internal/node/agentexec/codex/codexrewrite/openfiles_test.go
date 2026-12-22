package codexrewrite

import (
	"errors"
	"testing"
)

func TestLsofBatchCompleteIgnoresExitedPID(t *testing.T) {
	ids := []string{"101", "202"}
	seen := map[int]bool{101: true}
	exited := func(pid int) bool { return false }
	if !lsofBatchComplete(errors.New("exit status 1"), nil, seen, ids, exited) {
		t.Fatal("a disappeared process made an otherwise readable lsof batch incomplete")
	}
}

func TestLsofBatchCompleteFailsForUnreadableLivePID(t *testing.T) {
	ids := []string{"101", "202"}
	seen := map[int]bool{101: true}
	alive := func(pid int) bool { return pid == 202 }
	if lsofBatchComplete(errors.New("exit status 1"), nil, seen, ids, alive) {
		t.Fatal("an omitted live process was treated as a complete lsof batch")
	}
}

func TestLsofBatchCompleteFailsOnDiagnostic(t *testing.T) {
	ids := []string{"101"}
	if lsofBatchComplete(errors.New("exit status 1"), []byte("permission denied"), map[int]bool{}, ids, func(int) bool { return false }) {
		t.Fatal("lsof diagnostics were treated as an exited process")
	}
}

func TestLsofBatchCompleteAcceptsSuccessWithoutProcessProbe(t *testing.T) {
	called := false
	if !lsofBatchComplete(nil, nil, nil, []string{"101"}, func(int) bool {
		called = true
		return true
	}) {
		t.Fatal("successful lsof batch was rejected")
	}
	if called {
		t.Fatal("successful lsof batch probed process liveness")
	}
}
