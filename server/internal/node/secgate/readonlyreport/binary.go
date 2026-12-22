package readonlyreport

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// binaryIdentity records the executable injected into a reporting channel at
// issue time. info is the file's identity (device and inode); it is all that
// the running-image check (Linux) compares. paths serve only the path check
// (macOS): they keep both the invocation spelling and the symlink-resolved
// target, because the kernel may report either and an upgrade may replace the
// symlink target while an older helper is still running.
type binaryIdentity struct {
	paths []string
	info  os.FileInfo
}

func identifyBinary(path string) binaryIdentity {
	if path == "" {
		return binaryIdentity{}
	}
	id := binaryIdentity{}
	add := func(p string) {
		if p == "" {
			return
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		p = filepath.Clean(p)
		for _, have := range id.paths {
			if have == p {
				return
			}
		}
		id.paths = append(id.paths, p)
	}
	add(path)
	if target, err := os.Readlink(path); err == nil {
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		add(target)
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		add(resolved)
	}
	if fi, err := os.Stat(path); err == nil {
		id.info = fi
	}
	return id
}

// sameImage reports whether image, the file a process is running, is this
// binary by file identity. No path is consulted.
func (b binaryIdentity) sameImage(image os.FileInfo) bool {
	return b.info != nil && image != nil && os.SameFile(b.info, image)
}

// matches is the path check (macOS): path, as the kernel recorded it at exec,
// must now hold this binary by file identity. It looks at the file at that path
// today, not at the image the process is running.
func (b binaryIdentity) matches(path string) bool {
	if path == "" || b.info == nil {
		return false
	}
	raw, stripped := path, strings.TrimSuffix(path, " (deleted)")
	exists := false
	for _, candidate := range []string{raw, stripped} {
		fi, err := os.Stat(candidate)
		if err == nil {
			exists = true
			if os.SameFile(b.info, fi) {
				return true
			}
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	if exists {
		return false // a different image now occupies the path
	}
	// macOS may still report the original spelling of a deleted executable.
	// Keep an already running helper from the deleted old image valid, but only
	// when that path is one recorded at issuance and no file currently exists
	// there.
	return b.recorded(cleanAbs(stripped))
}

func (b binaryIdentity) recorded(path string) bool {
	for _, stored := range b.paths {
		if path == stored {
			return true
		}
	}
	return false
}

func cleanAbs(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return filepath.Clean(path)
}

// heldImage is an issued binary the Registry keeps open (see holdImage).
type heldImage struct {
	file *os.File
	info os.FileInfo
}

// keepLocked returns the issued binary's identity for a new grant. Where
// holdImage opened the file, the Registry keeps one open handle per distinct
// image until RevokeAll, so the recorded device and inode stay this file's for
// as long as a grant may name them.
func (r *Registry) keepLocked(file *os.File, info os.FileInfo) os.FileInfo {
	if file == nil {
		return info
	}
	for _, held := range r.held {
		if os.SameFile(held.info, info) {
			_ = file.Close()
			return held.info
		}
	}
	r.held = append(r.held, heldImage{file: file, info: info})
	return info
}

func (r *Registry) releaseHeldLocked() {
	for _, held := range r.held {
		_ = held.file.Close()
	}
	r.held = nil
}
