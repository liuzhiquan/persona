package webasset

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/nwverse/persona/server/internal/lazyre"
)

var LocalShellID = lazyre.New(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// OpenLocalShell opens a verified local shell's index and filesystem under dir/shells.
func OpenLocalShell(dir, id string) (fs.FS, func() error, bool) {
	if !LocalShellID.MatchString(id) {
		return nil, nil, false
	}
	shells, err := os.OpenRoot(filepath.Join(dir, "shells"))
	if err != nil {
		return nil, nil, false
	}
	defer shells.Close()
	root, err := shells.OpenRoot(id)
	if err != nil {
		return nil, nil, false
	}
	if st, err := root.Stat("index.html"); err != nil || !st.Mode().IsRegular() {
		root.Close()
		return nil, nil, false
	}
	return root.FS(), root.Close, true
}
