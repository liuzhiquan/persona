// Package archivetest builds in-memory fixtures for archive readers.
//
//persona:layer testkit
package archivetest

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"io"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

type ZipItem struct {
	Stored    bool
	Name      string
	IsDir     bool
	IsSymlink bool
	Target    string
	Encrypted bool
	Data      []byte
	ModTime   time.Time
}

func Zip(t *testing.T, items []ZipItem) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, it := range items {
		h := &zip.FileHeader{
			Name:     it.Name,
			Method:   zip.Deflate,
			Modified: it.ModTime,
		}
		switch {
		case it.Stored:
			h.Method = zip.Store
		case it.IsDir:
			h.SetMode(fs.ModeDir | 0o755)
			h.Method = zip.Store
			if !strings.HasSuffix(h.Name, "/") {
				h.Name += "/"
			}
		case it.IsSymlink:
			h.SetMode(fs.ModeSymlink | 0o777)
			h.Method = zip.Store
		default:
			h.SetMode(0o644)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if it.IsSymlink {
			if _, err := io.WriteString(w, it.Target); err != nil {
				t.Fatal(err)
			}
		} else if !it.IsDir && len(it.Data) > 0 {
			if _, err := w.Write(it.Data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	// Patch the encryption bit (bit 0 of general purpose bit flag) in both local and central headers for encrypted items.
	for _, it := range items {
		if !it.Encrypted {
			continue
		}
		raw = setZipEncryptedFlag(t, raw, it.Name)
	}
	return raw
}

func setZipEncryptedFlag(t *testing.T, raw []byte, name string) []byte {
	t.Helper()
	out := append([]byte(nil), raw...)
	nameBytes := []byte(name)
	found := false
	// Local file header: PK\x03\x04, flags at +6, nameLen at +26, extraLen at +28, name at +30.
	for i := 0; i+30+len(nameBytes) <= len(out); i++ {
		if out[i] == 'P' && out[i+1] == 'K' && out[i+2] == 3 && out[i+3] == 4 {
			nLen := int(binary.LittleEndian.Uint16(out[i+26 : i+28]))
			if nLen == len(nameBytes) && bytes.Equal(out[i+30:i+30+nLen], nameBytes) {
				out[i+6] |= 0x01
				found = true
			}
		}
		// Central directory header: PK\x01\x02, flags at +8, nameLen at +28, name at +46.
		if i+46+len(nameBytes) <= len(out) && out[i] == 'P' && out[i+1] == 'K' && out[i+2] == 1 && out[i+3] == 2 {
			nLen := int(binary.LittleEndian.Uint16(out[i+28 : i+30]))
			if nLen == len(nameBytes) && bytes.Equal(out[i+46:i+46+nLen], nameBytes) {
				out[i+8] |= 0x01
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("zip entry %q not found when setting encrypted flag", name)
	}
	return out
}

func Gzip(t *testing.T, data []byte, headerName string, modTime time.Time) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	gw.Name = headerName
	gw.ModTime = modTime
	if _, err := gw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func XZ(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	xw, err := xz.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := xw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := xw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func Zstd(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
