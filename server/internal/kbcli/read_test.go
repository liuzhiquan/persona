package kbcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/bus"
	"github.com/nwverse/persona/server/internal/nodeclient"
)

func readReplyLine(t *testing.T, result string) []byte {
	t.Helper()
	return replyLine(t, kbSockReply{OK: true, Result: json.RawMessage(result)})
}

func TestKBReadCLIFakeSocketSuccess(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		kind    string
		result  string
		checkIn func(*testing.T, json.RawMessage)
	}{
		{
			name:   "search",
			args:   []string{"search", "--query", "Orchard plan", "--messages=false", "--limit", "12"},
			kind:   assistantwire.MethodKBSearch,
			result: `{"hits":[{"path":"docs/plan.md","line":"Orchard plan"}]}`,
			checkIn: func(t *testing.T, raw json.RawMessage) {
				var p assistantwire.KBSearchParams
				if err := json.Unmarshal(raw, &p); err != nil {
					t.Fatal(err)
				}
				if p.Query != "Orchard plan" || p.Limit != 12 || p.Messages == nil || *p.Messages {
					t.Fatalf("search params = %+v", p)
				}
			},
		},
		{
			name:   "list",
			args:   []string{"list", "--kind", "docs", "--tag", "reading", "--limit", "20", "--offset", "40", "--include-untitled"},
			kind:   assistantwire.MethodKBList,
			result: `{"items":[],"tags":["reading"],"total":0}`,
			checkIn: func(t *testing.T, raw json.RawMessage) {
				var p assistantwire.KBListParams
				if err := json.Unmarshal(raw, &p); err != nil {
					t.Fatal(err)
				}
				if p.Kind != "docs" || p.Tag != "reading" || p.Limit != 20 || p.Offset != 40 || !p.IncludeUntitled {
					t.Fatalf("list params = %+v", p)
				}
			},
		},
		{
			name:   "get",
			args:   []string{"get", "--kind", "docs", "--id", "doc-1", "--recent-chars", "0"},
			kind:   assistantwire.MethodKBGet,
			result: `{"detail":{"kind":"docs","id":"doc-1"}}`,
			checkIn: func(t *testing.T, raw json.RawMessage) {
				var p assistantwire.KBGetParams
				if err := json.Unmarshal(raw, &p); err != nil {
					t.Fatal(err)
				}
				if p.Kind != "docs" || p.ID != "doc-1" || p.RecentChars == nil || *p.RecentChars != 0 {
					t.Fatalf("get params = %+v", p)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := &fakeDial{line: readReplyLine(t, tc.result)}
			code, out, errOut := runCLI(t, d, nil, tc.args...)
			if code != exitOK || out != tc.result+"\n" || errOut != "" {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, out, errOut)
			}
			reqs := d.requests()
			if len(reqs) != 1 || reqs[0].Kind != tc.kind {
				t.Fatalf("requests = %+v, want one %s", reqs, tc.kind)
			}
			// This is the read-path write guard: only the existing read RPC kinds are valid here.
			if tc.kind == nodeclient.KBPutDocKind || tc.kind == assistantwire.MethodKBPutDoc || tc.kind == assistantwire.MethodKBUpdate {
				t.Fatalf("read command selected write kind %q", tc.kind)
			}
			tc.checkIn(t, reqs[0].Input)
		})
	}
}

func TestKBReadCLIFakeSocketFailures(t *testing.T) {
	cases := []struct {
		name     string
		dial     *fakeDial
		wantCode int
		wantErr  string
	}{
		{
			name:     "knowledge base not ready",
			dial:     &fakeDial{line: replyLine(t, kbSockReply{OK: false, Code: assistantwire.CodeKBUnavailable, Error: "knowledge base is not open yet"})},
			wantCode: exitUnavailable, wantErr: "not open yet",
		},
		{
			name:     "knowledge base disabled",
			dial:     &fakeDial{line: replyLine(t, kbSockReply{OK: false, Code: assistantwire.CodeKBDisabled, Error: "knowledge base is disabled"})},
			wantCode: exitUnavailable, wantErr: "disabled",
		},
		{
			name:     "node unreachable",
			dial:     &fakeDial{err: nodeclient.ErrNoNode},
			wantCode: exitUnavailable, wantErr: "not reachable",
		},
		{
			name:     "read rejected",
			dial:     &fakeDial{line: replyLine(t, kbSockReply{OK: false, Code: "permission_denied", Error: "read rejected"})},
			wantCode: exitFailed, wantErr: "read rejected",
		},
		{
			name:     "manager invalid params",
			dial:     &fakeDial{line: replyLine(t, kbSockReply{OK: false, Code: bus.CodeInvalidParams, Error: "invalid read params"})},
			wantCode: exitUsage, wantErr: "invalid read params",
		},
		{
			name:     "older node unknown kind",
			dial:     &fakeDial{line: []byte("{\"error\":\"unknown kind\"}\n")},
			wantCode: exitUnavailable, wantErr: "unknown kind",
		},
		{
			name:     "older manager unknown method",
			dial:     &fakeDial{line: replyLine(t, kbSockReply{OK: false, Code: bus.CodeUnknownMethod, Error: "unknown method"})},
			wantCode: exitUnavailable, wantErr: "unknown method",
		},
		{
			name:     "missing result field",
			dial:     &fakeDial{line: readReplyLine(t, `{"unexpected":true}`)},
			wantCode: exitFailed, wantErr: "bad result",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runCLI(t, tc.dial, nil, "search", "--query", "example")
			if code != tc.wantCode || out != "" || !strings.Contains(errOut, tc.wantErr) {
				t.Fatalf("code=%d want=%d stdout=%q stderr=%q", code, tc.wantCode, out, errOut)
			}
			if len(tc.dial.requests()) != 1 {
				t.Fatalf("valid read should make exactly one socket call: %+v", tc.dial.requests())
			}
		})
	}
}

func TestKBReadCLIRejectsNullDetail(t *testing.T) {
	d := &fakeDial{line: readReplyLine(t, `{"detail":null}`)}
	code, out, errOut := runCLI(t, d, nil, "get", "--kind", "docs", "--id", "doc-1")
	if code != exitFailed || out != "" || !strings.Contains(errOut, "bad result") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
}

func TestKBReadCLIRejectsUsageAndWritesBeforeDial(t *testing.T) {
	cases := [][]string{
		{"search"},
		{"search", "--query", "x", "--limit", "201"},
		{"search", "--query", "x", "--limit", "-1"},
		{"search", "--query", "x", "extra"},
		{"search", "--query", "x", "--body", "replacement"},
		{"list"},
		{"list", "--kind", "unknown"},
		{"list", "--kind", "docs", "--offset", "-1"},
		{"list", "--kind", "docs", "--limit", "201"},
		{"list", "--kind", "docs", "--delete"},
		{"get", "--kind", "docs"},
		{"get", "--kind", "unknown", "--id", "x"},
		{"get", "--kind", "docs", "--id", "x", "--recent-chars", "20001"},
		{"get", "--kind", "docs", "--id", "x", "--recent-chars", "-1"},
		{"get", "--kind", "docs", "--id", "x", "--body", "replacement"},
		{"delete", "--kind", "docs", "--id", "x"},
		{"import", "--file", "x"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			d := &fakeDial{}
			code, out, errOut := runCLI(t, d, nil, args...)
			if code != exitUsage || out != "" || errOut == "" {
				t.Fatalf("args=%v code=%d stdout=%q stderr=%q", args, code, out, errOut)
			}
			if len(d.requests()) != 0 {
				t.Fatalf("invalid or write operation reached socket: %+v", d.requests())
			}
		})
	}
}

func TestKBReadCLIHelp(t *testing.T) {
	for _, command := range []string{"search", "list", "get"} {
		d := &fakeDial{}
		code, out, errOut := runCLI(t, d, nil, command, "-h")
		if code != exitOK || !strings.Contains(out, "usage: personad kb "+command) || !strings.Contains(out, "Exit codes") || errOut != "" {
			t.Fatalf("%s help: code=%d stdout=%q stderr=%q", command, code, out, errOut)
		}
		if len(d.requests()) != 0 {
			t.Fatalf("help dialed node: %+v", d.requests())
		}
	}
	d := &fakeDial{}
	code, out, _ := runCLI(t, d, nil, "-h")
	if code != exitOK || !strings.Contains(out, "kb search") || !strings.Contains(out, "kb list") || !strings.Contains(out, "kb get") {
		t.Fatalf("root help: code=%d out=%q", code, out)
	}
}

func TestKBReadCLIInterrupted(t *testing.T) {
	d := &fakeDial{fn: func(ctx context.Context, _ any) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stdout, stderr bytes.Buffer
	r := runner{dial: d.dial, readFile: os.ReadFile}
	code := r.run(ctx, []string{"search", "--query", "example"}, strings.NewReader(""), &stdout, &stderr)
	if code != exitInterrupted || !strings.Contains(stderr.String(), "interrupted") {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
}

func TestKBReadCLIRejectsTransportFailure(t *testing.T) {
	d := &fakeDial{err: errors.New("socket closed")}
	code, _, errOut := runCLI(t, d, nil, "get", "--kind", "docs", "--id", "doc-1")
	if code != exitUnavailable || !strings.Contains(errOut, "cannot reach the local Persona node") {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
}
