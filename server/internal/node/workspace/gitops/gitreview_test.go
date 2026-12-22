package gitops

import "testing"

func TestGitQuote(t *testing.T) {
	if got := GitQuote("a\tb\"c\\d\x01é"); got != `a\tb\"c\\d\001é` {
		t.Fatalf("got %q", got)
	}
	if !HeaderNames(`diff --git "a/x\ty" "b/x\ty"`, "x\ty") || !HeaderNames("diff --git a/x b/x", "x") || HeaderNames("diff --git a/xy b/xy", "y") {
		t.Fatal("headerNames")
	}
}
