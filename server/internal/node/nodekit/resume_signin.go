package nodekit

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/nwverse/persona/server/internal/proto"
)

// AssistantProfileHeld reports whether a live process holds a conversation so signed-in resume must not copy its
// transcript or move it to another profile.
func AssistantProfileHeld(running, alive, working, releaseCompaction, subagentBusy bool) bool {
	return running || alive && (working || releaseCompaction || subagentBusy)
}

// IsManagedCustomClaudeProfile reports whether profile matches a literal CLAUDE_CONFIG_DIR configured on any
// catalogued managed Claude launcher.
func IsManagedCustomClaudeProfile(
	profile string,
	entries []proto.ManagedLauncher,
	resolvedConfigDir func(proto.ManagedLauncher) string,
	samePath func(a, b string) bool,
) bool {
	if profile == "" {
		return false
	}
	for _, l := range entries {
		if a := l.AgentType(); a != "" && a != "claude" {
			continue
		}
		if dir := resolvedConfigDir(l); dir != "" && samePath(profile, dir) {
			return true
		}
	}
	return false
}

// IsOtherShellLauncherProfile reports whether selected is either Persona's private profile of another non-managed
// launcher (<data dir>/profiles/<other>) or an external CLAUDE_CONFIG_DIR owned by another non-managed Claude shell
// launcher (PATH wrapper script, alias, or shell function). User-owned directories, managed connections (#10453), and
// arbitrary non-launcher paths return false. When probeFunctions is non-nil, it gates probing _claude_launchers
// functions without a static ConfigDir so non-signed-out profiles skip extra shell probes.
func IsOtherShellLauncherProfile(
	home, profilesRoot, launcher, selected, profile string,
	privateProfile bool,
	defaultClaudeDir, userClaudeDir string,
	recordedLauncher string,
	legacyProfile func() (string, error),
	samePath, withinPath, sameProfile func(a, b string) bool,
	configPath func(string) string,
	isManagedCatalog, isDesktopLauncher func(string) bool,
	isManagedCustomProfile func(string) bool,
	launcherOwnProfile func(name string) (string, error),
	shellLaunchers func() ([]proto.Launcher, error),
	probeFunctions func() bool,
) bool {
	if selected == "default" || profile == "" || samePath(profile, filepath.Join(home, ".claude")) {
		return false
	}
	if recordedLauncher != "" && recordedLauncher != launcher && isManagedCatalog(recordedLauncher) {
		return false
	}
	if isManagedCustomProfile(profile) {
		return false
	}
	if privateProfile {
		owner := filepath.Base(profile)
		if owner == launcher || !samePath(profile, filepath.Join(profilesRoot, owner)) {
			return false
		}
		if isManagedCatalog(owner) {
			return false // refused by assistantProfileSelection (#10453)
		}
		return true
	}
	if profilesRoot != "" && withinPath(profilesRoot, profile) {
		return false
	}
	if samePath(profile, defaultClaudeDir) || samePath(profile, userClaudeDir) {
		return false
	}
	legacy, legacyErr := legacyProfile()
	if legacyErr != nil {
		return false
	}
	if legacy != "" && (sameProfile(selected, legacy) || samePath(profile, configPath(legacy))) {
		return false
	}
	// Check A: the conversation's recorded launcher (covers ~/.zshrc functions, aliases, and PATH scripts even when
	// not listed by _claude_launchers).
	if recordedLauncher != "" && recordedLauncher != launcher && !proto.IsExternalLauncher(recordedLauncher) {
		if prevOwn, err := launcherOwnProfile(recordedLauncher); err == nil && prevOwn != "" && prevOwn != "default" && samePath(profile, configPath(prevOwn)) {
			return true
		}
	}
	// Check B: discovered non-managed Claude shell launchers (covers PATH scripts like claude-gpt and aliases even
	// after a prior failed switch already overwrote st.Launcher to launcher).
	list, err := shellLaunchers()
	if err != nil {
		return false
	}
	var fnLaunchers []string
	for _, l := range list {
		if l.Name == "" || l.Name == launcher || isDesktopLauncher(l.Name) {
			continue
		}
		if l.Agent != "" && l.Agent != "claude" {
			continue
		}
		if isManagedCatalog(l.Name) {
			continue
		}
		if l.ConfigDir != "" {
			if samePath(profile, configPath(l.ConfigDir)) {
				return true
			}
			continue
		}
		if l.ShellKind == proto.LauncherShellFunction && l.Name != recordedLauncher {
			fnLaunchers = append(fnLaunchers, l.Name)
		}
	}
	// Check C: _claude_launchers functions without a static ConfigDir.
	if len(fnLaunchers) > 0 && (probeFunctions == nil || probeFunctions()) {
		for _, name := range fnLaunchers {
			if otherOwn, err := launcherOwnProfile(name); err == nil && otherOwn != "" && otherOwn != "default" && samePath(profile, configPath(otherOwn)) {
				return true
			}
		}
	}
	return false
}

// SignInCandidates returns the profiles signedInResume tries for launcher, in order, excluding selected: Persona's
// own profile of the launcher when it exists, then legacy (the user's own setup).
func SignInCandidates(
	home, profilesRoot, launcher, selected, legacy string,
	sameProfile func(a, b string) bool,
	dirExists func(string) bool,
) []string {
	var out []string
	add := func(dir string) {
		if dir != "default" {
			dir = filepath.Clean(proto.ExpandHome(dir, home))
			if !filepath.IsAbs(dir) {
				return
			}
		}
		if sameProfile(dir, selected) || slices.ContainsFunc(out, func(c string) bool { return sameProfile(c, dir) }) {
			return
		}
		out = append(out, dir)
	}
	if profilesRoot != "" {
		if own := filepath.Join(profilesRoot, launcher); dirExists(own) {
			add(own)
		}
	}
	if legacy != "" {
		add(legacy)
	}
	return out
}

// CopyClaudeConversation copies transcript <from>/<id>.jsonl and its directory <from>/<id> (subagents, tool results),
// when present, into project directory to. The transcript is written last and replaced whole (a temporary file
// renamed), so a copy that fails half way leaves no newer transcript there to resume, and the original stays intact.
func CopyClaudeConversation(from, to, id string) error {
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	dir := filepath.Join(from, id)
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(from, path)
			if err != nil {
				return err
			}
			target := filepath.Join(to, rel)
			switch {
			case d.IsDir():
				return os.MkdirAll(target, 0o700)
			case d.Type().IsRegular():
				return copyRegularFile(path, target)
			}
			return nil // a link or special file: not Claude Code's
		})
		if err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	src, err := os.Open(filepath.Join(from, id+".jsonl"))
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(to, "."+id+".jsonl.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // nothing once renamed
	if _, err := io.Copy(tmp, src); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(to, id+".jsonl"))
}

func copyRegularFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}
