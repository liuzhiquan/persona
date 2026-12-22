package nodeupdate

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, 6)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gzipSpec(raw, gz []byte, version string) proto.NodeUpdateBeginParams {
	rawSum := sha256.Sum256(raw)
	gzSum := sha256.Sum256(gz)
	return proto.NodeUpdateBeginParams{
		Size:             int64(len(raw)),
		SHA256:           hex.EncodeToString(rawSum[:]),
		Version:          version,
		Encoding:         proto.NodeUpdateEncodingGzip,
		CompressedSize:   int64(len(gz)),
		CompressedSHA256: hex.EncodeToString(gzSum[:]),
	}
}

func stageFiles(t *testing.T, exe string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(filepath.Dir(exe), ".node-update-stage-*"))
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

func TestGzipCommitEndToEndAndConfirmation(t *testing.T) {
	m, raw, restarts := testManager(t)
	var logs []string
	m.logf = func(format string, args ...any) { logs = append(logs, format) }
	oldHash := hash(t, m.exe)
	gz := gzipBytes(t, raw)
	p := gzipSpec(raw, gz, "next")

	id := receive(t, m, gz, p)
	first, err := m.Commit(context.Background(), id, nil)
	if err != nil {
		t.Fatalf("Commit(gzip): %v", err)
	}
	if !first.Accepted || first.ID != id || restarts.Load() != 0 {
		t.Fatalf("unexpected commit result: %+v restarts=%d", first, restarts.Load())
	}
	if got := hash(t, m.exe); got != p.SHA256 {
		t.Fatalf("installed sha256 = %s, want %s", got, p.SHA256)
	}
	installed, err := os.ReadFile(m.exe)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(installed, raw) {
		t.Fatal("installed executable bytes differ from uncompressed source")
	}
	if left := stageFiles(t, m.exe); len(left) != 0 {
		t.Fatalf("leftover stage files after commit: %v", left)
	}
	marker, err := loadPending(markerPath(m.exe))
	if err != nil {
		t.Fatal(err)
	}
	if hash(t, marker.Backup) != oldHash {
		t.Fatal("backup hash differs from previous executable")
	}
	if len(logs) == 0 {
		t.Fatal("expected decompression log entry")
	}

	m.ResponseWritten(id)
	if restarts.Load() != 1 {
		t.Fatalf("restarts = %d, want 1", restarts.Load())
	}
	running := &Manager{exe: m.exe, version: "next", startWatch: func(string, string, string) error { return nil }}
	if err := running.recover(); err != nil {
		t.Fatal(err)
	}
	if err := running.Confirm("next"); err != nil {
		t.Fatalf("Confirm: %v", err)
	}
}

func TestGzipResumeOffsetAndChunkRetry(t *testing.T) {
	m, raw, _ := testManager(t)
	gz := gzipBytes(t, raw)
	p := gzipSpec(raw, gz, "next")

	first, err := m.Begin(p)
	if err != nil {
		t.Fatal(err)
	}
	if first.Offset != 0 {
		t.Fatalf("initial offset = %d, want 0", first.Offset)
	}
	split := min(int64(len(gz)/2), int64(MaxChunk))
	if split <= 0 {
		t.Fatalf("compressed fixture too small: %d", len(gz))
	}
	c, err := m.Chunk(proto.NodeUpdateChunkParams{ID: first.ID, Offset: 0, Data: gz[:split]})
	if err != nil {
		t.Fatal(err)
	}
	if c.Offset != split {
		t.Fatalf("chunk offset = %d, want %d", c.Offset, split)
	}
	// Idempotent retry of already-received compressed bytes succeeds.
	retryChunk, err := m.Chunk(proto.NodeUpdateChunkParams{ID: first.ID, Offset: 0, Data: gz[:split]})
	if err != nil || retryChunk.Offset != split {
		t.Fatalf("chunk retry = %+v, %v", retryChunk, err)
	}
	// Re-issuing Begin with the same spec resumes at the compressed offset.
	resumed, err := m.Begin(p)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.ID != first.ID || resumed.Offset != split {
		t.Fatalf("resumed = %+v, want id=%s offset=%d", resumed, first.ID, split)
	}
	for offset := resumed.Offset; offset < int64(len(gz)); {
		end := min(offset+MaxChunk, int64(len(gz)))
		res, err := m.Chunk(proto.NodeUpdateChunkParams{ID: resumed.ID, Offset: offset, Data: gz[offset:end]})
		if err != nil {
			t.Fatal(err)
		}
		offset = res.Offset
	}
	if res, err := m.Commit(context.Background(), resumed.ID, nil); err != nil || !res.Accepted {
		t.Fatalf("Commit after resume = %+v, %v", res, err)
	}
	if got := hash(t, m.exe); got != p.SHA256 {
		t.Fatalf("installed sha256 = %s, want %s", got, p.SHA256)
	}
}

func TestGzipBeginValidation(t *testing.T) {
	m, raw, _ := testManager(t)
	gz := gzipBytes(t, raw)
	base := gzipSpec(raw, gz, "next")

	badCases := []struct {
		name string
		mod  func(*proto.NodeUpdateBeginParams)
	}{
		{"unsupported-encoding", func(p *proto.NodeUpdateBeginParams) { p.Encoding = "zstd" }},
		{"missing-compressed-size", func(p *proto.NodeUpdateBeginParams) { p.CompressedSize = 0 }},
		{"oversized-compressed-size", func(p *proto.NodeUpdateBeginParams) { p.CompressedSize = MaxSize + 1 }},
		{"bad-compressed-sha256", func(p *proto.NodeUpdateBeginParams) { p.CompressedSHA256 = "not-hex" }},
		{"compressed-fields-without-encoding", func(p *proto.NodeUpdateBeginParams) { p.Encoding = "" }},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			p := base
			tc.mod(&p)
			if _, err := m.Begin(p); err == nil {
				t.Fatalf("Begin(%s) succeeded, want error", tc.name)
			}
		})
	}
}

func TestGzipRejectsInvalidAndCleansUp(t *testing.T) {
	_, next := fixtures(t)
	raw, err := os.ReadFile(next)
	if err != nil {
		t.Fatal(err)
	}
	goodGz := gzipBytes(t, raw)

	// Flipping a mid-stream deflate byte may trigger either a deflate/checksum error or
	// expand past spec.Size (hitting the unpacked size bound); both surface under
	// "node compressed upload decompress:".
	corruptBody := append([]byte(nil), goodGz...)
	corruptBody[len(corruptBody)/2] ^= 0xff

	// Flipping a byte in the 4-byte CRC32 trailer (last 8..5 bytes) deterministically
	// triggers gzip checksum verification failure.
	corruptCRC := append([]byte(nil), goodGz...)
	corruptCRC[len(corruptCRC)-6] ^= 0xff

	truncatedGz := goodGz[:len(goodGz)/2]

	// Zip-bomb style: valid gzip whose uncompressed payload is larger than declared spec.Size.
	bombRaw := bytes.Repeat([]byte("A"), 64*1024)
	bombGz := gzipBytes(t, bombRaw)
	bombSpec := gzipSpec(bombRaw, bombGz, "next")
	bombSpec.Size = 1024

	// Valid gzip of wrong bytes with the same length as raw.
	wrongBytes := bytes.Repeat([]byte("X"), len(raw))
	wrongGz := gzipBytes(t, wrongBytes)
	wrongRawHashSpec := gzipSpec(raw, wrongGz, "next")

	tests := []struct {
		name       string
		wire       []byte
		spec       proto.NodeUpdateBeginParams
		wantErr    string
		incomplete bool
	}{
		{
			name: "compressed-sha256-mismatch",
			wire: goodGz,
			spec: func() proto.NodeUpdateBeginParams {
				p := gzipSpec(raw, goodGz, "next")
				p.CompressedSHA256 = strings.Repeat("0", 64)
				return p
			}(),
			wantErr: "compressed upload sha256 mismatch",
		},
		{
			name:       "incomplete-upload",
			wire:       goodGz[:len(goodGz)/2],
			spec:       gzipSpec(raw, goodGz, "next"),
			wantErr:    "incomplete",
			incomplete: true,
		},
		{
			name:    "truncated-gzip-stream",
			wire:    truncatedGz,
			spec:    gzipSpec(raw, truncatedGz, "next"),
			wantErr: "decompress",
		},
		{
			name:    "bad-gzip-header",
			wire:    []byte("not a gzip stream at all"),
			spec:    gzipSpec(raw, []byte("not a gzip stream at all"), "next"),
			wantErr: "gzip header",
		},
		{
			name:    "corrupt-gzip-payload",
			wire:    corruptBody,
			spec:    gzipSpec(raw, corruptBody, "next"),
			wantErr: "decompress",
		},
		{
			name:    "corrupt-gzip-crc",
			wire:    corruptCRC,
			spec:    gzipSpec(raw, corruptCRC, "next"),
			wantErr: "checksum",
		},
		{
			name:    "unpacked-exceeds-limit",
			wire:    bombGz,
			spec:    bombSpec,
			wantErr: "unpacked size exceeds limit",
		},
		{
			name:    "unpacked-sha256-mismatch",
			wire:    wrongGz,
			spec:    wrongRawHashSpec,
			wantErr: "executable sha256 mismatch",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, _, _ := testManager(t)
			before := hash(t, m.exe)
			id := receive(t, m, tc.wire, tc.spec)
			_, err := m.Commit(context.Background(), id, nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Commit(%s) error = %v, want substring %q", tc.name, err, tc.wantErr)
			}
			if hash(t, m.exe) != before {
				t.Fatalf("%s replaced installed executable", tc.name)
			}
			if _, err := os.Stat(markerPath(m.exe)); !os.IsNotExist(err) {
				t.Fatalf("%s armed rollback transaction", tc.name)
			}
			if tc.incomplete {
				// Incomplete upload keeps its .gz staging file for resume until aborted.
				if err := m.Abort(id); err != nil {
					t.Fatal(err)
				}
			}
			if left := stageFiles(t, m.exe); len(left) != 0 {
				t.Fatalf("%s left stage files behind: %v", tc.name, left)
			}
		})
	}
}
