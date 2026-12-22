package readonlyreport

import "os"

// Peer reads, for a local socket caller's pid, what PeerTrusted checks: the
// program it runs and its arguments. NodePeer builds the platform's Peer.
type Peer struct {
	// image returns the file the process is running, as the kernel holds it.
	// Where it is set (Linux) it is the only identity checked, compared by
	// device and inode with the issued and current binaries; no path is used.
	image func(pid int) (os.FileInfo, error)
	// execPath returns the executable path the kernel recorded at exec. Where
	// image is unset (macOS) the caller is checked by path: the file now at
	// that path, and at argv[0], must be an allowed binary.
	execPath func(pid int) (string, error)
	argv     func(pid int) ([]string, error)
}
