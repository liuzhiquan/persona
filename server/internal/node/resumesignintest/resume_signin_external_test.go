//go:build !windows

package resumesignintest_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/node"
	"github.com/nwverse/persona/server/internal/noderunner"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/testkit/fakeexe"
)

var realHostHome = os.Getenv("HOME")

func blockedHostDirs(testRoot string) []string {
	resolve := func(p string) string {
		if p == "" {
			return ""
		}
		if r, err := filepath.EvalSymlinks(filepath.Clean(p)); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	roots := []string{filepath.Clean(testRoot), resolve(testRoot)}
	var out []string
	seen := map[string]bool{}
	for _, cand := range []string{realHostHome, resolve(realHostHome)} {
		if cand == "" {
			continue
		}
		cand = filepath.Clean(cand)
		if seen[cand] {
			continue
		}
		seen[cand] = true
		containsTestRoot := false
		for _, r := range roots {
			if rel, err := filepath.Rel(cand, r); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				containsTestRoot = true
				break
			}
		}
		if !containsTestRoot {
			out = append(out, cand)
		}
	}
	return out
}

// TestMain keeps host shell variables from leaking into black-box node runs and dispatches runner subcommands.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "runner" {
		if err := noderunner.Command(context.Background(), os.Args[2:], "fixture"); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("PERSONA_NODE_TEST_ENV_CLEAN") == "" {
		_, legacyHome := compat.EnvNames("PERSONA_HOME")
		for _, k := range []string{
			"PERSONA_HOME", legacyHome, "PERSONA_AGENT", "PERSONA_ASSISTANT", "PERSONA_CURSOR_HOME",
			"PERSONA_SKILLS_DIR", "PERSONA_PLUGIN_SKILLS_DIR",
			"HERDR_SOCKET_PATH", "HERDR_SESSION", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "ANTHROPIC_BASE_URL",
			"PERSONA_MANAGED_LAUNCHER_SETTINGS", "PERSONA_MANAGED_LAUNCHER_CONFIG",
			"PERSONA_NODE_SESSION_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "ZDOTDIR",
			"TMUX", "TMUX_PANE", "HERDR_PANE_ID", "CODEX_THREAD_ID",
		} {
			_ = os.Unsetenv(k)
		}
		_ = os.Setenv("PERSONA_NODE_TEST_ENV_CLEAN", "1")
	}
	os.Exit(m.Run())
}

const signInCLIBody = `#!/bin/sh
case " $* " in
  *" --version "*|*" -v "*)
    echo "2.1.308 (Claude Code)"
    exit 0 ;;
  *" auth status "*)
    echo "${CLAUDE_CONFIG_DIR-unset}" >> "$CLI_FAKE_DIR/auth-runs"
    if [ -e "$CLI_FAKE_DIR/auth-unknown" ]; then echo 'not json'; exit 1; fi
    if [ -e "$CLI_FAKE_DIR/auth-only-dir" ]; then
      if [ -e "$CLI_FAKE_DIR/auth-dir" ] && [ "${CLAUDE_CONFIG_DIR+set}" = set ] && [ "$CLAUDE_CONFIG_DIR" = "$(cat "$CLI_FAKE_DIR/auth-dir")" ]; then
        echo '{"loggedIn": true, "authMethod": "claude.ai"}'; exit 0
      fi
      echo '{"loggedIn": false, "authMethod": "none"}'; exit 1
    fi
    if [ -e "$CLI_FAKE_DIR/auth-everywhere" ] || [ "${CLAUDE_CONFIG_DIR+set}" != set ] ||
      { [ -e "$CLI_FAKE_DIR/auth-dir" ] && [ "$CLAUDE_CONFIG_DIR" = "$(cat "$CLI_FAKE_DIR/auth-dir")" ]; }; then
      echo '{"loggedIn": true, "authMethod": "claude.ai"}'; exit 0
    fi
    echo '{"loggedIn": false, "authMethod": "none"}'; exit 1 ;;
esac
if [ "${CLAUDE_CONFIG_DIR+set}" = set ]; then
  dir=$CLAUDE_CONFIG_DIR
  printf 'set:%s\n' "$dir" > "$CLI_FAKE_DIR/cli-profile"
else
  dir=$HOME/.claude
  printf 'unset\n' > "$CLI_FAKE_DIR/cli-profile"
fi
printf '%s\n' "$$" > "$CLI_FAKE_DIR/cli-pid"
prev=
for a in "$@"; do
  if [ "$prev" = --resume ] && ! ls "$dir"/projects/*/"$a.jsonl" >/dev/null 2>&1; then
    echo "No conversation found with session ID: $a" >&2
    exit 1
  fi
  prev=$a
done
echo '{"type":"system","subtype":"init"}'
while IFS= read -r line; do
  case "$line" in
    *'"type":"user"'*)
      echo '{"type":"result","subtype":"success"}'
      echo done >> "$CLI_FAKE_DIR/turns-done" ;;
  esac
done
`

type harness struct {
	t           *testing.T
	root        string
	real        string
	home        string // symlink to real
	personaHome string
	fakeDir     string
	manager     *rpc.Peer

	mu        sync.Mutex
	lastState map[string]map[string]any
}

type harnessOpts struct {
	scoped      bool
	wrappers    map[string]string // launcher name -> CLAUDE_CONFIG_DIR relative to $HOME
	onlyAuthDir bool
}

func (h *harness) call(t *testing.T, method string, params any, out any) {
	t.Helper()
	if err := h.callErr(method, params, out); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

func (h *harness) callErr(method string, params any, out any) error {
	ctx, cancel := context.WithTimeout(h.t.Context(), 15*time.Second)
	defer cancel()
	return h.manager.Call(ctx, method, params, out)
}

func (h *harness) file(name string) string {
	b, _ := os.ReadFile(filepath.Join(h.fakeDir, name))
	return string(b)
}

func (h *harness) state(id string) map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lastState[id]
}

func (h *harness) waitForFileContains(t *testing.T, name string, count int) {
	t.Helper()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if strings.Count(h.file(name), "\n") >= count {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s to have %d lines (got %q)", name, count, h.file(name))
		}
		<-ticker.C
	}
}

func (h *harness) waitForSessionIdle(t *testing.T, id string) {
	t.Helper()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var reply struct {
			Sessions []proto.Session `json:"sessions"`
		}
		if err := h.callErr("sessions.list", map[string]any{}, &reply); err == nil {
			for _, s := range reply.Sessions {
				if s.SessionID == id && s.Status != proto.StatusWorking && s.State != proto.StateWorking {
					return
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for session %s to become idle", id)
		}
		<-ticker.C
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func writeProfileTranscript(t *testing.T, profile, cwd, id string) {
	t.Helper()
	b, err := json.Marshal(cwd)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(profile, "projects", "-assistant", id+".jsonl"),
		`{"type":"user","cwd":`+string(b)+`,"message":{"role":"user","content":"earlier"}}`+"\n")
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sameRealPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ra, ea := filepath.EvalSymlinks(filepath.Clean(a))
	rb, eb := filepath.EvalSymlinks(filepath.Clean(b))
	if ea == nil && eb == nil {
		return ra == rb
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func TestExternalShellLauncherSwitchToClaude(t *testing.T) {
	t.Run("path-wrapper-first-switch", func(t *testing.T) {
		id := "a5500000-0000-4000-8000-000000022601"
		h2 := startHarnessWithSeed(t, harnessOpts{
			wrappers: map[string]string{"claude-gpt": ".claude-gpt"},
		}, func(seed *harness) (string, string, string) {
			c := filepath.Join(seed.personaHome, "assistant")
			e := filepath.Join(seed.real, ".claude-gpt")
			writeProfileTranscript(t, e, c, id)
			writeFile(t, filepath.Join(e, "projects", "-assistant", id, "subagents", "agent-a.jsonl"), "{}\n")
			return id, c, e
		}, "claude-gpt")
		var res map[string]any
		h2.call(t, "assistant.send", map[string]any{
			"launcher": "claude", "cwd": h2.assistantCwd(), "text": "hello",
			"session_id": id, "model_fingerprint": "ext-signin-test",
		}, &res)
		if got := h2.file("cli-profile"); got != "unset\n" {
			t.Fatalf("child CLAUDE_CONFIG_DIR = %q, want unset", got)
		}
		moved := filepath.Join(h2.real, ".claude", "projects", "-assistant")
		for _, p := range []string{
			filepath.Join(moved, id+".jsonl"),
			filepath.Join(moved, id, "subagents", "agent-a.jsonl"),
			filepath.Join(h2.real, ".claude-gpt", "projects", "-assistant", id+".jsonl"),
			filepath.Join(h2.real, ".claude-gpt", "projects", "-assistant", id, "subagents", "agent-a.jsonl"),
		} {
			if !fileExists(p) {
				t.Fatalf("%s missing", p)
			}
		}
		if st := h2.state(id); st["config_dir"] != "default" || st["launcher"] != "claude" {
			t.Fatalf("recorded state = %v, want config_dir=default launcher=claude", st)
		}
	})

	t.Run("path-wrapper-after-prior-failed-switch", func(t *testing.T) {
		id := "a5500000-0000-4000-8000-000000022602"
		h := startHarnessWithSeed(t, harnessOpts{
			wrappers: map[string]string{"claude-gpt": ".claude-gpt"},
		}, func(seed *harness) (string, string, string) {
			c := filepath.Join(seed.personaHome, "assistant")
			e := filepath.Join(seed.real, ".claude-gpt")
			writeProfileTranscript(t, e, c, id)
			return id, c, e
		}, "claude")
		var res map[string]any
		h.call(t, "assistant.send", map[string]any{
			"launcher": "claude", "cwd": h.assistantCwd(), "text": "hello",
			"session_id": id, "model_fingerprint": "ext-signin-retry",
		}, &res)
		if got := h.file("cli-profile"); got != "unset\n" {
			t.Fatalf("child CLAUDE_CONFIG_DIR = %q, want unset", got)
		}
		if !fileExists(filepath.Join(h.real, ".claude", "projects", "-assistant", id+".jsonl")) {
			t.Fatal("transcript not copied to ~/.claude")
		}
		if !fileExists(filepath.Join(h.real, ".claude-gpt", "projects", "-assistant", id+".jsonl")) {
			t.Fatal("original transcript missing")
		}
	})

	for _, signedIn := range []bool{false, true} {
		name := "path-wrapper-own-profile-signed-out"
		if signedIn {
			name = "path-wrapper-own-profile-signed-in"
		}
		t.Run(name, func(t *testing.T) {
			id := "a5500000-0000-4000-8000-000000022603"
			h := startHarnessWithSeed(t, harnessOpts{
				wrappers: map[string]string{"claude-gpt": ".claude-gpt"},
			}, func(seed *harness) (string, string, string) {
				c := filepath.Join(seed.personaHome, "assistant")
				e := filepath.Join(seed.real, ".claude-gpt")
				writeProfileTranscript(t, e, c, id)
				own := filepath.Join(seed.personaHome, "profiles", "claude")
				if err := os.MkdirAll(own, 0o700); err != nil {
					t.Fatal(err)
				}
				if signedIn {
					writeFile(t, filepath.Join(seed.fakeDir, "auth-dir"), own)
				}
				return id, c, e
			}, "claude-gpt")
			var res map[string]any
			h.call(t, "assistant.send", map[string]any{
				"launcher": "claude", "cwd": h.assistantCwd(), "text": "hello",
				"session_id": id, "model_fingerprint": "ext-own-profile",
			}, &res)
			own := filepath.Join(h.personaHome, "profiles", "claude")
			wantAt := filepath.Join(h.real, ".claude")
			if signedIn {
				wantAt = own
			}
			if !fileExists(filepath.Join(wantAt, "projects", "-assistant", id+".jsonl")) {
				t.Fatalf("transcript not copied to %s", wantAt)
			}
			if !signedIn && fileExists(filepath.Join(own, "projects", "-assistant", id+".jsonl")) {
				t.Fatal("copied to signed-out Persona private profile")
			}
			if !fileExists(filepath.Join(h.real, ".claude-gpt", "projects", "-assistant", id+".jsonl")) {
				t.Fatal("original transcript missing")
			}
		})
	}

	t.Run("zshrc-function-wrapper", func(t *testing.T) {
		t.Setenv("SHELL", "/bin/zsh")
		id := "a5500000-0000-4000-8000-000000022604"
		h := startHarnessWithSeed(t, harnessOpts{}, func(seed *harness) (string, string, string) {
			c := filepath.Join(seed.personaHome, "assistant")
			e := filepath.Join(seed.real, ".claude-work-fn")
			writeProfileTranscript(t, e, c, id)
			writeFile(t, filepath.Join(seed.real, ".zshrc"),
				`function cc_work { CLAUDE_CONFIG_DIR=`+shellQuote(e)+` command claude "$@"; }`+"\n")
			return id, c, e
		}, "cc_work")
		var res map[string]any
		h.call(t, "assistant.send", map[string]any{
			"launcher": "claude", "cwd": h.assistantCwd(), "text": "hello",
			"session_id": id, "model_fingerprint": "ext-zshrc-fn",
		}, &res)
		if got := h.file("cli-profile"); got != "unset\n" {
			t.Fatalf("child CLAUDE_CONFIG_DIR = %q, want unset", got)
		}
		if !fileExists(filepath.Join(h.real, ".claude", "projects", "-assistant", id+".jsonl")) {
			t.Fatal("transcript not copied to ~/.claude")
		}
		if !fileExists(filepath.Join(h.real, ".claude-work-fn", "projects", "-assistant", id+".jsonl")) {
			t.Fatal("original transcript missing")
		}
	})

	t.Run("helper-listed-zshrc-function-after-failed-switch", func(t *testing.T) {
		t.Setenv("SHELL", "/bin/zsh")
		id := "a5500000-0000-4000-8000-000000022605"
		h := startHarnessWithSeed(t, harnessOpts{}, func(seed *harness) (string, string, string) {
			c := filepath.Join(seed.personaHome, "assistant")
			e := filepath.Join(seed.real, ".claude-helper-fn")
			writeProfileTranscript(t, e, c, id)
			writeFile(t, filepath.Join(seed.real, ".zshrc"),
				"_claude_launchers() { echo cc_fn; }\n"+
					`function cc_fn { CLAUDE_CONFIG_DIR=`+shellQuote(e)+` command claude "$@"; }`+"\n")
			return id, c, e
		}, "claude")
		var res map[string]any
		h.call(t, "assistant.send", map[string]any{
			"launcher": "claude", "cwd": h.assistantCwd(), "text": "hello",
			"session_id": id, "model_fingerprint": "ext-helper-fn",
		}, &res)
		if got := h.file("cli-profile"); got != "unset\n" {
			t.Fatalf("child CLAUDE_CONFIG_DIR = %q, want unset", got)
		}
		if !fileExists(filepath.Join(h.real, ".claude", "projects", "-assistant", id+".jsonl")) {
			t.Fatal("transcript not copied to ~/.claude")
		}
		if !fileExists(filepath.Join(h.real, ".claude-helper-fn", "projects", "-assistant", id+".jsonl")) {
			t.Fatal("original transcript missing")
		}
	})

	t.Run("idle-live-process-restarts-and-migrates", func(t *testing.T) {
		id := "a5500000-0000-4000-8000-000000022606"
		h := startHarnessWithSeed(t, harnessOpts{
			wrappers: map[string]string{"claude-gpt": ".claude-gpt"},
		}, func(seed *harness) (string, string, string) {
			c := filepath.Join(seed.personaHome, "assistant")
			e := filepath.Join(seed.real, ".claude-gpt")
			writeProfileTranscript(t, e, c, id)
			return id, c, e
		}, "claude-gpt")
		var res map[string]any
		h.call(t, "assistant.send", map[string]any{
			"launcher": "claude-gpt", "cwd": h.assistantCwd(), "text": "first",
			"session_id": id, "model_fingerprint": "ext-live-1",
		}, &res)
		h.waitForFileContains(t, "turns-done", 1)
		h.waitForSessionIdle(t, id)
		oldPID := strings.TrimSpace(h.file("cli-pid"))
		if oldPID == "" {
			t.Fatal("expected first claude-gpt pid")
		}

		h.call(t, "assistant.send", map[string]any{
			"launcher": "claude", "cwd": h.assistantCwd(), "text": "continue",
			"session_id": id, "model_fingerprint": "ext-live-2",
		}, &res)
		h.waitForFileContains(t, "turns-done", 2)
		newPID := strings.TrimSpace(h.file("cli-pid"))
		if newPID == "" || newPID == oldPID {
			t.Fatalf("expected restart onto new claude process (old=%q new=%q)", oldPID, newPID)
		}
		if got := h.file("cli-profile"); got != "unset\n" {
			t.Fatalf("child CLAUDE_CONFIG_DIR = %q, want unset", got)
		}
		if !fileExists(filepath.Join(h.real, ".claude", "projects", "-assistant", id+".jsonl")) {
			t.Fatal("transcript not copied to ~/.claude")
		}
		if !fileExists(filepath.Join(h.real, ".claude-gpt", "projects", "-assistant", id+".jsonl")) {
			t.Fatal("original transcript missing")
		}
		if st := h.state(id); st["config_dir"] != "default" || st["launcher"] != "claude" {
			t.Fatalf("recorded state = %v, want config_dir=default launcher=claude", st)
		}
	})

	t.Run("claude-auth-status-redirects-from-external-shell-launcher", func(t *testing.T) {
		id := "a5500000-0000-4000-8000-000000022607"
		h := startHarnessWithSeed(t, harnessOpts{
			wrappers: map[string]string{"claude-gpt": ".claude-gpt"},
		}, func(seed *harness) (string, string, string) {
			c := filepath.Join(seed.personaHome, "assistant")
			e := filepath.Join(seed.real, ".claude-gpt")
			writeProfileTranscript(t, e, c, id)
			own := filepath.Join(seed.personaHome, "profiles", "claude")
			writeFile(t, filepath.Join(seed.fakeDir, "auth-dir"), own)
			return id, c, e
		}, "claude-gpt")
		var status proto.ClaudeAuthStatus
		h.call(t, "claude.auth_status", map[string]any{
			"name": "claude", "purpose": "assistant", "conversation": id,
		}, &status)
		if status.State != proto.ClaudeLoggedIn {
			t.Fatalf("auth status = %+v, want logged_in (checked %q)", status, h.file("auth-runs"))
		}
		firstRun := strings.TrimSpace(h.file("auth-runs"))
		own := filepath.Join(h.personaHome, "profiles", "claude")
		if !sameRealPath(firstRun, own) {
			t.Fatalf("auth status checked %q, want %q (not .claude-gpt)", firstRun, own)
		}
		// Unowned explicit custom config_dir must still be checked directly.
		unowned := filepath.Join(h.real, ".claude-unowned")
		if err := os.MkdirAll(unowned, 0o700); err != nil {
			t.Fatal(err)
		}
		var unownedStatus proto.ClaudeAuthStatus
		h.call(t, "claude.auth_status", map[string]any{
			"name": "claude", "purpose": "assistant", "config_dir": unowned,
		}, &unownedStatus)
		if unownedStatus.State != proto.ClaudeNotLoggedIn {
			t.Fatalf("unowned auth status = %+v, want not_logged_in (checked %q)", unownedStatus, h.file("auth-runs"))
		}
	})
}

func TestExternalShellLauncherSecurityBoundaries(t *testing.T) {
	// P1 regression (#38546 review): a managed launcher gw sets CLAUDE_CONFIG_DIR to a direct child of <data>/profiles
	// whose basename ("gw-config") differs from "gw". Neither st.Launcher == "gw" nor overwritten st.Launcher == "claude"
	// may ever copy or migrate the conversation out of <data>/profiles/gw-config.
	for _, recorded := range []string{"gw", "claude"} {
		t.Run("managed-custom-dir-under-profiles-never-moves-"+recorded, func(t *testing.T) {
			id := "a5500000-0000-4000-8000-000000030101"
			h := startHarnessWithSeed(t, harnessOpts{}, func(seed *harness) (string, string, string) {
				c := filepath.Join(seed.personaHome, "assistant")
				gwConfig := filepath.Join(seed.personaHome, "profiles", "gw-config")
				writeProfileTranscript(t, gwConfig, c, id)
				return id, c, gwConfig
			}, recorded)
			gwConfig := filepath.Join(h.personaHome, "profiles", "gw-config")
			var okRes map[string]any
			h.call(t, "launchers.managed", map[string]any{
				"launchers": []proto.ManagedLauncher{{
					Name:    "gw",
					Kind:    "api",
					API:     "messages",
					BaseURL: "https://gw.example.com",
					APIKey:  "sk-test",
					Env:     "CLAUDE_CONFIG_DIR=" + gwConfig,
				}},
			}, &okRes)
			var sendRes map[string]any
			h.call(t, "assistant.send", map[string]any{
				"launcher": "claude", "cwd": h.assistantCwd(), "text": "hello",
				"session_id": id, "model_fingerprint": "p1-managed-custom",
			}, &sendRes)
			if fileExists(filepath.Join(h.real, ".claude", "projects", "-assistant", id+".jsonl")) {
				t.Fatalf("P1 violation: managed custom dir under profiles copied to ~/.claude (recorded=%s)", recorded)
			}
			if !fileExists(filepath.Join(gwConfig, "projects", "-assistant", id+".jsonl")) {
				t.Fatal("original transcript in gw-config missing")
			}
			gotProfile := strings.TrimSpace(h.file("cli-profile"))
			if gotProfile == "unset" || !sameRealPath(strings.TrimPrefix(gotProfile, "set:"), gwConfig) {
				t.Fatalf("child CLAUDE_CONFIG_DIR = %q, want set:%s", gotProfile, gwConfig)
			}
			if st := h.state(id); st != nil && st["config_dir"] == "default" {
				t.Fatalf("state config_dir moved to default: %v", st)
			}
		})
	}

	for _, tc := range []struct {
		name     string
		explicit bool
	}{
		{"default", false},
		{"explicit-home-claude", true},
	} {
		t.Run("expired-default-never-moves-to-persona-private-"+tc.name, func(t *testing.T) {
			id := "a5500000-0000-4000-8000-000000030001"
			h := startHarnessWithSeed(t, harnessOpts{onlyAuthDir: true}, func(seed *harness) (string, string, string) {
				c := filepath.Join(seed.personaHome, "assistant")
				homeClaude := filepath.Join(seed.real, ".claude")
				writeProfileTranscript(t, homeClaude, c, id)
				own := filepath.Join(seed.personaHome, "profiles", "claude")
				if err := os.MkdirAll(own, 0o700); err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(seed.fakeDir, "auth-dir"), own)
				if tc.explicit {
					return id, c, homeClaude
				}
				return id, c, "default"
			}, "claude")
			own := filepath.Join(h.personaHome, "profiles", "claude")
			var sendRes map[string]any
			h.call(t, "assistant.send", map[string]any{
				"launcher": "claude", "cwd": h.assistantCwd(), "text": "hello",
				"session_id": id, "model_fingerprint": "exp-default",
			}, &sendRes)
			if fileExists(filepath.Join(own, "projects", "-assistant", id+".jsonl")) {
				t.Fatal("expired user default ~/.claude copied to ~/.persona/profiles/claude")
			}
			if h.file("auth-runs") != "" {
				t.Fatalf("unexpected auth status probes: %q", h.file("auth-runs"))
			}
		})
	}

	t.Run("expired-claude-start-dir-never-moves-to-persona-private", func(t *testing.T) {
		id := "a5500000-0000-4000-8000-000000030002"
		h := startHarnessWithSeed(t, harnessOpts{onlyAuthDir: true}, func(seed *harness) (string, string, string) {
			c := filepath.Join(seed.personaHome, "assistant")
			startDir := filepath.Join(seed.real, ".claude-start")
			writeProfileTranscript(t, startDir, c, id)
			own := filepath.Join(seed.personaHome, "profiles", "claude")
			if err := os.MkdirAll(own, 0o700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(seed.fakeDir, "auth-dir"), own)
			return id, c, startDir
		}, "claude")
		startDir := filepath.Join(h.real, ".claude-start")
		var cfgRes map[string]any
		h.call(t, "node.configure", map[string]any{"claude_start_dir": startDir}, &cfgRes)
		var sendRes map[string]any
		h.call(t, "assistant.send", map[string]any{
			"launcher": "claude", "cwd": h.assistantCwd(), "text": "hello",
			"session_id": id, "model_fingerprint": "exp-start-dir",
		}, &sendRes)
		own := filepath.Join(h.personaHome, "profiles", "claude")
		if fileExists(filepath.Join(own, "projects", "-assistant", id+".jsonl")) {
			t.Fatal("expired claude_start_dir copied to ~/.persona/profiles/claude")
		}
	})

	t.Run("expired-shell-exported-config-dir-never-moves-to-persona-private", func(t *testing.T) {
		t.Setenv("SHELL", "/bin/zsh")
		id := "a5500000-0000-4000-8000-000000030003"
		h := startHarnessWithSeed(t, harnessOpts{onlyAuthDir: true}, func(seed *harness) (string, string, string) {
			c := filepath.Join(seed.personaHome, "assistant")
			shellDir := filepath.Join(seed.real, ".claude-shell")
			writeProfileTranscript(t, shellDir, c, id)
			writeFile(t, filepath.Join(seed.real, ".zshrc"), "export CLAUDE_CONFIG_DIR="+shellQuote(shellDir)+"\n")
			own := filepath.Join(seed.personaHome, "profiles", "claude")
			if err := os.MkdirAll(own, 0o700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(seed.fakeDir, "auth-dir"), own)
			return id, c, shellDir
		}, "claude")
		var sendRes map[string]any
		h.call(t, "assistant.send", map[string]any{
			"launcher": "claude", "cwd": h.assistantCwd(), "text": "hello",
			"session_id": id, "model_fingerprint": "exp-shell-dir",
		}, &sendRes)
		own := filepath.Join(h.personaHome, "profiles", "claude")
		if fileExists(filepath.Join(own, "projects", "-assistant", id+".jsonl")) {
			t.Fatal("expired shell-exported CLAUDE_CONFIG_DIR copied to ~/.persona/profiles/claude")
		}
	})

	t.Run("explicit-non-launcher-config-dir-never-moves", func(t *testing.T) {
		id := "a5500000-0000-4000-8000-000000030004"
		h := startHarnessWithSeed(t, harnessOpts{}, func(seed *harness) (string, string, string) {
			c := filepath.Join(seed.personaHome, "assistant")
			other := filepath.Join(seed.real, ".claude-custom-unowned")
			writeProfileTranscript(t, other, c, id)
			return id, c, other
		}, "claude")
		var sendRes map[string]any
		h.call(t, "assistant.send", map[string]any{
			"launcher": "claude", "cwd": h.assistantCwd(), "text": "hello",
			"session_id": id, "model_fingerprint": "unowned-dir",
		}, &sendRes)
		if fileExists(filepath.Join(h.real, ".claude", "projects", "-assistant", id+".jsonl")) {
			t.Fatal("unowned config_dir copied")
		}
		if h.file("auth-runs") != "" {
			t.Fatalf("unexpected auth probes for unowned dir: %q", h.file("auth-runs"))
		}
	})

	t.Run("managed-private-profile-still-refused", func(t *testing.T) {
		id := "a5500000-0000-4000-8000-000000030005"
		h := startHarnessWithSeed(t, harnessOpts{}, func(seed *harness) (string, string, string) {
			c := filepath.Join(seed.personaHome, "assistant")
			private := filepath.Join(seed.personaHome, "profiles", "gateway")
			writeProfileTranscript(t, private, c, id)
			return id, c, private
		}, "gateway")
		var okRes map[string]any
		h.call(t, "launchers.managed", map[string]any{
			"launchers": []proto.ManagedLauncher{{Name: "gateway", Kind: "api", API: "messages", Model: "gateway-model"}},
		}, &okRes)
		var sendRes map[string]any
		err := h.callErr("assistant.send", map[string]any{
			"launcher": "claude", "cwd": h.assistantCwd(), "text": "hello",
			"session_id": id, "model_fingerprint": "managed-private",
		}, &sendRes)
		var rpcErr *rpc.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != "assistant_launcher_profile_switch" {
			t.Fatalf("got err=%v, want assistant_launcher_profile_switch", err)
		}
		if fileExists(filepath.Join(h.real, ".claude", "projects", "-assistant", id+".jsonl")) {
			t.Fatal("managed private profile copied")
		}
	})

	for _, recorded := range []string{"gw-custom", "claude"} {
		t.Run("managed-custom-config-dir-never-moves-"+recorded, func(t *testing.T) {
			id := "a5500000-0000-4000-8000-000000030006"
			h := startHarnessWithSeed(t, harnessOpts{
				wrappers: map[string]string{"gw-custom": ".claude-managed-custom"},
			}, func(seed *harness) (string, string, string) {
				c := filepath.Join(seed.personaHome, "assistant")
				extDir := filepath.Join(seed.real, ".claude-managed-custom")
				writeProfileTranscript(t, extDir, c, id)
				return id, c, extDir
			}, recorded)
			extDir := filepath.Join(h.real, ".claude-managed-custom")
			var okRes map[string]any
			h.call(t, "launchers.managed", map[string]any{
				"launchers": []proto.ManagedLauncher{{
					Name:    "gw-custom",
					Kind:    "api",
					API:     "messages",
					BaseURL: "https://gw.example.com",
					APIKey:  "sk-test",
					Env:     "CLAUDE_CONFIG_DIR=" + extDir,
				}},
			}, &okRes)
			var sendRes map[string]any
			h.call(t, "assistant.send", map[string]any{
				"launcher": "claude", "cwd": h.assistantCwd(), "text": "hello",
				"session_id": id, "model_fingerprint": "managed-custom-ext",
			}, &sendRes)
			if fileExists(filepath.Join(h.real, ".claude", "projects", "-assistant", id+".jsonl")) {
				t.Fatal("managed custom CLAUDE_CONFIG_DIR copied")
			}
		})
	}

	t.Run("scoped-node-never-moves", func(t *testing.T) {
		id := "a5500000-0000-4000-8000-000000030007"
		h := startHarnessWithSeed(t, harnessOpts{
			scoped:   true,
			wrappers: map[string]string{"claude-gpt": ".claude-gpt"},
		}, func(seed *harness) (string, string, string) {
			c := filepath.Join(seed.personaHome, "session-dir")
			extDir := filepath.Join(seed.real, ".claude-gpt")
			writeProfileTranscript(t, extDir, c, id)
			scopedClaude := filepath.Join(seed.personaHome, "scoped-claude")
			writeProfileTranscript(t, scopedClaude, c, id)
			return id, c, extDir
		}, "claude-gpt")
		var sendRes map[string]any
		h.call(t, "assistant.send", map[string]any{
			"launcher": "claude", "cwd": filepath.Join(h.personaHome, "session-dir"), "text": "hello",
			"session_id": id, "model_fingerprint": "scoped-node",
		}, &sendRes)
		if fileExists(filepath.Join(h.real, ".claude", "projects", "-assistant", id+".jsonl")) {
			t.Fatal("scoped node copied transcript to ~/.claude")
		}
		gotProfile := strings.TrimSpace(h.file("cli-profile"))
		if !sameRealPath(strings.TrimPrefix(gotProfile, "set:"), filepath.Join(h.personaHome, "scoped-claude")) {
			t.Fatalf("scoped node child CLAUDE_CONFIG_DIR = %q, want scoped-claude", gotProfile)
		}
	})

	t.Run("target-wrapper-own-profile-still-conflicts", func(t *testing.T) {
		t.Setenv("SHELL", "/bin/zsh")
		id := "a5500000-0000-4000-8000-000000030008"
		h := startHarnessWithSeed(t, harnessOpts{
			wrappers: map[string]string{"claude-gpt": ".claude-gpt"},
		}, func(seed *harness) (string, string, string) {
			c := filepath.Join(seed.personaHome, "assistant")
			extDir := filepath.Join(seed.real, ".claude-gpt")
			otherWrapperDir := filepath.Join(seed.real, ".claude-other-wrapper")
			writeProfileTranscript(t, extDir, c, id)
			writeFile(t, filepath.Join(seed.real, ".zshrc"),
				`function cc_other { CLAUDE_CONFIG_DIR=`+shellQuote(otherWrapperDir)+` command claude "$@"; }`+"\n")
			return id, c, extDir
		}, "claude-gpt")
		var sendRes map[string]any
		err := h.callErr("assistant.send", map[string]any{
			"launcher": "cc_other", "cwd": h.assistantCwd(), "text": "hello",
			"session_id": id, "model_fingerprint": "wrapper-conflict",
		}, &sendRes)
		if err == nil || !strings.Contains(err.Error(), "conflicts with the launcher's own profile") {
			t.Fatalf("got err=%v, want wrapper conflict", err)
		}
		if fileExists(filepath.Join(h.real, ".claude-other-wrapper", "projects", "-assistant", id+".jsonl")) {
			t.Fatal("copied into conflicting wrapper profile")
		}
		if fileExists(filepath.Join(h.real, ".claude", "projects", "-assistant", id+".jsonl")) {
			t.Fatal("copied into ~/.claude despite target wrapper own profile")
		}
	})

	t.Run("held-live-process-never-copies-running-subagent", func(t *testing.T) {
		id := "a5500000-0000-4000-8000-000000030009"
		h := startHarnessWithSeed(t, harnessOpts{
			wrappers: map[string]string{"claude-gpt": ".claude-gpt"},
		}, func(seed *harness) (string, string, string) {
			c := filepath.Join(seed.personaHome, "assistant")
			extDir := filepath.Join(seed.real, ".claude-gpt")
			writeProfileTranscript(t, extDir, c, id)
			return id, c, extDir
		}, "claude-gpt")
		var sendRes map[string]any
		h.call(t, "assistant.send", map[string]any{
			"launcher": "claude-gpt", "cwd": h.assistantCwd(), "text": "first",
			"session_id": id, "model_fingerprint": "held-1",
		}, &sendRes)
		h.waitForFileContains(t, "turns-done", 1)
		h.waitForSessionIdle(t, id)

		extDir := filepath.Join(h.real, ".claude-gpt")
		writeFile(t, filepath.Join(extDir, "projects", "-assistant", id, "subagents", "agent-live.meta.json"),
			`{"finished":false,"toolUseId":"toolu_live"}`)

		h.call(t, "assistant.send", map[string]any{
			"launcher": "claude", "cwd": h.assistantCwd(), "text": "switch",
			"session_id": id, "model_fingerprint": "held-2",
		}, &sendRes)
		if fileExists(filepath.Join(h.real, ".claude", "projects", "-assistant", id+".jsonl")) {
			t.Fatal("copied transcript while running subagent held the live process")
		}
	})

	for _, tc := range []struct{ name, marker string }{
		{"already-signed-in-there", "auth-everywhere"},
		{"auth-unknown", "auth-unknown"},
		{"signed-in-nowhere", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := "a5500000-0000-4000-8000-000000030010"
			h := startHarnessWithSeed(t, harnessOpts{
				wrappers: map[string]string{"claude-gpt": ".claude-gpt"},
			}, func(seed *harness) (string, string, string) {
				c := filepath.Join(seed.personaHome, "assistant")
				extDir := filepath.Join(seed.real, ".claude-gpt")
				writeProfileTranscript(t, extDir, c, id)
				if tc.marker != "" {
					writeFile(t, filepath.Join(seed.fakeDir, tc.marker), "")
				}
				return id, c, extDir
			}, "claude-gpt")
			if tc.marker == "" {
				var cfgRes map[string]any
				h.call(t, "node.configure", map[string]any{"claude_start_dir": filepath.Join(h.real, "elsewhere")}, &cfgRes)
			}
			var sendRes map[string]any
			h.call(t, "assistant.send", map[string]any{
				"launcher": "claude", "cwd": h.assistantCwd(), "text": "hello",
				"session_id": id, "model_fingerprint": "noop-" + tc.name,
			}, &sendRes)
			if fileExists(filepath.Join(h.real, ".claude", "projects", "-assistant", id+".jsonl")) {
				t.Fatal("copied transcript unexpectedly")
			}
		})
	}
}

func (h *harness) assistantCwd() string {
	return filepath.Join(h.personaHome, "assistant")
}

// startHarnessWithSeed prepares isolated directories and transcripts before node starts so state.load returns
// the exact seeded session entry.
func startHarnessWithSeed(t *testing.T, opts harnessOpts, seed func(*harness) (id, cwd, configDir string), recordedLauncher string) *harness {
	t.Helper()
	root, err := os.MkdirTemp("", "rs-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })

	real := filepath.Join(root, "real")
	link := filepath.Join(root, "h")
	fakeDir := filepath.Join(root, "fake")
	binDir := filepath.Join(real, "bin")
	personaHome := filepath.Join(link, ".persona")
	if opts.scoped {
		personaHome = filepath.Join(link, ".persona-scoped")
	}
	for _, d := range []string{binDir, fakeDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(personaHome, 0o700); err != nil {
		t.Fatal(err)
	}
	fakeexe.WriteMode(t, filepath.Join(binDir, "claude"), signInCLIBody, 0o700)
	for name, extName := range opts.wrappers {
		script := "#!/bin/sh\nexport CLAUDE_CONFIG_DIR=\"$HOME/" + extName + "\"\nexec claude \"$@\"\n"
		fakeexe.WriteMode(t, filepath.Join(binDir, name), script, 0o700)
	}
	if opts.onlyAuthDir {
		writeFile(t, filepath.Join(fakeDir, "auth-only-dir"), "")
	}

	h := &harness{
		t:           t,
		root:        root,
		real:        real,
		home:        link,
		personaHome: personaHome,
		fakeDir:     fakeDir,
		lastState:   map[string]map[string]any{},
	}
	id, cwd, cfgDir := seed(h)
	sessions := map[string]any{
		id: map[string]any{
			"launcher":     recordedLauncher,
			"cwd":          cwd,
			"config_dir":   cfgDir,
			"origin_known": true,
		},
	}

	t.Setenv("HOME", link)
	t.Setenv("PERSONA_HOME", personaHome)
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	t.Setenv("CLI_FAKE_DIR", fakeDir)
	t.Setenv("PERSONA_SKILLS_DIR", filepath.Join(root, "skills"))
	t.Setenv("PERSONA_PLUGIN_SKILLS_DIR", filepath.Join(root, "plugin-skills"))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	_ = os.Unsetenv("CLAUDE_CONFIG_DIR")
	t.Setenv("PERSONA_NODE_SESSION_DIR", "")
	_ = os.Unsetenv("PERSONA_NODE_SESSION_DIR")
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	t.Setenv("HERDR_PANE_ID", "")
	t.Setenv("CODEX_THREAD_ID", "")
	if opts.scoped {
		sessDir := filepath.Join(personaHome, "session-dir")
		claudeDir := filepath.Join(personaHome, "scoped-claude")
		codexDir := filepath.Join(personaHome, "scoped-codex")
		for _, d := range []string{sessDir, claudeDir, codexDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PERSONA_NODE_SESSION_DIR", sessDir)
		t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
		t.Setenv("CODEX_HOME", codexDir)
	} else {
		emptyCodex := filepath.Join(root, "empty-codex")
		if err := os.MkdirAll(emptyCodex, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CODEX_HOME", emptyCodex)
	}

	n, err := node.New("0.15.0-test")
	if err != nil {
		t.Fatalf("node.New: %v", err)
	}

	cNode, cMgr := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- n.Serve(ctx, cNode, cNode, nil)
	}()

	stateReady := make(chan struct{})
	var readyOnce sync.Once
	manager := rpc.New("manager", cMgr)
	manager.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		switch method {
		case "state.load":
			readyOnce.Do(func() { close(stateReady) })
			return map[string]any{"sessions": sessions}, nil
		case "assistant.model":
			return map[string]any{"launcher": "claude", "origin": "user", "origin_known": true}, nil
		case "assistant.context":
			return map[string]any{"context": ""}, nil
		case "assistant.state.get":
			return map[string]any{"states": map[string]any{}}, nil
		case "assistant.state.set", "assistant.context.ack", "mcp.tools":
			return map[string]any{"ok": true, "tools": []any{}}, nil
		default:
			return map[string]any{"ok": true}, nil
		}
	}
	manager.OnEvent = func(event string, raw json.RawMessage) {
		if event != "state.put" {
			return
		}
		var p struct {
			SessionID string         `json:"session_id"`
			State     map[string]any `json:"state"`
		}
		if json.Unmarshal(raw, &p) == nil && p.SessionID != "" && p.State != nil {
			h.mu.Lock()
			h.lastState[p.SessionID] = p.State
			h.mu.Unlock()
		}
	}
	h.manager = manager

	mgrDone := make(chan struct{})
	go func() {
		defer close(mgrDone)
		_ = manager.Serve(ctx, cMgr)
	}()

	var stopOnce sync.Once
	t.Cleanup(func() {
		stopOnce.Do(func() {
			cancel()
			_ = cMgr.Close()
			_ = cNode.Close()
			select {
			case <-serveErr:
			case <-time.After(10 * time.Second):
			}
			select {
			case <-mgrDone:
			case <-time.After(5 * time.Second):
			}
		})
	})

	cfgParams := map[string]any{
		"machine_id":      "test-box",
		"manager_id":      "assistant",
		"engines":         []string{},
		"extra_path":      []string{binDir},
		"herdr_autostart": false,
	}
	if blocked := blockedHostDirs(root); len(blocked) > 0 {
		cfgParams["claude_dirs_blocked"] = blocked
		cfgParams["codex_dirs_blocked"] = blocked
	}
	var cfgRes map[string]any
	h.call(t, "node.configure", cfgParams, &cfgRes)
	select {
	case <-stateReady:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for node state.load")
	}
	return h
}
