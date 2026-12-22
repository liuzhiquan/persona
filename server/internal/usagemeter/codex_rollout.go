package usagemeter

import "strings"

// IsCodexUUID reports whether id is a canonical 36-byte hexadecimal UUID.
func IsCodexUUID(id string) bool {
	const idLen = 36
	if len(id) != idLen {
		return false
	}
	for i := range idLen {
		c := id[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
				return false
			}
		}
	}
	return true
}

// CodexRolloutID extracts the thread UUID from a Codex rollout filename, before
// any _<segment UUID> continuation suffix, or returns "" when absent. Usage
// collection and the device execution family share this parser so the
// dual-host usage collector does not have to link the node execution root.
func CodexRolloutID(path string) string {
	path = strings.TrimSuffix(path, ".zst")
	const ext, idLen = ".jsonl", 36
	if len(path) < idLen+len(ext) || !strings.HasSuffix(path, ext) {
		return ""
	}
	end := len(path) - len(ext)
	start := end - idLen
	if !IsCodexUUID(path[start:end]) {
		return ""
	}
	for start >= idLen+1 && path[start-1] == '_' && IsCodexUUID(path[start-idLen-1:start-1]) {
		end, start = start-1, start-idLen-1
	}
	return path[start:end]
}
