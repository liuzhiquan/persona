package hubapi

// Claude Code sessions the node finds running where Persona has no terminal pane: their source_kind
// (docs/integrations/claude-integration.md, "Claude outside Persona's terminals").
const (
	// SourceClaudeBg: a background session Claude's own daemon runs (/fork, /background).
	SourceClaudeBg = "claude_bg"
	// SourceClaudeDesktop: a session open in Claude's desktop app (entrypoint claude-desktop…).
	SourceClaudeDesktop = "claude_desktop"
	// SourceClaudeTerminal: claude in a terminal herdr, Orca and botmux do not run (entrypoint cli).
	SourceClaudeTerminal = "claude_cli"
)
