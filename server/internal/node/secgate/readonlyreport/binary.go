package readonlyreport

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// binaryIdentity records the executable injected into a reporting channel at
// issue time. Paths keep both the invocation spelling and the symlink-resolved
// target, because Linux reports the resolved /proc/pid/exe and an upgrade may
// replace the symlink target while an older helper is still running.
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
	// Linux reports a deleted executable as "<path> (deleted)" and macOS may
	// still report the original spelling. Keep an already running helper from
	// the deleted old image valid, but only when that path is one recorded at
	// issuance and no file currently exists there.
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
