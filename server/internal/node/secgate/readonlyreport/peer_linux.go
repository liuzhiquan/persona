//go:build linux

package readonlyreport

import (
	"os"
	"strconv"
)

// NodePeer identifies a caller by the file its process is running:
// /proc/<pid>/exe, followed by stat, reaches that file even after its path was
// removed or names another file. execPath is not consulted on Linux.
func NodePeer(_ func(int) (string, error), argv func(int) ([]string, error)) Peer {
	return Peer{image: runningImage, argv: argv}
}

func runningImage(pid int) (os.FileInfo, error) {
	return os.Stat("/proc/" + strconv.Itoa(pid) + "/exe")
}

// holdImage opens the issued binary so its device and inode cannot pass to
// another file while the Registry keeps it; the identity is the open file's.
func holdImage(path string) (*os.File, os.FileInfo) {
	if path == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil
	}
	return file, info
}
