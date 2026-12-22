package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestKBCLI runs main in a child process (this test binary, re-executed) for the `personad kb` dispatch: help exits
// 0 with the flags, and unknown subcommands, bad payloads and write-like read flags exit 2 before any socket call.
func TestKBCLI(t *testing.T) {
	if args := os.Getenv("PERSONAD_TEST_KB_ARGS"); args != "" {
		os.Args = append([]string{"personad"}, strings.Split(args, "\x1f")...)
		main()
		os.Exit(0)
	}
	home := t.TempDir()
	run := func(args ...string) (string, int) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestKBCLI$")
		cmd.Env = append(os.Environ(), "PERSONAD_TEST_KB_ARGS="+strings.Join(args, "\x1f"),
			"HOME="+home, "PERSONA_HOME="+filepath.Join(home, ".persona"))
		out, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return string(out), code
	}

	if out, code := run("kb", "put-doc", "-h"); code != 0 ||
		!strings.Contains(out, "usage: personad kb put-doc") || !strings.Contains(out, "--input-json") {
		t.Fatalf("kb put-doc -h: code=%d out=%q", code, out)
	}
	if out, code := run("kb", "-h"); code != 0 || !strings.Contains(out, "personad kb put-doc") ||
		!strings.Contains(out, "personad kb search") || !strings.Contains(out, "personad kb list") || !strings.Contains(out, "personad kb get") {
		t.Fatalf("kb -h: code=%d out=%q", code, out)
	}
	for _, sub := range []string{"search", "list", "get"} {
		if out, code := run("kb", sub, "-h"); code != 0 || !strings.Contains(out, "usage: personad kb "+sub) {
			t.Fatalf("kb %s -h: code=%d out=%q", sub, code, out)
		}
	}
	if out, code := run("kb", "search", "--query", "x", "--body", "write"); code != 2 || !strings.Contains(out, "flag provided but not defined") {
		t.Fatalf("kb search write flag: code=%d out=%q", code, out)
	}
	if out, code := run("kb", "delete", "--kind", "docs", "--id", "x"); code != 2 || !strings.Contains(out, `unknown subcommand "delete"`) {
		t.Fatalf("kb delete: code=%d out=%q", code, out)
	}
	if out, code := run("kb", "bogus"); code != 2 || !strings.Contains(out, `unknown subcommand "bogus"`) {
		t.Fatalf("kb bogus: code=%d out=%q", code, out)
	}
	// A client-side validation mistake exits 2 and never reaches the node socket (the throwaway HOME has no node).
	if out, code := run("kb", "put-doc", "--id", "bad id", "--title", "T", "--body", "B"); code != 2 ||
		!strings.Contains(out, "invalid --id") {
		t.Fatalf("kb put-doc bad id: code=%d out=%q", code, out)
	}
}
