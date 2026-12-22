package kbhistory

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// PressureLevel is the graded infrastructure backpressure tier for cooperative
// background yielding. Infrastructure pressure never stops the import
// permanently; it only stretches pacing (L1) or yields in bounded cancellable
// steps until host pressure recovers (L2).
type PressureLevel int

const (
	PressureL0 PressureLevel = 0 // Normal / low pressure: proceed at profile pace.
	PressureL1 PressureLevel = 1 // Mild-to-moderate pressure: stretch request and batch gaps gently.
	PressureL2 PressureLevel = 2 // High pressure or busy foreground: bounded cancellable yield window.
)

func (l PressureLevel) String() string {
	switch l {
	case PressureL1:
		return "L1"
	case PressureL2:
		return "L2"
	default:
		return "L0"
	}
}

// PressureSnapshot carries real infrastructure pressure indicators from the host
// (database foreground pool contention, interactive foreground request count)
// and/or local OS probes (Linux PSI IO/CPU stall averages and load average).
// Request latency from a single slow route is intentionally never included.
type PressureSnapshot struct {
	DBForegroundWaiting     int64   // acquires currently waiting on the foreground DB pool
	DBForegroundUtilization int     // 0-100 percentage of foreground DB pool acquired
	DBPoolSaturatedDelta    int64   // newly observed pool saturation events since previous sample
	DBLockContentionDelta   int64   // newly observed Postgres 55P03 lock-not-available events since previous sample
	ForegroundActive        int64   // active interactive foreground requests
	IOFullAvg10             float64 // Linux /proc/pressure/io full avg10 percentage (0-100)
	IOSomeAvg10             float64 // Linux /proc/pressure/io some avg10 percentage (0-100)
	CPUSomeAvg10            float64 // Linux /proc/pressure/cpu some avg10 percentage (0-100)
	LoadPerCPU              float64 // 1-minute load average divided by CPU count
}

// PressureProvider is an optional Host capability returning live infrastructure
// pressure indicators. Hosts that do not implement it degrade safely to local
// OS probing when available, or L0 when unavailable.
type PressureProvider interface {
	PressureSnapshot(ctx context.Context) PressureSnapshot
}

// ProbeSystemPressure reads lightweight local OS pressure indicators from Linux
// procfs (/proc/pressure/io, /proc/pressure/cpu, /proc/loadavg). Missing or
// unreadable files degrade cleanly to zero (L0) on non-Linux or restricted hosts.
func ProbeSystemPressure(_ context.Context) PressureSnapshot {
	return probeSystemPressureFiles("/proc/pressure/io", "/proc/pressure/cpu", "/proc/loadavg", max(runtime.NumCPU(), 1))
}

func probeSystemPressureFiles(ioPath, cpuPath, loadPath string, numCPU int) PressureSnapshot {
	var snap PressureSnapshot
	if raw, err := os.ReadFile(ioPath); err == nil {
		snap.IOSomeAvg10, snap.IOFullAvg10 = parsePSIAvg10(raw)
	}
	if raw, err := os.ReadFile(cpuPath); err == nil {
		snap.CPUSomeAvg10, _ = parsePSIAvg10(raw)
	}
	if raw, err := os.ReadFile(loadPath); err == nil {
		if load1, ok := parseLoadAvg1(raw); ok && numCPU > 0 {
			snap.LoadPerCPU = load1 / float64(numCPU)
		}
	}
	return snap
}

// parsePSIAvg10 extracts the avg10 percentages from a Linux /proc/pressure/* file.
func parsePSIAvg10(raw []byte) (someAvg10, fullAvg10 float64) {
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		kind := fields[0]
		if kind != "some" && kind != "full" {
			continue
		}
		for _, field := range fields[1:] {
			val, ok := strings.CutPrefix(field, "avg10=")
			if !ok {
				continue
			}
			n, err := strconv.ParseFloat(val, 64)
			if err != nil || n < 0 {
				continue
			}
			if kind == "some" {
				someAvg10 = n
			} else {
				fullAvg10 = n
			}
			break
		}
	}
	return someAvg10, fullAvg10
}

// parseLoadAvg1 extracts the 1-minute load average from a Linux /proc/loadavg file.
func parseLoadAvg1(raw []byte) (float64, bool) {
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}

type pressurePolicy struct {
	escalateSamples  int           // consecutive elevated samples required for gradual escalation
	recoverSamples   int           // consecutive cool samples required for de-escalation
	minHoldL1        time.Duration // minimum dwell time in L1 before cooling to L0
	minHoldL2        time.Duration // minimum dwell time in L2 before cooling down
	l2Window         time.Duration // bounded yield window per L2 wait episode
	l2Step           time.Duration // short cancellable probe step inside an L2 yield window
	l1LocalGap       time.Duration // minimum gentle yield gap added on the fast local track at L1
	l1LocalCap       time.Duration // upper bound for L1 extra delay on the local track
	l1RemoteMaxExtra time.Duration // upper bound for L1 extra delay on the remote track
	l1BatchGap       time.Duration // inter-batch breather at L1
}

func defaultPressurePolicy() pressurePolicy {
	return pressurePolicy{
		escalateSamples:  2,
		recoverSamples:   2,
		minHoldL1:        10 * time.Second,
		minHoldL2:        5 * time.Second,
		l2Window:         30 * time.Second,
		l2Step:           2 * time.Second,
		l1LocalGap:       500 * time.Millisecond,
		l1LocalCap:       2 * time.Second,
		l1RemoteMaxExtra: 5 * time.Second,
		l1BatchGap:       time.Second,
	}
}

type pressureController struct {
	policy     pressurePolicy
	level      PressureLevel
	metric     string
	upStreak   int
	downStreak int
	holdUntil  time.Time
}

func newPressureController(p pressurePolicy) *pressureController {
	if p.escalateSamples <= 0 {
		p.escalateSamples = 2
	}
	if p.recoverSamples <= 0 {
		p.recoverSamples = 2
	}
	if p.l2Window <= 0 {
		p.l2Window = 30 * time.Second
	}
	if p.l2Step <= 0 {
		p.l2Step = 2 * time.Second
	}
	return &pressureController{policy: p}
}

func (c *pressureController) holdFor(level PressureLevel) time.Duration {
	switch level {
	case PressureL2:
		return c.policy.minHoldL2
	case PressureL1:
		return c.policy.minHoldL1
	default:
		return 0
	}
}

// classifyPressure maps a PressureSnapshot to a raw PressureLevel using a
// hysteresis hold band relative to current so metrics hovering near a boundary
// do not oscillate. Hard active contention (foreground DB waiters, saturation,
// lock contention, concurrent foreground burst) sets immediate=true.
func classifyPressure(s PressureSnapshot, current PressureLevel) (PressureLevel, bool, string) {
	// Immediate hard foreground contention signals: yield without debounce delay.
	switch {
	case s.DBForegroundWaiting > 0:
		return PressureL2, true, "db_fg_wait"
	case s.DBPoolSaturatedDelta > 0:
		return PressureL2, true, "db_pool_saturated"
	case s.DBLockContentionDelta > 0:
		return PressureL2, true, "db_lock_contention"
	case s.ForegroundActive >= 2:
		return PressureL2, true, "fg_active"
	}

	// Gradual L2 signals (entry thresholds).
	switch {
	case s.DBForegroundUtilization >= 85:
		return PressureL2, false, "db_fg_util"
	case s.ForegroundActive >= 1 && (s.DBForegroundUtilization >= 50 || s.IOSomeAvg10 >= 10 || s.LoadPerCPU >= 0.7):
		return PressureL2, false, "fg_busy_load"
	case s.IOFullAvg10 >= 15 || s.IOSomeAvg10 >= 40:
		return PressureL2, false, "io_psi"
	case s.CPUSomeAvg10 >= 50:
		return PressureL2, false, "cpu_psi"
	case s.LoadPerCPU >= 1.5:
		return PressureL2, false, "load"
	}

	// L2 hysteresis hold band (only applies when already in L2).
	if current == PressureL2 {
		switch {
		case s.DBForegroundUtilization >= 75:
			return PressureL2, false, "db_fg_util"
		case s.IOFullAvg10 >= 10 || s.IOSomeAvg10 >= 30:
			return PressureL2, false, "io_psi"
		case s.CPUSomeAvg10 >= 40:
			return PressureL2, false, "cpu_psi"
		case s.LoadPerCPU >= 1.25:
			return PressureL2, false, "load"
		}
	}

	// Gradual L1 signals (entry thresholds).
	switch {
	case s.DBForegroundUtilization >= 60:
		return PressureL1, false, "db_fg_util"
	case s.ForegroundActive >= 1:
		return PressureL1, false, "fg_active"
	case s.IOFullAvg10 >= 5 || s.IOSomeAvg10 >= 15:
		return PressureL1, false, "io_psi"
	case s.CPUSomeAvg10 >= 20:
		return PressureL1, false, "cpu_psi"
	case s.LoadPerCPU >= 0.85:
		return PressureL1, false, "load"
	}

	// L1 hysteresis hold band (only applies when already in L1 or L2).
	if current >= PressureL1 {
		switch {
		case s.DBForegroundUtilization >= 45:
			return PressureL1, false, "db_fg_util"
		case s.IOFullAvg10 >= 3 || s.IOSomeAvg10 >= 10:
			return PressureL1, false, "io_psi"
		case s.CPUSomeAvg10 >= 12:
			return PressureL1, false, "cpu_psi"
		case s.LoadPerCPU >= 0.65:
			return PressureL1, false, "load"
		}
	}

	return PressureL0, false, ""
}

// Observe applies debounce and hysteresis to a new infrastructure snapshot and
// returns the effective level, triggering metric family, and whether the level changed.
func (c *pressureController) Observe(now time.Time, snap PressureSnapshot) (PressureLevel, string, bool) {
	raw, immediate, metric := classifyPressure(snap, c.level)
	switch {
	case raw > c.level:
		c.downStreak = 0
		if immediate {
			c.level, c.metric, c.upStreak = raw, metric, 0
			c.holdUntil = now.Add(c.holdFor(raw))
			return c.level, c.metric, true
		}
		c.upStreak++
		if c.upStreak >= c.policy.escalateSamples {
			c.level, c.metric, c.upStreak = raw, metric, 0
			c.holdUntil = now.Add(c.holdFor(raw))
			return c.level, c.metric, true
		}
		return c.level, c.metric, false
	case raw == c.level:
		c.upStreak, c.downStreak = 0, 0
		if metric != "" {
			c.metric = metric
		}
		return c.level, c.metric, false
	default:
		c.upStreak = 0
		if now.Before(c.holdUntil) {
			c.downStreak = 0
			return c.level, c.metric, false
		}
		c.downStreak++
		if c.downStreak >= c.policy.recoverSamples {
			c.level, c.metric, c.downStreak = raw, metric, 0
			if c.level > PressureL0 {
				c.holdUntil = now.Add(c.holdFor(c.level))
			} else {
				c.holdUntil = time.Time{}
			}
			return c.level, c.metric, true
		}
		return c.level, c.metric, false
	}
}

func (d *historyDriver) pressureCtrl() *pressureController {
	if d.pressure == nil {
		d.pressure = newPressureController(defaultPressurePolicy())
	}
	return d.pressure
}

// samplePressure probes the host/system pressure source, updates the graded
// controller, and records transitions in status.json and the event log.
func (d *historyDriver) samplePressure(ctx context.Context) (PressureLevel, string) {
	if d.pressureProbe == nil {
		return PressureL0, ""
	}
	ctrl := d.pressureCtrl()
	snap := d.pressureProbe(ctx)
	level, metric, changed := ctrl.Observe(d.now(), snap)
	if changed {
		d.recordPressureState(level, metric)
		if level == PressureL0 {
			d.log(logLine{Event: "pressure", historyReason: NewReason("pressure_recovered", "level", level.String())})
		} else {
			d.log(logLine{Event: "pressure", historyReason: NewReason("pressure_yield", "level", level.String(), "metric", metric)})
		}
	}
	return level, metric
}

func (d *historyDriver) recordPressureState(level PressureLevel, metric string) {
	if d.source == "" {
		return
	}
	d.setStatus(d.source, func(st *sourceStatus) {
		if level == PressureL0 {
			st.PressureLevel, st.PressureReason = "", ""
		} else {
			st.PressureLevel, st.PressureReason = level.String(), metric
		}
	})
}

// pressureExtraDelay computes the additional gentle inter-call delay under L1
// pressure without mutating pacer.mult or exceeding the pacer's interval cap.
func (d *historyDriver) pressureExtraDelay(pc *historyPacer, base time.Duration, level PressureLevel) time.Duration {
	if level != PressureL1 || pc == nil {
		return 0
	}
	pol := d.pressureCtrl().policy
	if pc == d.localPacer {
		extra := max(base, pol.l1LocalGap)
		if pol.l1LocalCap > 0 && base+extra > pol.l1LocalCap {
			extra = max(0, pol.l1LocalCap-base)
		}
		return extra
	}
	extra := base / 2
	if extra <= 0 {
		extra = time.Second
	}
	if pol.l1RemoteMaxExtra > 0 && extra > pol.l1RemoteMaxExtra {
		extra = pol.l1RemoteMaxExtra
	}
	if capDur := pc.pace.IntervalCap; capDur > 0 && base < capDur && base+extra > capDur {
		extra = capDur - base
	}
	return extra
}

// pressureBatchGap returns the gentle inter-batch yield breather under L1 pressure.
func (d *historyDriver) pressureBatchGap(level PressureLevel) time.Duration {
	if level != PressureL1 {
		return 0
	}
	return d.pressureCtrl().policy.l1BatchGap
}

// yieldUnderPressure checks for L2 pressure and, if active, waits in short
// cancellable steps up to one bounded yield window while re-probing pressure
// and checking the gate. It never triggers STOP or pause_too_long.
func (d *historyDriver) yieldUnderPressure(ctx context.Context) (yielded bool, stillHigh bool, err error) {
	if d.pressureProbe == nil {
		return false, false, nil
	}
	level, _ := d.samplePressure(ctx)
	if level < PressureL2 {
		return false, false, nil
	}
	pol := d.pressureCtrl().policy
	windowEnd := d.now().Add(pol.l2Window)
	for {
		if err := d.gate(ctx); err != nil {
			return true, true, err
		}
		left := windowEnd.Sub(d.now())
		if left <= 0 {
			level, _ = d.samplePressure(ctx)
			return true, level >= PressureL2, nil
		}
		step := min(left, pol.l2Step)
		if err := d.sleep(ctx, step); err != nil {
			return true, true, err
		}
		level, _ = d.samplePressure(ctx)
		if level < PressureL2 {
			return true, false, nil
		}
	}
}
