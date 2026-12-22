//go:build !windows

package cursoracptest_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestGrokHistoryEndToEndStandaloneNodeListsAndReadsItems(t *testing.T) {
	home := shortTempDir(t, "ca-grok-")
	workspace := filepath.Join(home, "workspace", "demo")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}

	// Write a Grok Desktop JSONL transcript mirror under ~/.grok/agent-host-daemon/projects/<slug>/agent-transcripts/<uuid>/<uuid>.jsonl.
	slug := strings.TrimPrefix(strings.ReplaceAll(workspace, "/", "-"), "-")
	const convID = "77777777-8888-4999-8aaa-bbbbbbbbbbbb"
	tdir := filepath.Join(home, ".grok", "agent-host-daemon", "projects", slug, "agent-transcripts", convID)
	if err := os.MkdirAll(tdir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"role":"user","message":{"content":[{"type":"text","text":"<user_query>\nExplain Grok mirror history\n</user_query>"}]}}`,
		`{"role":"assistant","message":{"content":[{"type":"text","text":"Grok mirror history reads JSONL transcripts directly."}]}}`,
	}
	if err := os.WriteFile(filepath.Join(tdir, convID+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	h := startStandaloneCursorNode(t, standaloneOpts{
		home:          home,
		cursorHistory: true,
	})

	var listOut struct {
		Sessions []proto.Session `json:"sessions"`
	}
	h.mustCall("sessions.list", map[string]any{}, &listOut)

	var foundID string
	for _, s := range listOut.Sessions {
		if strings.Contains(s.SessionID, convID) {
			foundID = s.SessionID
			break
		}
	}
	if foundID == "" {
		b, _ := json.Marshal(listOut.Sessions)
		t.Fatalf("Grok mirror session %s not listed in sessions.list: %s", convID, string(b))
	}

	items := h.sessionItems(foundID)
	var sawUser, sawAsst bool
	for _, it := range items {
		if it.Role == "user" && strings.Contains(it.Text, "Explain Grok mirror history") {
			sawUser = true
		}
		if it.Role == "assistant" && strings.Contains(it.Text, "Grok mirror history reads JSONL transcripts directly.") {
			sawAsst = true
		}
	}
	if !sawUser || !sawAsst {
		b, _ := json.Marshal(items)
		t.Fatalf("expected Grok user+assistant items, got: %s", string(b))
	}
}
