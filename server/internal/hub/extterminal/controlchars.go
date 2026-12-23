package extterminal

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode"
)

// ContainsControl reports whether a string of JSON body, a key or a value, has a terminal control character
// (IsControl). Every value of the body is read, not only the first, and one cut short is an error: no part of
// it goes unread. An empty body has none.
func ContainsControl(body []byte) (bool, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	depth := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) && depth == 0 {
			return false, nil
		}
		if errors.Is(err, io.EOF) {
			return false, io.ErrUnexpectedEOF
		}
		if err != nil {
			return false, err
		}
		switch tok := tok.(type) {
		case json.Delim:
			if tok == '{' || tok == '[' {
				depth++
			} else {
				depth--
			}
		case string:
			if strings.ContainsFunc(tok, IsControl) {
				return true, nil
			}
		}
	}
}

// IsControl is a control character (Unicode Cc: C0, DEL and C1) other than newline, carriage return and tab.
func IsControl(r rune) bool {
	return unicode.Is(unicode.Cc, r) && r != '\n' && r != '\r' && r != '\t'
}
