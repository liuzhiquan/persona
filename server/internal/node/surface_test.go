package node

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nwverse/persona/server/internal/transcript"
)

// The list reads the client a session runs in off its transcript (#6390): Claude's entrypoint or host attachments, and a rollout's originator.
func TestQuickMetaReadsTheSurface(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"desktop.jsonl":    {`{"type":"user","uuid":"a","timestamp":"2026-01-01T00:00:00Z","cwd":"/w","entrypoint":"claude-desktop","message":{"role":"user","content":"hi"}}` + "\n", transcript.SurfaceDesktop},
		"cli.jsonl":        {`{"type":"user","uuid":"a","timestamp":"2026-01-01T00:00:00Z","cwd":"/w","entrypoint":"cli","message":{"role":"user","content":"hi"}}` + "\n", transcript.SurfaceCLI},
		"sdk.jsonl":        {`{"type":"user","uuid":"a","timestamp":"2026-01-01T00:00:00Z","cwd":"/w","entrypoint":"sdk-cli","message":{"role":"user","content":"hi"}}` + "\n", ""},
		"t3-env.jsonl":     {`{"type":"user","uuid":"u1","timestamp":"2026-01-01T00:00:00Z","cwd":"/w","entrypoint":"sdk-ts","message":{"role":"user","content":"hi"}}` + "\n" + `{"type":"attachment","uuid":"e1","attachment":{"type":"environment","snapshot":{"additionalWorkingDirectories":["/Users/example/.t3/userdata/attachments"]}}}` + "\n", transcript.SurfaceT3Code},
		"rollout.jsonl":    {`{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"id":"t","cwd":"/w","originator":"Codex Desktop","cli_version":"1"}}` + "\n", transcript.SurfaceDesktop},
		"rollout-t3.jsonl": {`{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"id":"t","cwd":"/w","originator":"T3 Code","cli_version":"1"}}` + "\n", transcript.SurfaceT3Code},
	} {
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, []byte(c.body), 0o600); err != nil {
			t.Fatal(err)
		}
		if st, _ := os.Stat(p); readQuickMeta(p, st).surface != c.want {
			t.Errorf("%s: surface %q, want %q", name, readQuickMeta(p, st).surface, c.want)
		}
	}
}
