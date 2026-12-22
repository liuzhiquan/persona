//go:build !windows

package nodeclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const cursorTestConv = "d347d7ba-2fc0-455e-b4b4-cc1af2b96f96"

func TestParseCursorReport(t *testing.T) {
	in := `{"conversation_id":"` + strings.ToUpper(cursorTestConv) + `","session_id":"` + cursorTestConv +
		`","hook_event_name":"beforeShellExecution","command":"git status","cwd":"/work","tool_use_id":"t1",` +
		`"transcript_path":"/home/me/.cursor/projects/work/agent-transcripts/x/x.jsonl"}`
	r, ok := parseCursorReport("beforeShellExecution", []byte(in))
	if !ok || r.Conversation != cursorTestConv || r.Command != "git status" || r.Cwd != "/work" || r.ToolUseID != "t1" ||
		!strings.HasSuffix(r.TranscriptPath, "x.jsonl") {
		t.Fatalf("report = %+v %v", r, ok)
	}
	stop, ok := parseCursorReport("stop", []byte(`{"conversation_id":"`+cursorTestConv+`","status":"completed","transcript_path":null}`))
	if !ok || stop.Status != "completed" || stop.TranscriptPath != "" {
		t.Fatalf("stop = %+v %v", stop, ok)
	}
	long := strings.Repeat("é", cursorCommandMax)
	clipped, _ := parseCursorReport("beforeShellExecution", []byte(`{"conversation_id":"`+cursorTestConv+`","command":"`+long+`"}`))
	if len(clipped.Command) > cursorCommandMax || !json.Valid([]byte(`"`+clipped.Command+`"`)) {
		t.Fatalf("command not clipped on a character: %d bytes", len(clipped.Command))
	}
	for name, c := range map[string]struct{ ev, in string }{
		"unknown event":     {"afterFileEdit", `{"conversation_id":"` + cursorTestConv + `"}`},
		"not json":          {"stop", "nope"},
		"no id":             {"stop", `{}`},
		"bad id":            {"stop", `{"conversation_id":"../../x"}`},
		"other session":     {"stop", `{"conversation_id":"` + cursorTestConv + `","session_id":"11111111-1111-4111-8111-111111111111"}`},
		"event mismatch":    {"stop", `{"conversation_id":"` + cursorTestConv + `","hook_event_name":"sessionEnd"}`},
		"claude hook input": {"stop", `{"session_id":"` + cursorTestConv + `","hook_event_name":"Stop"}`},
	} {
		if _, ok := parseCursorReport(c.ev, []byte(c.in)); ok {
			t.Errorf("%s: accepted", name)
		}
	}
}

// countingReader records whether anything read it.
type countingReader struct {
	r     *strings.Reader
	reads int
}

func (c *countingReader) Read(p []byte) (int, error) { c.reads++; return c.r.Read(p) }

func TestCursorHookOutsideAPaneReadsAndDialsNothing(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "pch")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("PERSONA_HOME", home)
	l, err := net.Listen("unix", SocketPath())
	if err != nil {
		t.Skipf("unix socket: %v", err)
	}
	defer l.Close()
	dialed := make(chan struct{}, 1)
	go func() {
		if c, err := l.Accept(); err == nil {
			dialed <- struct{}{}
			c.Close()
		}
	}()
	in := &countingReader{r: strings.NewReader(`{"conversation_id":"` + cursorTestConv + `"}`)}
	var out bytes.Buffer
	start := time.Now()
	RunCursorHook(context.Background(), []string{"sessionStart"}, in, &out, func(string) string { return "" })
	if out.String() != "{}\n" || in.reads != 0 {
		t.Fatalf("printed %q, read %d times", out.String(), in.reads)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("took %s outside a pane", time.Since(start))
	}
	select {
	case <-dialed:
		t.Fatal("dialed the node outside a pane")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestCursorHookReportsThePane(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "pch")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("PERSONA_HOME", home)
	if err := os.MkdirAll(filepath.Dir(SocketPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", SocketPath())
	if err != nil {
		t.Skipf("unix socket: %v", err)
	}
	defer l.Close()
	got := make(chan Request, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		line, _ := bufio.NewReader(c).ReadBytes('\n')
		var req Request
		_ = json.Unmarshal(line, &req)
		got <- req
		_, _ = c.Write([]byte("{\"ok\":true}\n"))
	}()
	var out bytes.Buffer
	in := strings.NewReader(`{"conversation_id":"` + cursorTestConv + `","hook_event_name":"beforeSubmitPrompt","prompt":"secret words"}`)
	RunCursorHook(context.Background(), []string{"beforeSubmitPrompt"}, in, &out, func(k string) string {
		if k == HerdrPaneEnv {
			return "w6:p1"
		}
		return ""
	})
	if out.String() != "{}\n" {
		t.Fatalf("printed %q", out.String())
	}
	select {
	case req := <-got:
		var rep cursorReport
		if req.Kind != CursorHookKind || req.Pane != "w6:p1" || json.Unmarshal(req.Input, &rep) != nil ||
			rep.Conversation != cursorTestConv || rep.Event != "beforeSubmitPrompt" {
			t.Fatalf("request = %+v (%s)", req, req.Input)
		}
		if strings.Contains(string(req.Input), "secret") {
			t.Fatalf("the prompt went to the node: %s", req.Input)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no report")
	}
}

func TestRunHookTakesTheCursorFlag(t *testing.T) {
	t.Setenv("PERSONA_HOME", t.TempDir())
	t.Setenv(HerdrPaneEnv, "")
	var out bytes.Buffer
	RunHook(context.Background(), []string{CursorFlag, "stop"}, strings.NewReader(`{"conversation_id":"`+cursorTestConv+`"}`), &out)
	if out.String() != "{}\n" {
		t.Fatalf("printed %q", out.String())
	}
}

func TestParseCursorPreCompactReport(t *testing.T) {
	in := `{"conversation_id":"` + strings.ToUpper(cursorTestConv) + `","hook_event_name":"PreCompact",` +
		`"trigger":"auto","context_usage_percent":90.5,"context_tokens":181000,"context_window_size":200000,` +
		`"message_count":42,"messages_to_compact":30,"is_first_compaction":true}`
	for _, ev := range []string{"preCompact", "PreCompact"} {
		r, ok := parseCursorReport(ev, []byte(in))
		if !ok {
			t.Fatalf("event %q rejected valid PreCompact input", ev)
		}
		if r.Event != CursorEventPreCompact || r.Conversation != cursorTestConv || r.Trigger != "auto" ||
			r.ContextUsagePercent == nil || *r.ContextUsagePercent != 90.5 ||
			r.ContextTokens != 181000 || r.ContextWindowSize != 200000 ||
			r.MessageCount != 42 || r.MessagesToCompact != 30 ||
			r.IsFirstCompaction == nil || !*r.IsFirstCompaction {
			t.Fatalf("event %q parsed = %+v", ev, r)
		}
	}
	// Also accept camelCase hook_event_name with PascalCase CLI arg.
	camelIn := `{"conversation_id":"` + cursorTestConv + `","hook_event_name":"preCompact","trigger":"manual","context_tokens":50000,"context_window_size":200000,"is_first_compaction":false}`
	r, ok := parseCursorReport("PreCompact", []byte(camelIn))
	if !ok || r.Event != CursorEventPreCompact || r.Trigger != "manual" || r.IsFirstCompaction == nil || *r.IsFirstCompaction {
		t.Fatalf("camelCase hook_event_name parsed = %+v %v", r, ok)
	}
	// Mismatched hook_event_name is still rejected.
	if _, ok := parseCursorReport("preCompact", []byte(`{"conversation_id":"`+cursorTestConv+`","hook_event_name":"stop"}`)); ok {
		t.Fatal("accepted mismatched hook_event_name for preCompact")
	}
}

func TestCursorHookPreCompactReportsWithoutPane(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "pch")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("PERSONA_HOME", home)
	if err := os.MkdirAll(filepath.Dir(SocketPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", SocketPath())
	if err != nil {
		t.Skipf("unix socket: %v", err)
	}
	defer l.Close()

	got := make(chan Request, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		line, _ := bufio.NewReader(c).ReadBytes('\n')
		var req Request
		_ = json.Unmarshal(line, &req)
		got <- req
		_, _ = c.Write([]byte("{\"ok\":true}\n"))
	}()

	payload := `{"conversation_id":"` + cursorTestConv + `","hook_event_name":"PreCompact","trigger":"auto","context_usage_percent":89.5,"context_tokens":179000,"context_window_size":200000,"message_count":28,"messages_to_compact":20,"is_first_compaction":true}`
	var out bytes.Buffer
	RunCursorHook(context.Background(), []string{"PreCompact"}, strings.NewReader(payload), &out, func(string) string { return "" })
	if out.String() != "{}\n" {
		t.Fatalf("printed %q, want {}\n", out.String())
	}
	select {
	case req := <-got:
		var rep cursorReport
		if req.Kind != CursorHookKind || req.Pane != "" || json.Unmarshal(req.Input, &rep) != nil {
			t.Fatalf("request = %+v (%s)", req, req.Input)
		}
		if rep.Event != CursorEventPreCompact || rep.Conversation != cursorTestConv || rep.Trigger != "auto" ||
			rep.ContextTokens != 179000 || rep.ContextWindowSize != 200000 || rep.MessagesToCompact != 20 ||
			rep.IsFirstCompaction == nil || !*rep.IsFirstCompaction {
			t.Fatalf("report = %+v", rep)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("preCompact did not dial without pane")
	}
}
