package db

import (
	"context"
	"io/fs"
	"testing"

	"github.com/jackc/pgx/v5"
)

// The creator-mark migration adds the non-owner/visitor provenance to assistant_external_watches. A table that
// already holds rules (created before the column existed) must migrate and every existing row reads as the owner:
// creator_visitor false and an empty tree root.
func TestExternalWatchCreatorVisitorMigrationOnExistingRows(t *testing.T) {
	ctx := context.Background()
	dsn := freshDatabase(t)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	// The table as it stood immediately before the creator-mark migration (through the ack_text migration).
	if _, err := conn.Exec(ctx, `
CREATE TABLE assistant_external_watches (
    id text PRIMARY KEY CHECK (id <> ''),
    title text NOT NULL DEFAULT '',
    external_ref jsonb NOT NULL,
    pre_filter jsonb NOT NULL DEFAULT '{}'::jsonb,
    on_match text NOT NULL CHECK (on_match IN ('notify', 'wake')),
    one_shot boolean NOT NULL DEFAULT false,
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused', 'completed')),
    instruction text NOT NULL DEFAULT '',
    machine_id text NOT NULL DEFAULT '',
    session_id text NOT NULL DEFAULT '',
    new_conversation boolean NOT NULL DEFAULT false,
    space text NOT NULL DEFAULT '',
    trigger_count integer NOT NULL DEFAULT 0,
    last_triggered_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    ack_text text NOT NULL DEFAULT ''
);
INSERT INTO assistant_external_watches (id, title, external_ref, on_match) VALUES
    ('watch_owner_1', 'owner rule one', '{"provider":"mail"}'::jsonb, 'wake'),
    ('watch_owner_2', 'owner rule two', '{"provider":"mail"}'::jsonb, 'notify');
`); err != nil {
		t.Fatal(err)
	}

	sql, err := fs.ReadFile(migrations, "migrations/manager/20261222004212_external_watch_creator_visitor.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, string(sql)); err != nil {
		t.Fatalf("apply creator-mark migration: %v", err)
	}

	var visitor bool
	var root string
	for _, id := range []string{"watch_owner_1", "watch_owner_2"} {
		if err := conn.QueryRow(ctx,
			`SELECT creator_visitor, creator_dm_visitor FROM assistant_external_watches WHERE id = $1`, id,
		).Scan(&visitor, &root); err != nil {
			t.Fatalf("read %s after migration: %v", id, err)
		}
		if visitor || root != "" {
			t.Fatalf("existing row %s read as non-owner (%v, %q); want owner defaults", id, visitor, root)
		}
	}

	// A rule created after the migration keeps an explicit visitor mark and root.
	if _, err := conn.Exec(ctx, `
INSERT INTO assistant_external_watches (id, external_ref, on_match, creator_visitor, creator_dm_visitor)
VALUES ('watch_visitor_1', '{"provider":"mail"}'::jsonb, 'wake', true, 'visitor-full-session')`); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx,
		`SELECT creator_visitor, creator_dm_visitor FROM assistant_external_watches WHERE id = 'watch_visitor_1'`,
	).Scan(&visitor, &root); err != nil {
		t.Fatal(err)
	}
	if !visitor || root != "visitor-full-session" {
		t.Fatalf("new visitor row = (%v, %q), want (true, visitor-full-session)", visitor, root)
	}
}
