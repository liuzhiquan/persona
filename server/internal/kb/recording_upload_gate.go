package kb

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"sync"
)

// First-upload ownership serialization shared by the Manager's route classifier and the Assistant's legacy writer.
// Both run in the same personad process for a manager; the lock is keyed by canonical recording id and refcounted so
// idle ids do not accumulate. It is deliberately process-local: a remote manager has its own Assistant process, and
// the persistent KB/space conflict checks remain the final authority there.

var uploadLocks = struct {
	sync.Mutex
	gates map[string]*uploadGate
}{gates: map[string]*uploadGate{}}

type uploadGate struct {
	mu   sync.Mutex
	refs int
}

// uploadLockToken lets the Manager tell the in-process Assistant wrapper "I already hold this id's gate" without
// exposing a bypass header a caller could forge. It is generated per process and never published.
var uploadLockToken = func() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}()

const uploadLockHeader = "X-Persona-Recording-Upload-Lock"

// LockRecordingUpload acquires recording id's first-upload gate. The returned function releases it.
func LockRecordingUpload(id string) func() {
	uploadLocks.Lock()
	gate := uploadLocks.gates[id]
	if gate == nil {
		gate = &uploadGate{}
		uploadLocks.gates[id] = gate
	}
	gate.refs++
	uploadLocks.Unlock()
	gate.mu.Lock()
	return func() {
		gate.mu.Unlock()
		uploadLocks.Lock()
		gate.refs--
		if gate.refs == 0 {
			delete(uploadLocks.gates, id)
		}
		uploadLocks.Unlock()
	}
}

// MarkRecordingUploadLockHeld marks an internally forwarded request whose Manager side already holds this process's
// gate. External requests cannot forge the per-process token.
func MarkRecordingUploadLockHeld(header http.Header) {
	header.Set(uploadLockHeader, uploadLockToken)
}

// RecordingUploadLockPreheld reports whether r carries this process's internal preheld marker.
func RecordingUploadLockPreheld(r *http.Request) bool {
	return r.Header.Get(uploadLockHeader) == uploadLockToken
}
