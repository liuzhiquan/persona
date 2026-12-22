package cursor

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
)

// cursorAssistantPendingPrefix marks the provisional assistant session id of a Main Chat start
// until the bridge promotes the worker root to the real session id.
const cursorAssistantPendingPrefix = "cursor-asst-"

var errCursorAssistantDisabled = errors.New("cursor assistant mode is disabled on this node")

// The node shares these with the bridge: the same error value and the same pending-id prefix.
const AssistantPendingPrefix = cursorAssistantPendingPrefix

var ErrAssistantDisabled = errCursorAssistantDisabled

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
