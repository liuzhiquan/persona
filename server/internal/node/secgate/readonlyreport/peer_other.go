//go:build !linux

package readonlyreport

import "os"

// NodePeer identifies a caller by path: the executable path the kernel
// recorded at exec (macOS: KERN_PROCARGS2) and argv[0] must each name, by the
// file now at that path, the issued or the current binary. macOS checks by
// path, not by the image the process is running.
func NodePeer(execPath func(int) (string, error), argv func(int) ([]string, error)) Peer {
	return Peer{execPath: execPath, argv: argv}
}

// holdImage records the issued binary's identity without keeping it open: the
// path check compares the file now at a path, and an open handle would block
// replacing the binary on Windows.
func holdImage(path string) (*os.File, os.FileInfo) {
	if path == "" {
		return nil, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil
	}
	return nil, info
}
