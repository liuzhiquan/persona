package relayfold

import (
	"sync"
	"testing"
	"time"
)

func TestRetryIdentityIsStableAcrossAttempts(t *testing.T) {
	at := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	m := NewIdentity("", "main", "conversation_send", "", at, "same delivery", false, "")
	want := MessageID("lead", m)
	if want == "" {
		t.Fatal("empty delivery identity")
	}
	for attempt := 0; attempt < 100; attempt++ {
		if got := MessageID("lead", m); got != want {
			t.Fatalf("attempt %d changed identity: %q != %q", attempt, got, want)
		}
	}
	pinned := NewIdentity("relay-pinned", "main", "conversation_send", "", at, "same delivery", false, "")
	if got := MessageID("lead", pinned); got != "relay-pinned" {
		t.Fatalf("pinned retry identity = %q", got)
	}
}

func TestRetryIdentityConcurrentReads(t *testing.T) {
	m := identityForTest()
	want := MessageID("conv1", m)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if got := MessageID("conv1", m); got != want {
					t.Errorf("identity changed: %q != %q", got, want)
					return
				}
			}
		}()
	}
	wg.Wait()
}
