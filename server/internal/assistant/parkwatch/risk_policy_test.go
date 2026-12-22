package parkwatch

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFileRiskReadsAndRevokesPrivatePolicy(t *testing.T) {
	file := filepath.Join(t.TempDir(), "manager.json")
	command := "custom-cli jobs get 42"
	if err := os.WriteFile(file, []byte(`{"park_watch":{"read_only_commands":[["custom-cli","jobs","get","42"]]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	risk, _ := FileRisk(command, file)
	if risk != "low" {
		t.Fatal("private entry not read")
	}
	if err := os.WriteFile(file, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	risk, _ = FileRisk(command, file)
	if risk != "high" {
		t.Fatal("removed policy did not revoke automatic grant")
	}
}
