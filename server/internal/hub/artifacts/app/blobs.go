package artifactapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
	"github.com/nwverse/persona/server/internal/rpc"
)

// BlobQuota records a content-addressed blob in the hub-wide quota table before its bytes reach disk or memory.
type BlobQuota interface {
	UpsertArtifactBlobWithQuota(ctx context.Context, sha256Hex string, size int64, maxTotalHubBytes int64, now time.Time) error
}

// Blobs stores published-file bytes. With an empty data directory it keeps them in memory for tests; otherwise it
// writes atomically under <dir>/artifacts/blobs/<prefix>/<sha256>.
type Blobs struct {
	mu  sync.RWMutex
	mem map[string][]byte
}

func blobPath(dir, sha string) (string, error) {
	if !artifactrules.ValidSHA256Hex(sha) {
		return "", errors.New("invalid blob sha256")
	}
	if dir == "" {
		return "", nil
	}
	return filepath.Join(dir, "artifacts", "blobs", sha[:2], sha), nil
}

func (b *Blobs) Exists(dir, sha string) bool {
	if !artifactrules.ValidSHA256Hex(sha) {
		return false
	}
	if dir == "" {
		b.mu.RLock()
		_, ok := b.mem[sha]
		b.mu.RUnlock()
		return ok
	}
	p, err := blobPath(dir, sha)
	if err != nil || p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func (b *Blobs) Put(ctx context.Context, dir string, quota BlobQuota, data []byte, maxTotalHubBytes int64, now time.Time) (string, error) {
	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])
	if quota != nil {
		if err := quota.UpsertArtifactBlobWithQuota(ctx, shaHex, int64(len(data)), maxTotalHubBytes, now); err != nil {
			return "", err
		}
	}
	if dir == "" {
		b.mu.Lock()
		if b.mem == nil {
			b.mem = map[string][]byte{}
		}
		cp := make([]byte, len(data))
		copy(cp, data)
		b.mem[shaHex] = cp
		b.mu.Unlock()
		return shaHex, nil
	}
	dst, err := blobPath(dir, shaHex)
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(dst); err == nil && st.Mode().IsRegular() && st.Size() == int64(len(data)) {
		return shaHex, nil
	}
	tmpDir := filepath.Join(dir, "artifacts", "tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(tmpDir, "blob-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	return shaHex, nil
}

func (b *Blobs) Read(dir, sha string) ([]byte, error) {
	if !artifactrules.ValidSHA256Hex(sha) {
		return nil, os.ErrNotExist
	}
	if dir == "" {
		b.mu.RLock()
		data, ok := b.mem[sha]
		b.mu.RUnlock()
		if !ok {
			return nil, os.ErrNotExist
		}
		return data, nil
	}
	p, err := blobPath(dir, sha)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

func (b *Blobs) Remove(dir, sha string) {
	if !artifactrules.ValidSHA256Hex(sha) {
		return
	}
	if dir == "" {
		b.mu.Lock()
		delete(b.mem, sha)
		b.mu.Unlock()
		return
	}
	if p, err := blobPath(dir, sha); err == nil && p != "" {
		_ = os.Remove(p)
	}
}

type chunkUpload struct {
	totalBytes int64
	received   int64
	tmpPath    string
	buf        []byte
	updatedAt  time.Time
}

// Uploads tracks in-progress chunked bus blob uploads keyed by stored manager and content hash.
type Uploads struct {
	mu sync.Mutex
	m  map[string]*chunkUpload
}

// PutChunk validates and appends one chunk, persisting the completed blob through Blobs.
func (u *Uploads) PutChunk(ctx context.Context, blobs *Blobs, dir string, quota BlobQuota, scope string, p assistantwire.ArtifactBlobPutParams,
	maxFileBytes, maxTotalHubBytes int64, now time.Time,
) (assistantwire.ArtifactBlobPutResult, error) {
	if !artifactrules.ValidSHA256Hex(p.SHA256) {
		return assistantwire.ArtifactBlobPutResult{}, &rpc.Error{Code: "invalid_request", Message: "invalid sha256"}
	}
	if p.TotalBytes < 0 || p.TotalBytes > maxFileBytes {
		return assistantwire.ArtifactBlobPutResult{}, &rpc.Error{Code: "file_too_large", Message: "blob exceeds max_file_bytes"}
	}
	if p.Offset < 0 || p.Offset+int64(len(p.Data)) > p.TotalBytes {
		return assistantwire.ArtifactBlobPutResult{}, &rpc.Error{Code: "invalid_request", Message: "chunk exceeds declared total_bytes"}
	}
	key := scope + ":" + p.SHA256
	u.mu.Lock()
	if u.m == nil {
		u.m = map[string]*chunkUpload{}
	}
	up := u.m[key]
	if p.Offset == 0 {
		up = &chunkUpload{totalBytes: p.TotalBytes, buf: make([]byte, 0, p.TotalBytes), updatedAt: now}
		u.m[key] = up
	}
	if up == nil || up.totalBytes != p.TotalBytes || up.received != p.Offset {
		u.mu.Unlock()
		return assistantwire.ArtifactBlobPutResult{}, &rpc.Error{Code: "invalid_request", Message: "out-of-order chunk upload"}
	}
	up.buf = append(up.buf, p.Data...)
	up.received += int64(len(p.Data))
	up.updatedAt = now
	received := up.received
	done := p.Done || received == up.totalBytes
	var full []byte
	if done {
		if received != up.totalBytes {
			u.mu.Unlock()
			return assistantwire.ArtifactBlobPutResult{}, &rpc.Error{Code: "invalid_request", Message: "incomplete blob upload"}
		}
		full = up.buf
		delete(u.m, key)
	}
	u.mu.Unlock()

	if !done {
		return assistantwire.ArtifactBlobPutResult{SHA256: p.SHA256, SizeBytes: received, Complete: false}, nil
	}
	sum := sha256.Sum256(full)
	if hex.EncodeToString(sum[:]) != p.SHA256 {
		return assistantwire.ArtifactBlobPutResult{}, &rpc.Error{Code: "checksum_mismatch", Message: "uploaded blob sha256 mismatch"}
	}
	if _, err := blobs.Put(ctx, dir, quota, full, maxTotalHubBytes, now); err != nil {
		if errors.Is(err, db.ErrArtifactQuotaExceeded) {
			return assistantwire.ArtifactBlobPutResult{}, &rpc.Error{Code: "quota_exceeded", Message: "published pages storage quota exceeded"}
		}
		return assistantwire.ArtifactBlobPutResult{}, err
	}
	return assistantwire.ArtifactBlobPutResult{SHA256: p.SHA256, SizeBytes: int64(len(full)), Complete: true}, nil
}

func (u *Uploads) Prune(now time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for k, up := range u.m {
		if now.Sub(up.updatedAt) > 15*time.Minute {
			if up.tmpPath != "" {
				_ = os.Remove(up.tmpPath)
			}
			delete(u.m, k)
		}
	}
}
