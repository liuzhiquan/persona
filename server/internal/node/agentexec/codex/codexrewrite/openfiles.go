package codexrewrite

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ScanOpenRollouts returns open rollout file paths keyed by PID and whether
// every requested process could be read. On Windows it delegates to windowsScan.
func ScanOpenRollouts(pids []int, windowsScan func() (map[int][]string, bool)) (map[int][]string, bool) {
	if runtime.GOOS == "windows" {
		if windowsScan == nil {
			return map[int][]string{}, false
		}
		return windowsScan()
	}
	out := map[int][]string{}
	var ids []string
	for _, pid := range pids {
		if pid > 0 {
			ids = append(ids, strconv.Itoa(pid))
		}
	}
	if len(ids) == 0 {
		return out, true
	}
	if runtime.GOOS == "linux" {
		ok := true
		for _, pid := range ids {
			entries, err := os.ReadDir("/proc/" + pid + "/fd")
			if err != nil && !os.IsNotExist(err) {
				ok = false
			}
			for _, e := range entries {
				path, err := os.Readlink("/proc/" + pid + "/fd/" + e.Name())
				path = strings.TrimSuffix(path, " (deleted)")
				if err == nil && RolloutID(path) != "" {
					id, _ := strconv.Atoi(pid)
					out[id] = append(out[id], path)
				} else if err != nil && !os.IsNotExist(err) {
					ok = false
				}
			}
		}
		return out, ok
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "lsof", "-a", "-p", strings.Join(ids, ","), "-Fn")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	pid := 0
	seen := map[int]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "p") {
			pid, _ = strconv.Atoi(line[1:])
			if pid > 0 {
				seen[pid] = true
			}
		}
		if pid > 0 && strings.HasPrefix(line, "n") {
			path := line[1:]
			if filepath.IsAbs(path) && RolloutID(path) != "" {
				out[pid] = append(out[pid], path)
			}
		}
	}
	exitCode := 0
	if err != nil {
		exitCode = -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			exitCode = ee.ExitCode()
		}
	}
	return out, lsofBatchComplete(ctx.Err(), exitCode, stderr.Bytes(), seen, ids, processAlive)
}

// lsofBatchComplete keeps a batch complete when its only failure is a PID that
// exited between process discovery and lsof. A live PID omitted from lsof, or
// any diagnostic output, remains an unknown writer state.
func lsofBatchComplete(ctxErr error, exitCode int, stderr []byte, seen map[int]bool, ids []string, alive func(int) bool) bool {
	if ctxErr != nil || exitCode == 0 {
		return ctxErr == nil
	}
	if exitCode != 1 {
		return false
	}
	if len(stderr) > 0 {
		return false
	}
	for _, raw := range ids {
		pid, _ := strconv.Atoi(raw)
		if !seen[pid] && alive(pid) {
			return false
		}
	}
	return true
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

// CollectOpenThreads returns the set of Codex thread UUIDs held open under home
// by pids and whether at least one process's open files could be inspected.
func CollectOpenThreads(pids []int, home string, windowsScan func() (map[int][]string, bool)) (map[string]bool, bool) {
	if len(pids) == 0 || home == "" {
		return nil, false
	}
	if ids, ok := OpenThreadIDs(pids, home); ok {
		return ids, true
	}
	if runtime.GOOS == "linux" {
		return nil, false
	}
	files, ok := ScanOpenRollouts(pids, windowsScan)
	homes := normalizedHomesFor(home)
	var out map[string]bool
	for _, list := range files {
		for _, p := range list {
			if !pathWithinAny(p, homes) {
				continue
			}
			if fid := RolloutID(p); fid != "" {
				if out == nil {
					out = map[string]bool{}
				}
				out[fid] = true
			}
		}
	}
	return out, ok
}

func normalizedHomesFor(home string) []string {
	clean := filepath.Clean(home)
	homes := []string{clean}
	if real, err := filepath.EvalSymlinks(clean); err == nil && real != clean {
		homes = append(homes, real)
	}
	return homes
}

func pathWithinAny(path string, homes []string) bool {
	return pathWithinAnyForOS(path, homes, runtime.GOOS)
}

func pathWithinAnyForOS(path string, homes []string, goos string) bool {
	clean, sep := normalizePathForOS(path, goos)
	for _, h := range homes {
		hc, _ := normalizePathForOS(h, goos)
		if hc == "" {
			continue
		}
		if clean == hc {
			return true
		}
		prefix := hc
		if !strings.HasSuffix(prefix, sep) {
			prefix += sep
		}
		if strings.HasPrefix(clean, prefix) {
			return true
		}
	}
	return false
}

func normalizePathForOS(p, goos string) (string, string) {
	if goos == "windows" {
		s := strings.ReplaceAll(p, "/", `\`)
		unc := false
		if len(s) >= 8 && strings.EqualFold(s[:8], `\\?\UNC\`) {
			s, unc = s[8:], true
		} else {
			s = strings.TrimPrefix(s, `\\?\`)
			if strings.HasPrefix(s, `\\`) {
				s, unc = strings.TrimLeft(s, `\`), true
			}
		}
		for strings.Contains(s, `\\`) {
			s = strings.ReplaceAll(s, `\\`, `\`)
		}
		if unc {
			s = `\\` + s
		}
		if len(s) > 3 {
			s = strings.TrimRight(s, `\`)
		}
		return strings.ToLower(s), `\`
	}
	return filepath.Clean(p), string(filepath.Separator)
}
