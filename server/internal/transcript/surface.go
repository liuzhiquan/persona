package transcript

import (
	"bytes"
	"encoding/json"
	"strings"
)

// The client an agent runs in, as the apps draw it beside the agent's mark (a </> badge on the command line's)
// or group sessions By App. Unknown values are ignored by older clients and fall back safely to Other.
const (
	SurfaceDesktop = "desktop"
	SurfaceCLI     = "cli"
	SurfaceT3Code  = "t3code"
)

// ClaudeSurface is the client of a Claude Code transcript line's entrypoint: "cli" in a terminal, "claude-desktop"
// (and "claude-desktop-3p", the desktop app on a third-party provider) in Claude's desktop app, and "t3-code" when
// written by T3 Code's Claude runner. The SDK's ("sdk-cli", "sdk-ts"…) and anything newer say none.
func ClaudeSurface(entrypoint string) string {
	switch {
	case entrypoint == "cli":
		return SurfaceCLI
	case strings.HasPrefix(entrypoint, "claude-desktop"):
		return SurfaceDesktop
	case entrypoint == t3codeEntrypoint:
		return SurfaceT3Code
	}
	return ""
}

// ClaudeOneShot: a Claude Code transcript's entrypoint is a one-shot run of its command line by a program (`claude -p`,
// "sdk-cli"): a script at work, not a session of the user's. The Agent SDKs' ("sdk-ts", "sdk-py") are not: interactive
// hosts (Paseo, ACP clients) run the user's own sessions through them.
func ClaudeOneShot(entrypoint string) bool { return entrypoint == "sdk-cli" }

// CodexSurface is the client of a Codex rollout's originator (its session_meta): "Codex Desktop" is the Codex App,
// "codex-tui" / "codex_cli_rs" the command line, and "T3 Code" T3 Code's Codex runner. `codex exec` and the SDKs over
// it say none.
func CodexSurface(originator string) string {
	switch originator {
	case "Codex Desktop":
		return SurfaceDesktop
	case "codex-tui", "codex_cli_rs":
		return SurfaceCLI
	case "T3 Code":
		return SurfaceT3Code
	}
	return ""
}

var (
	byteT3CodeMarker = []byte("t3-code")
	byteDotT3Marker  = []byte(".t3")
)

// T3CodeClaudeLine reports whether a single Claude Code transcript JSONL line carries a structured,
// runtime-generated T3 Code host fingerprint:
//   - entrypoint == "t3-code"
//   - an environment attachment whose additionalWorkingDirectories includes .../.t3/userdata/attachments
//   - a deferred_tools_delta attachment listing an mcp__t3-code__* tool
//   - a system init record listing an mcp__t3-code__* tool or t3-code MCP server
//
// User/assistant message text and tool outputs are never inspected, preventing false positives when a normal
// session discusses T3 Code. Malformed lines return false.
func T3CodeClaudeLine(line []byte) bool {
	if !bytes.Contains(line, byteT3CodeMarker) && !bytes.Contains(line, byteDotT3Marker) {
		return false
	}
	var head struct {
		Type       string          `json:"type"`
		Subtype    string          `json:"subtype"`
		Entrypoint string          `json:"entrypoint"`
		Tools      json.RawMessage `json:"tools"`
		MCPServers json.RawMessage `json:"mcp_servers"`
		Attachment *struct {
			Type       string          `json:"type"`
			AddedNames json.RawMessage `json:"addedNames"`
			AddedLines json.RawMessage `json:"addedLines"`
			Snapshot   json.RawMessage `json:"snapshot"`
		} `json:"attachment"`
	}
	if unmarshalLine(line, &head) != nil {
		return false
	}
	if head.Entrypoint == t3codeEntrypoint {
		return true
	}
	if head.Type == "attachment" && head.Attachment != nil {
		switch head.Attachment.Type {
		case "environment":
			var snap struct {
				Dirs []string `json:"additionalWorkingDirectories"`
			}
			if len(head.Attachment.Snapshot) > 0 && unmarshalLine(head.Attachment.Snapshot, &snap) == nil {
				for _, d := range snap.Dirs {
					if isT3AttachmentsDir(d) {
						return true
					}
				}
			}
		case "deferred_tools_delta":
			if rawStringListHasT3MCPTool(head.Attachment.AddedNames) || rawStringListHasT3MCPTool(head.Attachment.AddedLines) {
				return true
			}
		}
	}
	if head.Type == "system" && head.Subtype == "init" {
		if rawStringListHasT3MCPTool(head.Tools) {
			return true
		}
		var servers []struct {
			Name string `json:"name"`
		}
		if len(head.MCPServers) > 0 && unmarshalLine(head.MCPServers, &servers) == nil {
			for _, srv := range servers {
				if srv.Name == t3codeEntrypoint {
					return true
				}
			}
		}
	}
	return false
}

func isT3AttachmentsDir(dir string) bool {
	clean := strings.ReplaceAll(strings.TrimSpace(dir), "\\", "/")
	clean = strings.TrimRight(clean, "/")
	if clean == "" {
		return false
	}
	return clean == ".t3/userdata/attachments" ||
		strings.HasSuffix(clean, "/.t3/userdata/attachments") ||
		strings.Contains(clean, "/.t3/userdata/attachments/") ||
		strings.HasPrefix(clean, ".t3/userdata/attachments/")
}

func isT3MCPToolName(name string) bool {
	s := strings.TrimSpace(name)
	s = strings.TrimPrefix(s, "- ")
	return strings.HasPrefix(s, "mcp__t3-code__")
}

func rawStringListHasT3MCPTool(raw json.RawMessage) bool {
	if len(raw) == 0 || !bytes.Contains(raw, byteT3CodeMarker) {
		return false
	}
	var items []string
	if unmarshalLine(raw, &items) != nil {
		return false
	}
	for _, item := range items {
		if isT3MCPToolName(item) {
			return true
		}
	}
	return false
}
