package archive

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"testing"
)

func TestStoredZipSeekReadsOnlyPrefix(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "*.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "data", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.Repeat([]byte("0123456789"), 100000)
	if _, err := w.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	s, err := openZipEntryStream(f, f.Name(), "rev", st.Size(), "data")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// A linear skip would exhaust this reader before reaching the requested offset.
	prefix := &io.LimitedReader{R: s.reader, N: sniffBytes}
	s.reader = prefix
	offset := len(body) - 17
	if err := s.SkipTo(int64(offset)); err != nil {
		t.Fatal(err)
	}
	got, eof, err := s.readChunk(32)
	if err != nil || !eof || prefix.N != 0 || !bytes.Equal(got, body[offset:]) {
		t.Fatalf("tail %q, eof %t, remaining prefix %d, error %v", got, eof, prefix.N, err)
	}
}
