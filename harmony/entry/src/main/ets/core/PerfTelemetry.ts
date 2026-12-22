import type { MemoryPressureTier } from './RuntimeMemoryBudget';

// Only durations and aggregate counters cross the diagnostics boundary. Absolute
// clocks, SDK event payloads and eviction targets stay out of the snapshot.
export interface StartupTiming {
  kind: 'cold' | 'warm';
  ttiMs: number;
  withinBudget: boolean;
}

export interface ColdTiming extends StartupTiming {
  create_to_window_ms: number;
  window_to_paint_ms: number;
  paint_to_interactive_ms: number;
}

export interface StartupSnapshot {
  cold_budget_ms: number;
  warm_budget_ms: number;
  cold?: ColdTiming;
  warm?: StartupTiming;
  warmCount: number;
}

const COLD_BUDGET_MS = 1500;
const WARM_BUDGET_MS = 400;

export class StartupTtiTracker {
  private created?: number;
  private window?: number;
  private painted?: number;
  private interactive?: number;
  private interrupted = false;
  private foreground?: number;
  private lastMs = 0;
  private warmMs = 0;
  private warmCount = 0;

  private advance(nowMs: number | undefined): number | undefined {
    if (nowMs === undefined || !Number.isFinite(nowMs) || nowMs < 0) return undefined;
    this.lastMs = Math.max(this.lastMs, nowMs);
    return this.lastMs;
  }

  // A missing milestone invalidates this launch. A duplicate callback with a
  // working clock cannot reconstruct the original time.
  private coldMilestone(nowMs: number | undefined): number | undefined {
    if (this.interrupted) return undefined;
    const time = this.advance(nowMs);
    if (time === undefined) this.interrupted = true;
    return time;
  }

  markAbilityCreate(nowMs: number | undefined): void {
    if (this.created === undefined) this.created = this.coldMilestone(nowMs);
  }

  markWindowStageCreate(nowMs: number | undefined): void {
    if (this.created !== undefined && this.window === undefined) this.window = this.coldMilestone(nowMs);
  }

  markFirstPaint(nowMs: number | undefined): void {
    if (this.window !== undefined && this.painted === undefined) this.painted = this.coldMilestone(nowMs);
  }

  markInteractive(nowMs: number | undefined): void {
    if (this.painted !== undefined && this.interactive === undefined) this.interactive = this.coldMilestone(nowMs);
  }

  markForeground(nowMs: number | undefined): void {
    if (this.foreground === undefined) this.foreground = this.advance(nowMs);
  }

  markWarmInteractive(nowMs: number | undefined): void {
    if (this.foreground === undefined) return;
    const start = this.foreground;
    this.foreground = undefined;
    const end = this.advance(nowMs);
    if (end === undefined) return;
    this.warmMs = end - start;
    this.warmCount++;
  }

  markBackground(): void {
    // A launch abandoned before interactivity is not a cold TTI measurement.
    if (this.interactive === undefined) this.interrupted = true;
    this.foreground = undefined;
  }

  snapshot(): StartupSnapshot {
    const result: StartupSnapshot = {
      cold_budget_ms: COLD_BUDGET_MS, warm_budget_ms: WARM_BUDGET_MS, warmCount: this.warmCount
    };
    if (this.created !== undefined && this.window !== undefined && this.painted !== undefined &&
      this.interactive !== undefined) {
      const ttiMs = this.interactive - this.created;
      result.cold = {
        kind: 'cold', ttiMs, withinBudget: ttiMs <= COLD_BUDGET_MS,
        create_to_window_ms: this.window - this.created,
        window_to_paint_ms: this.painted - this.window,
        paint_to_interactive_ms: this.interactive - this.painted
      };
    }
    if (this.warmCount > 0) {
      result.warm = { kind: 'warm', ttiMs: this.warmMs, withinBudget: this.warmMs <= WARM_BUDGET_MS };
    }
    return result;
  }
}

class SampleRing<T> {
  private readonly capacity: number;
  private readonly items: T[] = [];
  private cursor = 0;

  constructor(capacity: number) { this.capacity = capacity; }

  push(item: T): void {
    this.items[this.cursor] = item;
    this.cursor = (this.cursor + 1) % this.capacity;
  }

  get size(): number { return this.items.length; }

  latest(): T | undefined {
    return this.items[(this.cursor + this.capacity - 1) % this.capacity];
  }

  values(): T[] {
    return this.items.slice(this.cursor).concat(this.items.slice(0, this.cursor));
  }
}

export interface FrameSample {
  durationMs: number;
  budgetMs: number;
  slowFrame: boolean;
  jankFrame: boolean;
  frozenFrame: boolean;
  hitchMs: number;
  atMs: number;
}

// DisplaySync samples UI-thread callback cadence, not compositor presentation.
// Here fps is callbacks per second; slow/jank/frozen count callback intervals.
export interface FrameSnapshot {
  refreshHz: number;
  budgetMs: number;
  sampleCount: number;
  nominalFrames: number;
  slowFrames: number;
  jankFrames: number;
  frozenFrames: number;
  fps: number;
  meanMs: number;
  p95Ms: number;
  p99Ms: number;
  hitchMs: number;
  totalWindowMs: number;
  hitchTimeRatio: number;
  recentHitchesMs: number[];
}

export class FrameJankTracker {
  private readonly samples = new SampleRing<FrameSample>(300);
  private readonly hitches = new SampleRing<number>(50);
  private anchorNs?: number;
  private configuredHz = 60;
  private refreshHz = 60;
  private expectedIntervalMs = 0;

  constructor(refreshHz: number = 60) { this.setRefreshHz(refreshHz); }

  setRefreshHz(refreshHz: number): void {
    if (!Number.isFinite(refreshHz) || refreshHz <= 0 || refreshHz > 240 || !Number.isFinite(1000 / refreshHz)) return;
    this.configuredHz = refreshHz;
    this.refreshHz = refreshHz;
    this.expectedIntervalMs = 0;
  }

  private get budgetMs(): number { return Math.max(1000 / this.refreshHz, this.expectedIntervalMs); }

  onBackground(): void {
    this.anchorNs = undefined;
    this.setRefreshHz(this.configuredHz);
  }

  onFrame(timestampNs: number, targetTimestampNs?: number): void {
    if (!Number.isFinite(timestampNs) || timestampNs < 0 ||
      (this.anchorNs !== undefined && timestampNs <= this.anchorNs)) return;
    if (this.anchorNs !== undefined) {
      this.recordFrameDurationMs((timestampNs - this.anchorNs) / 1e6, timestampNs / 1e6);
    }
    this.anchorNs = timestampNs;
    // The SDK predicts the NEXT interval. Never infer a slower display from a missed vsync.
    if (targetTimestampNs !== undefined && Number.isFinite(targetTimestampNs) && targetTimestampNs > timestampNs) {
      this.expectedIntervalMs = (targetTimestampNs - timestampNs) / 1e6;
      const rate = 1000 / this.expectedIntervalMs;
      // Keep fractional LTPO idle rates. At normal rates the exact target still
      // bounds the budget even when the nominal Hz rounds up.
      const hz = rate < 24 ? rate : Math.round(rate);
      if (hz <= 240) this.refreshHz = hz;
    }
  }

  recordFrameDurationMs(durationMs: number, nowMs: number = 0): void {
    if (!Number.isFinite(durationMs) || durationMs <= 0) return;
    const budgetMs = this.budgetMs;
    // Inclusive counters: every frozen frame is also jank and slow. Count only
    // the excess over one vsync for a hitch, not the whole slow frame.
    const slowFrame = durationMs > 1.5 * budgetMs;
    const jankFrame = durationMs > 2 * budgetMs;
    const sample: FrameSample = {
      durationMs, budgetMs, slowFrame, jankFrame,
      frozenFrame: jankFrame && durationMs >= 700, hitchMs: slowFrame ? durationMs - budgetMs : 0,
      atMs: nonnegative(nowMs)
    };
    this.samples.push(sample);
    if (slowFrame) this.hitches.push(sample.hitchMs);
  }

  snapshot(): FrameSnapshot {
    const durations: number[] = [];
    let slow = 0;
    let jank = 0;
    let frozen = 0;
    let hitchMs = 0;
    let total = 0;
    for (const sample of this.samples.values()) {
      durations.push(sample.durationMs);
      if (sample.slowFrame) slow++;
      if (sample.jankFrame) jank++;
      if (sample.frozenFrame) frozen++;
      hitchMs += sample.hitchMs;
      total += sample.durationMs;
    }
    durations.sort((a: number, b: number): number => a - b);
    const n = durations.length;
    return {
      refreshHz: this.refreshHz, budgetMs: this.budgetMs, sampleCount: n,
      nominalFrames: n - slow, slowFrames: slow, jankFrames: jank, frozenFrames: frozen,
      fps: total > 0 ? 1000 * n / total : 0, meanMs: n ? total / n : 0,
      p95Ms: n ? durations[Math.ceil(n * 0.95) - 1] : 0,
      p99Ms: n ? durations[Math.ceil(n * 0.99) - 1] : 0,
      hitchMs, totalWindowMs: total, hitchTimeRatio: total > 0 ? hitchMs / total : 0,
      recentHitchesMs: this.hitches.values()
    };
  }
}

function nonnegative(value: number): number {
  return Number.isFinite(value) ? Math.max(0, value) : 0;
}

// A viewport step measures application work, not a DisplaySync or compositor frame.
export interface ScrollFrameBenchSummary {
  targetHz: number;
  count: number;
  p50Ms: number;
  p95Ms: number;
  p99Ms: number;
  maxMs: number;
  jankFrames: number;
  jankRatio: number;
  withinBudget: boolean;
}

function clampTargetHz(targetHz: number): number {
  return Number.isFinite(targetHz) ? Math.min(240, Math.max(30, targetHz)) : 60;
}

function scrollStepBudgetMs(hz: number): number {
  return 1000 / hz * 1.5;
}

export function summarizeScrollBench(frameDurationsMs: number[], targetHz: number = 60): ScrollFrameBenchSummary {
  const hz = clampTargetHz(targetHz);
  const threshold = scrollStepBudgetMs(hz);
  const sorted: number[] = [];
  let jankFrames = 0;
  for (const ms of frameDurationsMs) {
    if (!Number.isFinite(ms) || ms < 0) continue;
    sorted.push(ms);
    if (ms > threshold) jankFrames++;
  }
  sorted.sort((a: number, b: number): number => a - b);
  const count = sorted.length;
  // Nearest rank, as in FrameJankTracker. At least 95% must meet the step budget.
  const p95Ms = count ? sorted[Math.ceil(count * 0.95) - 1] : 0;
  const summary: ScrollFrameBenchSummary = {
    targetHz: hz, count, p50Ms: count ? sorted[Math.ceil(count * 0.5) - 1] : 0, p95Ms,
    p99Ms: count ? sorted[Math.ceil(count * 0.99) - 1] : 0, maxMs: count ? sorted[count - 1] : 0,
    jankFrames, jankRatio: count ? jankFrames / count : 0, withinBudget: count > 0 && p95Ms <= threshold
  };
  return summary;
}

export interface ChatSwitchMemorySample {
  vmHeapUsedKb: number;
}

export interface ChatSwitchDriftReport {
  count: number;
  baselineKb: number;
  peakKb: number;
  finalKb: number;
  netGrowthKb: number;
  postTrimRecoveryKb: number;
  monotonicLeakStreak: number;
  stable: boolean;
}

// Supply the post-trim reading last. Recovery is the observed drop from peak,
// not a claim about how much memory the OS reclaimed because of the trim.
export function evaluateChatSwitchMemoryDrift(samples: ChatSwitchMemorySample[], maxGrowthKb: number): ChatSwitchDriftReport {
  let count = 0;
  const baselineKb = samples.length ? nonnegative(samples[0].vmHeapUsedKb) : 0;
  const finalKb = samples.length ? nonnegative(samples[samples.length - 1].vmHeapUsedKb) : 0;
  let peakKb = 0;
  let previousKb = 0;
  let streak = 0;
  let monotonicLeakStreak = 0;
  for (const sample of samples) {
    const used = sample.vmHeapUsedKb;
    if (!Number.isFinite(used) || used <= 0) continue;
    // Count observations, not transitions: an all-rising series spans count samples.
    streak = used > previousKb ? streak + 1 : 1;
    monotonicLeakStreak = Math.max(monotonicLeakStreak, streak);
    peakKb = Math.max(peakKb, used);
    previousKb = used;
    count++;
  }
  // A dip before a missing post-trim reading is not evidence of recovery.
  const complete = baselineKb > 0 && finalKb > 0 && count >= 2;
  const netGrowthKb = complete ? finalKb - baselineKb : 0;
  const report: ChatSwitchDriftReport = {
    count, baselineKb, peakKb, finalKb, netGrowthKb,
    postTrimRecoveryKb: complete ? peakKb - finalKb : 0, monotonicLeakStreak,
    stable: complete && Number.isFinite(maxGrowthKb) && maxGrowthKb >= 0 &&
      netGrowthKb <= maxGrowthKb && monotonicLeakStreak < count
  };
  return report;
}

export interface ColdStartBudgetReport {
  coldMs: number;
  warmMs: number;
  coldBudgetMs: number;
  warmBudgetMs: number;
  coldWithinBudget: boolean;
  warmWithinBudget: boolean;
  withinBudget: boolean;
}

// Preserve missing measurements as -1 rather than reporting a successful zero-ms launch.
function timingOrMissing(ms: number): number {
  return Number.isFinite(ms) && ms >= 0 ? ms : -1;
}

export function evaluateColdStartBudget(coldMs: number, warmMs: number, coldBudgetMs: number = COLD_BUDGET_MS,
  warmBudgetMs: number = WARM_BUDGET_MS): ColdStartBudgetReport {
  const cold = timingOrMissing(coldMs);
  const warm = timingOrMissing(warmMs);
  const coldLimit = timingOrMissing(coldBudgetMs);
  const warmLimit = timingOrMissing(warmBudgetMs);
  const coldWithinBudget = cold >= 0 && cold <= coldLimit;
  const warmWithinBudget = warm >= 0 && warm <= warmLimit;
  const report: ColdStartBudgetReport = {
    coldMs: cold, warmMs: warm, coldBudgetMs: coldLimit, warmBudgetMs: warmLimit,
    coldWithinBudget, warmWithinBudget, withinBudget: coldWithinBudget && warmWithinBudget
  };
  return report;
}

interface ProfilingDiagnostic {
  startup?: ColdStartBudgetReport;
  scroll?: ScrollFrameBenchSummary;
  memory?: ChatSwitchDriftReport;
}

// Rebuild from scalar fields only. Never stringify caller objects, extra keys or SDK payloads.
export function formatPerfProfilingReport(startup?: ColdStartBudgetReport, scroll?: ScrollFrameBenchSummary,
  memory?: ChatSwitchDriftReport): string {
  const diagnostic: ProfilingDiagnostic = {};
  if (startup) {
    diagnostic.startup = evaluateColdStartBudget(startup.coldMs, startup.warmMs, startup.coldBudgetMs, startup.warmBudgetMs);
  }
  if (scroll) {
    const targetHz = clampTargetHz(scroll.targetHz);
    const count = Math.floor(nonnegative(scroll.count));
    const p95Ms = timingOrMissing(scroll.p95Ms);
    const summary: ScrollFrameBenchSummary = {
      targetHz, count, p50Ms: nonnegative(scroll.p50Ms), p95Ms,
      p99Ms: nonnegative(scroll.p99Ms), maxMs: nonnegative(scroll.maxMs),
      jankFrames: Math.min(count, Math.floor(nonnegative(scroll.jankFrames))),
      jankRatio: count > 0 ? Math.min(1, nonnegative(scroll.jankRatio)) : 0,
      withinBudget: count > 0 && p95Ms >= 0 && p95Ms <= scrollStepBudgetMs(targetHz)
    };
    diagnostic.scroll = summary;
  }
  if (memory) {
    const count = Math.floor(nonnegative(memory.count));
    const baselineKb = nonnegative(memory.baselineKb);
    const finalKb = nonnegative(memory.finalKb);
    const monotonicLeakStreak = Math.min(count, Math.floor(nonnegative(memory.monotonicLeakStreak)));
    // Net growth is a signed delta, not a counter. The caller's growth limit is not exported.
    const drift: ChatSwitchDriftReport = {
      count, baselineKb, peakKb: nonnegative(memory.peakKb), finalKb,
      netGrowthKb: Number.isFinite(memory.netGrowthKb) ? memory.netGrowthKb : 0,
      postTrimRecoveryKb: nonnegative(memory.postTrimRecoveryKb), monotonicLeakStreak,
      stable: memory.stable === true && baselineKb > 0 && finalKb > 0 && count >= 2 &&
        monotonicLeakStreak > 0 && monotonicLeakStreak < count && Number.isFinite(memory.netGrowthKb)
    };
    diagnostic.memory = drift;
  }
  return JSON.stringify(diagnostic);
}

export interface MemorySample {
  rssKb: number;
  pssKb?: number;
  vmHeapUsedKb: number;
  vmHeapTotalKb: number;
  nativeHeapKb: number;
  atMs: number;
}

export interface TrimMetrics {
  level: MemoryPressureTier;
  evictedFilesCount: number;
  evictedModulesCount: number;
  reclaimedVmKb: number;
}

export interface MemorySnapshot {
  sampleCount: number;
  rssKb: number;
  pssKb: number;
  vmHeapUsedKb: number;
  vmHeapTotalKb: number;
  nativeHeapKb: number;
  peakRssKb: number;
  peakPssKb: number;
  peakVmHeapUsedKb: number;
  peakNativeHeapKb: number;
  trimCount: number;
  lastTrim?: TrimMetrics;
  risingWindows: number;
  slopeWarning: boolean;
}

export class MemoryWatermarkTracker {
  private readonly samples = new SampleRing<MemorySample>(120);
  private readonly warningWindows: number;
  private readonly windowMs: number;
  private readonly minStepGrowthKb: number;
  private peakRssKb = 0;
  private peakPssKb = 0;
  private peakVmHeapUsedKb = 0;
  private peakNativeHeapKb = 0;
  private trimCount = 0;
  private lastTrim?: TrimMetrics;
  private vmTrendBase?: MemorySample;
  private processTrendBase?: MemorySample;
  private pssTrendBase?: MemorySample;
  private vmGrowth = 0;
  private rssGrowth = 0;
  private pssGrowth = 0;
  private nativeGrowth = 0;

  constructor(warningWindows: number = 3, windowMs: number = 30000, minStepGrowthKb: number = 1024) {
    this.minStepGrowthKb = Math.max(1, nonnegative(minStepGrowthKb));
    this.warningWindows = Math.max(1, Math.floor(nonnegative(warningWindows)));
    this.windowMs = Math.max(1, nonnegative(windowMs));
  }

  recordSample(input: MemorySample): void {
    const pss = input.pssKb;
    const measured = pss !== undefined && Number.isFinite(pss) && pss > 0;
    const sample: MemorySample = {
      rssKb: nonnegative(input.rssKb), pssKb: measured ? pss : this.samples.latest()?.pssKb,
      vmHeapUsedKb: nonnegative(input.vmHeapUsedKb), vmHeapTotalKb: nonnegative(input.vmHeapTotalKb),
      nativeHeapKb: nonnegative(input.nativeHeapKb), atMs: nonnegative(input.atMs)
    };
    this.samples.push(sample);
    this.peakRssKb = Math.max(this.peakRssKb, sample.rssKb);
    this.peakPssKb = Math.max(this.peakPssKb, sample.pssKb ?? 0);
    this.peakVmHeapUsedKb = Math.max(this.peakVmHeapUsedKb, sample.vmHeapUsedKb);
    this.peakNativeHeapKb = Math.max(this.peakNativeHeapKb, sample.nativeHeapKb);
    const base = this.vmTrendBase;
    if (!base) {
      this.vmTrendBase = sample;
    } else if (sample.atMs - base.atMs >= this.windowMs) {
      this.vmGrowth = this.growth(this.vmGrowth, base.vmHeapUsedKb, sample.vmHeapUsedKb);
      this.vmTrendBase = sample;
    }
    // VM reclamation must not restart the RSS or native heap sampling window.
    const processBase = this.processTrendBase;
    if (!processBase) {
      this.processTrendBase = sample;
    } else if (sample.atMs - processBase.atMs >= this.windowMs) {
      this.rssGrowth = this.growth(this.rssGrowth, processBase.rssKb, sample.rssKb);
      this.nativeGrowth = this.growth(this.nativeGrowth, processBase.nativeHeapKb, sample.nativeHeapKb);
      this.processTrendBase = sample;
    }
    // Carried-forward PSS is for display only, never a new trend observation.
    if (!measured) return;
    const previous = this.pssTrendBase;
    if (!previous) {
      this.pssTrendBase = sample;
    } else if (sample.atMs - previous.atMs >= this.windowMs) {
      this.pssGrowth = this.growth(this.pssGrowth, previous.pssKb ?? 0, sample.pssKb ?? 0);
      this.pssTrendBase = sample;
    }
  }

  private growth(streak: number, before: number, after: number): number {
    return before > 0 && after - before >= this.minStepGrowthKb ? streak + 1 : 0;
  }

  recordTrim(level: MemoryPressureTier, files: number, modules: number,
    beforeVmKb: number, afterVmKb: number): void {
    // A missing post-trim reading must never look like the entire heap was freed.
    const reclaimed = afterVmKb > 0 ? nonnegative(beforeVmKb - afterVmKb) : 0;
    const safeLevel: MemoryPressureTier = level === 'moderate' || level === 'low' || level === 'critical' ? level : 'normal';
    this.trimCount++;
    this.lastTrim = {
      level: safeLevel, evictedFilesCount: nonnegative(files), evictedModulesCount: nonnegative(modules),
      reclaimedVmKb: reclaimed
    };
    if (reclaimed > 0) this.resetVmTrend();
  }

  private resetVmTrend(): void {
    this.vmGrowth = 0;
    this.vmTrendBase = undefined;
  }

  resetTrend(): void {
    this.resetVmTrend();
    this.rssGrowth = 0;
    this.nativeGrowth = 0;
    this.processTrendBase = undefined;
    this.pssGrowth = 0;
    this.pssTrendBase = undefined;
  }

  snapshot(): MemorySnapshot {
    const latest = this.samples.latest();
    const risingWindows = Math.max(this.vmGrowth, this.rssGrowth, this.pssGrowth, this.nativeGrowth);
    const result: MemorySnapshot = {
      sampleCount: this.samples.size,
      rssKb: latest?.rssKb ?? 0, pssKb: latest?.pssKb ?? 0, nativeHeapKb: latest?.nativeHeapKb ?? 0,
      vmHeapUsedKb: latest?.vmHeapUsedKb ?? 0, vmHeapTotalKb: latest?.vmHeapTotalKb ?? 0,
      peakRssKb: this.peakRssKb, peakPssKb: this.peakPssKb,
      peakVmHeapUsedKb: this.peakVmHeapUsedKb, peakNativeHeapKb: this.peakNativeHeapKb,
      trimCount: this.trimCount, risingWindows,
      slopeWarning: risingWindows >= this.warningWindows
    };
    const trim = this.lastTrim;
    if (trim) {
      result.lastTrim = {
        level: trim.level, evictedFilesCount: trim.evictedFilesCount,
        evictedModulesCount: trim.evictedModulesCount, reclaimedVmKb: trim.reclaimedVmKb
      };
    }
    return result;
  }
}

export interface PerfDiagnosticsSnapshot {
  startup: StartupSnapshot;
  // Main-thread DisplaySync callbacks are not compositor frame presentations.
  cadenceSource: 'display_callback';
  frames: FrameSnapshot;
  memory: MemorySnapshot;
  // Independent OS reports from hiAppEvent, not inferred from callback gaps.
  appFreezes: number;
  mainThreadJanks: number;
  resourceOverlimits: number;
  status: 'ok' | 'degraded';
}
