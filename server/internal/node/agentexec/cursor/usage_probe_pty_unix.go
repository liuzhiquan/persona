//go:build !windows

package cursor

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/nwverse/persona/server/internal/node/agentexec/usagequota"
)

// defaultRunCursorUsagePTY launches a short-lived headless PTY running `cursor-agent --trust` in
// an empty temporary directory, triggers `/usage`, captures the rendered allowance panel without
// sending any model prompt, and terminates the entire process group before returning.
func defaultRunCursorUsagePTY(ctx context.Context, bin string, env []string) ([]byte, error) {
	ptyCtx, cancel := context.WithTimeout(ctx, cursorUsagePTYTimeout)
	defer cancel()

	tmp, err := os.MkdirTemp("", "persona-cursor-usage-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)

	cmd := exec.Command(bin, "--trust")
	cmd.Dir = tmp
	cmd.Env = append(env, "TERM=xterm-256color")

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 40, Cols: 120})
	if err != nil {
		return nil, err
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	cleanup := func() {
		// Try graceful close first (Escape closes modal, Ctrl-C twice exits CLI).
		_, _ = ptmx.Write([]byte("\x1b\x03\x03"))
		select {
		case <-waitDone:
		case <-time.After(cursorUsageExitGrace):
			if pid > 1 {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			select {
			case <-waitDone:
			case <-time.After(time.Second):
			}
		}
		_ = ptmx.Close()
	}
	defer cleanup()

	chunks := make(chan []byte, 32)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		tmpBuf := make([]byte, 8192)
		for {
			n, rerr := ptmx.Read(tmpBuf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, tmpBuf[:n])
				select {
				case chunks <- cp:
				case <-ptyCtx.Done():
					return
				}
			}
			if rerr != nil {
				return
			}
		}
	}()

	var buf bytes.Buffer
	step := 0
	started := time.Now()
	var sentUsageAt, sentEnterAt, panelReadyAt time.Time
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()

	for {
		select {
		case <-ptyCtx.Done():
			return buf.Bytes(), ptyCtx.Err()
		case <-readDone:
			return buf.Bytes(), nil
		case c := <-chunks:
			buf.Write(c)
			if step >= 2 && panelReadyAt.IsZero() && usagequota.HasCursorUsagePanelOutput(buf.Bytes()) {
				panelReadyAt = time.Now()
			}
		case now := <-tick.C:
			cleaned := usagequota.CleanCursorTerminalOutput(buf.Bytes())
			lower := strings.ToLower(cleaned)
			switch step {
			case 0:
				if strings.Contains(lower, "plan, search") || strings.Contains(lower, "cursor agent") && now.Sub(started) >= time.Second || now.Sub(started) >= 3500*time.Millisecond {
					_, _ = ptmx.Write([]byte("/usage"))
					step = 1
					sentUsageAt = now
				}
			case 1:
				if strings.Contains(lower, "show plan") || now.Sub(sentUsageAt) >= 800*time.Millisecond {
					_, _ = ptmx.Write([]byte("\r"))
					step = 2
					sentEnterAt = now
				}
			case 2:
				if panelReadyAt.IsZero() && now.Sub(sentEnterAt) >= 900*time.Millisecond && !strings.Contains(lower, "loading usage") {
					_, _ = ptmx.Write([]byte("\r"))
					step = 3
				}
			}
			if !panelReadyAt.IsZero() && now.Sub(panelReadyAt) >= 350*time.Millisecond {
				return buf.Bytes(), nil
			}
		}
	}
}
