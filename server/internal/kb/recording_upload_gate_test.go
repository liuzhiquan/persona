package kb

import (
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestRecordingUploadGateSerializesOneID isolates the first-upload invariant: waiters for the same recording id
// enter one at a time, while a different recording id is not blocked by it (cross-track isolation).
func TestRecordingUploadGateSerializesOneID(t *testing.T) {
	const id = audioRangeTestID
	unlock := LockRecordingUpload(id)

	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	var active atomic.Int32
	var maxActive atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock := LockRecordingUpload(id)
			if now := active.Add(1); now > maxActive.Load() {
				maxActive.Store(now)
			}
			entered <- struct{}{}
			<-release
			active.Add(-1)
			unlock()
		}()
	}

	select {
	case <-entered:
		t.Fatal("a second upload entered while the first id's gate was held")
	case <-time.After(50 * time.Millisecond):
	}

	// A different id must enter immediately even while id is held.
	otherDone := make(chan struct{})
	go func() {
		unlockOther := LockRecordingUpload("another-recording")
		unlockOther()
		close(otherDone)
	}()
	select {
	case <-otherDone:
	case <-time.After(2 * time.Second):
		t.Fatal("an unrelated recording id was blocked by the first id's gate")
	}

	unlock()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("a queued upload did not enter after release")
	}
	close(release)
	for range 7 {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("a queued upload did not enter after the first released")
		}
	}
	wg.Wait()
	if got := maxActive.Load(); got != 1 {
		t.Fatalf("concurrent holders for one id = %d, want 1", got)
	}
}

// TestRecordingUploadLockMarkerIsProcessSecret verifies the internal preheld marker is not the literal header name
// or a predictable constant and is only honored on a request carrying this process's value.
func TestRecordingUploadLockMarkerIsProcessSecret(t *testing.T) {
	if uploadLockToken == "" || len(uploadLockToken) < 32 {
		t.Fatal("missing process lock token")
	}
	r := httptest.NewRequest("PUT", "/api/v1/recordings/"+audioRangeTestID, nil)
	if RecordingUploadLockPreheld(r) {
		t.Fatal("request without marker treated as preheld")
	}
	MarkRecordingUploadLockHeld(r.Header)
	if !RecordingUploadLockPreheld(r) {
		t.Fatal("marked forwarded request not recognized")
	}
	r.Header.Set(uploadLockHeader, "forged")
	if RecordingUploadLockPreheld(r) {
		t.Fatal("forged marker accepted")
	}
}
