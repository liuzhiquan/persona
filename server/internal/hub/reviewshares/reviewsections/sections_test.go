package reviewsections

import (
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/db"
)

func TestLabelsFollowMarkdownBlockOrder(t *testing.T) {
	markdown := "# Title\n\nParagraph one.\n\n## Details\n\nWait for confirm before adding position.\n"
	labels := Labels(markdown)
	want := map[string]string{
		"sec-1": "Title",
		"sec-2": "Paragraph one.",
		"sec-3": "Details",
		"sec-4": "Wait for confirm before adding position.",
	}
	if len(labels) != len(want) {
		t.Fatalf("labels = %#v, want %#v", labels, want)
	}
	for key, label := range want {
		if labels[key] != label {
			t.Errorf("%s = %q, want %q", key, labels[key], label)
		}
	}
}

func TestLabelsNameFenceTableQuoteAndList(t *testing.T) {
	markdown := "```go\nfmt.Println(\"x\")\n```\n\n" +
		"| A | B |\n| --- | --- |\n| 1 | 2 |\n\n" +
		"> quote line\n\n- item one\n- item two\n\n---\n"
	labels := Labels(markdown)
	want := map[string]string{
		"sec-1": "code (go)",
		"sec-2": "A | B",
		"sec-3": "quote line",
		"sec-4": "item one",
		"sec-5": "---",
	}
	for key, label := range want {
		if labels[key] != label {
			t.Errorf("%s = %q, want %q (all: %#v)", key, labels[key], label, labels)
		}
	}
}

func TestEnrichRecoversSectionFromQuoteAndKeepsStoredLabel(t *testing.T) {
	markdown := "# Title\n\n## Details\n\nWait for confirm before adding position.\n"
	comments := []db.ReviewComment{
		{SectionKey: "sec-2", QuoteText: "Wait for confirm"},
		{SectionKey: "sec-2", SectionLabel: "Stored", QuoteText: "Wait for confirm"},
		{SectionKey: "missing", QuoteText: ""},
	}
	got := Enrich(comments, markdown)
	if !strings.Contains(got[0].SectionLabel, "Wait for confirm") {
		t.Fatalf("quote recovery gave %q", got[0].SectionLabel)
	}
	if got[1].SectionLabel != "Stored" {
		t.Fatalf("stored label was replaced: %q", got[1].SectionLabel)
	}
	if got[2].SectionLabel != "missing" {
		t.Fatalf("unknown section fallback = %q", got[2].SectionLabel)
	}
}

func TestLabelTruncatesLongHeadingsAtRuneBoundary(t *testing.T) {
	long := strings.Repeat("界", 100)
	got := Label("# "+long, "sec-1", "", "")
	runes := []rune(got)
	if len(runes) != 72 || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated label has %d runes and suffix %q", len(runes), got)
	}
}
