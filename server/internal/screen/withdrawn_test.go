package screen

import (
	"strings"
	"testing"
)

func TestWithdrawnDraftCaptures(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"typed", "fix the flaky test"},
		{"multiline", "first line\nsecond line"},
		{"wrapped", strings.TrimSpace(strings.Repeat("please refactor the module and keep behaviour the same ", 4))},
	} {
		shown := fixture(t, "claude-2.1.312-"+tc.name+"-162.ansi")
		if _, ok := WithdrawnDraft(shown, tc.raw); !ok {
			t.Errorf("did not recognize the %s box", tc.name)
		}
	}
}

func TestWithdrawnDraftRejectsBreakInsideShortWord(t *testing.T) {
	// Claude moved "the" to the next row. A manual newline after "th" puts the
	// break at the right edge too, but the draft now differs from the prompt.
	shown := strings.ReplaceAll(fixture(t, "claude-2.1.312-wrapped-162.ansi"), "\r", "")
	edited := strings.Replace(shown, "behaviour\n  the same", "behaviour th\n  e same", 1)
	raw := strings.TrimSpace(strings.Repeat("please refactor the module and keep behaviour the same ", 4))
	if _, ok := WithdrawnDraft(edited, raw); ok {
		t.Fatal("treated a newline inside a short word as a terminal wrap")
	}
}

func TestWithdrawnDraft(t *testing.T) {
	const paste = "\n\n<pasted_content id=\"a1\">\nfirst\nsecond\n</pasted_content id=\"a1\">\n"
	const cursor = "\x1b[7m \x1b[0m"
	rule := "\x1b[38;2;136;136;136m" + strings.Repeat("─", 16) + "\x1b[0m"
	box := func(s string) string { return rule + "\n❯\u00a0" + s + "\n" + rule }
	for _, tc := range []struct {
		name, box, raw string
		want           bool
	}{
		{"cursor", "blue sky" + cursor, "blue sky", true},
		{"blank line", "one\n\n  two", "one\n\ntwo", true},
		{"indentation", "one\n    two", "one\n  two", true},
		{"wide wrap", "春夏秋冬春夏秋\n  冬", "春夏秋冬春夏秋冬", true},
		{"wide wrap after words", "note: 春夏秋冬\n  春", "note: 春夏秋冬春", true},
		{"wrap in a word", "abcdefghijklmn\n  op", "abcdefghijklmnop", true},
		{"long word after words", "look abcdefghi\n  jklmnop", "look abcdefghijklmnop", true},
		{"short word split at edge", "hello world te\n  st", "hello world test", false},
		{"wrap between words", "hello world\n  again", "hello world again", true},
		{"extra space", "blue  sky", "blue sky", false},
		{"missing space", "bluesky", "blue sky", false},
		{"leading space", " blue sky", "blue sky", false},
		{"trailing space without cursor", "blue sky ", "blue sky", false},
		{"trailing space", "blue sky " + cursor, "blue sky", false},
		{"nonbreaking space", "blue\u00a0sky", "blue sky", false},
		{"indent changed", "one\n   two", "one\ntwo", false},
		{"added break", "blue\n  sky", "bluesky", false},
		{"break in place of space", "blue\n  sky", "blue sky", false},
		{"removed break", "blue sky", "blue\nsky", false},
		{"added image", "blue [Image #1]", "blue", false},
		{"literal image chip", "[Image #1]", "[Image #1]", false},
		{"grey suggestion", "\x1b[2mblue\x1b[0m", "blue", false},
		{"paste", "[Pasted text #2 +1 lines]", paste, true},
		{"words around paste", "a[Pasted text #2 +1 lines]b", "a" + paste + "b", true},
		{"space added before paste", "a [Pasted text #2 +1 lines]b", "a" + paste + "b", false},
		{"paste count", "[Pasted text #2 +2 lines]", paste, false},
		{"paste label edit", "[Pasted text  #2 +1 lines]", paste, false},
		{"added paste", "[Pasted text #2 +1 lines][Pasted text #3]", paste, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot, ok := WithdrawnDraft(box(tc.box), tc.raw)
			if ok != tc.want || ok != (snapshot != "") {
				t.Fatalf("got %q, %t, want match %t", snapshot, ok, tc.want)
			}
		})
	}
	if _, ok := WithdrawnDraft(Plain(box("blue")), "blue"); ok {
		t.Fatal("a plain read cannot distinguish a typed draft from a grey suggestion")
	}
	if _, ok := WithdrawnDraft(rule+"\n! blue\n"+rule, "! blue"); ok {
		t.Fatal("a shell command is never a returned prompt")
	}
	a, ok := WithdrawnDraft(box("[Pasted text #2 +1 lines]"), paste)
	b, also := WithdrawnDraft(box("[Pasted text #3 +1 lines]"), paste)
	if !ok || !also || a == b {
		t.Fatal("the snapshot must distinguish two paste numbers with the same line count")
	}
}

// What Claude Code 2.1.337 put back into the box for messages it took back, beside their transcript lines (#24231).
func TestWithdrawnBoxHolds(t *testing.T) {
	paste6 := "\n\n<pasted_content id=\"677f\">\nCan this build TF?\nhttps://example.com/apple-build\n\n<attached_images>\npath:/work/a.jpg\n</attached_images>\n</pasted_content id=\"677f\">\n"
	long1 := "\n\n<pasted_content id=\"677f\">\nword word word end\n</pasted_content id=\"677f\">\n"
	long2 := "\n\n<pasted_content id=\"677f\">\nalpha alpha\nbeta end\n</pasted_content id=\"677f\">\n"
	cases := []struct {
		name, box, raw string
		want           bool
	}{
		{"one line", "One line via agent prompt", "One line via agent prompt", true},
		{"wrapped across rows", "Think hard before replying: list every\n  integer triple", "Think hard before replying: list every integer triple", true},
		{"short multi-line paste shown whole", "Two line message here?\n  https://example.com/x", "Two line message here?\nhttps://example.com/x", true},
		{"wide characters", "能不能用这个打 tf? https://example.com/apple-build", "能不能用这个打 tf?\nhttps://example.com/apple-build", true},
		{"long paste with line breaks", "[Pasted text #2 +5 lines]", paste6, true},
		{"long one-line paste", "[Pasted text #5]", long1, true},
		{"one line break says lines", "[Pasted text #7 +1 lines]", long2, true},
		{"a draft glued after a placeholder", "[Pasted text #3 +5 lines]Two line message here?\n  https://example.com/x", paste6 + "\nTwo line message here?\nhttps://example.com/x", true},

		{"a word added", "One line via agent prompt, please", "One line via agent prompt", false},
		{"a word changed", "One line via agent promp", "One line via agent prompt", false},
		{"only the start", "One line", "One line via agent prompt", false},
		{"another paste's count", "[Pasted text #2 +4 lines]", paste6, false},
		{"a placeholder for words typed whole", "[Pasted text #1 +1 lines]", "Two line message here?\nhttps://example.com/x", false},
		{"words for a placeholder", "word word word end", long1, false},
		{"an image chip", "[Image #1] look at this", "look at this", false},
		{"empty box", "", "One line", false},
		{"no message", "One line", "  ", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := WithdrawnBoxHolds(c.box, c.raw); got != c.want {
				t.Fatalf("WithdrawnBoxHolds(%q, %q) = %v, want %v", c.box, c.raw, got, c.want)
			}
		})
	}
}
