package agyinput

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

// A task log's last line is a prompt only when it reads as one: progress output and an overlong line are not (#39026).
func TestLogPrompt(t *testing.T) {
	for name, tc := range map[string]struct{ log, prompt string }{
		"question":              {"Downloading [100%]\r\nContinue? [y/N] ", "Continue? [y/N]"},
		"numbered choice":       {"Profiles:\r\nChoose [1/2] ", "Choose [1/2]"},
		"progress bar":          {"Downloading model\r\n 45% |#####     | 1.2 GB/2.7 GB", ""},
		"pytest progress":       {"collected 8 items\r\n\r\ntests/test_a.py ........   \x1b[32m [100%]\x1b[0m", ""},
		"git progress":          {"Receiving objects:  44% (440/1000)\rReceiving objects:  45% (450/1000)", ""},
		"pytest test name":      {"tests/test_b.py::test_a \x1b[32mPASSED\x1b[0m\x1b[32m [ 50%]\x1b[0m\r\ntests/test_b.py::TestX::test_c[two words] ", ""},
		"pytest-xdist result":   {"\r\n[gw1]\x1b[36m [ 50%] \x1b[0m\x1b[32mPASSED\x1b[0m tests/test_b.py::test_c[small] ", ""},
		"pytest test asks":      {"collected 1 item\r\n\r\ntests/test_b.py::test_c[small] Continue? [y/N] ", "tests/test_b.py::test_c[small] Continue? [y/N]"},
		"pytest test's secret":  {"collected 1 item\r\n\r\ntests/test_b.py::test_c[small] Password: ", "tests/test_b.py::test_c[small] Password:"},
		"too long for a prompt": {strings.Repeat("x", proto.CommandInputMaxPrompt+1) + ":", ""},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "task-7.log")
			if err := os.WriteFile(path, []byte(tc.log), 0o600); err != nil {
				t.Fatal(err)
			}
			prompt, _, _, ok := LogPrompt(path, int64(len(tc.log)))
			if prompt != tc.prompt || ok != (tc.prompt != "") {
				t.Fatalf("LogPrompt = %q, %v; want %q", prompt, ok, tc.prompt)
			}
		})
	}
}
