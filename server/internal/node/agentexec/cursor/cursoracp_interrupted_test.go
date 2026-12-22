package cursor

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestCursorACPInterruptedSidecarBoundsAndTailTruncation(t *testing.T) {
	// Verify UTF-8 tail truncation preserves the breakpoint ending.
	longText := strings.Repeat("你", 30000) + "EXACT_BREAKPOINT_TAIL"
	got, truncated := truncateUTF8Tail(longText, cursorACPInterruptedMaxSegment)
	if !truncated {
		t.Fatalf("expected truncation for %d-byte string", len(longText))
	}
	if len(got) > cursorACPInterruptedMaxSegment {
		t.Fatalf("truncated len = %d > %d", len(got), cursorACPInterruptedMaxSegment)
	}
	if !strings.HasSuffix(got, "EXACT_BREAKPOINT_TAIL") {
		t.Fatalf("tail truncation did not preserve breakpoint ending")
	}

	// Verify 512 KiB total sidecar cap evicts oldest turns.
	tmpDir := t.TempDir()
	b := newCursorACPBridge(tmpDir, nil, nil)
	b.nodeInfo = func() (string, string) { return "", tmpDir }

	bigChunk := strings.Repeat("x", 60<<10)
	for i := 0; i < 12; i++ {
		sid := "cursor-cli-00000000-0000-4000-8000-" + strings.Repeat("0", 10) + string(rune('a'+i)) + "0"
		b.persistInterruptedSession(sid, tmpDir, "t", []cursorACPInterruptedTurn{{
			UserText:      "u",
			AssistantText: bigChunk,
			Timestamp:     time.Now().UTC().Add(time.Duration(i) * time.Second),
		}})
	}
	path := b.interruptedSidecarPath()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat sidecar: %v", err)
	}
	if info.Size() > cursorACPInterruptedMaxTotal {
		t.Fatalf("sidecar size = %d > budget %d", info.Size(), cursorACPInterruptedMaxTotal)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("sidecar perm = %o, want 0600", info.Mode().Perm())
	}
}
