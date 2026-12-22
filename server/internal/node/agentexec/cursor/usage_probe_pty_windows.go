//go:build windows

package cursor

import (
	"context"
	"errors"
)

var errCursorUsagePTYUnsupported = errors.New("cursor CLI PTY usage probe is not supported on Windows")

func defaultRunCursorUsagePTY(_ context.Context, _ string, _ []string) ([]byte, error) {
	return nil, errCursorUsagePTYUnsupported
}
