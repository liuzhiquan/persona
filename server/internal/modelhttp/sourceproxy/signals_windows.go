//go:build windows

package sourceproxy

import "os"

func forwardedSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}

func exitCodeFromState(ps *os.ProcessState) int {
	if ps == nil {
		return 1
	}
	return ps.ExitCode()
}
