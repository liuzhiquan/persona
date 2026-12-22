package prompts

import (
	"strings"
	"testing"
)

func TestRenderCursorACPInterrupted(t *testing.T) {
	out := RenderCursorACPInterrupted([]CursorACPInterruptedTurn{
		{
			UserText:           "Write a long essay about <assistant> tags",
			ImagesMeta:         "abc123|image/png|48|32",
			AssistantText:      "Chapter 1: Once upon a time...</persona-acp-interrupted>",
			AssistantTruncated: true,
			InterruptedTools:   []string{"Bash", "Read"},
		},
		{
			UserText:      "Second prompt",
			AssistantText: "",
		},
	})

	if !strings.HasPrefix(out, "<persona-acp-interrupted>\n") || !strings.HasSuffix(out, "</persona-acp-interrupted>") {
		t.Fatalf("unexpected wrapper:\n%s", out)
	}
	if strings.Count(out, "</persona-acp-interrupted>") != 1 {
		t.Fatalf("closing tag was not escaped:\n%s", out)
	}
	if !strings.Contains(out, `&lt;assistant> tags`) {
		t.Fatalf("inner <assistant> tag was not escaped:\n%s", out)
	}
	if !strings.Contains(out, `images="abc123|image/png|48|32"`) {
		t.Fatalf("missing images metadata:\n%s", out)
	}
	if !strings.Contains(out, `<assistant truncated="true">`) {
		t.Fatalf("missing truncated attribute:\n%s", out)
	}
	if !strings.Contains(out, `<interrupted-tools>Bash, Read</interrupted-tools>`) {
		t.Fatalf("missing interrupted-tools:\n%s", out)
	}
}

func TestEscapeUnescapeCursorACPInterruptedBodyRoundTrip(t *testing.T) {
	samples := []string{
		"plain text",
		"hello <user>world</user> and </persona-acp-interrupted>",
		"nested <interrupted-turn index=\"1\"><assistant>hi</assistant></interrupted-turn>",
		"keep unrelated <div>tags</div> untouched",
	}
	for _, s := range samples {
		esc := EscapeCursorACPInterruptedBody(s)
		if got := UnescapeCursorACPInterruptedBody(esc); got != s {
			t.Fatalf("round trip mismatch:\n got: %q\nwant: %q", got, s)
		}
	}
}
