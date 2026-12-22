package archivehttp

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/nwverse/persona/server/internal/proto"
)

// Serve writes the selected entry bytes after the hub sets representation headers.
func Serve(w http.ResponseWriter, r *http.Request, req proto.ArchiveEntryRequest, first *proto.ArchiveEntryChunk,
	fetch func(proto.ArchiveEntryRequest) (*proto.ArchiveEntryChunk, error),
	machineID string, logf func(string, ...any),
) {
	start, stop, status := int64(0), int64(proto.ArchiveMaxEntryBytes), http.StatusOK
	if first.SizeKnown {
		w.Header().Set("Accept-Ranges", "bytes")
		stop = first.Size
		if r.Method != http.MethodHead {
			start, stop, status = selectRange(r.Header, first.Size, w.Header().Get("ETag"), first.Modified)
			switch status {
			case http.StatusRequestedRangeNotSatisfiable:
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", first.Size))
				w.WriteHeader(status)
				return
			case http.StatusPartialContent:
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, stop-1, first.Size))
			}
		}
		w.Header().Set("Content-Length", strconv.FormatInt(stop-start, 10))
	} else if first.EOF {
		w.Header().Set("Content-Length", strconv.Itoa(len(first.Data)))
	}
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}

	rc := http.NewResponseController(w)
	if len(first.Data) > 0 {
		if _, err := w.Write(first.Data); err != nil {
			return
		}
		_ = rc.Flush()
	}
	if first.EOF {
		return
	}

	written := start + int64(len(first.Data))
	streamID := first.StreamID
	if start > 0 {
		streamID = ""
	}
	pathResolved := first.Path
	if pathResolved == "" {
		pathResolved = req.Path
	}

	for {
		nextReq := proto.ArchiveEntryRequest{
			Path:     pathResolved,
			Cwd:      req.Cwd,
			Entry:    req.Entry,
			Revision: first.Revision,
			StreamID: streamID,
			Offset:   written,
			Length:   proto.ArchiveEntryChunkBytes,
		}
		if status == http.StatusPartialContent {
			nextReq.Length = int(min(int64(nextReq.Length), stop-written))
		}
		chunk, err := fetch(nextReq)
		if err != nil {
			if r.Context().Err() == nil {
				logf("[%s] archive entry stream from %s aborted at byte %d: %v", w.Header().Get("X-Request-Id"), machineID, written, err)
			}
			panic(http.ErrAbortHandler)
		}
		if chunk.Offset != written || chunk.Revision != first.Revision ||
			written+int64(len(chunk.Data)) > stop ||
			first.SizeKnown && chunk.EOF && written+int64(len(chunk.Data)) != stop ||
			(!chunk.EOF && len(chunk.Data) == 0) {
			if r.Context().Err() == nil {
				logf("[%s] archive entry stream from %s failed consistency check at byte %d", w.Header().Get("X-Request-Id"), machineID, written)
			}
			panic(http.ErrAbortHandler)
		}
		if len(chunk.Data) > 0 {
			if _, err := w.Write(chunk.Data); err != nil {
				return
			}
			_ = rc.Flush()
			written += int64(len(chunk.Data))
		}
		streamID = chunk.StreamID
		if chunk.EOF || status == http.StatusPartialContent && written == stop {
			return
		}
	}
}
