package intake

import (
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

// The URL namespace and deterministic legacy derivation match the old writer,
// so importing the same old record cannot create a second identity.
var intakeNamespace = [16]byte{
	0x6b, 0xa7, 0xb8, 0x11, 0x9d, 0xad, 0x11, 0xd1,
	0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8,
}

var fallbackID atomic.Uint64

func uuidV5(name string) EntryID {
	h := sha1.New() // UUIDv5 naming, not a security primitive.
	_, _ = h.Write(intakeNamespace[:])
	_, _ = h.Write([]byte(name))
	b := h.Sum(nil)[:16]
	b[6], b[8] = b[6]&0x0f|0x50, b[8]&0x3f|0x80
	return EntryID(fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]))
}

func operationEntryID(operation OperationID) EntryID {
	return uuidV5("intake-op:" + string(operation))
}

// LegacyWaterEntryID ports the old stable import identity exactly.
func LegacyWaterEntryID(storageKey, recordID string, at time.Time) EntryID {
	return uuidV5("water-ext:" + storageKey + ":" + recordID + ":" + at.UTC().Format(time.RFC3339Nano))
}

func reminderEntryID(reminder, action string) EntryID {
	return uuidV5("water-reminder:" + reminder + ":" + action)
}

func newOperationID() OperationID {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return OperationID("op-" + hex.EncodeToString(raw[:]))
	}
	n := fallbackID.Add(1)
	return OperationID(fmt.Sprintf("op-%x-%x", time.Now().UnixNano(), n))
}

func validOperationID(id OperationID) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func validEntryID(id EntryID) bool {
	if len(id) == 0 || len(id) > 128 || strings.TrimSpace(string(id)) != string(id) {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// DigestSnapshot is a non-reversible binding for import receipts and safe error
// evidence. Length prefixes keep field boundaries unambiguous.
func DigestSnapshot(snapshot LegacyWaterSnapshot) string {
	h := sha256.New()
	for _, part := range [][]byte{
		[]byte(snapshot.StorageKey), []byte(snapshot.Version), snapshot.Config, snapshot.State,
	} {
		var length [8]byte
		n := uint64(len(part))
		for i := range length {
			length[i] = byte(n >> (56 - 8*i))
		}
		_, _ = h.Write(length[:])
		_, _ = h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil))
}
