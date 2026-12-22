package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/hub/files/archivehttp/archivetest"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

type archiveNode struct {
	mu           sync.Mutex
	old          bool
	listResp     *proto.ArchiveListResponse
	listErr      error
	entryData    []byte
	sizeUnknown  bool
	prematureAt  int64
	entryMime    string
	entryName    string
	entryErr     error
	failAtOffset int64
	chunkLimit   int
	onEntry      func(proto.ArchiveEntryRequest)
	listReqs     []proto.ArchiveListRequest
	entryReqs    []proto.ArchiveEntryRequest
	m            *Machine
	cut          func()
}

func (a *archiveNode) connect(h *Hub) {
	toNode, nodeIn := io.Pipe()
	toHub, hubIn := io.Pipe()
	hubPeer, nodePeer := rpc.New("h", nodeIn), rpc.New("n", hubIn)
	nodePeer.OnRequest = a.handle
	ctx, cancel := context.WithCancel(context.Background())
	go hubPeer.Serve(ctx, toHub)
	go nodePeer.Serve(ctx, toNode)
	a.cut = func() { cancel(); toNode.Close(); toHub.Close(); hubPeer.Close(rpc.ErrClosed) }
	a.m = newMachine(h, MachineConfig{ID: "m1", Name: "box"})
	a.m.peer = hubPeer
	h.byID["m1"] = a.m
}

func (a *archiveNode) handle(_ context.Context, method string, params json.RawMessage) (any, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.old {
		return nil, errors.New("unknown method " + method)
	}
	switch method {
	case proto.MethodFileArchiveList:
		var req proto.ArchiveListRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		a.listReqs = append(a.listReqs, req)
		if a.listErr != nil {
			return nil, a.listErr
		}
		return a.listResp, nil
	case proto.MethodFileArchiveEntry:
		var req proto.ArchiveEntryRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		a.entryReqs = append(a.entryReqs, req)
		hook := a.onEntry
		if hook != nil {
			a.mu.Unlock()
			hook(req)
			a.mu.Lock()
		}
		if a.entryErr != nil {
			return nil, a.entryErr
		}
		if a.failAtOffset > 0 && req.Offset >= a.failAtOffset {
			return nil, &rpc.Error{Code: proto.CodeArchiveTooLarge, Message: "limit exceeded"}
		}
		step := req.Length
		if a.chunkLimit > 0 && step > a.chunkLimit {
			step = a.chunkLimit
		}
		end := min(int64(len(a.entryData)), req.Offset+int64(step))
		eof := end >= int64(len(a.entryData)) || (a.prematureAt > 0 && req.Offset >= a.prematureAt)
		var streamID proto.ArchiveStreamID
		if !eof {
			streamID = "st-1"
		}
		name := a.entryName
		if name == "" {
			name = "readme.md"
		}
		mimeType := a.entryMime
		if mimeType == "" {
			mimeType = "text/markdown"
		}
		return proto.ArchiveEntryChunk{
			Path:      "/work/demo.zip",
			Entry:     req.Entry,
			Name:      name,
			Size:      int64(len(a.entryData)),
			SizeKnown: !a.sizeUnknown,
			Mime:      mimeType,
			Modified:  time.Unix(1700000000, 0).UTC(),
			Revision:  "rev-1",
			StreamID:  streamID,
			Offset:    req.Offset,
			Data:      a.entryData[req.Offset:end],
			EOF:       eof,
		}, nil
	default:
		return nil, errors.New("unexpected method " + method)
	}
}

func archiveTestHub(t *testing.T, node *archiveNode) (*Hub, *http.ServeMux) {
	t.Helper()
	h := newTestHub(t)
	node.connect(h)
	t.Cleanup(node.cut)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/machines/{mid}/file/archive", h.withMachine(h.archiveList))
	mux.HandleFunc("GET /api/v1/machines/{mid}/file/archive/entry", h.withMachine(h.archiveEntry))
	return h, mux
}

func TestArchiveFeatureAdvertised(t *testing.T) {
	if !slices.Contains(proto.Features, proto.FeatureFileArchive) {
		t.Fatalf("proto.Features lacks %q", proto.FeatureFileArchive)
	}
}

func TestArchiveListAndErrorMapping(t *testing.T) {
	node := &archiveNode{
		listResp: &proto.ArchiveListResponse{
			Path:          "/work/demo.zip",
			Name:          "demo.zip",
			Format:        "zip",
			Size:          256,
			Revision:      "rev-1",
			Entries:       []proto.ArchiveEntry{{Path: "a.txt", Name: "a.txt", Size: 5, SizeKnown: true}},
			TotalEntries:  1,
			MaxEntryBytes: proto.ArchiveMaxEntryBytes,
		},
	}
	_, mux := archiveTestHub(t, node)

	// Missing path -> 400.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/machines/m1/file/archive", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing path status = %d, want 400", rec.Code)
	}

	// Happy path.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/machines/m1/file/archive?path=demo.zip&cwd=/work", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var got proto.ArchiveListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Format != "zip" || len(got.Entries) != 1 || got.Entries[0].Path != "a.txt" {
		t.Fatalf("unexpected list response: %+v", got)
	}

	// Structured archive error mappings.
	errCases := []struct {
		rpcCode    string
		wantStatus int
		lang       string
		wantSubstr string
	}{
		{proto.CodeArchiveUnsupported, http.StatusUnsupportedMediaType, "en", "not supported"},
		{proto.CodeArchiveEncrypted, http.StatusUnprocessableEntity, "zh-Hans", "加密"},
		{proto.CodeArchiveCorrupt, http.StatusUnprocessableEntity, "ja", "破損"},
		{proto.CodeArchiveTooLarge, http.StatusRequestEntityTooLarge, "en", "size limit"},
		{proto.CodeArchiveSymlink, http.StatusUnprocessableEntity, "en", "Symbolic links"},
		{proto.CodeArchiveInvalidEntry, http.StatusBadRequest, "en", "cannot be opened"},
		{proto.CodeNotFound, http.StatusNotFound, "en", ""},
		{proto.CodeFileChanged, http.StatusConflict, "en", ""},
	}
	for _, tc := range errCases {
		node.mu.Lock()
		node.listErr = &rpc.Error{Code: tc.rpcCode, Message: "detail"}
		node.mu.Unlock()
		req := httptest.NewRequest("GET", "/api/v1/machines/m1/file/archive?path=demo.zip", nil)
		req.Header.Set("Accept-Language", tc.lang)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != tc.wantStatus {
			t.Errorf("%s status = %d, want %d (body=%s)", tc.rpcCode, rec.Code, tc.wantStatus, rec.Body.String())
		}
		var body struct {
			Code  string `json:"code"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s invalid json: %v", tc.rpcCode, err)
		}
		if body.Code != tc.rpcCode {
			t.Errorf("%s code = %q, want %q", tc.rpcCode, body.Code, tc.rpcCode)
		}
		if tc.wantSubstr != "" && !strings.Contains(body.Error, tc.wantSubstr) {
			t.Errorf("%s (%s) error = %q, want substring %q", tc.rpcCode, tc.lang, body.Error, tc.wantSubstr)
		}
	}

	// Old node -> 409 node_outdated.
	node.mu.Lock()
	node.listErr = nil
	node.old = true
	node.mu.Unlock()
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/machines/m1/file/archive?path=demo.zip", nil))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), proto.CodeNodeOutdated) {
		t.Fatalf("old node = %d %s, want 409 node_outdated", rec.Code, rec.Body.String())
	}
}

func TestArchiveEntryStreamingAndHeaders(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789abcdef"), 16) // 256 bytes
	node := &archiveNode{
		entryData:  payload,
		entryMime:  "image/png",
		entryName:  "shot.png",
		chunkLimit: 64, // force 4 chunks
	}
	_, mux := archiveTestHub(t, node)

	// Missing entry -> 400.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/machines/m1/file/archive/entry?path=demo.zip", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing entry status = %d, want 400", rec.Code)
	}

	// Multi-chunk inline image stream.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/machines/m1/file/archive/entry?path=demo.zip&cwd=/work&entry=img/shot.png&inline=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("entry status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if !bytes.Equal(rec.Body.Bytes(), payload) {
		t.Fatalf("streamed bytes mismatch: got %d want %d", rec.Body.Len(), len(payload))
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", got)
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "inline;") || !strings.Contains(got, "shot.png") {
		t.Fatalf("Content-Disposition = %q, want inline shot.png", got)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != "sandbox" {
		t.Fatalf("CSP = %q, want sandbox", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if len(node.entryReqs) != 4 || node.entryReqs[1].StreamID != "st-1" || node.entryReqs[1].Offset != 64 {
		t.Fatalf("unexpected chunk requests: %+v", node.entryReqs)
	}

	// HTML must never be served inline even when inline=1, and carries CSP sandbox.
	node.mu.Lock()
	node.entryMime = "text/html"
	node.entryName = "index.html"
	node.entryData = []byte("<h1>hi</h1>")
	node.chunkLimit = 1024
	node.mu.Unlock()
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/machines/m1/file/archive/entry?path=demo.zip&entry=index.html&inline=1", nil))
	if !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("HTML must stay attachment, got %q", rec.Header().Get("Content-Disposition"))
	}
	if rec.Header().Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("HTML must carry sandbox CSP")
	}

	// PDF inline omits CSP sandbox (matching downloadFile).
	node.mu.Lock()
	node.entryMime = "application/pdf"
	node.entryName = "doc.pdf"
	node.entryData = []byte("%PDF-1.7\n")
	node.mu.Unlock()
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/machines/m1/file/archive/entry?path=demo.zip&entry=doc.pdf&inline=1", nil))
	if !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline") || rec.Header().Get("Content-Security-Policy") != "" {
		t.Fatalf("PDF headers = cd:%q csp:%q", rec.Header().Get("Content-Disposition"), rec.Header().Get("Content-Security-Policy"))
	}

	// Mid-stream failure aborts the HTTP response via http.ErrAbortHandler.
	node.mu.Lock()
	node.entryData = payload
	node.chunkLimit = 64
	node.failAtOffset = 64
	node.mu.Unlock()
	var panicked any
	func() {
		defer func() { panicked = recover() }()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/machines/m1/file/archive/entry?path=demo.zip&entry=big.bin", nil))
	}()
	if panicked != http.ErrAbortHandler {
		t.Fatalf("mid-stream error panic = %v, want http.ErrAbortHandler", panicked)
	}
}

func archiveResponseHandler(t *testing.T, payload []byte, limit int, hook func(proto.ArchiveEntryRequest)) (http.Handler, func() []proto.ArchiveEntryRequest) {
	node := &archiveNode{entryData: payload, chunkLimit: limit, entryMime: "text/plain", onEntry: hook}
	h, mux := archiveTestHub(t, node)
	return h.outerLayers(jsonRouteErrors(mux)), func() []proto.ArchiveEntryRequest {
		node.mu.Lock()
		defer node.mu.Unlock()
		return slices.Clone(node.entryReqs)
	}
}

func TestArchiveEntryFlushesChunksThroughOuterLayers(t *testing.T) {
	archivetest.Flush(t, archiveResponseHandler)
}
func TestArchiveEntryRanges(t *testing.T) {
	archivetest.Ranges(t, archiveResponseHandler, strconv.Quote(archiveEntryETag("rev-1", "data")))
}
func TestArchiveEntryRangeChunkBoundary(t *testing.T) {
	archivetest.ChunkBoundary(t, archiveResponseHandler)
}

func TestArchiveEntryUnknownSize(t *testing.T) {
	for _, method := range []string{"GET", "HEAD"} {
		node := &archiveNode{sizeUnknown: true, entryData: []byte("abcdef"), chunkLimit: 2}
		_, mux := archiveTestHub(t, node)
		req := httptest.NewRequest(method, archivetest.EntryURL, nil)
		req.Header.Set("Range", "bytes=2-3")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		want := "abcdef"
		if method == "HEAD" {
			want = ""
		}
		if rec.Code != 200 || rec.Body.String() != want || rec.Header().Get("Content-Length") != "" || rec.Header().Get("Accept-Ranges") != "" || node.entryReqs[0].Length != 0 || (method == "GET" && node.entryReqs[1].StreamID == "") {
			t.Fatalf("%s: %d %v %q %+v", method, rec.Code, rec.Header(), rec.Body.String(), node.entryReqs)
		}
	}
}

func TestArchiveEntryShortStream(t *testing.T) {
	for _, span := range []string{"", "bytes=1-8"} {
		for _, fail := range []bool{true, false} {
			node := &archiveNode{entryData: []byte("0123456789"), chunkLimit: 2}
			if fail {
				node.failAtOffset = 3
			} else {
				node.prematureAt = 3
			}
			_, mux := archiveTestHub(t, node)
			req := httptest.NewRequest("GET", archivetest.EntryURL, nil)
			req.Header.Set("Range", span)
			rec := httptest.NewRecorder()
			func() {
				defer func() {
					if v := recover(); v != http.ErrAbortHandler || (span != "" && rec.Code != 206) {
						t.Fatalf("range %q fail %t: status %d panic %v", span, fail, rec.Code, v)
					}
				}()
				mux.ServeHTTP(rec, req)
			}()
		}
	}
}
