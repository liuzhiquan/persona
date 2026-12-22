//go:build unix

package localimage_test

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/localimage"
)

// TestVisualEvidenceLocalFIFONeverBlocks verifies that a named pipe (FIFO) placed inside
// visualEvidenceRoot with a .png extension is rejected immediately without blocking open/read.
func TestVisualEvidenceLocalFIFONeverBlocks(t *testing.T) {
	root := t.TempDir()
	fifoPath := filepath.Join(root, "hang-pipe.png")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	_, _, code, err := localimage.ReadContainedNamed(root, "hang-pipe.png")
	if err == nil || code != "invalid_path" {
		t.Fatalf("localimage.ReadContainedNamed(FIFO) = (code=%q, err=%v), want (invalid_path, non-nil)", code, err)
	}
}
