package nodecua

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestCuaSessionNamesMove(t *testing.T) {
	n := &cuaSessionNames{fresh: map[cuaNameKey]cuaName{}}
	if got := n.of("bin", "persona-c1"); got != "persona-c1" {
		t.Fatalf("a label is its own name: %q", got)
	}
	if got := n.move("bin", "persona-c1", "persona-c1", "persona-c1-a"); got != "persona-c1-a" {
		t.Fatal(got)
	}
	if got := n.move("bin", "persona-c1", "persona-c1", "persona-c1-b"); got != "persona-c1-a" {
		t.Fatalf("two calls lost the same name: the first one's is kept: %q", got)
	}
	if got := n.move("bin", "persona-c1", "persona-c1-a", "persona-c1-c"); got != "persona-c1-c" || n.of("bin", "persona-c1") != got {
		t.Fatalf("that one lost in turn: %q", got)
	}
	if n.of("bin", "persona-c2") != "persona-c2" || n.of("other", "persona-c1") != "persona-c1" {
		t.Fatal("other labels and other binaries keep their names")
	}
}

func TestCuaInputUnder(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`{"pid":7,"session":"persona-c1"}`, `{"pid":7,"session":"persona-c1-a"}`},
		{`{"pid":7,"session":"mine"}`, `{"pid":7,"session":"mine"}`},
		{`{"pid":7}`, `{"pid":7}`},
	} {
		if got := string(cuaInputUnder([]byte(c.in), "persona-c1", "persona-c1-a")); got != c.want {
			t.Errorf("%s: %s, want %s", c.in, got, c.want)
		}
	}
}

func TestCuaHeldElsewhere(t *testing.T) {
	for _, c := range []struct {
		name, out, err string
		want           bool
	}{
		{name: "0.38.0", err: "cua-driver run_steps: session is not available to this transport", want: true},
		{name: "newer", err: "cua-driver run_steps: session 'persona-c1' is live on another connection (mcp_stdio); make this call from that connection", want: true},
		{name: "one-shot", out: `{"status": "refused", "refusal": {"code": "session_ended", "message": "session is not available to this transport"}}`, want: true},
		{name: "ended", err: "cua-driver run_steps: session has ended; tool call 'run_steps' was rejected."},
		{name: "quoted by a step that ran", err: "cua-driver run_steps: step 2 failed: session is not available to this transport"},
		{name: "an answer", out: `{"ok": true}`},
	} {
		var err error
		if c.err != "" {
			err = errors.New(c.err)
		}
		if got := cuaHeldElsewhere("run_steps", "persona-c1", &proto.ComputerResult{Output: json.RawMessage(c.out)}, err); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// An element token whose window could not be read to trace it: the refusal says that too.
func TestCuaGateTokenRefusalSaysWhyTheReadFailed(t *testing.T) {
	fakeCuaLook(t, gateApps, func() string {
		return `{"windows": [{"app_name": "Réglages Système", "pid": 70, "window_id": 7, "is_on_screen": true}]}`
	})
	read := cuaRead // fakeCuaLook puts the real one back
	cuaRead = func(ctx context.Context, tool string, args map[string]any) (json.RawMessage, error) {
		if tool == "get_window_state" {
			return nil, errors.New("cua-driver get_window_state: timed out")
		}
		return read(ctx, tool, args)
	}
	v := cuaVerdict(context.Background(), "click", json.RawMessage(`{"element_token": "s00000063:4"}`))
	if !strings.Contains(v, "could not tell which window") || !strings.Contains(v, "cua-driver get_window_state: timed out") {
		t.Fatalf("%q", v)
	}
}

// A secret fill runs under the name its conversation's session goes under now, in every call it makes.
func TestComputerFillUsesTheSessionsCurrentName(t *testing.T) {
	skipPOSIXOnWindows(t, "a shell script stands in for cua-driver")
	dir, sec := computerFillTest(t, "secure", computerFillUser, fillTestPassword)
	cuaNames.move(cuaBin(), "persona-c1", "persona-c1", "persona-c1-a")
	if _, err := computerCall(context.Background(), computerFillParams(t, sec, `{"app": "com.example.signin", "steps": [
		{"type_text": {"role": "textfield", "name": "Username", "secret": "op://Personal/Example Login/username"}},
		{"type_text": {"role": "textfield", "name": "Password", "secret": "op://Personal/Example Login/password"}}]}`)); err != nil {
		t.Fatal(err)
	}
	calls := fakeCuaCalls(t, dir)
	for _, c := range calls {
		if c.args["session"] != "persona-c1-a" {
			t.Errorf("%s under %v", c.tool, c.args["session"])
		}
	}
	if len(calls) == 0 {
		t.Fatal("nothing was called")
	}
}
