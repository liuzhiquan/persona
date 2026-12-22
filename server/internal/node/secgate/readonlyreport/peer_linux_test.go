//go:build linux

package readonlyreport

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/host"
)

const peerHelperEnv = "READONLYREPORT_TEST_PEER_HELPER"

// A copy of this test binary started with peerHelperEnv=1 stands in for a
// process calling the node's socket: it waits until the test closes its stdin.
func init() {
	if os.Getenv(peerHelperEnv) == "1" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
}

// procArgv reads /proc/<pid>/cmdline as the node's Linux reader does.
func procArgv(pid int) ([]string, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || data[len(data)-1] != 0 {
		return nil, fmt.Errorf("incomplete process arguments")
	}
	return strings.Split(string(data[:len(data)-1]), "\x00"), nil
}

type peerPrograms struct {
	t     *testing.T
	image []byte
}

func newPeerPrograms(t *testing.T) peerPrograms {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	return peerPrograms{t: t, image: image}
}

// install writes a copy of the test binary at path: a distinct file each call.
func (p peerPrograms) install(path string) {
	p.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(path, p.image, 0o755); err != nil {
		p.t.Fatal(err)
	}
}

// start runs path with args (argv[0] is path) and returns its pid; the process
// ends with the test.
func (p peerPrograms) start(path string, args ...string) int {
	p.t.Helper()
	var cmd *exec.Cmd
	var stdin io.WriteCloser
	var err error
	for range 20 {
		cmd = exec.Command(path, args...)
		cmd.Env = append(os.Environ(), peerHelperEnv+"=1")
		if stdin, err = cmd.StdinPipe(); err != nil {
			p.t.Fatal(err)
		}
		if err = cmd.Start(); err == nil || !errors.Is(err, syscall.ETXTBSY) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		p.t.Fatalf("start %s: %v", path, err)
	}
	p.t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd.Process.Pid
}

// On Linux a reporting caller is the file its process runs, by device and
// inode: the binary recorded at issuance or the node's current binary, whatever
// any path names now.
func TestLinuxPeerIsTheRunningBinary(t *testing.T) {
	programs := newPeerPrograms(t)
	dir := t.TempDir()
	issued := filepath.Join(dir, "v1", "personad")
	current := filepath.Join(dir, "v2", "personad")
	programs.install(issued)
	programs.install(current)
	link := filepath.Join(dir, "personad")
	if err := os.Symlink(issued, link); err != nil {
		t.Fatal(err)
	}
	presence := readyPresence(map[string]string{testPane: testSess1}, map[string]host.Agent{testSess1: codexAgent(testPane, testSess1)})
	reg := New()
	t.Cleanup(func() { reg.RevokeAll() })
	token, err := reg.Issue(issued, presence)
	if err != nil {
		t.Fatal(err)
	}
	reg.Bind(token, testPane, testSess1, false)
	peer := NodePeer(nil, procArgv)
	trusted := func(r *Registry, pid int) bool { return r.PeerTrusted(token, pid, current, peer) }

	fromIssued := programs.start(issued, "mcp")
	fromLink := programs.start(link, "mcp")
	fromCurrent := programs.start(current, "mcp")
	for _, tc := range []struct {
		name string
		pid  int
	}{{"the issued binary", fromIssued}, {"a link to the issued binary", fromLink}, {"the current binary", fromCurrent}} {
		if !trusted(reg, tc.pid) {
			t.Fatalf("helper started from %s refused", tc.name)
		}
	}
	for _, tc := range []struct {
		name string
		args []string
	}{{"no subcommand", nil}, {"an extra argument", []string{"mcp", "extra"}}, {"another subcommand", []string{"launch"}}} {
		if trusted(reg, programs.start(current, tc.args...)) {
			t.Fatalf("current binary with %s trusted", tc.name)
		}
	}
	if reg.PeerTrusted(token, 1, current, peer) {
		t.Fatal("pid <= 1 trusted")
	}
	if reg.PeerTrusted(token, fromCurrent, current, NodePeer(nil, func(int) ([]string, error) { return nil, os.ErrNotExist })) {
		t.Fatal("unreadable arguments trusted")
	}

	// A different program stays refused whatever its path names after it
	// started.
	other := filepath.Join(dir, "other")
	programs.install(other)
	otherPID := programs.start(other, "mcp")
	if trusted(reg, otherPID) {
		t.Fatal("different program trusted")
	}
	for _, tc := range []struct {
		name  string
		place func() error
	}{
		{"a symbolic link to the current binary", func() error { return os.Symlink(current, other) }},
		{"a hard link to the current binary", func() error { return os.Link(current, other) }},
		{"a hard link to the issued binary", func() error { return os.Link(issued, other) }},
	} {
		if err := os.Remove(other); err != nil {
			t.Fatal(err)
		}
		if err := tc.place(); err != nil {
			t.Fatal(err)
		}
		if trusted(reg, otherPID) {
			t.Fatalf("different program trusted with %s at its path", tc.name)
		}
	}

	// The old version's directory is removed: helpers still running the issued
	// binary match it; a program later started from that path does not.
	if err := os.RemoveAll(filepath.Dir(issued)); err != nil {
		t.Fatal(err)
	}
	if !trusted(reg, fromIssued) || !trusted(reg, fromLink) {
		t.Fatal("helper running the removed issued binary refused")
	}
	programs.install(issued)
	placed := programs.start(issued, "mcp")
	if trusted(reg, placed) {
		t.Fatal("program at the issued path trusted")
	}
	if err := os.Remove(issued); err != nil {
		t.Fatal(err)
	}
	if trusted(reg, placed) {
		t.Fatal("program from the removed issued path trusted")
	}

	// A restarted node has no grants: a current-version helper reaches the
	// stale token handling, an old-version helper is refused.
	restarted := New()
	if !restarted.PeerTrusted(token, fromCurrent, current, peer) {
		t.Fatal("current-version helper refused after restart")
	}
	if restarted.PeerTrusted(token, fromIssued, current, peer) {
		t.Fatal("old-version helper trusted after restart")
	}
	view, status, msg := restarted.Access(token, presence, "mcp.call")
	if status != StatusMissing || msg != StaleRestartMessage() || view.Session() != "" {
		t.Fatalf("restarted old token = status %s msg %q view %+v", status, msg, view)
	}
}

// The Registry keeps the issued binary open: with nothing running it, a file
// written later at the same path still gets a device and inode of its own.
func TestLinuxIssuedBinaryStaysHeld(t *testing.T) {
	programs := newPeerPrograms(t)
	dir := t.TempDir()
	issued := filepath.Join(dir, "v1", "personad")
	current := filepath.Join(dir, "v2", "personad")
	programs.install(issued)
	programs.install(current)
	presence := readyPresence(map[string]string{testPane: testSess1}, map[string]host.Agent{testSess1: codexAgent(testPane, testSess1)})
	reg := New()
	t.Cleanup(func() { reg.RevokeAll() })
	token, err := reg.Issue(issued, presence)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Issue(issued, presence); err != nil {
		t.Fatal(err)
	}
	if len(reg.held) != 1 {
		t.Fatalf("held images = %d, want one per distinct binary", len(reg.held))
	}
	if err := os.Remove(issued); err != nil {
		t.Fatal(err)
	}
	programs.install(issued)
	if reg.PeerTrusted(token, programs.start(issued, "mcp"), current, NodePeer(nil, procArgv)) {
		t.Fatal("file written later at the issued path trusted")
	}
	if reg.RevokeAll() != 2 || reg.held != nil {
		t.Fatalf("RevokeAll left held images: %d", len(reg.held))
	}
}
