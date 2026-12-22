// Package archivetest checks archive responses through the complete HTTP stack.
//
//persona:layer testkit
package archivetest

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

type Setup func(t *testing.T, payload []byte, chunkLimit int, hook func(proto.ArchiveEntryRequest)) (http.Handler, func() []proto.ArchiveEntryRequest)

func Flush(t *testing.T, setup Setup) {
	payload := bytes.Repeat([]byte("line-of-archive-text-for-stream\n"), 64) // Exceed the gzip threshold even with a known length.
	for _, enc := range []string{"identity", "gzip"} {
		t.Run(enc, func(t *testing.T) {
			secondRequested := make(chan struct{})
			releaseSecond := make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(releaseSecond) }) }

			handler, _ := setup(t, payload, 64, func(req proto.ArchiveEntryRequest) {
				if req.Offset == 64 {
					close(secondRequested)
					<-releaseSecond
				}
			})
			srv := httptest.NewServer(handler)
			t.Cleanup(srv.Close)
			t.Cleanup(unblock)

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/v1/machines/m1/file/archive/entry?path=demo.zip&entry=log.txt", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Accept-Encoding", enc)

			client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("first chunk headers were not flushed before chunk 2 arrived: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}

			if resp.Header.Get("Accept-Ranges") != "bytes" || (enc == "identity" && resp.ContentLength != int64(len(payload))) {
				t.Fatalf("stream headers: %v", resp.Header)
			}
			var reader io.Reader = resp.Body
			if enc == "gzip" {
				if got := resp.Header.Get("Content-Encoding"); got != "gzip" {
					t.Fatalf("Content-Encoding = %q, want gzip", got)
				}
				gz, err := gzip.NewReader(resp.Body)
				if err != nil {
					t.Fatalf("gzip header not flushed with first chunk: %v", err)
				}
				defer gz.Close()
				reader = gz
			}

			// First 64-byte chunk must arrive BEFORE chunk 2 is released on the node.
			first := make([]byte, 64)
			if _, err := io.ReadFull(reader, first); err != nil {
				t.Fatalf("first chunk body was not flushed before chunk 2 arrived: %v", err)
			}
			if !bytes.Equal(first, payload[:64]) {
				t.Fatalf("first chunk = %q, want %q", first, payload[:64])
			}
			select {
			case <-secondRequested:
			case <-ctx.Done():
				t.Fatal("timed out waiting for second chunk request")
			}

			unblock()
			rest, err := io.ReadAll(reader)
			if err != nil {
				t.Fatalf("reading remaining chunks: %v", err)
			}
			if !bytes.Equal(rest, payload[64:]) {
				t.Fatalf("remaining bytes = %q, want %q", rest, payload[64:])
			}
		})
	}
}

const EntryURL = "/api/v1/machines/m1/file/archive/entry?path=demo.zip&entry=data"

func Ranges(t *testing.T, setup Setup, etag string) {
	const data = "0123456789"

	modified := time.Unix(1700000000, 0).UTC()
	for _, tc := range []struct {
		name, method, span, validator string
		status                        int
		body, contentRange            string
		start                         int
	}{
		{"head", "HEAD", "", "", 200, "", "", 0},
		{"bounded", "GET", "bytes=2-8", "", 206, "2345678", "bytes 2-8/10", 2},
		{"open", "GET", "bytes=7-", "", 206, "789", "bytes 7-9/10", 7},
		{"suffix", "GET", "bytes=-2", "", 206, "89", "bytes 8-9/10", 8},
		{"clamp", "GET", "bytes=8-99", "", 206, "89", "bytes 8-9/10", 8},
		{"strong", "GET", "bytes=0-1", etag, 206, "01", "bytes 0-1/10", 0},
		{"weak", "GET", "bytes=1-2", "W/" + etag, 200, data, "", 0},
		{"stale", "GET", "bytes=1-2", `"old"`, 200, data, "", 0},
		{"date", "GET", "bytes=1-2", modified.Format(http.TimeFormat), 206, "12", "bytes 1-2/10", 1},
		{"other date", "GET", "bytes=1-2", modified.Add(time.Second).Format(http.TimeFormat), 200, data, "", 0},
		{"invalid", "GET", "bytes=+1-3", "", 200, data, "", 0},
		{"multiple", "GET", "bytes=0-1,3-4", "", 200, data, "", 0},
		{"outside", "GET", "bytes=9999-", "", 416, "", "bytes */10", 0},
		{"zero", "GET", "bytes=-0", "", 416, "", "bytes */10", 0},
		{"reversed", "GET", "bytes=5-2", "", 416, "", "bytes */10", 0},
		{"empty", "GET", "bytes=0-", "", 416, "", "bytes */0", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := []byte(data)
			if tc.name == "empty" {
				payload = nil
			}
			handler, requests := setup(t, payload, 3, nil)
			req := httptest.NewRequest(tc.method, EntryURL, nil)
			if tc.span != "" {
				req.Header.Set("Range", tc.span)
				req.Header.Set("Accept-Encoding", "gzip")
			}
			if tc.validator != "" {
				req.Header.Set("If-Range", tc.validator)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			hdr := rec.Result().Header
			if rec.Code != tc.status || rec.Body.String() != tc.body || hdr.Get("Content-Range") != tc.contentRange || hdr.Get("Content-Encoding") != "" || hdr.Get("Accept-Ranges") != "bytes" || hdr.Get("ETag") != etag {
				t.Fatalf("response %d %v %q", rec.Code, hdr, rec.Body.String())
			}
			length := len(tc.body)
			if tc.method == "HEAD" {
				length = len(data)
			}
			if tc.status != 416 && hdr.Get("Content-Length") != strconv.Itoa(length) {
				t.Fatalf("length: %v", hdr)
			}
			calls := requests()
			if len(calls) == 0 || calls[0].Offset != 0 || calls[0].Length != 0 {
				t.Fatalf("probe: %+v", calls)
			}
			cur := tc.start
			for _, call := range calls[1:] {
				remaining := tc.start + len(tc.body) - cur
				if remaining <= 0 || call.Offset != int64(cur) || (call.StreamID == "") != (cur == tc.start && cur > 0) || (tc.status == 206 && call.Length != remaining) {
					t.Fatalf("unexpected stream requests: %+v", calls)
				}
				cur += min(remaining, 3)
			}
		})
	}
}

func ChunkBoundary(t *testing.T, setup Setup) {
	const limit = proto.ArchiveEntryChunkBytes
	payload := bytes.Repeat([]byte("abcdefgh"), limit/8+4)
	handler, requests := setup(t, payload, 0, nil)
	req := httptest.NewRequest("GET", EntryURL, nil)
	req.Header.Set("Range", "bytes=3-"+strconv.Itoa(limit+7))
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 206 || rec.Header().Get("Content-Encoding") != "" || !bytes.Equal(rec.Body.Bytes(), payload[3:limit+8]) {
		t.Fatalf("range: %d %v, %d bytes", rec.Code, rec.Header(), rec.Body.Len())
	}
	calls := requests()
	if len(calls) != 3 || calls[1].Length != limit || calls[2].Offset != limit+3 || calls[2].Length != 5 || calls[2].StreamID != "st-1" {
		t.Fatalf("calls: %+v", calls)
	}
}
