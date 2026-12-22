package assistant_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/node/sessionexec/assistant"
)

func TestVisitorClaudeMdExcludeFilesIncludesCwdAndAncestors(t *testing.T) {
	home := "/home/owner"
	cwd := filepath.Join(home, ".persona", "assistant")
	cfg := filepath.Join(home, ".claude-alt")

	got := assistant.VisitorClaudeMdExcludeFiles(cwd, home, cfg, nil)
	for _, want := range []string{
		filepath.Join(cwd, "CLAUDE.md"),
		filepath.Join(cwd, "CLAUDE.local.md"),
		filepath.Join(cwd, "AGENTS.md"),
		filepath.Join(cwd, ".claude", "rules", "**"),
		filepath.Join(home, "CLAUDE.md"),
		filepath.Join(cfg, "CLAUDE.md"),
	} {
		if !slices.Contains(got, want) {
			t.Errorf("VisitorClaudeMdExcludeFiles missing %q in %v", want, got)
		}
	}

	// Guest excludes remain unchanged (owner-parity for meeting/guest rooms that keep cwd/CLAUDE.md).
	guest := assistant.ClaudeMdExcludeFiles(cwd, home, cfg, nil)
	if slices.Contains(guest, filepath.Join(cwd, "CLAUDE.md")) {
		t.Errorf("ClaudeMdExcludeFiles unexpectedly excluded cwd CLAUDE.md: %v", guest)
	}
}
