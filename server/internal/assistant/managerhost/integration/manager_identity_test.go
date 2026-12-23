package integration_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

// A manager's database is never the hub's: SameDatabase tells the hub's own apart from another on the same server.
func TestSameDatabase(t *testing.T) {
	hub := "postgres://persona:pw@[fd00::20]:5432/persona?sslmode=disable"
	if !assistant.SameDatabase("postgres://other@[FD00::20]:5432/persona", hub) {
		t.Fatal("the hub's own database on the same server")
	}
	if assistant.SameDatabase("postgres://persona:pw@[fd00::20]:5432/mine", hub) || assistant.SameDatabase("postgres://persona@[fd00::21]:5432/persona", hub) ||
		assistant.SameDatabase("postgres://persona@[fd00::20]:5433/persona", hub) {
		t.Fatal("another database taken for the hub's")
	}
	// Every name of this machine is one, and 5432 is the port when none is written.
	local := "postgres://persona:pw@127.0.0.1:5432/persona?sslmode=disable"
	for _, same := range []string{"postgres://x@localhost/persona", "postgres://x@[::1]:5432/persona", "postgres://x@127.0.0.2/persona",
		"postgres://x@LOCALHOST:5432/persona"} {
		if !assistant.SameDatabase(same, local) {
			t.Errorf("%s is the hub's own database too", same)
		}
	}
	if assistant.SameDatabase("postgres://x@localhost:18661/persona", local) {
		t.Error("another port on this machine")
	}
	// host= and port= are where pgx connects: the server they name is compared, a Unix socket by its directory.
	if !assistant.SameDatabase("postgres:///persona?host=FD00::20", hub) || !assistant.SameDatabase("postgres://x@elsewhere/persona?host=localhost", local) ||
		!assistant.SameDatabase("postgres://x@localhost:18661/persona?port=5432", local) {
		t.Error("the hub's own database named by host= / port=")
	}
	socket := "postgres://persona@/persona?host=/var/run/postgresql"
	if !assistant.SameDatabase("postgres:///persona?host=/var/run/postgresql&port=5432", socket) ||
		!assistant.SameDatabase("postgres:///persona?host=/var/run/postgresql/&port=05432", socket) {
		t.Error("the same socket")
	}
	if assistant.SameDatabase("postgres:///persona?host=/tmp", socket) || assistant.SameDatabase("postgres:///persona?host=/var/run/postgresql&port=5433", socket) ||
		assistant.SameDatabase("postgres:///persona?host=/var/run/postgresql", local) {
		t.Error("another socket taken for the hub's")
	}
}

// The manager says its own id in manager.hello; the assistant the hub starts says assistant, as before.
func TestBusHelloSaysTheManagersID(t *testing.T) {
	for id, want := range map[string]string{"": assistantwire.AssistantID, "m-0a1b2c": "m-0a1b2c"} {
		b := assistant.NewBusHub(assistant.BusOptions{ID: id, Hub: "http://[fd00::20]:18660", Token: "t"})
		client := b.Client()
		p, _ := client.HelloParams().(map[string]any)
		if p["id"] != want {
			t.Errorf("id %q says %v", id, p["id"])
		}
		if client.StopWhenRevoked {
			t.Errorf("StopWhenRevoked without asking")
		}
	}
}
