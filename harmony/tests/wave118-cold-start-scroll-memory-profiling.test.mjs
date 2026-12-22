import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { registerHooks, stripTypeScriptTypes } from 'node:module';
import test from 'node:test';
import { resolveArkTSImport } from './support/arkts-import.mjs';
import {
  evaluateChatSwitchMemoryDrift, evaluateColdStartBudget, formatPerfProfilingReport, summarizeScrollBench
} from '../entry/src/main/ets/core/PerfTelemetry.ts';
import { BoundedLruMap } from '../entry/src/main/ets/core/RuntimeMemoryBudget.ts';

test('nearest ranks use all valid steps, preserve zero and never sort the input', () => {
  const steps = Object.freeze([Infinity, 25.01, NaN, 25, 0, -1, 4, 2]);
  assert.deepEqual(summarizeScrollBench(steps, 60), {
    targetHz: 60, count: 5, p50Ms: 4, p95Ms: 25.01, p99Ms: 25.01, maxMs: 25.01,
    jankFrames: 1, jankRatio: 0.2, withinBudget: false
  });
  const frames = Array.from({ length: 100 }, (_, i) => 100 - i);
  const result = summarizeScrollBench(frames, 60);
  assert.deepEqual([result.p50Ms, result.p95Ms, result.p99Ms, result.maxMs], [50, 95, 99, 100]);
  assert.equal(result.jankFrames, 75);
});

test('clamped refresh and strict 1.5-frame boundary; a missing run cannot pass', () => {
  for (const hz of [undefined, NaN, Infinity, -Infinity]) {
    assert.equal(summarizeScrollBench([25], hz).targetHz, 60);
  }
  for (const [hz, expected] of [[-2, 30], [0, 30], [120, 120], [300, 240]]) {
    const limit = 1500 / expected;
    const steps = Array(20).fill(limit);
    steps[0] += 0.001;
    const result = summarizeScrollBench(steps, hz);
    assert.equal(result.targetHz, expected);
    assert.equal(result.jankFrames, 1);
    assert.equal(result.withinBudget, true);
    assert.equal(summarizeScrollBench(steps.slice(0, 19), hz).withinBudget, false);
  }
  for (const steps of [[], [-1, NaN, Infinity]]) {
    const result = summarizeScrollBench(steps, 60);
    assert.equal(result.count, 0);
    assert.equal(result.withinBudget, false);
    assert.equal(result.jankRatio, 0);
    assert.equal(result.maxMs, 0);
  }
});

const drift = (values, limit = 64) => evaluateChatSwitchMemoryDrift(values.map(vmHeapUsedKb => ({ vmHeapUsedKb })), limit);

test('heap drift reports signed growth, peak recovery and the longest rising run in time order', () => {
  assert.deepEqual(drift([100, 120, 140, 105, 105, 110, 90]), {
    count: 7, baselineKb: 100, peakKb: 140, finalKb: 90, netGrowthKb: -10,
    postTrimRecoveryKb: 50, monotonicLeakStreak: 3, stable: true
  });
  assert.equal(drift([100, 110, 110], 10).stable, true);
  assert.equal(drift([100, 110, 110], 9).stable, false);
  assert.equal(drift([100, 100], 0).stable, true);
  assert.equal(drift([100, 101, 102]).stable, false);
  assert.equal(drift([100, 101, 102]).monotonicLeakStreak, 3);
});

test('missing heap counters do not count as recovery or interrupt a rising streak', () => {
  for (const values of [[], [NaN, Infinity, 0, -1], [100], [99, NaN, 100, -1], [100, 150, 110, NaN], [0, 120, 100]]) {
    const result = drift(values);
    assert.equal(result.stable, false);
    assert.equal(result.postTrimRecoveryKb, 0);
    assert.ok(Object.values(result).every(v => typeof v === 'boolean' || Number.isFinite(v)));
  }
  for (const limit of [Infinity, NaN, -1]) assert.equal(drift([120, 100], limit).stable, false);
});

test('startup uses the Wave 102 defaults and inclusive independent cold and warm limits', () => {
  assert.deepEqual(evaluateColdStartBudget(1500, 400), {
    coldMs: 1500, warmMs: 400, coldBudgetMs: 1500, warmBudgetMs: 400,
    coldWithinBudget: true, warmWithinBudget: true, withinBudget: true
  });
  assert.equal(evaluateColdStartBudget(0, 0, 0, 0).withinBudget, true);
  const slow = evaluateColdStartBudget(2.5, 1, 2, 1);
  assert.equal(slow.coldWithinBudget, false);
  assert.equal(slow.warmWithinBudget, true);
  assert.equal(slow.withinBudget, false);
  for (const bad of [NaN, Infinity, -Infinity, -1]) {
    assert.equal(evaluateColdStartBudget(bad, 0).coldWithinBudget, false);
    assert.equal(evaluateColdStartBudget(0, bad).warmWithinBudget, false);
    assert.equal(evaluateColdStartBudget(0, 0, bad, 1).withinBudget, false);
    assert.equal(evaluateColdStartBudget(0, 0, 1, bad).withinBudget, false);
  }
});

test('diagnostic JSON emits only finite allowlisted scalars, not foreign keys, payloads or toJSON hooks', () => {
  const startup = evaluateColdStartBudget(42, 10);
  const scroll = summarizeScrollBench([3, 10, 1], 90);
  const memory = drift([200, 300, 100]);
  const expected = JSON.stringify({ startup, scroll, memory });
  for (const part of [startup, scroll, memory]) {
    part.path = '/private/fixture';
    part.token = 'synthetic';
    part.toJSON = () => assert.fail('serialized an input object');
  }
  assert.deepEqual(JSON.parse(formatPerfProfilingReport(startup, scroll, memory)), JSON.parse(expected));
  startup.coldMs = 'private';
  scroll.maxMs = Infinity;
  scroll.withinBudget = 'private';
  memory.netGrowthKb = NaN;
  memory.stable = 'private';
  const result = formatPerfProfilingReport(startup, scroll, memory);
  assert.doesNotMatch(result, /private|token|NaN|Infinity|null|\//);
  assert.equal(JSON.parse(result).startup.coldWithinBudget, false);
  assert.equal(formatPerfProfilingReport(), '{}');
});

test('profiling rechecks scroll budgets and clamps malformed counters without losing signed growth', () => {
  const scroll = summarizeScrollBench([10]);
  const memory = drift([110, 100]);
  const report = () => JSON.parse(formatPerfProfilingReport(undefined, scroll, memory));
  scroll.targetHz = 999;
  scroll.jankRatio = 5;
  scroll.jankFrames = 9;
  assert.deepEqual(report().scroll, {
    targetHz: 240, count: 1, p50Ms: 10, p95Ms: 10, p99Ms: 10, maxMs: 10,
    jankFrames: 1, jankRatio: 1, withinBudget: false
  });
  scroll.targetHz = -10;
  scroll.jankRatio = -1;
  scroll.jankFrames = -1;
  scroll.withinBudget = false;
  assert.deepEqual(report().scroll, summarizeScrollBench([10], 30));
  scroll.targetHz = NaN;
  assert.equal(report().scroll.targetHz, 60);
  scroll.withinBudget = true;
  for (const invalid of [NaN, -1, Infinity]) {
    scroll.p95Ms = invalid;
    const sanitized = report().scroll;
    assert.equal(sanitized.withinBudget, false);
    assert.deepEqual(JSON.parse(formatPerfProfilingReport(undefined, sanitized)).scroll, sanitized);
  }
  scroll.p95Ms = 0;
  scroll.count = -1;
  scroll.jankFrames = 1;
  scroll.jankRatio = 1;
  assert.equal(report().scroll.jankRatio, 0);
  assert.equal(report().scroll.withinBudget, false);
  assert.equal(report().memory.netGrowthKb, -10);
  Object.assign(memory, { count: -1, baselineKb: -1, peakKb: NaN, finalKb: Infinity, netGrowthKb: -Infinity,
    postTrimRecoveryKb: -5, monotonicLeakStreak: -3, url: 'https://example.test' });
  assert.deepEqual(report().memory, {
    count: 0, baselineKb: 0, peakKb: 0, finalKb: 0, netGrowthKb: 0,
    postTrimRecoveryKb: 0, monotonicLeakStreak: 0, stable: false
  });
});

// Execute the Hypium bodies themselves so the stress workloads cannot drift
// apart. Only SDK boundaries are simulated; Node does not measure device performance.
const hooks = registerHooks({
  resolve(specifier, context, next) {
    if (specifier.startsWith('@kit.') || specifier.endsWith('.so') || specifier === '@ohos/hypium') {
      return { url: 'bench:' + specifier, shortCircuit: true };
    }
    // The SDK build copies this checked-in codec to generated/Wire.
    if (specifier === '../generated/Wire') return resolveArkTSImport('./rustcore/Wire.ts', context.parentURL);
    if (context.parentURL?.includes('/entry/src/') && specifier.startsWith('.')) {
      return resolveArkTSImport(specifier, context.parentURL);
    }
    return next(specifier, context);
  },
  load(url, context, next) {
    const module = source => ({ format: 'module', shortCircuit: true, source });
    if (url === 'bench:@ohos/hypium') return module(`
      import assert from 'node:assert/strict';
      export const cases = new Map();
      export const describe = (_, fn) => fn();
      export const it = (name, _, fn) => cases.set(name, fn);
      export const expect = actual => ({ assertTrue: () => assert.equal(actual, true),
        assertFalse: () => assert.equal(actual, false), assertEqual: value => assert.equal(actual, value) });
    `);
    if (url.endsWith('.so')) return module('export default undefined;');
    if (url.startsWith('bench:')) return module(`
      export const AbilityConstant = { MemoryLevel: { MEMORY_LEVEL_MODERATE: 0 } }, appMemoryOptimizer = {};
      export class FrameCallback {}
      export const UIContext = {}, window = {}, displaySync = {}, hiAppEvent = {}, jsLeakWatcher = {}, taskpool = {};
      let ticks = 0, reads = 0;
      export const systemDateTime = { TimeType: { ACTIVE: 1 }, getUptime: (_, ns) => ++ticks * (ns ? 1e6 : 1) };
      export const hidebug = {
        getAppVMMemoryInfo: () => ({ heapUsed: 1000 + (reads++ % 8) * 32 }),
        getVMRuntimeStat: () => Math.floor(reads / 8)
      };
      export const common = {}, relationalStore = {}, cert = {}, cryptoFramework = {}, deviceInfo = {},
        rcp = {}, socket = {}, connection = {}, bundleManager = {}, hilog = {}, i18n = {},
        util = { generateRandomUUID: () => 'fixture' }, url = { URL: { parseURL: value => new URL(value) } };
    `);
    if (url.endsWith('.ets')) {
      const source = readFileSync(new URL(url), 'utf8').replace(/@(ObservedV2|Trace|Concurrent)\s+/g, '');
      return module(stripTypeScriptTypes(source));
    }
    return next(url, context);
  }
});
const { HarmonyPerfMonitor } = await import('../entry/src/main/ets/platform/HarmonyPerfMonitor.ets');
const { NativeMemoryOptimizer } = await import('../entry/src/main/ets/platform/NativeMemoryOptimizer.ets');
const { cases } = await import('@ohos/hypium');
const { hidebug } = await import('@kit.PerformanceAnalysisKit');
const { systemDateTime } = await import('@kit.BasicServicesKit');
const { default: suite } = await import('../entry/src/ohosTest/ets/test/PerformanceAndLeaks.test.ets');
hooks.deregister();

test('export uses rendered startup timings and does not modify live cadence or retain a benchmark', t => {
  let clock = 10;
  const optimizer = new NativeMemoryOptimizer({ canUseCapability: () => false });
  const monitor = new HarmonyPerfMonitor({ nowMs: () => clock, readMemory: atMs => ({ atMs, vmHeapUsedKb: 500 }) }, optimizer);
  t.after(() => monitor.dispose());
  assert.equal(JSON.parse(monitor.exportProfilingDiagnostic()).startup.withinBudget, false);
  monitor.markAbilityCreate();
  monitor.markWindowStageCreate();
  monitor.onForeground();
  const context = { postFrameCallback: cb => { clock += 12; cb.onIdle(1); } };
  monitor.onContentLoaded(context, true);
  monitor.onBackground();
  monitor.onForeground({ getMainWindowSync: () => ({ getUIContext: () => context }) });
  const scroll = summarizeScrollBench([90, 20], 60);
  const memory = drift([100, 110, 105]);
  assert.deepEqual(JSON.parse(monitor.exportProfilingDiagnostic(scroll, memory)), {
    startup: evaluateColdStartBudget(12, 12), scroll, memory
  });
  assert.equal(monitor.snapshot().frames.sampleCount, 0);
  assert.deepEqual(Object.keys(JSON.parse(monitor.exportProfilingDiagnostic())), ['startup']);
  monitor.dispose();
  assert.equal(optimizer.reportListenerCount, 0);
  assert.equal(monitor.activeHandleCount, 0);
  assert.equal(JSON.parse(monitor.exportProfilingDiagnostic()).startup.withinBudget, false);
});

test('headless resumes wait for a ready render even when the model finishes late', t => {
  for (const readyBeforeIdle of [true, false]) {
    let clock = 10;
    const queue = [];
    const optimizer = new NativeMemoryOptimizer({ canUseCapability: () => false });
    const monitor = new HarmonyPerfMonitor({
      nowMs: () => clock, readMemory: atMs => ({ atMs, vmHeapUsedKb: 500 }),
      postResumeFrame: callback => queue.push(callback)
    }, optimizer);
    t.after(() => monitor.dispose());
    monitor.markAbilityCreate();
    monitor.markWindowStageCreate();
    monitor.onForeground();
    monitor.onContentLoaded({ postFrameCallback: callback => callback.onIdle(1) }, false);
    monitor.onBackground();
    monitor.onForeground();
    if (readyBeforeIdle) monitor.onModelReady();
    queue.shift().onIdle(1);
    if (!readyBeforeIdle) monitor.onModelReady();
    assert.equal(monitor.snapshot().startup.warmCount, 0);
    clock += 15;
    queue.shift().onIdle(1);
    assert.equal(monitor.snapshot().startup.warm.ttiMs, 15);
    monitor.dispose();
  }
});

test('pressure prunes only inactive entries, counts real removals and releases subscriptions', () => {
  const optimizer = new NativeMemoryOptimizer({ canUseCapability: () => false });
  const cache = new BoundedLruMap(4);
  let active = 'a';
  const stop = optimizer.addInactiveCacheTrim(cache, () => active);
  const session = { draft: 'fixture' };
  cache.set('a', 1);
  cache.set('b', session);
  cache.set('c', 3);
  active = 'b';
  assert.equal(optimizer.handleMemoryLevel(2).trimListenersInvoked, 1);
  assert.equal(cache.size, 1);
  assert.equal(cache.get('b'), session);
  assert.equal(optimizer.cacheEvictionCount, 2);
  optimizer.handleMemoryLevel(0);
  assert.equal(optimizer.cacheEvictionCount, 2);
  active = 'uncached';
  optimizer.handleMemoryLevel(1);
  assert.equal(optimizer.cacheEvictionCount, 3);
  assert.equal(cache.size, 0);
  stop();
  cache.set('d', 4);
  assert.equal(optimizer.handleMemoryLevel(1).trimListenersInvoked, 0);
  assert.equal(cache.size, 1);
  optimizer.dispose();
  optimizer.addInactiveCacheTrim(cache, () => active);
  assert.equal(optimizer.listenerCount, 0);
});

suite();
assert.equal(cases.size, 11);
for (const name of [
  'verifies_cold_start_tti_budget_and_perf_telemetry_lifecycle',
  'classifies_monotonic_heap_growth_and_post_trim_recovery',
  'verifies_rapid_chat_switch_memory_stability_and_trim_recovery'
]) {
  test('host replay: ' + name, async t => {
    const previous = globalThis.canIUse;
    globalThis.canIUse = capability => capability === 'SystemCapability.MiscServices.Time';
    t.after(() => { globalThis.canIUse = previous; });
    await cases.get(name)();
  });
}

test('host replay: scroll yields between batches and excludes the yields from step timings', async t => {
  let now = 0;
  t.mock.method(systemDateTime, 'getUptime', () => ++now * 1e6);
  const timer = globalThis.setTimeout;
  let turns = 0;
  t.mock.method(globalThis, 'setTimeout', (resume, delay) => timer(() => {
    turns++;
    now += 50;
    resume();
  }, delay));
  const log = t.mock.method(console, 'info', () => {});
  await cases.get('verifies_500_message_long_chat_scroll_frame_pacing_and_timeline_lookup')();
  assert.equal(turns, 15);
  const line = log.mock.calls.find(call => call.arguments[0].includes('viewport_steps_500')).arguments[0];
  const { scroll } = JSON.parse(line.slice(line.indexOf('{')));
  assert.equal(scroll.count, 977);
  assert.equal(scroll.maxMs, 1);
});

test('switch replay tolerates missing HiDebug counters', async t => {
  const unavailable = () => { throw new Error('counter unavailable'); };
  t.mock.method(hidebug, 'getVMRuntimeStat', unavailable);
  t.mock.method(hidebug, 'getAppVMMemoryInfo', unavailable);
  await cases.get('verifies_rapid_chat_switch_memory_stability_and_trim_recovery')();
});

test('rising samples are bounded even when GC runs between observations or stats are unavailable', async t => {
  const run = cases.get('verifies_rapid_chat_switch_memory_stability_and_trim_recovery');
  let used = 1000;
  let increment = 32;
  let collections = 0;
  const stat = t.mock.method(hidebug, 'getVMRuntimeStat', () => ++collections);
  t.mock.method(hidebug, 'getAppVMMemoryInfo', () => ({ heapUsed: used += increment }));
  await run();
  assert.equal(collections, 2);
  stat.mock.mockImplementation(() => { throw new Error('GC unavailable'); });
  await run();
  increment = 4096;
  await assert.rejects(run, assert.AssertionError);
});
