package nodecua

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/osproc"
)

// sessionDaemon is a fake cua-driver whose sessions belong to the connection that used them, as in 0.38.0: each `mcp`
// child is a connection, the one-shot calls share one ("cli-explicit"). Its state is files in dir: held/<name> and
// ended/<name> hold the owner, calls has a line per call (owner, tool, session), broken makes every call fail with
// what it holds.
type sessionDaemon struct {
	t        *testing.T
	dir, bin string
}

const sessionDaemonEnv = "PERSONA_CUA_SESSION_DAEMON"

func newSessionDaemon(t *testing.T) *sessionDaemon {
	t.Helper()
	skipPOSIXOnWindows(t, "a shell script stands in for cua-driver")
	resetCuaTestState(t)
	d := &sessionDaemon{t: t, dir: t.TempDir()}
	for _, sub := range []string{"held", "ended"} {
		if err := os.Mkdir(filepath.Join(d.dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	d.bin = filepath.Join(d.dir, "cua-driver")
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = status ]; then echo 'Cua Driver daemon is running'; exit 0; fi\nexport %s=%s\nexec %s -test.run='^TestHelperCuaSessionDaemon$' -- \"$@\"\n",
		sessionDaemonEnv, osproc.ShellQuote(d.dir), osproc.ShellQuote(os.Args[0]))
	if err := os.WriteFile(d.bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	oldBin, oldOS := cuaBin, cuaGateOS
	cuaBin, cuaGateOS = func() string { return d.bin }, "darwin"
	t.Cleanup(func() { cuaBin, cuaGateOS = oldBin, oldOS })
	return d
}

// end ends every held session, as the daemon does when their connection closes and when the user presses Stop.
func (d *sessionDaemon) end() {
	d.t.Helper()
	held, err := os.ReadDir(filepath.Join(d.dir, "held"))
	if err != nil {
		d.t.Fatal(err)
	}
	for _, e := range held {
		if err := os.Rename(filepath.Join(d.dir, "held", e.Name()), filepath.Join(d.dir, "ended", e.Name())); err != nil {
			d.t.Fatal(err)
		}
	}
}

// reap has the pool reap its idle child now, and the daemon see its connection close.
func (d *sessionDaemon) reap() {
	d.t.Helper()
	defaultCuaMCPPool.mu.Lock()
	c := defaultCuaMCPPool.clients[d.bin]
	defaultCuaMCPPool.mu.Unlock()
	if c == nil {
		d.t.Fatal("no resident child to reap")
	}
	c.mu.Lock()
	c.lastUsed = time.Now().Add(-2 * cuaMCPIdleTimeout)
	c.mu.Unlock()
	c.reapIfIdle()
	c.mu.Lock()
	running := c.cmd != nil
	c.mu.Unlock()
	if running {
		d.t.Fatal("the idle child was not reaped")
	}
	d.end()
}

// calls takes the calls logged so far, each as "tool session".
func (d *sessionDaemon) calls() []string {
	d.t.Helper()
	path := filepath.Join(d.dir, "calls")
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		d.t.Fatal(err)
	}
	_ = os.Remove(path)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (d *sessionDaemon) write(name, text string) {
	d.t.Helper()
	if err := os.WriteFile(filepath.Join(d.dir, name), []byte(text), 0o644); err != nil {
		d.t.Fatal(err)
	}
}

func TestHelperCuaSessionDaemon(t *testing.T) {
	dir := os.Getenv(sessionDaemonEnv)
	if dir == "" {
		t.Skip("helper process")
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	os.Exit(runSessionDaemon(dir, args))
}

func runSessionDaemon(dir string, args []string) int {
	switch args[0] {
	case "call":
		input, _ := io.ReadAll(os.Stdin)
		text, refusal, failed := sessionDaemonCall(dir, "cli-explicit", args[len(args)-1], input)
		switch {
		case refusal != "": // a tool's refusal is its answer on stdout
			fmt.Println(refusal)
		case failed: // the daemon's own goes to stderr
			fmt.Fprintln(os.Stderr, text)
			return 1
		default:
			fmt.Println(text)
		}
		return 0
	case "mcp":
		if _, err := os.Stat(filepath.Join(dir, "no-mcp")); err == nil {
			return 1
		}
	default:
		return 1
	}
	owner := fmt.Sprintf("mcp-%d", os.Getpid())
	br := bufio.NewReader(os.Stdin)
	for {
		raw, err := readCuaMCP(br)
		if err != nil {
			return 0
		}
		var msg cuaMCPMessage
		if json.Unmarshal(raw, &msg) != nil || msg.ID == nil {
			continue
		}
		result := json.RawMessage(`{"protocolVersion": "2025-06-18", "capabilities": {"tools": {}}}`)
		if msg.Method == "tools/call" {
			var p struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			text, _, failed := sessionDaemonCall(dir, owner, p.Name, p.Arguments)
			result, _ = json.Marshal(map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": failed})
		}
		frame, _ := json.Marshal(cuaMCPMessage{JSONRPC: "2.0", ID: msg.ID, Result: result})
		fmt.Printf("%s\n", frame)
	}
}

// sessionDaemonCall is one call over owner's connection: what it answers, and for a tool's refusal also the JSON a
// one-shot call prints.
func sessionDaemonCall(dir, owner, tool string, input []byte) (text, refusal string, failed bool) {
	var args struct {
		Session string `json:"session"`
	}
	_ = json.Unmarshal(input, &args)
	if f, err := os.OpenFile(filepath.Join(dir, "calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		_, _ = fmt.Fprintf(f, "%s %s\n", tool, args.Session)
		_ = f.Close()
	}
	if b, err := os.ReadFile(filepath.Join(dir, "broken")); err == nil {
		return string(b), "", true
	}
	read := func(sub string) string {
		b, _ := os.ReadFile(filepath.Join(dir, sub, args.Session))
		return string(b)
	}
	const notOurs = "session is not available to this transport"
	held, ended := read("held"), read("ended")
	switch {
	case tool == "start_session" && (ended != "" && ended != owner || held != "" && held != owner):
		return notOurs, `{"code": "session_unavailable"}`, true
	case tool != "start_session" && ended != "":
		return "session has ended; tool call '" + tool + "' was rejected. Call start_session with session '" + args.Session +
			"' to start it again, or use a new session label.", "", true
	case held != "" && held != owner:
		return notOurs, `{"status": "refused", "refusal": {"code": "session_ended", "message": "` + notOurs + `"}}`, true
	}
	_ = os.Remove(filepath.Join(dir, "ended", args.Session))
	if err := os.WriteFile(filepath.Join(dir, "held", args.Session), []byte(owner), 0o644); err != nil {
		return err.Error(), "", true
	}
	switch tool {
	case "list_windows":
		return `{"windows": [{"app_name": "Calculator", "pid": 63, "window_id": 5, "is_on_screen": true}]}`, "", false
	case "list_apps":
		return `{"apps": [{"name": "Calculator", "bundle_id": "com.apple.calculator", "pid": 63, "running": true}]}`, "", false
	}
	return `{"ok": true}`, "", false
}

const pressKey = `{"pid": 63, "window_id": 5, "key": "return"}`

// The gate's session belongs to the resident child: once that is reaped, the next child may not start it again, and
// the gate still has to read the screen.
func TestCuaGateReadsAfterItsChildIsReaped(t *testing.T) {
	d := newSessionDaemon(t)
	ctx := context.Background()
	for round := range 3 { // the second and third find the name of the child before them gone
		if v := cuaVerdict(ctx, "press_key", json.RawMessage(pressKey)); v != "" {
			t.Fatalf("round %d: Calculator with nothing in the way: %q\n%q", round, v, d.calls())
		}
		d.calls()
		if v := cuaVerdict(ctx, "press_key", json.RawMessage(pressKey)); v != "" {
			t.Fatalf("round %d, again: %q", round, v)
		}
		for _, c := range d.calls() {
			if tool, name, _ := strings.Cut(c, " "); tool == "start_session" || (name == "persona-gate") != (round == 0) {
				t.Fatalf("round %d: later reads keep the name that works: %q", round, c)
			}
		}
		d.reap()
	}
}

// A conversation's session is the hub's to start again (the user may have stopped it). Once the hub does, it goes on
// from the next child too, for every later call.
func TestCuaConversationGoesOnAfterItsChildIsReaped(t *testing.T) {
	d := newSessionDaemon(t)
	call := func(tool string) error {
		t.Helper()
		_, err := computerCall(context.Background(), json.RawMessage(`{"session": "persona-c1", "tool": "`+tool+`", "args": {}}`))
		return err
	}
	if err := call("run_steps"); err != nil {
		t.Fatal(err)
	}
	d.reap()
	d.calls()
	if err := call("run_steps"); err == nil || !strings.Contains(err.Error(), "cua-driver run_steps: session has ended") {
		t.Fatalf("the hub is told it ended: %v", err)
	}
	if got := d.calls(); len(got) != 1 || got[0] != "run_steps persona-c1" {
		t.Fatalf("the node started a conversation's session by itself: %q", got)
	}
	if err := call("start_session"); err != nil {
		t.Fatalf("started again from the next child: %v", err)
	}
	d.calls()
	for _, tool := range []string{"run_steps", "get_window_state"} {
		if err := call(tool); err != nil {
			t.Fatalf("%s after it was started again: %v", tool, err)
		}
	}
	got := d.calls()
	name := strings.TrimPrefix(got[0], "run_steps ")
	if len(got) != 2 || got[1] != "get_window_state "+name || !strings.HasPrefix(name, "persona-c1-") {
		t.Fatalf("both under one name of the conversation's: %q", got)
	}

	// The user's Stop: again nothing runs until the hub starts it, and this child may start its own name.
	d.end()
	if err := call("run_steps"); err == nil || !strings.Contains(err.Error(), "session has ended") {
		t.Fatalf("stopped on the screen: %v", err)
	}
	if err := call("start_session"); err != nil {
		t.Fatal(err)
	}
	if got := d.calls(); len(got) != 2 || got[1] != "start_session "+name {
		t.Fatalf("a stopped session is started under its own name: %q", got)
	}
}

// A session another connection still holds: the refused call did nothing, so it runs once, under a fresh name.
func TestCuaSessionHeldByAnotherConnection(t *testing.T) {
	for _, transport := range []string{"mcp", "one-shot"} {
		t.Run(transport, func(t *testing.T) {
			d := newSessionDaemon(t)
			if transport == "one-shot" {
				d.write("no-mcp", "")
			}
			d.write("held/persona-c1", "mcp-another")
			res, err := computerCall(context.Background(), json.RawMessage(`{"session": "persona-c1", "tool": "run_steps", "args": {}}`))
			if err != nil || string(res.Output) != `{"ok": true}` {
				t.Fatalf("%v %+v", err, res)
			}
			got := d.calls()
			if len(got) != 3 || got[0] != "run_steps persona-c1" || !strings.HasPrefix(got[1], "start_session persona-c1-") ||
				got[2] != strings.Replace(got[1], "start_session", "run_steps", 1) {
				t.Fatalf("refused, a fresh name started, then run once: %q", got)
			}
		})
	}
}

// A read that keeps failing: the call is refused, saying what Cua Driver said, and the node's log has it.
func TestCuaGateRefusalSaysWhyTheReadFailed(t *testing.T) {
	d := newSessionDaemon(t)
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	for _, broken := range []string{"accessibility permission was revoked", "session has ended; tool call 'x' was rejected."} {
		d.write("broken", broken)
		logged.Reset()
		cause, _, _ := strings.Cut(broken, ";")
		v := cuaVerdict(context.Background(), "press_key", json.RawMessage(pressKey))
		if !strings.Contains(v, "windows could not be read") || !strings.Contains(v, "cua-driver list_windows: "+cause) {
			t.Errorf("the refusal carries the cause %q: %q", cause, v)
		}
		n := 0
		for line := range strings.Lines(logged.String()) {
			if strings.Contains(line, "cua-driver list_windows: "+cause) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("one log line for the failed read of the windows: %d in %q", n, logged.String())
		}
	}
}
