package knowledge

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/kb"
)

// Background knowledge work shares one small machine with the foreground: a full file scan, index build and several
// model/IO lanes can turn a busy disk or a saturated foreground pool into long interactive reads. The gate below is
// the one place that decides when those jobs start. It uses only generic host signals: foreground pool waiting, IO
// pressure (Linux PSI when the kernel provides it), load average, recent KB reads and active searches. A high sample
// holds the restricted mode for a short while; normal concurrency returns only after every signal has been quiet for
// kbPressureRecoverAfter, so a flapping metric cannot oscillate the lanes.

const (
	kbPressureSampleEvery  = 5 * time.Second
	kbPressureHold         = 30 * time.Second
	kbPressureRecoverAfter = 2 * time.Minute
	kbForegroundQuiet      = 90 * time.Second
	kbBackgroundPoll       = 250 * time.Millisecond

	// kbHeavyLaneNormal is the global number of archive/topics/organize/titles/minutes/recap runs at once. Five
	// always-on lanes and the optional organize lane used to start together; two keeps their model work moving
	// without several full directory and metadata scans competing for one disk.
	kbHeavyLaneNormal = 2
	kbHeavyLaneBusy   = 1
	// kbIndexEveryBusy stretches the periodic full stat scan while the machine is restricted. A first build or a
	// wanted purge does not wait for this interval, but it still waits for a currently quiet moment.
	kbIndexEveryBusy = 15 * time.Minute

	kbIOFull10High = 10.0
	kbIOSome10High = 50.0
)

// kbResourceSample is one reading of the shared base. Zero values mean the platform does not expose that signal.
type kbResourceSample struct {
	fgWaiting  int64
	fgAcquired int32
	fgMax      int32
	ioSome10   float64
	ioFull10   float64
	load1      float64
	cores      int
}

// high reports a sample that should restrict new background work. Any current foreground pool waiter is enough: the
// foreground pool is the one interactive calls use. IO PSI full means all tasks on the machine are stalled on IO;
// some is broader and gets a higher threshold. Load average covers platforms without PSI.
func (s kbResourceSample) high() bool {
	if s.fgWaiting > 0 {
		return true
	}
	if s.fgMax > 0 && s.fgAcquired >= s.fgMax {
		return true
	}
	if s.ioFull10 >= kbIOFull10High || s.ioSome10 >= kbIOSome10High {
		return true
	}
	if s.load1 > 0 && s.cores > 0 && s.load1 >= float64(s.cores)*1.5 {
		return true
	}
	return false
}

// kbPressurePolicy is the gate's decision for one round.
type kbPressurePolicy struct {
	interactive bool          // a KB read or search happened recently
	pressured   bool          // a high resource sample is still held
	restricted  bool          // busy, or still inside the stable-quiet recovery window
	heavyLimit  int           // maximum heavy lanes running at once
	indexEvery  time.Duration // periodic full-scan interval
	yieldIndex  bool          // an index run must not start or continue now
	reason      string        // sanitized reason for a state-change log
}

// kbPressureGate owns the hysteresis state. Its zero value is usable; tests call observe with synthetic samples and
// pass their own decision time to policy/evaluateLocked.
type kbPressureGate struct {
	mu sync.Mutex

	sample func() kbResourceSample

	sampledAt  time.Time
	last       kbResourceSample
	sampleSeq  uint64
	appliedSeq uint64

	highUntil       time.Time
	restricted      bool
	quietSince      time.Time
	lastForeground  time.Time
	lastLoggedState bool // the last restricted state written to the log
}

// noteInteraction records a foreground KB read. It is deliberately separate from the resource sample so a search
// arriving between samples makes the next lane decision immediately.
func (g *kbPressureGate) noteInteraction(now time.Time) {
	g.mu.Lock()
	g.lastForeground = now
	g.restricted = true
	g.quietSince = time.Time{}
	g.mu.Unlock()
}

func (g *kbPressureGate) policy(now time.Time, lastSearch time.Time) kbPressurePolicy {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sample != nil && (g.sampledAt.IsZero() || now.Sub(g.sampledAt) >= kbPressureSampleEvery) {
		g.last = g.sample()
		g.sampleSeq++
		g.sampledAt = now
	}
	return g.evaluateLocked(now, lastSearch)
}

// observe applies one synthetic resource sample. Tests use it instead of mutating last directly.
func (g *kbPressureGate) observe(now time.Time, s kbResourceSample) kbPressurePolicy {
	g.last = s
	g.sampleSeq++
	return g.evaluateLocked(now, time.Time{})
}

// evaluateLocked applies hysteresis to the latest sample. Tests call observe with synthetic samples.
func (g *kbPressureGate) evaluateLocked(now time.Time, lastSearch time.Time) kbPressurePolicy {
	if g.sampleSeq != g.appliedSeq {
		g.appliedSeq = g.sampleSeq
		if g.last.high() {
			g.highUntil = now.Add(kbPressureHold)
			g.restricted = true
			g.quietSince = time.Time{}
		}
	}
	pressured := now.Before(g.highUntil)
	recentSearch := !lastSearch.IsZero() && now.Sub(lastSearch) < kbForegroundQuiet
	interactive := recentSearch || !g.lastForeground.IsZero() && now.Sub(g.lastForeground) < kbForegroundQuiet
	if interactive {
		g.restricted = true
		g.quietSince = time.Time{}
	}
	busy := pressured || interactive
	if !busy && g.restricted {
		if g.quietSince.IsZero() {
			g.quietSince = now
		}
		if now.Sub(g.quietSince) >= kbPressureRecoverAfter {
			g.restricted = false
			g.quietSince = time.Time{}
		}
	}
	p := kbPressurePolicy{
		interactive: interactive,
		pressured:   pressured,
		restricted:  g.restricted,
		heavyLimit:  kbHeavyLaneNormal,
		indexEvery:  kbIndexEvery,
		yieldIndex:  busy,
	}
	if g.restricted {
		p.heavyLimit = kbHeavyLaneBusy
		p.indexEvery = kbIndexEveryBusy
	}
	switch {
	case pressured && interactive:
		p.reason = "foreground activity and host resource pressure"
	case pressured:
		p.reason = "host resource pressure"
	case interactive:
		p.reason = "recent foreground knowledge reads"
	}
	return p
}

// logTransition says once when background work starts yielding and once when normal concurrency returns.
func (g *kbPressureGate) logTransition(logf func(string, ...any), p kbPressurePolicy) {
	g.mu.Lock()
	changed := p.restricted != g.lastLoggedState
	g.lastLoggedState = p.restricted
	g.mu.Unlock()
	if !changed || logf == nil {
		return
	}
	if p.restricted {
		logf("kb: background scans and heavy lanes yield: %s", p.reason)
	} else {
		logf("kb: background scans and heavy lanes resume normal concurrency after a quiet period")
	}
}

// readKBResources reads the foreground pool and the portable host pressure files. It never logs values that could
// identify a machine; only the boolean decision and a coarse reason reach the KB log.
func (c *Component) readKBResources() kbResourceSample {
	var s kbResourceSample
	if st := c.host.Store(); st != nil {
		if reader, ok := st.(interface{ PoolStats() db.PoolStatsReport }); ok {
			for _, p := range reader.PoolStats().Pools {
				if p.Role != db.PoolForeground.String() && p.Role != "" {
					continue
				}
				s.fgWaiting += p.Waiting
				s.fgAcquired += p.Acquired
				s.fgMax += p.MaxConns
			}
		}
	}
	s.ioSome10, s.ioFull10 = readKBPSI("/proc/pressure/io")
	if raw, err := os.ReadFile("/proc/loadavg"); err == nil {
		if fields := strings.Fields(string(raw)); len(fields) > 0 {
			s.load1, _ = strconv.ParseFloat(fields[0], 64)
		}
	}
	s.cores = runtime.GOMAXPROCS(0)
	return s
}

// readKBPSI parses the "some avg10=…" and "full avg10=…" lines. Missing files and malformed values are zero: the
// other signals still apply.
func readKBPSI(path string) (some, full float64) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		kind, rest, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		for _, field := range strings.Fields(rest) {
			name, value, ok := strings.Cut(field, "=")
			if !ok || name != "avg10" {
				continue
			}
			n, err := strconv.ParseFloat(value, 64)
			if err != nil {
				continue
			}
			switch kind {
			case "some":
				some = n
			case "full":
				full = n
			}
		}
	}
	return some, full
}

// kbPolicy returns the current decision for e. e may be nil in scheduler tests.
func (c *Component) kbPolicy(e *kb.Engine) kbPressurePolicy {
	var last time.Time
	if e != nil {
		last = e.LastSearchAt()
	}
	p := c.kbPressure.policy(time.Now(), last)
	var logf func(string, ...any)
	if c.host != nil {
		logf = c.host.Logf
	}
	c.kbPressure.logTransition(logf, p)
	return p
}

// waitForKBBackground blocks an index run while a search is active or the base is under pressure. It is called only at
// safe boundaries where the update holds no index lock. ctx is the manager's run context, so shutdown always wins.
func (c *Component) waitForKBBackground(ctx context.Context, e *kb.Engine) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		p := c.kbPolicy(e)
		if !p.yieldIndex && !e.SearchActive() {
			return nil
		}
		t := time.NewTimer(kbBackgroundPoll)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}
