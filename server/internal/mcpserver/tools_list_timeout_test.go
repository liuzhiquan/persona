package mcpserver

import (
	"testing"
	"time"
)

// A cold hub takes over 13 s to list tools, and Codex kills the server when the
// list fails, so the ceiling stays well above that and below Codex's startup one.
func TestToolsListToleratesAColdHub(t *testing.T) {
	if toolsListTimeout < 30*time.Second || toolsListTimeout >= 60*time.Second {
		t.Fatalf("toolsListTimeout = %v, want at least 30s and under Codex's 60s startup timeout", toolsListTimeout)
	}
}
