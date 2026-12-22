package db

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/nwverse/persona/server/internal/telemetry"
)

// A query inside a traced request is a span (telemetry.DBQuery, #38442) with its operation and its first table, read
// from the statement only once the query ended and only for a traced one; the statement and its parameters never
// leave. The pool's tracer (poolTracer) starts and ends it; waiting for a guarded pool's connection is a span too
// (guardedPool.acquire).

// queryEndKey holds a traced query's statement and its span's end, from the tracer's start to its end.
type queryEndKey struct{}

type queryEnd struct {
	sql string
	end func(operation, table string, rows int64, failed bool)
}

// startQuerySpan is ctx with sql's span started, when ctx is in a traced request.
func startQuerySpan(ctx context.Context, sql string) context.Context {
	ctx, end := telemetry.DBQuery(ctx)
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
