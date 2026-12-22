package updateprogram_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nwverse/persona/server/internal/hub/updateprogram"
	"github.com/nwverse/persona/server/internal/update"
)

// publishNodesForTest runs the same confirmed-release publisher as the Hub updater with an explicit node directory.
// The root only supplied identity.NodeBinaryDir, the configured AutoUpdateNodes switch and its discard logger.
func publishNodesForTest(t *testing.T, nodes, staged, from, version string, autoUpdate bool, development *update.DevelopmentCandidate) error {
	t.Helper()
	t.Setenv("PERSONA_NODE_BINARIES", nodes)
	return updateprogram.PublishConfirmedNodes(update.Pending{
		Nodes: staged, FromVersion: from, Development: development,
	}, nodes, version, update.Build{}, func() bool { return autoUpdate }, func(string, ...any) {})
}

// With node updates on, the release's builds replace those of the platforms it carries. A build of a platform it does
// not carry (Windows next to a release published without it, as up to 0.9.1) stayed unlabelled and passed for the new
// hub's version: Redeploy sent it and the node refused it at its self-check (#12958). It goes aside, so the manager
// fetches the build of the hub's version from its release, or says there is none.
func TestUpdateNodesSetsAsideWhatTheReleaseDoesNotCarry(t *testing.T) {
	nodes := t.TempDir()
	t.Setenv("PERSONA_NODE_BINARIES", nodes)
	write := func(dir, name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(nodes, "personad-linux-amd64", "v1 linux")
	write(nodes, "personad-windows-amd64.exe", "v1 windows")
	write(nodes, "personad-windows-arm64", "older windows, named before .exe was kept")
	write(nodes, "personad-darwin-arm64", "a release's build")
	write(nodes, "personad-darwin-arm64.version", "v0-202611010000\n") // labelled: says what it is, stays
	staged := t.TempDir()
	write(staged, "personad-linux-amd64", "v2 linux")

	if err := publishNodesForTest(t, nodes, staged, "v1", "v2", true, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(nodes, "personad-linux-amd64")); string(b) != "v2 linux" {
		t.Fatalf("the release's build: %q", b)
	}
	for _, name := range []string{"personad-windows-amd64.exe", "personad-windows-arm64"} {
		if _, err := os.Stat(filepath.Join(nodes, name)); !os.IsNotExist(err) {
			t.Errorf("%s of v1 still passes for v2: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(nodes, name+".prev")); err != nil {
			t.Errorf("%s was not set aside: %v", name, err)
		}
	}
	for _, kept := range []string{"personad-darwin-arm64", "personad-darwin-arm64.version"} {
		if _, err := os.Stat(filepath.Join(nodes, kept)); err != nil {
			t.Errorf("%s: %v", kept, err)
		}
	}
}

// A hub that updated itself alone sets aside the unlabelled node builds of its previous version: the manager would
// hand them out as the hub's own version, and Redeploy would put the old node back (#1825).
func TestHubOnlyUpdateSetsAsideOldNodeBuilds(t *testing.T) {
	nodes := t.TempDir()
	t.Setenv("PERSONA_NODE_BINARIES", nodes)
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(nodes, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("personad-linux-arm64", "v1 build")           // left by the last deploy: passes for the hub's version
	write("personad-darwin-arm64", "a release's build") // labelled: says what it is, stays
	write("personad-darwin-arm64.version", "v1-202611010000\n")
	write("persona-node-linux-arm64", "persona-node") // only ever used with a matching version file
	write("persona-node-linux-arm64.version", "v1\n")
	write("personad-linux-arm64.gz", "an archive") // not a build

	if err := publishNodesForTest(t, nodes, "", "v2", "v2", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(nodes, "personad-linux-arm64")); err != nil {
		t.Fatalf("a reinstall of the same version moved the hub's own build: %v", err)
	}

	if err := publishNodesForTest(t, nodes, "", "v1", "v2", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(nodes, "personad-linux-arm64")); !os.IsNotExist(err) {
		t.Fatalf("the v1 build still passes for v2: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(nodes, "personad-linux-arm64.prev")); err != nil || string(b) != "v1 build" {
		t.Fatalf("set aside: %q %v", b, err)
	}
	for _, kept := range []string{"personad-darwin-arm64", "personad-darwin-arm64.version", "persona-node-linux-arm64",
		"persona-node-linux-arm64.version", "personad-linux-arm64.gz"} {
		if _, err := os.Stat(filepath.Join(nodes, kept)); err != nil {
			t.Errorf("%s: %v", kept, err)
		}
	}

	// Node updates on: the release's builds replace them (TestUpdateNodesBinariesInPlace), and one the release does not
	// bring goes aside all the same (TestUpdateNodesSetsAsideWhatTheReleaseDoesNotCarry).
	write("personad-linux-amd64", "v2 build")
	if err := publishNodesForTest(t, nodes, "", "v2", "v3", true, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(nodes, "personad-linux-amd64")); !os.IsNotExist(err) {
		t.Fatalf("the v2 build still passes for v3 with node updates on: %v", err)
	}
}

// Once confirmed, the release's node binaries go where "Redeploy" takes them (deploy.go), and only machines whose
// node is another build, reached through the hub, are redeployed: never the hub's own machine.
func TestUpdateNodesBinariesInPlace(t *testing.T) {
	nodes := t.TempDir()
	t.Setenv("PERSONA_NODE_BINARIES", nodes)
	staged := t.TempDir()
	os.WriteFile(filepath.Join(staged, "personad-darwin-arm64"), []byte("node for macs"), 0o755)
	os.WriteFile(filepath.Join(staged, "personad-darwin-arm64.gz"), []byte("the download"), 0o644)
	os.WriteFile(filepath.Join(nodes, "personad-darwin-arm64"), []byte("old node"), 0o755)
	// What the old one was said to be (docs/operations/docker.md "Node builds"): not the release's, so it goes with it.
	os.WriteFile(filepath.Join(nodes, "personad-darwin-arm64.version"), []byte("v1-202611010000\n"), 0o644)
	if err := publishNodesForTest(t, nodes, staged, "", "v2", true, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(nodes, "personad-darwin-arm64")); string(b) != "node for macs" {
		t.Fatalf("node binary %q", b)
	}
	if _, err := os.Stat(filepath.Join(nodes, "personad-darwin-arm64.gz")); !os.IsNotExist(err) {
		t.Fatal("the download itself went in with the binaries")
	}
	if b, err := os.ReadFile(filepath.Join(nodes, "personad-darwin-arm64.version")); err != nil || string(b) != "v2\n" {
		t.Fatalf("package version = %q, %v", b, err)
	}
}

func TestDevelopmentRejectsUnrebuiltPackagesThatCannotBeSetAside(t *testing.T) {
	nodes := t.TempDir()
	stale := filepath.Join(nodes, "personad-windows-amd64")
	if err := os.WriteFile(stale, []byte("old package"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(stale+".prev", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := publishNodesForTest(t, nodes, t.TempDir(), "previous-version", "v2", false, &update.DevelopmentCandidate{}); err == nil {
		t.Fatal("accepted stale packages that still claim the new version")
	}
}
