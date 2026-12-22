package extterminal_test

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode"

	"github.com/nwverse/persona/server/internal/hub/extterminal"
)

// A body's strings are read as JSON reads them, keys and values, in every value of the body: a control character
// other than newline, carriage return and tab in any of them is found; a body that is not JSON, or is cut short, is
// an error.
func TestTerminalControls(t *testing.T) {
	str := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b)
	}
	for _, c := range []struct {
		name, body string
		found      bool
	}{
		{"plain text", `{"text":"carry on with the plan"}`, false},
		{"CJK", `{"text":"继续，按计划来"}`, false},
		{"emoji", `{"text":"done 🎉"}`, false},
		{"an escaped emoji", `{"text":"\ud83d\ude00"}`, false},
		{"newline, carriage return and tab", `{"text":"a\nb\r\nc\td"}`, false},
		{"numbers, booleans and null", `{"n":1.5,"ok":true,"none":null,"list":[1,2]}`, false},
		{"no body", ``, false},
		{"two values", `{"text":"a"} {"text":"b"}`, false},
		{"escape", `{"text":"\u001b"}`, true},
		{"an escape sequence", `{"text":` + str("go on\x1b[0m") + `}`, true},
		{"DEL", `{"text":` + str("a\x7fb") + `}`, true},
		{"DEL as it is", "{\"text\":\"a\x7fb\"}", true},
		{"U+009B", `{"text":"\u009b"}`, true},
		{"U+009B as it is", `{"text":"` + "\u009b" + `"}`, true},
		{"NUL", `{"text":"\u0000"}`, true},
		{"a key spelled in another case", `{"Text":"\u001b"}`, true},
		{"a key", `{"\u001b":"x"}`, true},
		{"deep in the body", `{"attachments":[{"name":"a\u001bb"}]}`, true},
		{"a second value", `{"text":"ok"} {"text":"\u001b"}`, true},
		{"a body that is a string", `"\u001b"`, true},
	} {
		found, err := extterminal.ContainsControl([]byte(c.body))
		if err != nil || found != c.found {
			t.Errorf("%s: %v %v, want %v", c.name, found, err, c.found)
		}
	}
	for _, body := range []string{`{"text":"a`, `{"text":"ok"`, `[`, `{"text":"ok"} x`, "{\"text\":\"\x1b\"}", `{"a" "b"}`} {
		if found, err := extterminal.ContainsControl([]byte(body)); err == nil {
			t.Errorf("%q: read (%v)", body, found)
		}
	}
	for r := rune(0); r <= 0x2000; r++ {
		want := (r < 0x20 || r >= 0x7f && r <= 0x9f) && r != '\n' && r != '\r' && r != '\t'
		if extterminal.IsControl(r) != want || want != (unicode.IsControl(r) && !strings.ContainsRune("\n\r\t", r)) {
			t.Errorf("U+%04X: %v, want %v", r, extterminal.IsControl(r), want)
		}
	}
}
