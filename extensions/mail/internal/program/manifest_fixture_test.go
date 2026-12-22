package program

import (
	"os"
	"testing"
)

// testManifest reads the module's one authoring manifest. Tests run with the
// package directory as their working directory.
func testManifest(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../persona-extension.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
