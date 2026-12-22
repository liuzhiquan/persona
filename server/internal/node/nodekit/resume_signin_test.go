package nodekit

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestAssistantProfileHeld(t *testing.T) {
	cases := []struct {
		name              string
		running           bool
		alive             bool
		working           bool
		releaseCompaction bool
		subagentBusy      bool
		want              bool
	}{
		{"idle-dead", false, false, false, false, false, false},
		{"idle-alive", false, true, false, false, false, false},
		{"running-same-launcher", true, true, false, false, false, true},
		{"running-flag-only", true, false, false, false, false, true},
		{"dead-with-flags", false, false, true, true, true, false},
		{"alive-working", false, true, true, false, false, true},
		{"alive-release-compaction", false, true, false, true, false, true},
		{"alive-subagent-busy", false, true, false, false, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := AssistantProfileHeld(tc.running, tc.alive, tc.working, tc.releaseCompaction, tc.subagentBusy); got != tc.want {
				t.Fatalf("AssistantProfileHeld(%v,%v,%v,%v,%v) = %v, want %v",
					tc.running, tc.alive, tc.working, tc.releaseCompaction, tc.subagentBusy, got, tc.want)
			}
		})
	}
}

func TestIsManagedCustomClaudeProfile(t *testing.T) {
	same := func(a, b string) bool { return filepath.Clean(a) == filepath.Clean(b) }
	resolve := func(l proto.ManagedLauncher) string {
		for _, part := range strings.Split(l.Env, "\n") {
			if v, ok := strings.CutPrefix(part, "CLAUDE_CONFIG_DIR="); ok {
				return v
			}
		}
		return ""
	}
	entries := []proto.ManagedLauncher{
		{Name: "gw-claude", Kind: "api", API: "messages", Env: "CLAUDE_CONFIG_DIR=/home/u/.claude-gw"},
		{Name: "gw-codex", Agent: "codex", Env: "CLAUDE_CONFIG_DIR=/home/u/.codex-gw"},
		{Name: "gw-empty", Kind: "api", API: "messages"},
	}
	if IsManagedCustomClaudeProfile("", entries, resolve, same) {
		t.Fatal("empty profile matched")
	}
	if !IsManagedCustomClaudeProfile("/home/u/.claude-gw", entries, resolve, same) {
		t.Fatal("claude managed custom dir did not match")
	}
	if IsManagedCustomClaudeProfile("/home/u/.codex-gw", entries, resolve, same) {
		t.Fatal("non-claude managed launcher matched")
	}
	if IsManagedCustomClaudeProfile("/home/u/.claude-other", entries, resolve, same) {
		t.Fatal("unrelated profile matched")
	}
}

func TestIsOtherShellLauncherProfile(t *testing.T) {
	home := "/home/u"
	profilesRoot := "/home/u/.persona/profiles"
	samePath := func(a, b string) bool {
		return a != "" && b != "" && filepath.Clean(a) == filepath.Clean(b)
	}
	withinPath := func(root, p string) bool {
		rel, err := filepath.Rel(root, p)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	sameProfile := func(a, b string) bool { return a == b || samePath(a, b) }
	configPath := func(s string) string {
		if s == "default" {
			return filepath.Join(home, ".claude")
		}
		return filepath.Clean(proto.ExpandHome(s, home))
	}
	isDesktop := func(name string) bool { return name == "claude-desktop" }
	noManaged := func(string) bool { return false }
	noCustom := func(string) bool { return false }
	noOwn := func(string) (string, error) { return "", nil }
	noShell := func() ([]proto.Launcher, error) { return nil, nil }

	call := func(selected, recorded string, private bool, opts ...func(*struct {
		launcher, defaultDir, userDir, legacy string
		legacyErr                             error
		isManaged, isCustom                   func(string) bool
		ownFn                                 func(string) (string, error)
		shellFn                               func() ([]proto.Launcher, error)
		probeFn                               func() bool
	})) bool {
		o := struct {
			launcher, defaultDir, userDir, legacy string
			legacyErr                             error
			isManaged, isCustom                   func(string) bool
			ownFn                                 func(string) (string, error)
			shellFn                               func() ([]proto.Launcher, error)
			probeFn                               func() bool
		}{
			launcher:   "claude",
			defaultDir: filepath.Join(home, ".claude"),
			userDir:    filepath.Join(home, ".claude"),
			legacy:     "default",
			isManaged:  noManaged,
			isCustom:   noCustom,
			ownFn:      noOwn,
			shellFn:    noShell,
		}
		for _, fn := range opts {
			fn(&o)
		}
		return IsOtherShellLauncherProfile(
			home, profilesRoot, o.launcher, selected, configPath(selected), private,
			o.defaultDir, o.userDir, recorded,
			func() (string, error) { return o.legacy, o.legacyErr },
			samePath, withinPath, sameProfile, configPath,
			o.isManaged, isDesktop, o.isCustom, o.ownFn, o.shellFn, o.probeFn,
		)
	}

	t.Run("private-profiles", func(t *testing.T) {
		if !call(filepath.Join(profilesRoot, "gateway"), "gateway", true) {
			t.Fatal("other non-managed private profile should return true")
		}
		if call(filepath.Join(profilesRoot, "claude"), "claude", true) {
			t.Fatal("target launcher's own private profile must return false")
		}
		if call(filepath.Join(profilesRoot, "gateway"), "gateway", true, func(o *struct {
			launcher, defaultDir, userDir, legacy string
			legacyErr                             error
			isManaged, isCustom                   func(string) bool
			ownFn                                 func(string) (string, error)
			shellFn                               func() ([]proto.Launcher, error)
			probeFn                               func() bool
		}) {
			o.isManaged = func(name string) bool { return name == "gateway" }
		}) {
			t.Fatal("managed private profile must return false")
		}
		if call(filepath.Join(profilesRoot, "gateway", "nested"), "gateway", false) {
			t.Fatal("nested dir under profilesRoot must return false")
		}
		// P1 regression (#38546 review): managed launcher gw sets CLAUDE_CONFIG_DIR to <profilesRoot>/gw-config
		// (a direct child of profilesRoot whose basename differs from "gw"). Managed checks must run before
		// the privateProfile fallback returns true, even after st.Launcher has been overwritten to "claude"
		// or while gw is withheld (env not yet pulled).
		gwConfig := filepath.Join(profilesRoot, "gw-config")
		t.Run("managed-custom-dir-under-profiles-recorded-gw", func(t *testing.T) {
			if call(gwConfig, "gw", true, func(o *struct {
				launcher, defaultDir, userDir, legacy string
				legacyErr                             error
				isManaged, isCustom                   func(string) bool
				ownFn                                 func(string) (string, error)
				shellFn                               func() ([]proto.Launcher, error)
				probeFn                               func() bool
			}) {
				o.isManaged = func(name string) bool { return name == "gw" }
				o.isCustom = func(p string) bool { return p == gwConfig }
			}) {
				t.Fatal("managed custom dir under profilesRoot (recorded gw) must return false")
			}
		})
		t.Run("managed-custom-dir-under-profiles-overwritten-claude", func(t *testing.T) {
			if call(gwConfig, "claude", true, func(o *struct {
				launcher, defaultDir, userDir, legacy string
				legacyErr                             error
				isManaged, isCustom                   func(string) bool
				ownFn                                 func(string) (string, error)
				shellFn                               func() ([]proto.Launcher, error)
				probeFn                               func() bool
			}) {
				o.isManaged = func(name string) bool { return name == "gw" }
				o.isCustom = func(p string) bool { return p == gwConfig }
			}) {
				t.Fatal("managed custom dir under profilesRoot (overwritten claude) must return false")
			}
		})
		t.Run("managed-custom-dir-under-profiles-recorded-gw-withheld-no-custom-hit", func(t *testing.T) {
			if call(gwConfig, "gw", true, func(o *struct {
				launcher, defaultDir, userDir, legacy string
				legacyErr                             error
				isManaged, isCustom                   func(string) bool
				ownFn                                 func(string) (string, error)
				shellFn                               func() ([]proto.Launcher, error)
				probeFn                               func() bool
			}) {
				o.isManaged = func(name string) bool { return name == "gw" }
			}) {
				t.Fatal("withheld managed launcher (recorded gw) must return false even without custom hit")
			}
		})
	})

	t.Run("user-and-managed-exclusions", func(t *testing.T) {
		if call("default", "claude", false) {
			t.Fatal("default must return false")
		}
		if call(filepath.Join(home, ".claude"), "claude", false) {
			t.Fatal("~/.claude must return false")
		}
		if call("/home/u/.claude-start", "claude", false, func(o *struct {
			launcher, defaultDir, userDir, legacy string
			legacyErr                             error
			isManaged, isCustom                   func(string) bool
			ownFn                                 func(string) (string, error)
			shellFn                               func() ([]proto.Launcher, error)
			probeFn                               func() bool
		}) {
			o.defaultDir = "/home/u/.claude-start"
		}) {
			t.Fatal("defaultClaudeDir must return false")
		}
		if call("/home/u/.claude-user", "claude", false, func(o *struct {
			launcher, defaultDir, userDir, legacy string
			legacyErr                             error
			isManaged, isCustom                   func(string) bool
			ownFn                                 func(string) (string, error)
			shellFn                               func() ([]proto.Launcher, error)
			probeFn                               func() bool
		}) {
			o.userDir = "/home/u/.claude-user"
		}) {
			t.Fatal("userClaudeDir must return false")
		}
		if call("/home/u/.claude-legacy", "claude", false, func(o *struct {
			launcher, defaultDir, userDir, legacy string
			legacyErr                             error
			isManaged, isCustom                   func(string) bool
			ownFn                                 func(string) (string, error)
			shellFn                               func() ([]proto.Launcher, error)
			probeFn                               func() bool
		}) {
			o.legacy = "/home/u/.claude-legacy"
		}) {
			t.Fatal("legacy profile must return false")
		}
		if call("/home/u/.claude-gpt", "claude-gpt", false, func(o *struct {
			launcher, defaultDir, userDir, legacy string
			legacyErr                             error
			isManaged, isCustom                   func(string) bool
			ownFn                                 func(string) (string, error)
			shellFn                               func() ([]proto.Launcher, error)
			probeFn                               func() bool
		}) {
			o.legacyErr = errors.New("boom")
		}) {
			t.Fatal("legacyErr must fail closed")
		}
		if call("/home/u/.claude-gw", "gw-custom", false, func(o *struct {
			launcher, defaultDir, userDir, legacy string
			legacyErr                             error
			isManaged, isCustom                   func(string) bool
			ownFn                                 func(string) (string, error)
			shellFn                               func() ([]proto.Launcher, error)
			probeFn                               func() bool
		}) {
			o.isManaged = func(name string) bool { return name == "gw-custom" }
			o.ownFn = func(string) (string, error) { return "/home/u/.claude-gw", nil }
		}) {
			t.Fatal("managed recorded launcher must return false")
		}
		if call("/home/u/.claude-gw", "claude", false, func(o *struct {
			launcher, defaultDir, userDir, legacy string
			legacyErr                             error
			isManaged, isCustom                   func(string) bool
			ownFn                                 func(string) (string, error)
			shellFn                               func() ([]proto.Launcher, error)
			probeFn                               func() bool
		}) {
			o.isCustom = func(p string) bool { return p == "/home/u/.claude-gw" }
			o.shellFn = func() ([]proto.Launcher, error) {
				return []proto.Launcher{{Name: "claude-gpt", ConfigDir: "/home/u/.claude-gw"}}, nil
			}
		}) {
			t.Fatal("managed custom CLAUDE_CONFIG_DIR must return false")
		}
	})

	t.Run("recorded-launcher-check-a", func(t *testing.T) {
		if !call("/home/u/.claude-fn", "cc_fn", false, func(o *struct {
			launcher, defaultDir, userDir, legacy string
			legacyErr                             error
			isManaged, isCustom                   func(string) bool
			ownFn                                 func(string) (string, error)
			shellFn                               func() ([]proto.Launcher, error)
			probeFn                               func() bool
		}) {
			o.ownFn = func(name string) (string, error) {
				if name == "cc_fn" {
					return "/home/u/.claude-fn", nil
				}
				return "", nil
			}
		}) {
			t.Fatal("recorded non-managed shell launcher should match")
		}
		probed := false
		if call("/home/u/.claude-ext", proto.ExternalLauncherPrefix+"0123456789abcdef0123456789abcdef", false, func(o *struct {
			launcher, defaultDir, userDir, legacy string
			legacyErr                             error
			isManaged, isCustom                   func(string) bool
			ownFn                                 func(string) (string, error)
			shellFn                               func() ([]proto.Launcher, error)
			probeFn                               func() bool
		}) {
			o.ownFn = func(string) (string, error) {
				probed = true
				return "/home/u/.claude-ext", nil
			}
		}) || probed {
			t.Fatal("external launcher must not be probed")
		}
	})

	t.Run("discovered-launchers-check-b-and-c", func(t *testing.T) {
		list := []proto.Launcher{
			{Name: "claude-desktop", ConfigDir: "/home/u/.claude-desktop"},
			{Name: "codex-alt", Agent: "codex", ConfigDir: "/home/u/.claude-codex"},
			{Name: "managed-one", ConfigDir: "/home/u/.claude-managed"},
			{Name: "claude-gpt", ConfigDir: "/home/u/.claude-gpt"},
			{Name: "cc_fn", ShellKind: proto.LauncherShellFunction},
		}
		if !call("/home/u/.claude-gpt", "claude", false, func(o *struct {
			launcher, defaultDir, userDir, legacy string
			legacyErr                             error
			isManaged, isCustom                   func(string) bool
			ownFn                                 func(string) (string, error)
			shellFn                               func() ([]proto.Launcher, error)
			probeFn                               func() bool
		}) {
			o.isManaged = func(name string) bool { return name == "managed-one" }
			o.shellFn = func() ([]proto.Launcher, error) { return list, nil }
		}) {
			t.Fatal("discovered PATH wrapper should match even when recordedLauncher == claude")
		}
		for _, ignored := range []string{"/home/u/.claude-desktop", "/home/u/.claude-codex", "/home/u/.claude-managed", "/home/u/.claude-unowned"} {
			if call(ignored, "claude", false, func(o *struct {
				launcher, defaultDir, userDir, legacy string
				legacyErr                             error
				isManaged, isCustom                   func(string) bool
				ownFn                                 func(string) (string, error)
				shellFn                               func() ([]proto.Launcher, error)
				probeFn                               func() bool
			}) {
				o.isManaged = func(name string) bool { return name == "managed-one" }
				o.shellFn = func() ([]proto.Launcher, error) { return list, nil }
			}) {
				t.Fatalf("ignored launcher dir %s matched", ignored)
			}
		}

		probed := false
		if call("/home/u/.claude-fn", "claude", false, func(o *struct {
			launcher, defaultDir, userDir, legacy string
			legacyErr                             error
			isManaged, isCustom                   func(string) bool
			ownFn                                 func(string) (string, error)
			shellFn                               func() ([]proto.Launcher, error)
			probeFn                               func() bool
		}) {
			o.shellFn = func() ([]proto.Launcher, error) { return list, nil }
			o.probeFn = func() bool { return false }
			o.ownFn = func(name string) (string, error) {
				probed = true
				return "/home/u/.claude-fn", nil
			}
		}) || probed {
			t.Fatal("Check C must skip probing when probeFunctions returns false")
		}
		if !call("/home/u/.claude-fn", "claude", false, func(o *struct {
			launcher, defaultDir, userDir, legacy string
			legacyErr                             error
			isManaged, isCustom                   func(string) bool
			ownFn                                 func(string) (string, error)
			shellFn                               func() ([]proto.Launcher, error)
			probeFn                               func() bool
		}) {
			o.shellFn = func() ([]proto.Launcher, error) { return list, nil }
			o.probeFn = func() bool { return true }
			o.ownFn = func(name string) (string, error) {
				if name == "cc_fn" {
					return "/home/u/.claude-fn", nil
				}
				return "", nil
			}
		}) {
			t.Fatal("Check C should match when probeFunctions returns true")
		}
	})
}

func TestSignInCandidates(t *testing.T) {
	home := "/home/u"
	profilesRoot := "/home/u/.persona/profiles"
	same := func(a, b string) bool { return a == b }

	got := SignInCandidates(home, profilesRoot, "claude", "/home/u/.claude-gpt", "default", same, func(dir string) bool {
		return dir == "/home/u/.persona/profiles/claude"
	})
	if want := []string{"/home/u/.persona/profiles/claude", "default"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}

	got = SignInCandidates(home, profilesRoot, "claude", "/home/u/.persona/profiles/claude", "~/.claude-alt", same, func(string) bool {
		return true
	})
	if want := []string{"/home/u/.claude-alt"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}

	got = SignInCandidates(home, profilesRoot, "claude", "/home/u/.claude-gpt", "relative/dir", same, func(string) bool {
		return false
	})
	if len(got) != 0 {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestCopyClaudeConversation(t *testing.T) {
	dir := t.TempDir()
	from := filepath.Join(dir, "from")
	to := filepath.Join(dir, "to")
	id := "conv-1"
	subDir := filepath.Join(from, id, "subagents")
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(from, id+".jsonl")
	sub := filepath.Join(subDir, "agent-a.jsonl")
	if err := os.WriteFile(transcript, []byte("{\"ok\":true}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sub, []byte("{\"sub\":true}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(transcript, filepath.Join(from, id, "link.jsonl"))

	if err := CopyClaudeConversation(from, to, id); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(to, id+".jsonl")); err != nil || string(b) != "{\"ok\":true}\n" {
		t.Fatalf("copied transcript = %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(to, id, "subagents", "agent-a.jsonl")); err != nil || string(b) != "{\"sub\":true}\n" {
		t.Fatalf("copied subagent = %q, %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(to, id, "link.jsonl")); err == nil {
		t.Fatal("symlink should be skipped")
	}
	if _, err := os.Stat(transcript); err != nil {
		t.Fatalf("original transcript missing: %v", err)
	}
}
