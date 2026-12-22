package node

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/nwverse/persona/server/internal/node/agentexec/cursor"
)

type cursorState struct {
	on atomic.Bool

	history cursor.HistoryStore

	wmu     sync.Mutex
	watches map[string]*cursorWatchHandle

	hooksMu    sync.Mutex
	hooksWait  sync.WaitGroup
	preCompact cursor.PreCompactStore
	roots      cursor.AssistantRootStore
}

type cursorACPBridgeState struct {
	mu          sync.Mutex
	cancel      context.CancelFunc
	done        chan struct{}
	instance    string
	defaultMode string
	active      *cursor.ECursorACPBridge
}

type cursorWatchHandle struct {
	cancel context.CancelFunc
	stored bool
}
