package sessioncache

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestOverlayArchivedInfo(t *testing.T) {
	changed := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	row := proto.Session{
		Title: "Archived title", ReadOnlyReason: "archived",
		ArchiveChangedAt: &changed,
	}
	row.SetArchiveSource(&proto.ArchiveSource{Kind: proto.ArchiveSourceAssistant})
	obj := map[string]any{
		"machine_id": "node-machine",
		"title":      "node title",
		"empty":      "",
	}
	OverlayArchivedInfo(obj, row, "m1", "s1")
	if obj["archived"] != true {
		t.Fatalf("archived = %#v", obj["archived"])
	}
	if obj["machine_id"] != "node-machine" || obj["title"] != "node title" {
		t.Fatal("a non-empty node value was overwritten")
	}
	if obj["session_id"] != "s1" || obj["read_only_reason"] != "archived" {
		t.Fatalf("missing fallback fields: %#v", obj)
	}
	if obj["archive_changed_at"] != &changed {
		t.Fatalf("archive_changed_at = %#v", obj["archive_changed_at"])
	}
	src, ok := obj["archive_source"].(*proto.ArchiveSource)
	if !ok || src.Kind != proto.ArchiveSourceAssistant {
		t.Fatalf("archive_source = %#v", obj["archive_source"])
	}

	zero := proto.Session{Title: "t"}
	obj = map[string]any{}
	OverlayArchivedInfo(obj, zero, "m1", "s1")
	if _, present := obj["archive_changed_at"]; present {
		t.Fatal("zero archive change time added")
	}
	if _, present := obj["archive_source"]; present {
		t.Fatal("nil archive source added")
	}
}
