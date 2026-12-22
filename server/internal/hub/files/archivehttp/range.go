// Package archivehttp selects a single HTTP byte range for a known-size response.
//
//persona:layer library
package archivehttp

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// selectRange returns a half-open interval and the HTTP response status.
// Malformed or multiple ranges and stale validators select the entire response.
func selectRange(h http.Header, size int64, etag string, modified time.Time) (int64, int64, int) {
	if len(h.Values("Range")) != 1 || len(h.Values("If-Range")) > 1 {
		return 0, size, http.StatusOK
	}
	if v := h.Get("If-Range"); h.Values("If-Range") != nil && v != etag {
		date, err := http.ParseTime(v)
		if err != nil || modified.IsZero() || !date.Equal(modified.Truncate(time.Second)) {
			return 0, size, http.StatusOK
		}
	}
	unit, spec, ok := strings.Cut(h.Get("Range"), "=")
	left, right, dash := strings.Cut(strings.TrimSpace(spec), "-")
	if !ok || !strings.EqualFold(unit, "bytes") || !dash || left+right == "" {
		return 0, size, http.StatusOK
	}
	start, okStart := decimal(left)
	last, okLast := decimal(right)
	if !okStart || !okLast {
		return 0, size, http.StatusOK
	}
	stop := size
	if left == "" {
		start = size - min(size, last)
	} else if right != "" && last < size {
		stop = last + 1
	}
	if start >= stop {
		return 0, 0, http.StatusRequestedRangeNotSatisfiable
	}
	return start, stop, http.StatusPartialContent
}

// An omitted bound defaults to zero. Overflow saturates beyond any entry size.
func decimal(s string) (int64, bool) {
	if s == "" {
		return 0, true
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, _ := strconv.ParseInt(s, 10, 64)
	return n, true
}
