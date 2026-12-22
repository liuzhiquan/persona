package cardreport

import "testing"

func TestNormalizeWithLegacyReusesVisualPolicy(t *testing.T) {
	links := NormalizeWithLegacy("https://example.com/old", []Link{{Label: " Labeled ", URL: "https://example.com/new"}, {Label: "Duplicate", URL: "https://example.com/new"}, {Label: "Bad", URL: "javascript:alert(1)"}})
	if len(links) != 2 || links[0].Label != "Labeled" || links[1].URL != "https://example.com/old" {
		t.Fatalf("unsafe or duplicate links: %+v", links)
	}
	if len(NormalizeWithLegacy("", nil)) != 0 {
		t.Fatal("empty legacy card gained links")
	}
}
