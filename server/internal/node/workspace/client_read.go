package workspace

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// ReadMissing is the error of a method that reads what a client asked for (file.read, file.chunk, thumbnails, the
// listings, the Files page's reads) as it goes back to the hub: when that path, or a folder above it, is not there,
// proto.CodeNotFound with the same words, which the hub answers as 404 not_found and the apps show as a file that is
// gone, not as a service that failed (#18227). Any other error is err.
func ReadMissing(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return &rpc.Error{Code: proto.CodeNotFound, Message: err.Error()}
	}
	return err
}

// maxReadRoots is how many folders one read may be confined to (InsideVisible).
const maxReadRoots = 8

// InsideVisible reports whether a client may read path (absolute and clean, links not followed) when it confines the
// read to roots (file/download's within, docs/protocol/protocol.md): path lies below one of roots, and the file it
// names with links followed (real) lies below one of roots with links followed, each with no folder or file name
// below that root starting with a dot, and the real file keeps path's extension. No roots: nothing is confined
// (true). A root that is not absolute, more than maxReadRoots, or a path real cannot follow: false.
func InsideVisible(path string, roots []string, real func(string) (string, error)) bool {
	if len(roots) == 0 {
		return true
	}
	if len(roots) > maxReadRoots || !filepath.IsAbs(path) {
		return false
	}
	file, err := real(path)
	if err != nil || !strings.EqualFold(filepath.Ext(path), filepath.Ext(file)) {
		return false
	}
	asked, followed := false, false
	for _, root := range roots {
		if !filepath.IsAbs(root) {
			return false
		}
		root = filepath.Clean(root)
		asked = asked || visibleBelow(root, path)
		if realRoot, err := real(root); err == nil {
			followed = followed || visibleBelow(realRoot, file)
		}
	}
	return asked && followed
}

// visibleBelow reports whether p lies below dir with no name on the way there, p's own included, starting with a
// dot (so no "..", no .git, no .env).
func visibleBelow(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == "." {
		return false
	}
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		if name == "" || strings.HasPrefix(name, ".") {
			return false
		}
	}
	return true
}
