package cursor

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/usagequota"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
)

// Cursor CLI subscription usage via local `cursor-agent` output (docs/server/usage-windows.md).
//
// Persona never reads ~/.cursor OAuth tokens or makes direct requests to api2.cursor.sh. Instead,
// in a bounded background poll mirroring usagewindows_claude.go, the node invokes the locally
// installed `cursor-agent` CLI without starting any model conversation:
//
//  1. `cursor-agent about --format json` (falling back to plain `cursor-agent about`) for the
//     subscription tier and signed-in email (hashed locally into an opaque SHA-256 account_key).
//  2. A short-lived headless PTY running `cursor-agent --trust` in an empty temp directory that
//     triggers `/usage`, reads the rendered allowance panel (Included, optional Auto / API, and
//     reset date), exits cleanly, and kills its entire process group on completion or timeout.
//
// Polling is debounced by usagequota.ShouldProbeCursor: at most every 5 minutes when Cursor was
// active or a window reset elapsed, 30-minute backoff when a probe fails or returns no windows,
// and no idle wakeup when there is no recent local Cursor activity.

const (
	cursorUsageAboutTimeout  = 15 * time.Second
	cursorUsagePTYTimeout    = 20 * time.Second
	cursorUsageExitGrace     = 500 * time.Millisecond
	cursorActivityMaxDepth   = 3
	cursorActivityMaxEntries = 1024
)

// UsageProbe tracks the last local cursor-agent CLI quota probe state.
type UsageProbe struct {
	at         time.Time
	hasWindows bool
	nextReset  time.Time
	seen       bool
}

// UsageProbeEnv bundles the minimal node-owned callbacks needed by CollectCLIUsage.
type UsageProbeEnv struct {
	home               string
	baseEnv            func() []string
	dirReadable        func(dir string) bool
	runtimeActiveSince func(since time.Time) bool
}

// NewUsageProbeEnv constructs a UsageProbeEnv from narrow node callbacks.
func NewUsageProbeEnv(
	home string,
	baseEnv func() []string,
	dirReadable func(dir string) bool,
	runtimeActiveSince func(since time.Time) bool,
) UsageProbeEnv {
	return UsageProbeEnv{
		home:               home,
		baseEnv:            baseEnv,
		dirReadable:        dirReadable,
		runtimeActiveSince: runtimeActiveSince,
	}
}

var (
	// cursorUsageFindBin locates the local cursor-agent binary; swapped in tests.
	cursorUsageFindBin = defaultFindCursorUsageBin

	// cursorUsageAboutRun executes `cursor-agent about` and returns raw output; swapped in tests.
	cursorUsageAboutRun = defaultRunCursorAbout

	// cursorUsagePTYRun executes the headless PTY `/usage` probe and returns raw output; swapped in tests.
	cursorUsagePTYRun = defaultRunCursorUsagePTY

	// cursorUsageNow provides the current time; swapped in tests.
	cursorUsageNow = time.Now
)

func defaultFindCursorUsageBin() string {
	for _, envKey := range []string{"PERSONA_CURSOR_BIN", "CURSOR_AGENT_BIN"} {
		if p := strings.TrimSpace(os.Getenv(envKey)); p != "" {
			if st, err := os.Stat(p); err == nil && !st.IsDir() && (st.Mode().Perm()&0o111 != 0 || runtime.GOOS == "windows") {
				return p
			}
			if looked, err := exec.LookPath(p); err == nil {
				return looked
			}
		}
	}
	bin := "cursor-agent"
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if p, err := exec.LookPath(bin); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	for _, dir := range []string{
		filepath.Join(home, ".local", "bin"),
		"/opt/homebrew/bin",
		"/usr/local/bin",
	} {
		cand := filepath.Join(dir, bin)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() && (st.Mode().Perm()&0o111 != 0 || runtime.GOOS == "windows") {
			return cand
		}
	}
	return ""
}

func filterUsageEnv(env []string, drop ...string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		skip := false
		for _, d := range drop {
			if strings.EqualFold(key, d) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, kv)
		}
	}
	return out
}

func cursorUsageEnv(baseFn func() []string) []string {
	var base []string
	if baseFn != nil {
		base = baseFn()
	} else {
		base = os.Environ()
	}
	return filterUsageEnv(base, "HERDR_PANE_ID", "HC_TERMINAL_ID", "TMUX_PANE")
}

func killCursorProbeGroupOnCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = osproc.SessionGroupAttr()
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return osproc.StopGroup(cmd.Process.Pid, true)
	}
	cmd.WaitDelay = 2 * time.Second
}

func defaultRunCursorAbout(ctx context.Context, bin string, env []string) ([]byte, error) {
	run := func(args ...string) ([]byte, error) {
		aboutCtx, cancel := context.WithTimeout(ctx, cursorUsageAboutTimeout)
		defer cancel()
		cmd := exec.CommandContext(aboutCtx, bin, args...)
		cmd.Env = env
		killCursorProbeGroupOnCancel(cmd)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		return out.Bytes(), err
	}
	if out, err := run("about", "--format", "json"); err == nil && len(bytes.TrimSpace(out)) > 0 {
		return out, nil
	}
	return run("about")
}

// cursorUsageRoot returns PERSONA_CURSOR_HOME when set, else <home>/.cursor (or "" when home is empty).
func cursorUsageRoot(home string) string {
	if d := strings.TrimSpace(os.Getenv("PERSONA_CURSOR_HOME")); d != "" {
		return d
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".cursor")
}

// dirTreeModifiedAfter checks root and nested entries up to maxDepth levels deep (capped at
// maxEntries visited entries) so writes to nested SQLite/WAL or JSONL transcript files
// (e.g. acp-sessions/<uuid>/store.db-wal, chats/<hash>/<session>/store.db-wal,
// projects/<slug>/agent-transcripts/<uuid>.jsonl) are detected even when the top-level directory
// mtime does not change.
func dirTreeModifiedAfter(root string, since time.Time, maxDepth, maxEntries int) bool {
	if st, err := os.Stat(root); err == nil && st.ModTime().After(since) {
		return true
	}
	type item struct {
		path  string
		depth int
	}
	queue := []item{{path: root, depth: 0}}
	visited := 0
	for len(queue) > 0 && visited < maxEntries {
		cur := queue[0]
		queue = queue[1:]
		entries, err := os.ReadDir(cur.path)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if visited >= maxEntries {
				return false
			}
			visited++
			if e.Type()&os.ModeSymlink != 0 {
				continue
			}
			if info, err := e.Info(); err == nil && info.ModTime().After(since) {
				return true
			}
			if e.IsDir() && cur.depth+1 < maxDepth {
				queue = append(queue, item{
					path:  filepath.Join(cur.path, e.Name()),
					depth: cur.depth + 1,
				})
			}
		}
	}
	return false
}

func cursorConfigPresent(env UsageProbeEnv) (string, bool) {
	root := cursorUsageRoot(env.home)
	if root == "" {
		return "", false
	}
	if env.dirReadable != nil && !env.dirReadable(root) {
		return "", false
	}
	st, err := os.Stat(root)
	if err != nil || !st.IsDir() {
		return "", false
	}
	return root, true
}

func cursorActiveSince(env UsageProbeEnv, root string, since time.Time) bool {
	if env.runtimeActiveSince != nil && env.runtimeActiveSince(since) {
		return true
	}
	if root == "" {
		return false
	}
	for _, sub := range []string{"chats", "projects", "acp-sessions"} {
		if dirTreeModifiedAfter(filepath.Join(root, sub), since, cursorActivityMaxDepth, cursorActivityMaxEntries) {
			return true
		}
	}
	return false
}

func earliestCursorWindowReset(windows []proto.UsageWindow) time.Time {
	var earliest time.Time
	for _, w := range windows {
		if w.ResetsAt == nil || w.ResetsAt.IsZero() {
			continue
		}
		if earliest.IsZero() || w.ResetsAt.Before(earliest) {
			earliest = *w.ResetsAt
		}
	}
	return earliest
}

// CollectCLIUsage probes the local `cursor-agent` CLI outside the node's usageWin lock when due,
// writing any collected account into found and returning the updated probe state.
func CollectCLIUsage(
	ctx context.Context,
	env UsageProbeEnv,
	prev UsageProbe,
	found map[string]proto.UsageNodeAccount,
	manual bool,
) (UsageProbe, bool) {
	if ctx.Err() != nil {
		return prev, false
	}
	root, ok := cursorConfigPresent(env)
	if !ok {
		return prev, false
	}
	bin := cursorUsageFindBin()
	if bin == "" {
		return prev, false
	}
	now := cursorUsageNow().UTC()
	active := prev.seen && cursorActiveSince(env, root, prev.at)
	if !usagequota.ShouldProbeCursor(now, prev.at, prev.hasWindows, prev.nextReset, prev.seen, active, manual) {
		return prev, false
	}

	childEnv := cursorUsageEnv(env.baseEnv)
	var about usagequota.CursorAbout
	if aboutRaw, err := cursorUsageAboutRun(ctx, bin, childEnv); err == nil {
		if parsed, ok := usagequota.ParseCursorAbout(aboutRaw); ok {
			about = parsed
		}
	}
	if ctx.Err() != nil {
		return prev, false
	}

	panelRaw, err := cursorUsagePTYRun(ctx, bin, childEnv)
	if ctx.Err() != nil {
		return prev, false
	}

	// Record finishedAt after the CLI exits so any file timestamps touched by the probe itself
	// never look like new user activity on the next polling round.
	finishedAt := cursorUsageNow().UTC()
	nextProbe := UsageProbe{at: finishedAt, seen: true}
	if err != nil {
		return nextProbe, true
	}

	acct, ok := usagequota.ParseCursorUsagePanel(panelRaw, about, finishedAt)
	if !ok || len(acct.Windows) == 0 {
		return nextProbe, true
	}
	acctKey := usagequota.CursorAccountKey(about.Email())
	sourceSuffix := "default"
	if acctKey != "" {
		sourceSuffix = acctKey[:16]
	}
	source := usagequota.CursorUsagePrefix + sourceSuffix
	found[source] = proto.UsageNodeAccount{
		UsageAccount: acct,
		AccountKey:   acctKey,
		SourceKey:    source,
	}
	nextProbe.hasWindows = true
	nextProbe.nextReset = earliestCursorWindowReset(acct.Windows)
	return nextProbe, true
}
