package workspace

import (
	"errors"
	"io/fs"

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
