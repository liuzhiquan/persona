package db

import (
	"context"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
)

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

// A batch's span says what its statements share: one operation and table when they agree, "other" and "unknown" once
// two differ or when there are none; a literal is never a table (#38629).
func TestBatchShapeIsWhatItsStatementsShare(t *testing.T) {
	for _, c := range []struct {
		name             string
		stmts            []string
		operation, table string
	}{
		{"none", nil, "other", "unknown"},
		{"one statement repeated", []string{"INSERT INTO inbox_items (id) VALUES ($1)", "INSERT INTO inbox_items (id) VALUES ($1)",
			"INSERT INTO inbox_items (id) VALUES ($1)"}, "insert", "inbox_items"},
		{"two operations on one table", []string{"DELETE FROM search_terms WHERE doc = $1",
			"INSERT INTO search_terms (doc, term) VALUES ($1, $2)"}, "other", "search_terms"},
		{"one operation on two tables", []string{"UPDATE todos SET done = true WHERE id = $1",
			"UPDATE todo_runs SET ended = now() WHERE todo = $1"}, "update", "unknown"},
		{"a literal is never a table", []string{"INSERT INTO notes (body) VALUES ('from secret_table')",
			"INSERT INTO notes (body) VALUES ($1)"}, "insert", "notes"},
		{"nothing shared", []string{"INSERT INTO todos (id) VALUES ($1)", "DELETE FROM notes", "INSERT INTO todos (id) VALUES ($1)"},
			"other", "unknown"},
		{"back to the first after another", []string{"INSERT INTO todos (id) VALUES ($1)", "SELECT 1 FROM todos",
			"INSERT INTO todos (id) VALUES ($1)"}, "other", "todos"},
	} {
		if operation, table := batchShape(c.stmts); operation != c.operation || table != c.table {
			t.Errorf("%s: %s %s, want %s %s", c.name, operation, table, c.operation, c.table)
		}
	}
}

// spanRecord is what one statement span says: never the statement or its parameters.
type spanRecord struct {
	operation, table string
	rows             int64
	failed           bool
}

// spanRecorder stands in for telemetry.DBQuery: while traced, every span the tracer starts is recorded when it ends.
type spanRecorder struct {
	traced bool
	spans  []spanRecord
}

func (r *spanRecorder) start(ctx context.Context) (context.Context, func(operation, table string, rows int64, failed bool)) {
	if !r.traced {
		return ctx, nil
	}
	return ctx, func(operation, table string, rows int64, failed bool) {
		r.spans = append(r.spans, spanRecord{operation, table, rows, failed})
	}
}

// The pool's tracer gives a traced request's batch one span and its CopyFrom one span, as it gives each query one,
// and records nothing for an untraced one (#38629).
func TestPoolTracerSpansQueriesBatchesAndCopies(t *testing.T) {
	url := os.Getenv("PERSONA_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("PERSONA_TEST_DATABASE_URL not set")
	}
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	rec := &spanRecorder{}
	cfg.Tracer = poolTracer{spans: rec.start}
	ctx := t.Context()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, `CREATE TEMP TABLE span_probe (id int PRIMARY KEY, note text)`); err != nil {
		t.Fatal(err)
	}
	next := 100 // the next id a queued insert takes
	batch := func(stmts ...string) error {
		var b pgx.Batch
		for _, sql := range stmts {
			if sql == "insert" {
				b.Queue(`INSERT INTO span_probe (id, note) VALUES ($1, 'from secret_table')`, next)
				next++
				continue
			}
			b.Queue(sql)
		}
		return conn.SendBatch(ctx, &b).Close()
	}
	copyRows := func(ids ...int) error {
		rows := make([][]any, len(ids))
		for i, id := range ids {
			rows[i] = []any{id, "copied"}
		}
		_, err := conn.CopyFrom(ctx, pgx.Identifier{"span_probe"}, []string{"id", "note"}, pgx.CopyFromRows(rows))
		return err
	}

	// Untraced: the statements run and nothing is recorded.
	if err := batch("insert", "insert"); err != nil {
		t.Fatal(err)
	}
	if err := copyRows(1, 2); err != nil {
		t.Fatal(err)
	}
	if len(rec.spans) != 0 {
		t.Fatalf("spans without a traced request: %v", rec.spans)
	}

	rec.traced = true
	if _, err := conn.Exec(ctx, `UPDATE span_probe SET note = 'x' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := batch("insert", "insert", "insert"); err != nil {
		t.Fatal(err)
	}
	if err := batch("insert", `SELECT count(*) FROM span_probe`); err != nil {
		t.Fatal(err)
	}
	if err := batch(`INSERT INTO span_probe (id) VALUES (1)`); err == nil {
		t.Fatal("a duplicate key in a batch did not fail")
	}
	if err := copyRows(10, 11, 12); err != nil {
		t.Fatal(err)
	}
	// Rows read from a batch, and a batch pgx ends twice because it fails before it is sent: one span each.
	var read pgx.Batch
	read.Queue(`SELECT id FROM span_probe WHERE id = 10`)
	res := conn.SendBatch(ctx, &read)
	var id int
	if err := res.QueryRow().Scan(&id); err != nil || id != 10 {
		t.Fatalf("row read from a batch: %d, %v", id, err)
	}
	if err := res.Close(); err != nil {
		t.Fatal(err)
	}
	if err := batch(`SELECT * FROM span_probe_missing`); err == nil {
		t.Fatal("a batch on a missing table did not fail")
	}
	want := []spanRecord{
		{"update", "span_probe", 1, false},
		{"insert", "span_probe", 3, false},
		{"other", "span_probe", 2, false},
		{"insert", "span_probe", 0, true},
		{"insert", "span_probe", 3, false},
		{"select", "span_probe", 1, false},
		{"select", "span_probe_missing", 0, true},
	}
	if !slices.Equal(rec.spans, want) {
		t.Fatalf("spans %v, want %v", rec.spans, want)
	}
}
