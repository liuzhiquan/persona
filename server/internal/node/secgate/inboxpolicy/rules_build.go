package inboxpolicy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// BuildReadRules builds the Claude Code Read(/path/**) allow rules for an Inbox investigation's
// skills and knowledge base directories, resolving one symlink level on installed skills.
func BuildReadRules(home, dir string) []string {
	var skillRoots []string
	if home != "" {
		skillRoots = append(skillRoots, filepath.Join(home, ".claude", "skills"))
	}
	if dir != "" {
		skillRoots = append(skillRoots, filepath.Join(dir, "skills"))
	}
	roots := slices.Clone(skillRoots)
	if dir != "" {
		roots = append(roots, filepath.Join(dir, "data"))
	}
	var rules []string
	add := func(path string) {
		if path == "" || strings.Contains(path, ",") {
			return
		}
		path = filepath.ToSlash(filepath.Clean(path))
		if path[0] != '/' {
			path = "/" + path // a Windows drive path
		}
		rule := "Read(/" + path + "/**)"
		if !slices.Contains(rules, rule) {
			rules = append(rules, rule)
		}
	}
	for _, root := range roots {
		if strings.Contains(root, ",") {
			continue
		}
		add(root)
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			add(resolved)
		}
	}
	// Installed Skills are commonly one symlink per Skill. Resolve just this bounded level rather than walking a Skill's
	// contents: its files may contain unrelated links, which retain the normal approval boundary.
	for _, root := range skillRoots {
		if strings.Contains(root, ",") {
			continue
		}
		entries, _ := os.ReadDir(root)
		for _, entry := range entries {
			if entry.Type()&os.ModeSymlink == 0 {
				continue
			}
			resolved, err := filepath.EvalSymlinks(filepath.Join(root, entry.Name()))
			if err != nil {
				continue
			}
			if info, err := os.Stat(resolved); err == nil && info.IsDir() {
				add(resolved)
			}
		}
	}
	return rules
}

// secretDenySpec supplies the node-local directory and secret-name inventories to BuildSecretDenyEntries.
// Exported via alias so this library package adds no counted exported-field record.
type secretDenySpec struct {
	Dir                  string
	Home                 string
	DataSecrets          []string
	DataCredentialGlobs  []string
	DataSecretDirs       []string
	SecretDirs           []string
	SecretFiles          []string
	AgyManagedProfileDir string
	ClaudeDirs           []string
	ClaudeSecretNames    []string
	CodexDirs            []string
	CodexSecretNames     []string
	IncludeAgy           bool
	AgyRoots             []string
}

// SecretDenySpec aliases secretDenySpec for node callers.
type SecretDenySpec = secretDenySpec

// BuildSecretDenyEntries assembles the secret file/glob and secret directory entries denied for origin:inbox.
func BuildSecretDenyEntries(sp SecretDenySpec) []SecretEntry {
	var entries []SecretEntry
	add := func(p string, directory bool) {
		if p != "" {
			entries = append(entries, NewSecretEntry(p, directory))
		}
	}
	if sp.Dir != "" {
		for _, name := range sp.DataSecrets {
			add(filepath.Join(sp.Dir, name), false)     // exact rules also make the launch contract explicit
			add(filepath.Join(sp.Dir, name+"*"), false) // DataSecrets covers backups by their name prefix
		}
		// These primary keys also have exact rules, rather than relying on the suffix globs below.
		for _, name := range []string{"secret.key", "launch.key"} {
			add(filepath.Join(sp.Dir, name), false)
		}
		for _, glob := range sp.DataCredentialGlobs {
			add(filepath.Join(sp.Dir, glob), false)
		}
		for _, dir := range append(slices.Clone(sp.DataSecretDirs), "managers", "run", "extensions/run") {
			add(filepath.Join(sp.Dir, dir), true)
		}
	}
	if sp.Home != "" {
		for _, dir := range sp.SecretDirs {
			add(filepath.Join(sp.Home, dir), true)
		}
		for _, name := range sp.SecretFiles {
			add(filepath.Join(sp.Home, name), false)
		}
		// Managed Antigravity profiles keep their OAuth token files in private HOMEs under ~/.persona/agy-profiles,
		// including profiles disabled or deregistered without a purge: close the whole folder regardless of registry
		// state, so both the Claude Read denies and the companion deny_read_paths carry the same fixed rule.
		add(filepath.Join(sp.Home, sp.AgyManagedProfileDir), true)
	}
	for _, dir := range sp.ClaudeDirs {
		for _, name := range sp.ClaudeSecretNames {
			add(filepath.Join(dir, name), false)
		}
	}
	for _, dir := range sp.CodexDirs {
		for _, name := range sp.CodexSecretNames {
			add(filepath.Join(dir, name), false)
		}
	}
	if sp.IncludeAgy {
		for _, dir := range sp.AgyRoots {
			for _, name := range AgySecretNames {
				add(filepath.Join(dir, name), false)
			}
			for _, sub := range []string{AgyInboxPolicyDirName, "persona-supervision", "conversations"} {
				add(filepath.Join(dir, sub), true)
			}
			if parent := filepath.Dir(dir); parent != "" && parent != dir {
				add(filepath.Join(parent, "config"), true)
			}
		}
		if sp.Home != "" {
			add(filepath.Join(sp.Home, ".gemini", "config"), true)
		}
	}
	return entries
}

// BuildSharedMemoryDirs collects deduplicated shared auto-memory directories for the assistant workspaces.
func BuildSharedMemoryDirs(dir, assistantHome string, cwds []string, oneMemory func(string) bool, memoryKey func(string) string, memoryDir func(string) string, projectDirs []string) []string {
	var dirs []string
	add := func(d string) {
		if d == "" {
			return
		}
		d = filepath.Clean(d)
		if !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	var candidates []string
	addCwd := func(c string) {
		if c = strings.TrimSpace(c); c != "" && !slices.Contains(candidates, c) {
			candidates = append(candidates, c)
		}
	}
	for _, c := range cwds {
		addCwd(c)
	}
	if dir != "" {
		addCwd(filepath.Join(dir, "assistant"))
	}
	if assistantHome != "" {
		addCwd(assistantHome)
	}
	for _, cwd := range candidates {
		if !oneMemory(cwd) {
			continue
		}
		key := memoryKey(cwd)
		add(memoryDir(cwd))
		for _, p := range projectDirs {
			add(filepath.Join(p, key, "memory"))
		}
	}
	return dirs
}

// BuildSharedMemoryDenyPaths renders slash-normalized /** glob patterns for all shared memory directories.
func BuildSharedMemoryDenyPaths(dirs []string) []string {
	var patterns []string
	for _, dir := range dirs {
		for _, p := range OriginalAndResolved(dir) {
			pat := filepath.ToSlash(filepath.Clean(p))
			if pat == "" {
				continue
			}
			pat += "/**"
			if !slices.Contains(patterns, pat) {
				patterns = append(patterns, pat)
			}
		}
	}
	return patterns
}

// BuildAgyRoots returns the deduplicated absolute Antigravity data directories closed to origin:inbox.
func BuildAgyRoots(dataRoot, home string, expandHome func(string, string) string) []string {
	var roots []string
	add := func(dir string) {
		if dir = expandHome(strings.TrimSpace(dir), home); dir != "" && filepath.IsAbs(dir) {
			dir = filepath.Clean(dir)
			if !slices.Contains(roots, dir) {
				roots = append(roots, dir)
			}
		}
	}
	add(dataRoot)
	if home != "" {
		add(filepath.Join(home, ".gemini", "antigravity-cli"))
	}
	return roots
}

// BuildOwnSteps grants the spilled-steps exception to a read or in-file search asked by an Antigravity conversation.
func BuildOwnSteps(isAgy bool, toolName string, conversationID func() (string, bool)) OwnSteps {
	if !isAgy {
		return OwnSteps{}
	}
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "read", "view_file", "read_file", "grep", "grep_search":
	default:
		return OwnSteps{}
	}
	if conversation, ok := conversationID(); ok {
		return NewOwnSteps(conversation)
	}
	return OwnSteps{}
}
