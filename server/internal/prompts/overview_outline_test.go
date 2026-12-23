package prompts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOverviewOutlineExtractGolden(t *testing.T) {
	got := RenderOverviewOutlineExtract(OverviewOutlineExtract{Language: "en", Direction: "Example direction",
		CustomInstructions: "  Always group by service name.  ", RequireExplicitSubject: true})
	path := filepath.Join("testdata", "overview_outline_extract.golden")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(got), 0600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("overview outline prompt differs from golden:\n%s", got)
	}
	for _, required := range []string{"Example direction", "names its own subject", "Always group by service name.", "Never add next steps", "English"} {
		if !strings.Contains(got, required) {
			t.Fatalf("missing %q", required)
		}
	}
}

func TestOverviewOutlineExtractOptionalParts(t *testing.T) {
	got := RenderOverviewOutlineExtract(OverviewOutlineExtract{Language: "ja"})
	for _, absent := range []string{"names its own subject", "owner's own rules"} {
		if strings.Contains(got, absent) {
			t.Fatalf("unexpected %q in:\n%s", absent, got)
		}
	}
	if !strings.Contains(got, "the main conversation") || !strings.Contains(got, "Japanese") {
		t.Fatalf("main-conversation prompt = %s", got)
	}
}

func TestOverviewOutlineExtractMergesGlobalAndDirectionRules(t *testing.T) {
	got := RenderOverviewOutlineExtract(OverviewOutlineExtract{Language: "en", Direction: "Example direction",
		GlobalInstructions: " Name the service first. ", CustomInstructions: "Group by release.", RequireExplicitSubject: true})
	global, own := strings.Index(got, "rules for every outline"), strings.Index(got, "own rules for this outline")
	if global < 0 || own < global || !strings.Contains(got, "Name the service first.\n") || !strings.Contains(got, "Group by release.") {
		t.Fatalf("global rules must come before the direction's own:\n%s", got)
	}
	if strings.Contains(RenderOverviewOutlineExtract(OverviewOutlineExtract{Language: "en", CustomInstructions: "x"}), "every outline") {
		t.Fatal("no global rules: no global section")
	}
}
