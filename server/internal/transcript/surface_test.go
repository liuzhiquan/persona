package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSurfaces(t *testing.T) {
	for in, want := range map[string]string{"cli": SurfaceCLI, "claude-desktop": SurfaceDesktop, "claude-desktop-3p": SurfaceDesktop,
		"t3-code": SurfaceT3Code, "sdk-cli": "", "sdk-ts": "", "future-host": "", "": ""} {
		if got := ClaudeSurface(in); got != want {
			t.Errorf("ClaudeSurface(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"Codex Desktop": SurfaceDesktop, "codex-tui": SurfaceCLI, "codex_cli_rs": SurfaceCLI,
		"T3 Code": SurfaceT3Code, "codex_exec": "", "codex_sdk_ts": "", "future-ide": "", "": ""} {
		if got := CodexSurface(in); got != want {
			t.Errorf("CodexSurface(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseLineReadsTheSurface(t *testing.T) {
	var m Meta
	ParseLine(0, []byte(`{"type":"user","uuid":"a","message":{"role":"user","content":"hi"},"entrypoint":"claude-desktop"}`), &m)
	if m.Surface != SurfaceDesktop {
		t.Fatalf("Claude desktop line: surface %q", m.Surface)
	}
	m = Meta{}
	ParseLine(0, []byte(`{"type":"user","uuid":"a","message":{"role":"user","content":"hi"},"entrypoint":"t3-code"}`), &m)
	if m.Surface != SurfaceT3Code {
		t.Fatalf("Claude t3-code line: surface %q", m.Surface)
	}
	m = Meta{}
	ParseLine(0, []byte(`{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"id":"t","cwd":"/w","originator":"codex-tui","cli_version":"1"}}`), &m)
	if m.Surface != SurfaceCLI {
		t.Fatalf("Codex CLI rollout: surface %q", m.Surface)
	}
	m = Meta{}
	ParseLine(0, []byte(`{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"id":"t","cwd":"/w","originator":"T3 Code","cli_version":"1"}}`), &m)
	if m.Surface != SurfaceT3Code {
		t.Fatalf("Codex T3 Code rollout: surface %q", m.Surface)
	}
}

func TestT3CodeClaudeLineFingerprintsAndFalsePositiveGuard(t *testing.T) {
	positives := []struct {
		name, line string
	}{
		{"entrypoint", `{"type":"user","uuid":"u1","entrypoint":"t3-code","message":{"role":"user","content":"hi"}}`},
		{"env attachment unix", `{"type":"attachment","uuid":"e1","attachment":{"type":"environment","snapshot":{"additionalWorkingDirectories":["/Users/example/.t3/userdata/attachments"]}}}`},
		{"env attachment nested", `{"type":"attachment","uuid":"e1","attachment":{"type":"environment","snapshot":{"additionalWorkingDirectories":["/Users/example/.t3/userdata/attachments/thread-1/"]}}}`},
		{"env attachment windows", `{"type":"attachment","uuid":"e1","attachment":{"type":"environment","snapshot":{"additionalWorkingDirectories":["C:\\Users\\example\\.t3\\userdata\\attachments"]}}}`},
		{"deferred tools addedNames", `{"type":"attachment","uuid":"d1","attachment":{"type":"deferred_tools_delta","addedNames":["Read","mcp__t3-code__thread_list"]}}`},
		{"deferred tools addedLines", `{"type":"attachment","uuid":"d2","attachment":{"type":"deferred_tools_delta","addedLines":["- mcp__t3-code__project_list"]}}`},
		{"system init tools", `{"type":"system","subtype":"init","tools":["Bash","mcp__t3-code__thread_read"]}`},
		{"system init mcp_servers", `{"type":"system","subtype":"init","mcp_servers":[{"name":"t3-code","status":"connected"}]}`},
	}
	for _, tc := range positives {
		if !T3CodeClaudeLine([]byte(tc.line)) {
			t.Errorf("%s: expected T3CodeClaudeLine=true", tc.name)
		}
	}

	negatives := []struct {
		name, line string
	}{
		{"user discussing markers", `{"type":"user","uuid":"u1","entrypoint":"cli","message":{"role":"user","content":"check ~/.t3/userdata/attachments and mcp__t3-code__thread_list"}}`},
		{"assistant discussing markers", `{"type":"assistant","uuid":"a1","entrypoint":"cli","message":{"role":"assistant","content":[{"type":"text","text":".t3/userdata/attachments mcp__t3-code__"}]}}`},
		{"other added dir", `{"type":"attachment","uuid":"e1","attachment":{"type":"environment","snapshot":{"additionalWorkingDirectories":["/work/t3-notes","/Users/example/.t3/other"]}}}`},
		{"other mcp tools", `{"type":"attachment","uuid":"d1","attachment":{"type":"deferred_tools_delta","addedNames":["mcp__persona__todo_list","mcp__t3-other__ping"]}}`},
		{"other system init server", `{"type":"system","subtype":"init","tools":["Bash"],"mcp_servers":[{"name":"persona"}]}`},
		{"malformed json", `{"type":"attachment","attachment":{"type":"environment","snapshot":{"additionalWorkingDirectories":[".t3/userdata/attachments"`},
		{"non-string tools array", `{"type":"system","subtype":"init","tools":[{"name":"mcp__t3-code__x"}]}`},
	}
	for _, tc := range negatives {
		if T3CodeClaudeLine([]byte(tc.line)) {
			t.Errorf("%s: expected T3CodeClaudeLine=false", tc.name)
		}
	}
}

func TestParseLinePreservesT3CodeSurfaceAcrossSDKAndCLILines(t *testing.T) {
	var m Meta
	ParseLine(0, []byte(`{"type":"user","uuid":"u1","entrypoint":"sdk-ts","message":{"role":"user","content":"hi"}}`), &m)
	ParseLine(1, []byte(`{"type":"attachment","uuid":"e1","attachment":{"type":"environment","snapshot":{"additionalWorkingDirectories":["/Users/example/.t3/userdata/attachments"]}}}`), &m)
	if m.Surface != SurfaceT3Code {
		t.Fatalf("after environment attachment: surface = %q, want %q", m.Surface, SurfaceT3Code)
	}
	// Later SDK or default CLI lines do not erase a verified T3 Code surface.
	ParseLine(2, []byte(`{"type":"assistant","uuid":"a1","entrypoint":"sdk-ts","message":{"role":"assistant","content":[{"type":"text","text":"ok"}]}}`), &m)
	ParseLine(3, []byte(`{"type":"assistant","uuid":"a2","entrypoint":"cli","message":{"role":"assistant","content":[{"type":"text","text":"ok"}]}}`), &m)
	if m.Surface != SurfaceT3Code {
		t.Fatalf("after sdk/cli lines: surface = %q, want %q", m.Surface, SurfaceT3Code)
	}
	// Opening in Claude Desktop still upgrades to desktop.
	ParseLine(4, []byte(`{"type":"user","uuid":"u2","entrypoint":"claude-desktop","message":{"role":"user","content":"next"}}`), &m)
	if m.Surface != SurfaceDesktop {
		t.Fatalf("after claude-desktop line: surface = %q, want %q", m.Surface, SurfaceDesktop)
	}
}

// A one-shot run of Claude Code's command line by a program (`claude -p`); the Agent SDKs' interactive hosts are not.
func TestClaudeOneShot(t *testing.T) {
	for in, want := range map[string]bool{"sdk-cli": true, "sdk-ts": false, "sdk-py": false, "cli": false, "claude-desktop": false, "": false} {
		if got := ClaudeOneShot(in); got != want {
			t.Errorf("ClaudeOneShot(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestReadHeadT3CodeSurfacesAndFalsePositiveGuard(t *testing.T) {
	dir := t.TempDir()
	longPrompt := strings.Repeat("a", 34*1024)
	cases := map[string]struct{ body, want string }{
		"t3-entry.jsonl": {`{"type":"user","uuid":"a","timestamp":"2026-01-01T00:00:00Z","cwd":"/w","entrypoint":"t3-code","message":{"role":"user","content":"hi"}}` + "\n", SurfaceT3Code},
		"t3-env.jsonl": {`{"type":"user","uuid":"u1","timestamp":"2026-01-01T00:00:00Z","cwd":"/w","entrypoint":"sdk-ts","message":{"role":"user","content":"hi"}}` + "\n" +
			`{"type":"attachment","uuid":"e1","attachment":{"type":"environment","snapshot":{"additionalWorkingDirectories":["/Users/example/.t3/userdata/attachments"]}}}` + "\n" +
			`{"type":"assistant","uuid":"a1","timestamp":"2026-01-01T00:00:01Z","entrypoint":"sdk-ts","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}` + "\n", SurfaceT3Code},
		"t3-env-past-32k.jsonl": {`{"type":"user","uuid":"u1","timestamp":"2026-01-01T00:00:00Z","cwd":"/w","entrypoint":"sdk-ts","message":{"role":"user","content":"` + longPrompt + `"}}` + "\n" +
			`{"type":"attachment","uuid":"e1","attachment":{"type":"environment","snapshot":{"additionalWorkingDirectories":["/Users/example/.t3/userdata/attachments"]}}}` + "\n" +
			strings.Repeat(`{"type":"assistant","uuid":"pad","timestamp":"2026-01-01T00:00:01Z","entrypoint":"sdk-ts","message":{"role":"assistant","content":[{"type":"text","text":"`+strings.Repeat("x", 4096)+`"}]}}`+"\n", 120), SurfaceT3Code},
		"t3-tools.jsonl": {`{"type":"user","uuid":"u1","timestamp":"2026-01-01T00:00:00Z","cwd":"/w","entrypoint":"cli","message":{"role":"user","content":"hi"}}` + "\n" +
			`{"type":"attachment","uuid":"d1","attachment":{"type":"deferred_tools_delta","addedNames":["mcp__t3-code__thread_list"]}}` + "\n", SurfaceT3Code},
		"cli-mentions-t3.jsonl": {`{"type":"user","uuid":"u1","timestamp":"2026-01-01T00:00:00Z","cwd":"/w","entrypoint":"cli","message":{"role":"user","content":"inspect ~/.t3/userdata/attachments and mcp__t3-code__"}}` + "\n" +
			`{"type":"assistant","uuid":"a1","timestamp":"2026-01-01T00:00:01Z","entrypoint":"cli","message":{"role":"assistant","content":[{"type":"text","text":"checked .t3/userdata/attachments"}]}}` + "\n", SurfaceCLI},
		"rollout-t3.jsonl":  {`{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"id":"t","cwd":"/w","originator":"T3 Code","cli_version":"1"}}` + "\n", SurfaceT3Code},
		"rollout-unk.jsonl": {`{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"id":"t","cwd":"/w","originator":"unknown-ide","cli_version":"1"}}` + "\n", ""},
	}
	for name, tc := range cases {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		head, _, _ := ReadHead(f)
		_ = f.Close()
		if head.Surface != tc.want {
			t.Errorf("%s: ReadHead surface = %q, want %q", name, head.Surface, tc.want)
		}
	}
}
