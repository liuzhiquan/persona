package db

import "testing"

// A query's span says its operation and first table only: read past quoted strings and comments, so neither a literal
// nor a comment ever comes out as a table, and "unknown" when there is no plain name (#38442).
func TestQueryShapeNamesTheOperationAndFirstTableOnly(t *testing.T) {
	for _, c := range []struct{ sql, operation, table string }{
		{"SELECT id, title FROM todos WHERE owner = $1", "select", "todos"},
		{"  select count(*)\n from public.inbox_items i join todos t on t.id = i.todo", "select", "inbox_items"},
		{`SELECT * FROM "Sessions"`, "select", "sessions"},
		{"INSERT INTO assistant_settings (k, v) VALUES ($1, $2) ON CONFLICT (k) DO UPDATE SET v = excluded.v", "insert", "assistant_settings"},
		{"UPDATE todos SET done = true WHERE id = $1", "update", "todos"},
		{"DELETE FROM todo_runs WHERE todo = $1", "delete", "todo_runs"},
		{"WITH r AS (SELECT todo FROM todo_runs) SELECT * FROM todos", "with", "todo_runs"},
		{"SELECT 'from secret_table' AS note FROM notes", "select", "notes"},
		{"SELECT 'it''s from x' FROM y", "select", "y"},
		{"-- from comment_table\nSELECT 1 FROM real_table", "select", "real_table"},
		{"/* from block_table */ SELECT 1 FROM t2", "select", "t2"},
		{"SELECT 1", "select", "unknown"},
		{"SELECT * FROM (SELECT 1) sub", "select", "unknown"},
		{"SELECT * FROM unnest($1::text[])", "select", "unnest"},
		{"LISTEN todo_changes", "other", "unknown"},
		{"", "other", "unknown"},
		{"SELECT * FROM 'quoted'", "select", "unknown"},
		{"SELECT * FROM _hidden", "select", "unknown"},
		{"SELECT $$ from secret $$ FROM t", "select", "t"},
		{"SELECT $body$ from secret $body$ FROM t WHERE id = $1", "select", "t"},
		{`SELECT E'it\' from secret' FROM t`, "select", "t"},
		{"SELECT e'x' FROM t", "select", "t"},
		{"SELECT $$ from secret", "select", "unknown"},
		{"SELECT 'open from secret", "select", "unknown"},
	} {
		if operation, table := queryShape(c.sql); operation != c.operation || table != c.table {
			t.Errorf("%q: %s %s, want %s %s", c.sql, operation, table, c.operation, c.table)
		}
	}
}
