package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/hub/files/archivehttp"
	"github.com/nwverse/persona/server/internal/hub/files/servemime"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

const archiveCallTimeout = time.Minute

func (h *Hub) archiveCallErr(w http.ResponseWriter, r *http.Request, err error) {
	if h.nodeOutdated(w, r, err, "hub-download.outdated_archive", nil) {
		return
	}
	var re *rpc.Error
	if errors.As(err, &re) {
		lw := routeLanguageWriter{ResponseWriter: w, language: h.requestLang(r)}
		switch re.Code {
		case proto.CodeArchiveUnsupported:
			writeErrCode(lw, http.StatusUnsupportedMediaType, re.Code, i18n.Err("hub-download.archive_unsupported", nil))
			return
		case proto.CodeArchiveEncrypted:
			writeErrCode(lw, http.StatusUnprocessableEntity, re.Code, i18n.Err("hub-download.archive_encrypted", nil))
			return
		case proto.CodeArchiveCorrupt:
			writeErrCode(lw, http.StatusUnprocessableEntity, re.Code, i18n.Err("hub-download.archive_corrupt", nil))
			return
		case proto.CodeArchiveTooLarge:
			writeErrCode(lw, http.StatusRequestEntityTooLarge, re.Code, i18n.Err("hub-download.archive_too_large", nil))
			return
		case proto.CodeArchiveSymlink:
			writeErrCode(lw, http.StatusUnprocessableEntity, re.Code, i18n.Err("hub-download.archive_symlink", nil))
			return
		case proto.CodeArchiveInvalidEntry:
			writeErrCode(lw, http.StatusBadRequest, re.Code, i18n.Err("hub-download.archive_invalid_entry", nil))
			return
		}
	}
	callErr(w, r, err)
}

// archiveList relays GET /api/v1/machines/{mid}/file/archive to the node's file.archive_list RPC.
func (h *Hub) archiveList(w http.ResponseWriter, r *http.Request, m *Machine) {
	q := r.URL.Query()
	req := proto.ArchiveListRequest{
		Path: q.Get("path"),
		Cwd:  q.Get("cwd"),
	}
	if strings.TrimSpace(req.Path) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("path is required"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), archiveCallTimeout)
	defer cancel()
	var out proto.ArchiveListResponse
	if err := m.call(ctx, proto.MethodFileArchiveList, req, &out); err != nil {
		h.archiveCallErr(w, r, err)
		return
	}
	if out.Entries == nil {
		out.Entries = []proto.ArchiveEntry{}
	}
	writeJSON(w, out)
}

// archiveEntry streams GET /api/v1/machines/{mid}/file/archive/entry from the node's file.archive_entry RPC.
func (h *Hub) archiveEntry(w http.ResponseWriter, r *http.Request, m *Machine) {
	q := r.URL.Query()
	req := proto.ArchiveEntryRequest{
		Path:     q.Get("path"),
		Cwd:      q.Get("cwd"),
		Entry:    q.Get("entry"),
		Revision: q.Get("revision"),
		Offset:   0,
		Length:   proto.ArchiveEntryChunkBytes,
	}
	if strings.TrimSpace(req.Path) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("path is required"))
		return
	}
	if strings.TrimSpace(req.Entry) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("entry is required"))
		return
	}

	fetch := func(p proto.ArchiveEntryRequest) (*proto.ArchiveEntryChunk, error) {
		ctx, cancel := context.WithTimeout(r.Context(), archiveCallTimeout)
		defer cancel()
		var out proto.ArchiveEntryChunk
		if err := m.call(ctx, proto.MethodFileArchiveEntry, p, &out); err != nil {
			return nil, err
		}
		return &out, nil
	}

	if r.Method == http.MethodHead || r.Header.Get("Range") != "" {
		req.Length = 0
	}
	first, err := fetch(req)
	if err != nil {
		h.archiveCallErr(w, r, err)
		return
	}
	n := int64(len(first.Data))
	if first.Revision == "" || first.Offset != 0 || len(first.Data) > req.Length ||
		first.SizeKnown && (first.Size < n || first.Size > proto.ArchiveMaxEntryBytes || first.EOF && n != first.Size) {
		writeErr(w, http.StatusBadGateway, errors.New("invalid archive entry metadata"))
		return
	}

	contentType, mediaType := servemime.ContentType(first.Mime)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("ETag", fmt.Sprintf("%q", archiveEntryETag(first.Revision, first.Entry)))
	disposition := "attachment"
	if q.Get("inline") == "1" && servemime.Inline(mediaType) {
		disposition = "inline"
	}
	name := first.Name
	if name == "" {
		name = "entry"
	}
	w.Header().Set("Content-Disposition", servemime.Disposition(disposition, name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if contentType != "application/pdf" {
		w.Header().Set("Content-Security-Policy", "sandbox")
	}
	if !first.Modified.IsZero() {
		w.Header().Set("Last-Modified", first.Modified.UTC().Format(http.TimeFormat))
	}
	archivehttp.Serve(w, r, req, first, fetch, m.cfg.ID, h.logf)
}

func archiveEntryETag(revision, entry string) string {
	sum := sha256.Sum256([]byte(revision + "\x00" + entry))
	return revision + "-" + hex.EncodeToString(sum[:8])
}
