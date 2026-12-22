package screen

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/nwverse/persona/server/internal/lazyre"
)

// A message Claude Code took back (#24231, docs/protocol/protocol.md "Withdrawn messages"): Esc before any reply puts
// its words back into the input box, as typed when they were typed (wrapped across the box's rows), and a paste Claude
// collapsed as a placeholder for it (measured on 2.1.337):
//
//	[Pasted text #5]             a one-line paste (no line breaks)
//	[Pasted text #7 +1 lines]    a paste with K line breaks ("lines" also for one)
//
// The transcript keeps such a paste in <pasted_content id="…">…</pasted_content id="…"> (a short paste Claude shows
// whole is written without it), so the line says what the box must show.

// pastedBlockRE: one paste the transcript wrapped, its content between the tags (the wrapper puts a line break on each
// side of it).
var pastedBlockRE = lazyre.New(`(?s)<pasted_content(?:\s+id="[^"]*")?\s*>(.*?)</pasted_content(?:\s+id="[^"]*")?\s*>`)

// HasCollapsedPaste reports whether the prompt hides text behind a paste
// label. Without an earlier observation, a matching line count is insufficient.
func HasCollapsedPaste(raw string) bool { return pastedBlockRE.MatchString(raw) }

// WithdrawnDraft matches a complete Claude draft against the transcript and returns the visible rows, including
// paste numbers, for comparison just before clearing. Input.Text loses leading and trailing spaces. A change in
// the rows, even a reflow after a resize, requires leaving the draft alone (#38633).
func WithdrawnDraft(shown, raw string) (string, bool) {
	if colorless(shown) {
		return "", false
	}
	code, in := CheckClaude(shown)
	if code != InputDraft || !WithdrawnBoxHolds(in.Text, raw) {
		return "", false
	}
	rows := withdrawnRows(inputBox(shown))
	draft := strings.Join(rows, "\n")
	if draft == "" || strings.Contains(squash(draft), "[Image#") {
		return "", false
	}
	want := withPasteLabels(raw, draft)
	if want == "" || draft != want && !withdrawnWraps(rows, want, shown) {
		return "", false
	}
	return draft, true
}

// Remove only the prompt, the two-column gutter and a final inverse cursor. Preserve the user's indentation.
func withdrawnRows(b *box) []string {
	rows := make([]string, len(b.raw))
	for i, line := range b.raw {
		row := Plain(line)
		if runs := sgrRuns(line); len(runs) != 0 && runs[len(runs)-1].inverse && runs[len(runs)-1].text == " " {
			row = strings.TrimSuffix(row, " ")
		}
		prefix := "  "
		switch {
		case i == 0 && strings.HasPrefix(row, "❯\u00a0"):
			prefix = "❯\u00a0"
		case i == 0:
			prefix = "❯ "
		case row == "":
			continue
		}
		var ok bool
		if rows[i], ok = strings.CutPrefix(row, prefix); !ok {
			return nil
		}
	}
	return rows
}

var pasteLabelRE = lazyre.New(`\[Pasted text #\d+(?: \+\d+ lines)?\]`)

// WithdrawnBoxHolds checked each paste's position and line count. Only the transcript adds the framing
// newlines. Keep the exact labels so replacing one paste with another changes the snapshot.
func withPasteLabels(raw, draft string) string {
	labels := pasteLabelRE.FindAllString(draft, -1)
	blocks := pastedBlockRE.FindAllStringIndex(raw, -1)
	if len(labels) != len(blocks) {
		return ""
	}
	if len(blocks) == 0 {
		return raw
	}
	var text strings.Builder
	last := 0
	for i, m := range blocks {
		text.WriteString(strings.TrimSuffix(raw[last:m[0]], "\n\n"))
		text.WriteString(labels[i])
		last = m[1]
		if strings.HasPrefix(raw[last:], "\n") {
			last++
		}
	}
	text.WriteString(raw[last:])
	return text.String()
}

// A short row must end in a real newline. At a wrap Claude cuts a word at the edge or moves a whole word
// to the next row, dropping the separating space. Allow two columns for the prompt and up to two at the
// right edge for the cursor (claude-2.1.312-wrapped-162.ansi).
func withdrawnWraps(rows []string, raw, shown string) bool {
	cols := 0
	for line := range strings.SplitSeq(Plain(shown), "\n") {
		if isRule(line) {
			cols = ansi.StringWidth(strings.TrimSpace(line)) - 4
		}
	}
	for i, row := range rows {
		var ok bool
		if raw, ok = strings.CutPrefix(raw, row); !ok {
			return false
		}
		if i == len(rows)-1 {
			return raw == ""
		}
		if rest, ok := strings.CutPrefix(raw, "\n"); ok {
			raw = rest
			continue
		}
		next := rows[i+1]
		if cols <= 0 || row == "" || next == "" {
			return false
		}
		if rest, ok := strings.CutPrefix(raw, " "); ok {
			word, _, _ := strings.Cut(next, " ")
			if word == "" || strings.HasSuffix(row, " ") || ansi.StringWidth(row)+1+ansi.StringWidth(word) <= cols {
				return false
			}
			raw = rest
		} else if ansi.StringWidth(row)+ansi.StringWidth(string(firstRune(next))) <= cols || splitsShortWord(row, raw, cols) {
			return false
		}
	}
	return false
}

// Claude moves an ASCII word that fits on a fresh row as a unit. A break inside
// it is an edit even at the right edge. Wide characters can wrap individually.
func splitsShortWord(row, rest string, cols int) bool {
	prefix := row[strings.LastIndexByte(row, ' ')+1:]
	if end := strings.IndexAny(rest, " \n"); end >= 0 {
		rest = rest[:end]
	}
	if prefix == "" || len(prefix)+len(rest) > cols {
		return false
	}
	for _, r := range prefix + rest {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return true
}

// WithdrawnBoxHolds says the input box's text (Input.Text) could be the message raw, as its transcript line has it,
// put back by Claude: the same characters, spaces and line breaks aside (the box wraps rows), and in place of each
// paste the transcript wrapped, the placeholder with its count of line breaks (any paste number). Anything else, a word
// added, changed or missing, is someone's draft.
func WithdrawnBoxHolds(box, raw string) bool {
	b := squash(box)
	if b == "" || strings.TrimSpace(raw) == "" {
		return false
	}
	last := 0
	for _, m := range pastedBlockRE.FindAllStringSubmatchIndex(raw, -1) {
		var ok bool
		if b, ok = strings.CutPrefix(b, squash(raw[last:m[0]])); !ok {
			return false
		}
		paste := strings.TrimSuffix(strings.TrimPrefix(raw[m[2]:m[3]], "\n"), "\n")
		if b, ok = cutPastePlaceholder(b, strings.Count(paste, "\n")); !ok {
			return false
		}
		last = m[1]
	}
	return b == squash(raw[last:])
}

// cutPastePlaceholder cuts the placeholder of a paste with k line breaks off the start of s (spaces already dropped):
// "[Pastedtext#N]" for none, "[Pastedtext#N+klines]" for k.
func cutPastePlaceholder(s string, k int) (string, bool) {
	rest, ok := strings.CutPrefix(s, "[Pastedtext#")
	if !ok {
		return s, false
	}
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	if digits == 0 {
		return s, false
	}
	rest = rest[digits:]
	want := "]"
	if k > 0 {
		want = "+" + strconv.Itoa(k) + "lines]"
	}
	if rest, ok = strings.CutPrefix(rest, want); !ok {
		return s, false
	}
	return rest, true
}
