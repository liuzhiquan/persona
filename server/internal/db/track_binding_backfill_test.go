package db

import (
	"context"
	"testing"
)

func TestBackfillUnboundTracksForKind(t *testing.T) {
	d, ctx := open(t), context.Background()
	for _, tr := range []Track{
		{Slug: "qa-legacy", Kind: "space", Template: "space"},
		{Slug: "qa-pre-kinds", Kind: "", Template: "space"},
		{Slug: "qa-bound", Kind: "space", Template: "space", BoundExtension: "space-conversations", BoundInstallation: "old@1"},
		{Slug: "qa-partial", Kind: "space", Template: "space", BoundExtension: "space-conversations"},
		{Slug: "qa-builtin", Kind: "space", Template: "space"},
		{Slug: "health", Kind: "space", Template: "health"},
		{Slug: "qa-other-kind", Kind: "orchestration", Template: "assistant"},
	} {
		if err := d.InsertTrack(ctx, tr); err != nil {
			t.Fatalf("insert %s: %v", tr.Slug, err)
		}
	}
	if _, err := d.pool.Exec(ctx, `UPDATE assistant_tracks SET builtin = true WHERE slug = 'qa-builtin'`); err != nil {
		t.Fatal(err)
	}

	const installation = "space-conversations@1700000000000000"
	n, err := d.BackfillUnboundTracksForKind(ctx, "space", "space-conversations", installation)
	if err != nil || n != 2 {
		t.Fatalf("backfill = %d, %v; want exactly the space and pre-kinds rows", n, err)
	}
	rows, err := d.Tracks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bySlug := map[string]Track{}
	for _, row := range rows {
		bySlug[row.Slug] = row
	}
	want := map[string][2]string{
		"qa-legacy":     {"space-conversations", installation},
		"qa-pre-kinds":  {"space-conversations", installation},
		"qa-bound":      {"space-conversations", "old@1"},
		"qa-partial":    {"space-conversations", ""},
		"qa-builtin":    {"", ""},
		"health":        {"", ""},
		"qa-other-kind": {"", ""},
	}
	for slug, binding := range want {
		row := bySlug[slug]
		if row.BoundExtension != binding[0] || row.BoundInstallation != binding[1] {
			t.Fatalf("%s binding = %q/%q, want %q/%q", slug, row.BoundExtension, row.BoundInstallation, binding[0], binding[1])
		}
	}
	if n, err := d.BackfillUnboundTracksForKind(ctx, "space", "space-conversations", installation); err != nil || n != 0 {
		t.Fatalf("second backfill = %d, %v; want 0", n, err)
	}
}
