package sessioncache

import (
	"sync"
	"testing"
)

func TestIndexStateLifecycle(t *testing.T) {
	var s IndexState
	if s.Enabled() {
		t.Fatal("zero state must be disabled")
	}
	if _, ready := s.BeginPass("m1"); ready {
		t.Fatal("a pass ran before the first paginated reader")
	}
	s.Enable()
	if !s.Enabled() {
		t.Fatal("Enable did not activate the index")
	}
	if reuse, ready := s.BeginPass("m1"); !ready || !reuse {
		t.Fatalf("first pass: reuse=%v ready=%v", reuse, ready)
	}
	s.FinishPass("m1", false)
	if !s.Indexed("m1") {
		t.Fatal("finished pass not recorded")
	}
	if reuse, _ := s.BeginPass("m1"); reuse {
		t.Fatal("unaligned pass allowed payload reuse")
	}
	s.FinishPass("m1", true)
	if reuse, _ := s.BeginPass("m1"); !reuse {
		t.Fatal("aligned pass did not restore reuse")
	}
	s.UpdateCrossFold("m1", map[string]bool{"parent": true})
	if !s.HasCrossFolds() {
		t.Fatal("cross-fold reference not tracked")
	}
	s.DropMachine("m1")
	if s.Indexed("m1") {
		t.Fatal("machine still indexed after DropMachine")
	}
	if _, ok := s.unaligned["m1"]; ok {
		t.Fatal("alignment book survived DropMachine")
	}
	if !s.HasCrossFolds() {
		// DropMachine deliberately leaves fold reconciliation to the hub, which re-indexes dependents first.
		t.Fatal("DropMachine must not perform cross-fold reconciliation on its own")
	}
}

// TestIndexStateIndexLockIsIndependent documents the concurrency split: pass bookkeeping stays under the hub's
// sessionsMu, while the transport index serves readers under its own lock. This test exercises that index path under
// -race without touching the guarded maps concurrently.
func TestIndexStateIndexReadsDuringPasses(t *testing.T) {
	var s IndexState
	s.Enable()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 100 {
			s.TransportIndex().ReplaceOwned("m1", "", nil)
			s.FinishPass("m1", true)
		}
	}()
	go func() {
		defer wg.Done()
		for range 100 {
			_ = s.TransportIndex().Revision()
			s.TransportIndex().Items([]string{"m1/s1"})
		}
	}()
	wg.Wait()
}
