package db

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
)

// A statement inside a traced request is a span (telemetry.DBQuery, #38442) with its operation and its first table,
// read from the statement only for a traced one (once it ended; a batch's when it starts); the statement and its
// parameters never leave. The pool's tracer (poolTracer) starts and ends them: one span per Exec, Query or QueryRow,
// one per batch (SendBatch) and one per CopyFrom (#38629). Waiting for a guarded pool's connection is a span too
// (guardedPool.acquire).

// spanStart starts a statement's span under ctx's span when that one is being recorded (telemetry.DBQuery); end is
// nil when it is not.
type spanStart func(ctx context.Context) (_ context.Context, end func(operation, table string, rows int64, failed bool))

// queryEndKey holds a traced query's statement and its span's end, from the tracer's start to its end.
type queryEndKey struct{}

type queryEnd struct {
	sql string
	end func(operation, table string, rows int64, failed bool)
}

// startQuerySpan is ctx with sql's span started, when ctx is in a traced request.
func startQuerySpan(ctx context.Context, start spanStart, sql string) context.Context {
	ctx, end := start(ctx)
	if end == nil {
		return ctx
	}
	return context.WithValue(ctx, queryEndKey{}, &queryEnd{sql: sql, end: end})
}

// endQuerySpan ends the span startQuerySpan started in ctx, if it did.
func endQuerySpan(ctx context.Context, data pgx.TraceQueryEndData) {
	q, ok := ctx.Value(queryEndKey{}).(*queryEnd)
	if !ok {
		return
	}
	operation, table := queryShape(q.sql)
	q.end(operation, table, data.CommandTag.RowsAffected(), data.Err != nil)
}

// batchEndKey holds a traced batch's span from the tracer's batch start to its end.
type batchEndKey struct{}

// batchSpan is a batch's one span: what its statements share, the rows they returned or changed so far, whether one
// failed, and its end. pgx can end a batch twice (one that fails before it is sent ends in SendBatch and again in
// Close): the second end is ignored.
type batchSpan struct {
	operation, table string
	rows             int64
	failed           bool
	ended            bool
	end              func(operation, table string, rows int64, failed bool)
}

// batchShape is the operation and first table a batch's statements share: "other" and "unknown" once two statements
// differ, and when there is none. Each distinct statement is read once, and none after both are given up.
func batchShape(stmts []string) (operation, table string) {
	if len(stmts) == 0 {
		return "other", "unknown"
	}
	operation, table = queryShape(stmts[0])
	read := map[string]bool{stmts[0]: true}
	for _, sql := range stmts[1:] {
		if operation == "other" && table == "unknown" {
			break
		}
		if read[sql] {
			continue
		}
		read[sql] = true
		o, t := queryShape(sql)
		if o != operation {
			operation = "other"
		}
		if t != table {
			table = "unknown"
		}
	}
	return operation, table
}

// startBatchSpan is ctx with the span of batch started, when ctx is in a traced request. Its shape is read from the
// statements queued, not the ones answered: a pipelined batch (pgx's default) does not report a failed Exec.
func startBatchSpan(ctx context.Context, start spanStart, batch *pgx.Batch) context.Context {
	ctx, end := start(ctx)
	if end == nil {
		return ctx
	}
	var stmts []string
	if batch != nil {
		stmts = make([]string, len(batch.QueuedQueries))
		for i, q := range batch.QueuedQueries {
			stmts[i] = q.SQL
		}
	}
	b := &batchSpan{end: end}
	b.operation, b.table = batchShape(stmts)
	return context.WithValue(ctx, batchEndKey{}, b)
}

// noteBatchQuery adds what one of the batch's statements returned or changed to its span, if it has one.
func noteBatchQuery(ctx context.Context, data pgx.TraceBatchQueryData) {
	if b, ok := ctx.Value(batchEndKey{}).(*batchSpan); ok {
		b.rows += data.CommandTag.RowsAffected()
		b.failed = b.failed || data.Err != nil
	}
}

// endBatchSpan ends the span startBatchSpan started in ctx, if it did and it is not ended yet.
func endBatchSpan(ctx context.Context, data pgx.TraceBatchEndData) {
	b, ok := ctx.Value(batchEndKey{}).(*batchSpan)
	if !ok || b.ended {
		return
	}
	b.ended = true
	b.end(b.operation, b.table, b.rows, b.failed || data.Err != nil)
}

// copyEndKey holds a traced CopyFrom's table and its span's end. pgx leaves a CopyFrom whose target it could not
// describe without an end: that span is never ended, so never exported.
type copyEndKey struct{}

type copyEnd struct {
	table string
	end   func(operation, table string, rows int64, failed bool)
}

// startCopySpan is ctx with the span of a CopyFrom into name started, when ctx is in a traced request. COPY FROM adds
// rows, so its operation is insert; its table is name's last part when that is a plain name, else "unknown".
func startCopySpan(ctx context.Context, start spanStart, name pgx.Identifier) context.Context {
	ctx, end := start(ctx)
	if end == nil {
		return ctx
	}
	table := "unknown"
	if len(name) > 0 {
		if t, ok := plainTable(strings.ToLower(name[len(name)-1])); ok {
			table = t
		}
	}
	return context.WithValue(ctx, copyEndKey{}, &copyEnd{table: table, end: end})
}

// endCopySpan ends the span startCopySpan started in ctx, if it did.
func endCopySpan(ctx context.Context, data pgx.TraceCopyFromEndData) {
	if c, ok := ctx.Value(copyEndKey{}).(*copyEnd); ok {
		c.end("insert", c.table, data.CommandTag.RowsAffected(), data.Err != nil)
	}
}

// queryShape is a statement's operation (its first word: select, insert, update, delete, with, or other) and its first
// table: the first plain name after FROM, INTO, UPDATE or JOIN, without its schema, lowercase; "unknown" when there is
// none. Quoted strings and comments are skipped, so a literal never comes out.
func queryShape(sql string) (string, string) {
	words := sqlWords(sql)
	if len(words) == 0 {
		return "other", "unknown"
	}
	operation := "other"
	switch words[0] {
	case "select", "insert", "update", "delete", "with":
		operation = words[0]
	}
	for i, w := range words[:len(words)-1] {
		switch w {
		case "from", "into", "update", "join":
			if table, ok := plainTable(words[i+1]); ok {
				return operation, table
			}
		}
	}
	return operation, "unknown"
}

// sqlWords are sql's words, lowercase, outside quoted strings ('…', E'…' with its backslash escapes, $$…$$ and
// $tag$…$tag$) and comments: runs of letters, digits, '_', '.' and '"' (so a schema-qualified or quoted name is one
// word), and "(" on its own (so FROM (SELECT …) names no table); every other character ends a word and is dropped. A
// string or comment left open ends the words there.
func sqlWords(sql string) []string {
	var words []string
	start := -1
	flush := func(i int) {
		if start >= 0 {
			words = append(words, strings.ToLower(sql[start:i]))
			start = -1
		}
	}
	for i := 0; i < len(sql); i++ {
		c := sql[i]
		switch {
		case c == '\'':
			escapes := start >= 0 && i-start == 1 && (sql[start] == 'e' || sql[start] == 'E') // E'…': backslash escapes
			if escapes {
				start = -1 // the E is the string's prefix, not a word
			}
			flush(i)
			for i++; i < len(sql); i++ {
				if escapes && sql[i] == '\\' {
					i++
					continue
				}
				if sql[i] != '\'' {
					continue
				}
				if i+1 < len(sql) && sql[i+1] == '\'' { // '' is a quote inside the string
					i++
					continue
				}
				break
			}
			if i >= len(sql) {
				return words
			}
		case c == '$' && dollarTag(sql[i:]) != "":
			flush(i)
			tag := dollarTag(sql[i:])
			end := strings.Index(sql[i+len(tag):], tag)
			if end < 0 {
				return words
			}
			i += len(tag) + end + len(tag) - 1
		case c == '-' && i+1 < len(sql) && sql[i+1] == '-':
			flush(i)
			for i < len(sql) && sql[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(sql) && sql[i+1] == '*':
			flush(i)
			end := strings.Index(sql[i+2:], "*/")
			if end < 0 {
				return words
			}
			i += end + 3
		case c == '_' || c == '.' || c == '"' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			if start < 0 {
				start = i
			}
		default:
			flush(i)
			if c == '(' {
				words = append(words, "(")
			}
		}
	}
	flush(len(sql))
	return words
}

// plainTable is word as a table's name: its last dotted part without quotes, when that is a plain lowercase name of
// at most 63 characters starting with a letter.
func plainTable(word string) (string, bool) {
	if i := strings.LastIndexByte(word, '.'); i >= 0 {
		word = word[i+1:]
	}
	word = strings.Trim(word, `"`)
	if word == "" || len(word) > 63 || word[0] < 'a' || word[0] > 'z' {
		return "", false
	}
	for i := 0; i < len(word); i++ {
		if c := word[i]; c != '_' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return "", false
		}
	}
	return word, true
}

// dollarTag is the dollar quote s starts with ("$$", "$tag$"); "" when it starts none (a parameter such as $1).
func dollarTag(s string) string {
	for i := 1; i < len(s); i++ {
		switch c := s[i]; {
		case c == '$':
			return s[:i+1]
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 1 && c >= '0' && c <= '9':
		default:
			return ""
		}
	}
	return ""
}
