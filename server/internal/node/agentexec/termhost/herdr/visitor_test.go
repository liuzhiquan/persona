package herdr

import (
	"strings"
	"testing"
)

type stubVisitorBuildDeps struct{}

func (stubVisitorBuildDeps) Logf(string, ...any)                                 {}
func (stubVisitorBuildDeps) Bin() string                                         { return "/usr/local/bin/personad" }
func (stubVisitorBuildDeps) Home() string                                        { return "/home/owner" }
func (stubVisitorBuildDeps) Dir() string                                         { return "/home/owner/.persona" }
func (stubVisitorBuildDeps) PSQuote(s string) string                             { return "'" + s + "'" }
func (stubVisitorBuildDeps) LauncherQ(name string, q func(string) string) string { return q(name) }
func (stubVisitorBuildDeps) LauncherIn(name, dir string, q func(string) string) string {
	return "CLAUDE_CONFIG_DIR=" + q(dir) + " " + q(name)
}
func (stubVisitorBuildDeps) CommandInProfile(cmd, dir string, q func(string) string) string {
	return "CLAUDE_CONFIG_DIR=" + q(dir) + " " + cmd
}
func (stubVisitorBuildDeps) PluginDir() string     { return "/home/owner/.persona/skills-plugin" }
func (stubVisitorBuildDeps) WriteMCPConfig() error { return nil }
func (stubVisitorBuildDeps) MCPConfigPath() string { return "/home/owner/.persona/mcp.json" }
func (stubVisitorBuildDeps) AllowedTools(plugin string) string {
	return "mcp__persona__task_get,Bash(sh /script *)"
}
func (stubVisitorBuildDeps) VisitorAllowedTools() string { return "mcp__persona" }
func (stubVisitorBuildDeps) ReadonlyHooksPlugin() string { return "/home/owner/.persona/ro-hooks" }
func (stubVisitorBuildDeps) MCPSuffix(spec Launch, q func(string) string) string {
	return " --mcp-config /home/owner/custom-mcp.json"
}
func (stubVisitorBuildDeps) LocalEnvironment(name, value, command string) string {
	return name + "=" + value + " " + command
}
func (stubVisitorBuildDeps) AgentCommand(cmd string, _ func(string) string, _ ...string) string {
	return cmd
}
func (stubVisitorBuildDeps) AgentStartCommand(cmd string, _ func(string) string, _ ...string) string {
	return cmd
}
func (stubVisitorBuildDeps) RestoreShells(string) []string        { return []string{"/bin/sh"} }
func (stubVisitorBuildDeps) PaneShell() string                    { return "/bin/sh" }
func (stubVisitorBuildDeps) PSPane(...string) bool                { return false }
func (stubVisitorBuildDeps) ValidModes(string, string) error      { return nil }
func (stubVisitorBuildDeps) ModeFlags(mode, effort string) string { return ModeFlags(mode, effort) }
func (stubVisitorBuildDeps) PlanThenFlags(string, string) string  { return "" }
func (stubVisitorBuildDeps) OmpKnownFile(string) string           { return "" }
func (stubVisitorBuildDeps) LocalInvocation(program string, q func(string) string) string {
	return q(program)
}
func (stubVisitorBuildDeps) CodexLauncher(name string, q func(string) string) string { return q(name) }
func (stubVisitorBuildDeps) CodexTaskFlags(string, func(string) string) string       { return "" }
func (stubVisitorBuildDeps) WorkAgent(string) (string, string, bool)                 { return "", "", false }
func (stubVisitorBuildDeps) WorkAgentCommand(string, string, string, string, string) string {
	return ""
}
func (stubVisitorBuildDeps) WorkAgentResume(string, string, string) string       { return "" }
func (stubVisitorBuildDeps) AgyPaneLauncherQ(string, func(string) string) string { return "" }
func (stubVisitorBuildDeps) AgyRuntimeModelEffort(string, string, string) (string, string) {
	return "", ""
}
func (stubVisitorBuildDeps) HerdrAgentName(kind string) string   { return kind }
func (stubVisitorBuildDeps) WithHerdrAgent(_, cmd string) string { return cmd }
func (stubVisitorBuildDeps) TakesAssign(...string) bool          { return true }
func (stubVisitorBuildDeps) RuntimeIDMatch(string) bool          { return false }

func TestVisitorClaudeCommandLineAndResumeArgv(t *testing.T) {
	d := stubVisitorBuildDeps{}
	const sid = "11111111-1111-4111-8111-111111111111"

	visitorSpec := Launch{
		Launcher:       "claude",
		Settings:       "/home/owner/.persona/assistant-visitor-" + sid + ".json",
		Hooks:          "/home/owner/.persona/claude-hooks",
		AdditionalDirs: []string{"/home/owner/secret-repo"},
		Plugins:        true,
		Visitor:        true,
		Mode:           "default",
	}
	cmd := ClaudeCommandLine(d, visitorSpec, "--session-id "+sid, Dquote)
	for _, want := range []string{
		`--setting-sources ""`,
		`--tools ""`,
		`--allowedTools mcp__persona`,
		`--strict-mcp-config`,
		`--mcp-config /home/owner/.persona/mcp.json`,
	} {
		if !strings.Contains(cmd, want) {
			t.Errorf("visitor ClaudeCommandLine missing %q in:\n%s", want, cmd)
		}
	}
	for _, forbid := range []string{
		"--add-dir",
		"skills-plugin",
		"Bash(",
		"custom-mcp.json",
	} {
		if strings.Contains(cmd, forbid) {
			t.Errorf("visitor ClaudeCommandLine leaked %q in:\n%s", forbid, cmd)
		}
	}

	argv, ok := ClaudeResumeArgv(d, visitorSpec, sid)
	if !ok || len(argv) < 2 {
		t.Fatalf("visitor ClaudeResumeArgv failed: ok=%v argv=%v", ok, argv)
	}
	joined := strings.Join(argv, " ")
	for _, want := range []string{
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1",
		"ENABLE_TOOL_SEARCH=false",
		`--tools ""`,
		`--setting-sources ""`,
		`--strict-mcp-config`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("visitor ClaudeResumeArgv missing %q in:\n%s", want, joined)
		}
	}

	// Owner parity: owner command keeps --add-dir, skills plugin, Bash no-ask rules, custom MCP, and no --tools "".
	ownerSpec := visitorSpec
	ownerSpec.Visitor = false
	ownerCmd := ClaudeCommandLine(d, ownerSpec, "--session-id "+sid, Dquote)
	for _, want := range []string{"--add-dir", "skills-plugin", "Bash(", "custom-mcp.json"} {
		if !strings.Contains(ownerCmd, want) {
			t.Errorf("owner ClaudeCommandLine missing %q in:\n%s", want, ownerCmd)
		}
	}
	if strings.Contains(ownerCmd, "--tools") || strings.Contains(ownerCmd, "--setting-sources") {
		t.Errorf("owner ClaudeCommandLine unexpectedly restricted tools/settings:\n%s", ownerCmd)
	}
}
