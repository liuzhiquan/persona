import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { registerHooks, stripTypeScriptTypes } from 'node:module';
import test from 'node:test';
import { resolveArkTSImport } from './support/arkts-import.mjs';
import {
  clampHoverCrease, resolveHoverSplitGeometry, resolveFoldLayout, selectHorizontalFoldCrease,
  FOLD_STATUS_EXPANDED as expanded, FOLD_STATUS_FOLDED as folded, FOLD_STATUS_HALF_FOLDED as half
} from '../entry/src/main/ets/core/FoldPosture.ts';
import {
  computeFoldOverlayClearance, FoldOverlayFrame, FoldPostureSessionSnapshot, foldInspectorWidth, inspectorTabIndex
} from '../entry/src/main/ets/core/FoldPostureStress.ts';

const ets = new URL('../entry/src/main/ets/', import.meta.url);
const read = path => readFileSync(new URL(path, ets), 'utf8');
const hooks = registerHooks({
  resolve(specifier, context, next) {
    if (context.parentURL?.startsWith(ets.href) && specifier.startsWith('.')) {
      return resolveArkTSImport(specifier, context.parentURL);
    }
    return next(specifier, context);
  },
  load(url, context, next) {
    if (url.endsWith('ShellBannerMetrics.ets')) return {
      format: 'module', shortCircuit: true,
      source: stripTypeScriptTypes(read(url).replace(/@(ObservedV2|Trace)\s+/g, ''))
    };
    return next(url, context);
  }
});
const { ShellBannerMetrics } = await import('../entry/src/main/ets/models/ShellBannerMetrics.ets');
const { swarmSelectionDigest } = await import('../entry/src/main/ets/core/SwarmFoldInspector.ts');
const { planPostureTransition } = await import('../entry/src/main/ets/core/TriFoldCockpit.ts');
const { applyInspectorOpenForPosture, createDefaultWorkstationLayout, solveThreePaneBudget } =
  await import('../entry/src/main/ets/core/WorkstationLayout.ts');
hooks.deregister();

function frame(status, width, scale = 1, height = 773) {
  const f = new FoldOverlayFrame();
  f.foldStatus = status;
  f.foldDisplayMode = status === folded ? 2 : 1;
  f.widthVp = width;
  f.heightVp = height;
  f.creaseTopVp = 377.75; // stale native seam is also delivered while leaving hover
  f.creaseHeightVp = 18.5;
  f.fontScale = scale;
  return f;
}

function checkRegions(f, c) {
  for (const value of Object.values(c)) assert.ok(Number.isFinite(value) && value >= 0, String(value));
  const right = f.widthVp - c.inspectorWidthVp;
  const regions = [
    ['demo', 0, 0, right, c.demoHeightVp],
    ['call', 0, c.callTopVp, right, c.callTopVp + c.callHeightVp],
    ['recording', 0, c.recordingTopVp, right, c.recordingTopVp + c.recordingHeightVp]
  ];
  if (c.inspectorWidthVp) regions.push(['inspector', right, 0, f.widthVp, c.inspectorHeightVp]);
  if (f.foldStatus === half && f.creaseHeightVp > 0) {
    assert.ok(c.creaseTopVp <= f.creaseTopVp && c.creaseBottomVp >= f.creaseTopVp + f.creaseHeightVp);
    regions.push(['crease', 0, c.creaseTopVp, f.widthVp, c.creaseBottomVp]);
  } else assert.equal(c.creaseBottomVp, c.creaseTopVp);
  for (const [i, [name, x, y, r, b]] of regions.entries()) {
    assert.ok(x >= 0 && y >= 0 && r > x && b > y && r <= f.widthVp && b <= f.heightVp, name);
    for (const [other, x2, y2, r2, b2] of regions.slice(i + 1)) {
      assert.ok(x >= r2 || x2 >= r || y >= b2 || y2 >= b, `${name} overlaps ${other}: ${JSON.stringify(c)}`);
    }
  }
}

test('100 rapid cover, expanded, hover and book samples preserve one session and one layout frame', () => {
  const session = new FoldPostureSessionSnapshot('owner');
  session.inspectorOpen = true;
  session.select(0, 'machine:session');
  session.reconcile(720, expanded);
  session.rememberScroll(0, 418.5);
  const metrics = new ShellBannerMetrics();
  const owner = new Object();
  for (let i = 0; i < 100; i++) {
    const status = [folded, expanded, half, expanded, half][i % 5];
    const cover = status === folded;
    const width = cover ? 390 + i % 41 : 720 + (i * 13) % 121;
    const f = frame(status, width, [0.85, 1, 1.3, 1.6, 2][Math.floor(i / 5) % 5]);
    const hover = status === half && i % 2 === 0;
    if (!hover) f.creaseHeightVp = 0;
    const layout = resolveFoldLayout({ windowWidthVp: width, widthClass: cover ? 'sm' : 'md',
      isFoldable: true, foldStatus: status, foldDisplayMode: f.foldDisplayMode, nativeHoverAvailable: hover });
    assert.equal(layout.hoverMode, hover);
    const show = session.reconcile(width, status);
    assert.equal(show, !cover);
    if (!show) session.rememberScroll(0, 0);
    assert.equal(session.inspectorOpen, true);
    assert.equal(session.activeTab, 0);
    assert.equal(session.scrollOffset(0), 418.5);
    assert.equal(session.swarmSelection, 'machine:session');
    metrics.syncFoldFrame(f);
    metrics.syncCallOverlay(true, show, true, cover ? 32 : 0);
    metrics.reserveInspector(owner, show ? foldInspectorWidth(layout.inspectorWidth, width, 64, 320) : 0);
    metrics.setDemoStripHeight(42.25 + i % 17);
    metrics.setCallPillHeight(i % 2 ? 52.5 : 113.75);
    const c = metrics.clearance();
    assert.equal(c.inspectorWidthVp, show ? 268 : 0);
    assert.equal(c.callTopVp, metrics.callReturnPillTopPadding());
    assert.equal(c.recordingTopVp, metrics.demoStripHeightVp + metrics.activeRecordingBannerTopPadding());
    assert.ok(c.recordingTopVp >= c.callTopVp + metrics.callPillHeightVp + 8);
    checkRegions(f, c);
  }
});

test('all five regions stay disjoint at fractional sizes and 0.85–2x; oversized stacks move the call below the hinge', () => {
  for (const width of [390, 410, 430, 707, 720, 760, 840]) {
    const wide = width >= 660;
    for (const status of wide ? [expanded, half] : [folded]) {
      for (const scale of [0.85, 1, 1.25, 1.5, 1.75, 2]) {
        for (const top of [180.25, 256, 377.8]) {
          const f = frame(status, width, scale);
          f.creaseTopVp = top;
          f.callRows = 2;
          for (const measured of [0, 52.5, 120, 175]) {
            const c = computeFoldOverlayClearance({ frame: f, isWide: wide, isDemo: true,
              compactNavInset: 44, demoStripHeightVp: 40 + 8 * scale, callPillVisible: true,
              callPillHeightVp: measured, inspectorWidthVp: 268, recordingHeightVp: 52 + 12 * scale });
            checkRegions(f, c);
            if (measured) assert.equal(c.callHeightVp, measured);
            if (status === half && top < 181) {
              assert.ok(c.callTopVp >= c.creaseBottomVp + 8);
              assert.equal(c.recordingPaddingVp, 4);
            } else if (status !== half) assert.ok(c.recordingTopVp >= c.callTopVp + c.callHeightVp + 8);
          }
        }
      }
    }
  }
});

test('the real transition planner retains open intent when temporary bounds drop the inspector', () => {
  const workstation = applyInspectorOpenForPosture(createDefaultWorkstationLayout(), 'dual_unfolded', true);
  let previous = { nextPosture: '', inspectorOpen: false, inspectorUserToggled: false, inspectorTab: 2 };
  for (const width of [720, 660, 659, 660, 623, 624, 720, 390, 720]) {
    const nextLayout = resolveFoldLayout({ windowWidthVp: width, widthClass: 'md', isFoldable: true,
      foldStatus: width === 390 ? folded : expanded, foldDisplayMode: 1, nativeHoverAvailable: false });
    const plan = planPostureTransition({ previousPosture: previous.nextPosture, nextLayout, workstation,
      currentInspectorOpen: previous.inspectorOpen, currentInspectorUserToggled: previous.inspectorUserToggled,
      currentInspectorTab: previous.inspectorTab, currentCollapsed: !!previous.collapsed,
      currentInspectorCollapsedRail: !!previous.inspectorCollapsedRail, hasProfile: true, narrowFullscreen: false,
      oldWide: previous.nextPosture === 'dual_unfolded', nextWide: nextLayout.navigationMode === 'split' });
    const budget = solveThreePaneBudget({ windowWidthVp: width, railWidthVp: 64, preferredMasterWidthVp: nextLayout.masterWidth,
      masterMinVp: nextLayout.masterMin, masterMaxVp: nextLayout.masterMax, detailMinVp: nextLayout.detailMin,
      preferredInspectorWidthVp: nextLayout.inspectorWidth, wantsInspector: plan.inspectorOpen,
      supportsInspector: nextLayout.supportsInspector, userCollapsed: false });
    assert.equal(budget.showInspector, width >= 624);
    assert.equal(plan.inspectorTab, 2);
    previous = plan;
  }
});

test('window origin, keyboard occlusion and recording presence govern relocation, not a sliver below the seam', () => {
  const f = frame(half, 720, 1, 170);
  f.windowTopVp = 200;
  f.creaseTopVp = 340;
  f.creaseHeightVp = 18;
  f.recordingVisible = false;
  const input = { frame: f, isWide: true, isDemo: true, compactNavInset: 0, demoStripHeightVp: 42,
    callPillVisible: true, callPillHeightVp: 52, inspectorWidthVp: 268 };
  const top = computeFoldOverlayClearance(input);
  assert.equal(top.creaseTopVp, 140);
  assert.equal(top.callTopVp, 50);
  assert.equal(top.callHeightVp, 52);
  f.heightVp = 600;
  f.recordingVisible = true;
  const lower = computeFoldOverlayClearance(input);
  assert.equal(lower.callTopVp, 166);
  f.keyboardHeightVp = 430;
  assert.ok(computeFoldOverlayClearance(input).callTopVp < 140);
  f.keyboardHeightVp = 486;
  input.callPillVisible = false;
  assert.equal(computeFoldOverlayClearance(input).recordingTopVp, 46, 'only the trailing spacer is occluded');
  f.windowTopVp = 400;
  const offscreen = computeFoldOverlayClearance(input);
  assert.equal(offscreen.creaseTopVp, offscreen.creaseBottomVp);
});

test('a recording that cannot fit above the hinge moves first, with or without a call', () => {
  const f = frame(half, 720);
  f.creaseTopVp = 106;
  const input = { frame: f, isWide: true, isDemo: true, compactNavInset: 0, demoStripHeightVp: 56,
    callPillVisible: false, callPillHeightVp: 110, inspectorWidthVp: 268 };
  for (const visible of [false, true]) {
    input.callPillVisible = visible;
    const c = computeFoldOverlayClearance(input);
    assert.ok(c.recordingTopVp >= c.creaseBottomVp + 8);
    assert.equal(c.recordingTopVp, 56 + c.recordingPaddingVp);
    assert.ok(c.recordingTopVp + c.recordingHeightVp <= f.heightVp);
    if (visible) {
      assert.ok(c.callTopVp >= c.recordingTopVp + c.recordingHeightVp + 8);
      assert.equal(c.callHeightVp, 110);
    } else assert.equal(c.callHeightVp, 0);
  }
  f.creaseTopVp = 118;
  input.callPillHeightVp = 52;
  const separate = computeFoldOverlayClearance(input);
  assert.ok(separate.callTopVp + separate.callHeightVp <= separate.creaseTopVp);
  assert.ok(separate.recordingTopVp >= separate.creaseBottomVp + 8);
});

test('IME cannot crowd a call out of a compact window or leave dead padding', () => {
  const f = frame(expanded, 390, 1, 640);
  const input = { frame: f, isWide: false, isDemo: false, compactNavInset: 32, demoStripHeightVp: 0,
    callPillVisible: true, callPillHeightVp: 112, inspectorWidthVp: 0 };
  for (const visible of [98, 140, 180]) {
    f.keyboardHeightVp = f.heightVp - visible;
    const c = computeFoldOverlayClearance(input);
    assert.ok(c.callHeightVp >= 48);
    assert.ok(c.callTopVp + c.callHeightVp <= visible);
    assert.equal(c.recordingPaddingVp, c.callTopVp + c.callHeightVp + 8);
  }
  f.recordingVisible = false;
  assert.equal(computeFoldOverlayClearance(input).recordingPaddingVp, 4);
});

test('compact wins against stale width; bounded hysteresis, user dismissal and tab-specific offsets survive jitter', () => {
  const s = new FoldPostureSessionSnapshot('A');
  s.inspectorOpen = true;
  assert.equal(s.reconcile(707, folded, 4), true);
  assert.equal(s.reconcile(840, folded), false);
  assert.equal(s.reconcile(390, expanded), false);
  assert.equal(s.reconcile(623, expanded), false);
  assert.equal(s.reconcile(624, expanded), true);
  assert.equal(s.reconcile(622, half), true);
  assert.equal(s.reconcile(619, half), false);
  assert.equal(s.reconcile(623, half), false);
  assert.equal(s.reconcile(720, half), true);
  s.select(0, 'one');
  s.rememberScroll(0, 280);
  s.select(2, 'one');
  s.rememberScroll(2, 620);
  s.rememberScroll(0, 0);
  for (const bad of [NaN, Infinity, -40]) s.rememberScroll(2, bad);
  assert.equal(s.scrollOffset(0), 280);
  assert.equal(s.scrollOffset(2), 620);
  s.select(0, 'two');
  assert.equal(s.scrollOffset(0), 0);
  assert.equal(s.scrollOffset(2), 620);
  s.inspectorOpen = false;
  assert.equal(s.reconcile(720, expanded), false);
  assert.equal(new FoldPostureSessionSnapshot('B').swarmSelection, '');
});

test('crease edges round outwards; off-window and corrupt samples cannot inflate the pane budget', () => {
  assert.deepEqual(resolveHoverSplitGeometry(773.5, 377.75, 18.5),
    { active: true, topPaneHeightVp: 377, creaseBandVp: 20, bottomPaneHeightVp: 376 });
  assert.equal(clampHoverCrease(700, 692.5, 80).creaseBandVp, 8);
  assert.equal(resolveHoverSplitGeometry(700, 692.5, 80).active, false);
  assert.equal(selectHorizontalFoldCrease([{ left: 0, top: -1, width: 720, height: 8 }]).valid, false);
  let previous = 0;
  for (let width = 390; width <= 840; width++) {
    const pane = foldInspectorWidth(480, width, 64, 320);
    assert.ok(pane >= previous && pane <= width - 384);
    previous = pane;
    const layout = resolveFoldLayout({ windowWidthVp: width, widthClass: 'md', isFoldable: true,
      foldStatus: half, foldDisplayMode: 1, nativeHoverAvailable: false });
    if (layout.navigationMode === 'split') {
      assert.ok(layout.masterMin <= layout.masterWidth && layout.masterWidth <= layout.masterMax);
      assert.ok(layout.masterWidth + layout.detailMin <= width);
    }
  }
  for (const bad of [-1, NaN, Infinity, -Infinity]) {
    assert.equal(foldInspectorWidth(288, bad, 64, 320), 0);
    assert.equal(resolveHoverSplitGeometry(773, bad, 12).active, false);
    const f = frame(half, bad, bad, bad);
    f.creaseTopVp = f.creaseHeightVp = f.callRows = bad;
    const c = computeFoldOverlayClearance({ frame: f, isWide: true, isDemo: true, callPillVisible: true,
      compactNavInset: bad, callPillHeightVp: bad, demoStripHeightVp: bad, inspectorWidthVp: bad, defaultTopVp: bad });
    for (const v of Object.values(c)) assert.ok(Number.isFinite(v) && v >= 0);
  }
});

test('posture and inspector changes preserve unchanged Areas, filter jitter and fence late releases', () => {
  const metrics = new ShellBannerMetrics();
  const first = new Object(), next = new Object();
  metrics.syncCallOverlay(true, true, true, 0);
  metrics.syncFoldFrame(frame(expanded, 720));
  metrics.reserveInspector(first, 268);
  metrics.setCallPillHeight(110);
  metrics.setDemoStripHeight(54);
  metrics.syncFoldFrame(frame(expanded, 720));
  assert.equal(metrics.callPillHeightVp, 110);
  const mode = frame(expanded, 720);
  mode.foldDisplayMode = 2;
  metrics.syncFoldFrame(mode);
  metrics.syncFoldFrame(frame(half, 720));
  metrics.reserveInspector(first, 260);
  metrics.setDemoStripHeight(54.49);
  metrics.setCallPillHeight(109.51);
  assert.equal(metrics.demoStripHeightVp, 54);
  assert.equal(metrics.callPillHeightVp, 110);
  assert.equal(metrics.clearance().recordingTopVp, 54 + 8 + 110 + 8);
  metrics.setDemoStripHeight(54.5);
  metrics.setCallPillHeight(110.5);
  assert.equal(metrics.demoStripHeightVp, 54.5);
  assert.equal(metrics.callPillHeightVp, 110.5);
  metrics.reserveInspector(next, 280);
  metrics.reserveInspector(first, 0);
  metrics.releaseInspector(first);
  assert.equal(metrics.clearance().inspectorWidthVp, 280);
  metrics.releaseInspector(next);
  assert.equal(metrics.clearance().inspectorWidthVp, 0);
  metrics.setCallPillHeight(128);
  metrics.syncCallOverlay(true, false, true, 30);
  assert.equal(metrics.callPillHeightVp, 128);
  metrics.syncCallOverlay(false, false, true, 30);
  metrics.setCallPillHeight(128);
  assert.equal(metrics.callPillHeightVp, 0);
  assert.equal(metrics.activeRecordingBannerTopPadding(6), 6);
  metrics.syncCallOverlay(false, false, false, 30);
  assert.equal(metrics.demoStripHeightVp, 0);
});

function componentMethods(source, methods, deps = {}) {
  const body = methods.map(name => {
    const match = source.match(new RegExp(`^  (?:@Computed )?(?:private )?(?:get )?${name}(?:\\(|: )[^]*?^  }`, 'm'));
    assert.ok(match, name);
    return match[0].replace('@Computed ', '');
  }).join('\n');
  const code = stripTypeScriptTypes(`class Component { ${body} }`);
  return new Function(...Object.keys(deps), `return ${code}`)(...Object.values(deps));
}

test('real panel methods remount without serializing a board, restore after content growth, and fence replacement owners', () => {
  const source = read('components/FoldInspectorPanel.ets');
  const methods = ['activeOwner', 'visitScope', 'beginVisit', 'swarmSelectionFromOwner', 'syncPanelBounds',
    'availableWindowWidth', 'boundedPanelWidth', 'rememberScroll', 'restoreScroll', 'aboutToDisappear',
    'swarmOwnerChanged', 'swarmSelectionKey', 'panelHeight', 'scrollSource'];
  assert.match(source, /const key: \[string, number\] = \[owner.scope\(\), owner.connectionGeneration\(\)\]/);
  assert.match(source, /@Local private restoringSelection:/);
  assert.match(source, /@Local private visitGeneration:/);
  const Panel = componentMethods(source, methods, {
    FoldPostureSessionSnapshot, foldInspectorWidth, inspectorTabIndex, swarmSelectionDigest, foldVisits: new WeakMap(),
    ScrollSource: { DRAG: 0, FLING: 1, SCROLL_BAR_FLING: 2 },
    InspectorLayoutFrame: class { constructor(fn) { this.onFrame = fn; } }
  });
  const metrics = new ShellBannerMetrics();
  const row = id => ({ kind: 'session', id, session: id, machine: 'machine', key: () => id, data: () => ({}) });
  let generation = 1;
  const model = { selected: row('a'), sessions: [row('a')], profile: { id: 'hub' },
    scope: () => 'hub', connectionGeneration: () => generation };
  const scrolls = [], frames = [];
  const mount = (status, tab) => {
    const panel = Object.assign(new Panel(), {
      model, bannerMetrics: metrics, initialTab: tab, windowWidthVp: 720, masterWidthVp: 64, detailMinVp: 320,
      env: { windowWidthVp: 720, foldStatus: status }, panelWidth: 268, scrollingTab: -1,
      swarmOwnerEpoch: 1, getUIContext: () => ({ postFrameCallback: frame => frames.push(frame) }),
      pulseScroller: { currentOffset: () => ({ yOffset: 182 }), scrollTo: options => scrolls.push(options.yOffset) },
      swarmController: { dispose() {} }, floatWindow: { syncHub: { currentEnvelope: null } }
    });
    panel.beginVisit();
    return panel;
  };
  const first = mount(expanded, 0);
  first.scrollingTab = 0;
  first.rememberScroll(0, first.pulseScroller);
  first.env.foldStatus = folded;
  first.syncPanelBounds();
  assert.equal(first.presenting, false);
  first.aboutToDisappear();
  model.selected = row('');
  const resumed = mount(half, 0);
  assert.equal(resumed.workbenchTab, 0);
  assert.equal(resumed.swarmSelectionFromOwner(model).id, 'a');
  resumed.pulseScroller.currentOffset = () => ({ yOffset: 0 });
  resumed.restoreScroll(0, resumed.pulseScroller);
  assert.deepEqual(scrolls, [182]);
  model.selected = row('b');
  assert.equal(resumed.swarmSelectionFromOwner(model).id, 'b');
  const dismissed = resumed.visit;
  resumed.aboutToDisappear();
  assert.equal(dismissed.inspectorOpen, false, 'parent dismissal without a close button click');
  const shortcut = mount(expanded, 1);
  assert.equal(shortcut.workbenchTab, 1);
  shortcut.aboutToDisappear();
  generation++;
  model.selected = row('');
  const replaced = mount(expanded, 2);
  assert.equal(replaced.workbenchTab, 2);
  assert.equal(replaced.swarmSelectionFromOwner(model), null);
  assert.equal(replaced.visit.scrollOffset(0), 0);
  replaced.machinesScroller = replaced.pulseScroller;
  replaced.machinesScroller.currentOffset = () => ({ yOffset: 83 });
  replaced.scrollingTab = 2;
  replaced.rememberScroll(2, replaced.machinesScroller);
  replaced.detailModel = { ...model, selected: row('x') };
  replaced.swarmOwnerChanged();
  assert.equal(replaced.scrollingTab, -1);
  assert.equal(replaced.visit.scrollOffset(2), 0);
  replaced.detailModel = undefined;
  replaced.swarmOwnerChanged();
  replaced.machinesScroller.currentOffset = () => ({ yOffset: 51 });
  frames.shift().onFrame();
  assert.deepEqual(scrolls, [182], 'ignore the superseded owner');
  frames.shift().onFrame();
  assert.deepEqual(scrolls, [182, 83]);
  const oldDigest = replaced.swarmSelectionKey;
  generation++;
  replaced.scrollingTab = 2;
  replaced.swarmOwnerChanged();
  assert.notEqual(replaced.swarmSelectionKey, oldDigest);
  for (const momentum of [1, 2]) {
    replaced.scrollSource(2, momentum);
    replaced.rememberScroll(2, replaced.machinesScroller);
  }
  assert.equal(replaced.scrollingTab, -1);
  frames.shift().onFrame();
  assert.deepEqual(scrolls, [182, 83, 0], 'reset an equal-sized view after reconnect');
  const replacement = mount(half, 2);
  replaced.panelWidth = 240;
  replaced.syncPanelBounds();
  replaced.aboutToDisappear();
  metrics.syncCallOverlay(false, true, false, 0);
  metrics.syncFoldFrame(frame(half, 720));
  assert.equal(metrics.clearance().inspectorWidthVp, 268);
  assert.equal(replacement.visit.inspectorOpen, true);
  replacement.rootTopVp = 37.75;
  assert.equal(replacement.panelHeight(), 377 - 37.75);
  replacement.rootTopVp = 390;
  assert.equal(replacement.panelHeight(), 0);
  const tiny = frame(half, 720);
  for (const top of [0, 22, 179.99, 650]) {
    tiny.creaseTopVp = top;
    metrics.syncFoldFrame(tiny);
    assert.equal(metrics.clearance().inspectorHeightVp, tiny.heightVp);
    assert.equal(replacement.panelHeight(), '100%');
  }
  // Overlay teardown must leave inspector ownership intact.
  metrics.resetOverlay();
  assert.equal(metrics.ownsInspector(replacement.pulseScroller), true);
  // Same-tick fold unmount before @Monitor updates presenting must preserve visit.inspectorOpen.
  replacement.env.foldStatus = folded;
  replacement.aboutToDisappear();
  assert.equal(replacement.visit, undefined);
  const afterSameTickFold = mount(expanded, 2);
  assert.equal(afterSameTickFold.visit.inspectorOpen, true);
  // Hinged cramped keyboard layout keeps a reachable call control above the hinge.
  const crampedHinge = frame(half, 720);
  crampedHinge.heightVp = 720;
  crampedHinge.creaseTopVp = 80;
  crampedHinge.creaseHeightVp = 16;
  crampedHinge.keyboardHeightVp = 592;
  crampedHinge.recordingVisible = true;
  const cramped = computeFoldOverlayClearance({
    frame: crampedHinge, isWide: true, isDemo: false, compactNavInset: 0,
    demoStripHeightVp: 0, callPillVisible: true, callPillHeightVp: 48,
    inspectorWidthVp: 0, defaultTopVp: 4
  });
  assert.ok(cramped.callHeightVp >= 48, 'hinged IME layout preserves reachable call control');
  assert.ok(cramped.callTopVp + cramped.callHeightVp <= cramped.creaseTopVp, 'call stays above hinge');
});

test('host follows the mounted Index gate, excludes local capture, and releases the lower deck width', () => {
  const source = read('components/ShellOverlayHost.ets');
  const bannerId = 'shell.active_recording.banner';
  assert.ok(read('pages/IndexSheetHosts.ets').includes(`.id('${bannerId}')`));
  let attached = false, afterLayout, current;
  const observer = {
    on(event, fn) { assert.equal(event, 'didLayout'); afterLayout = fn; },
    off(event, fn) { assert.equal(event, 'didLayout'); assert.equal(fn, afterLayout); afterLayout = undefined; }
  };
  const ui = { getUIObserver: () => observer, px2vp: n => n,
    getFrameNodeById(id) { assert.equal(id, bannerId); return { isAttached: () => attached }; } };
  const Host = componentMethods(source, ['hasOtherRecording', 'syncBannerOverlay', 'stopRecordingObserver',
    'computeCallReturnPillTopPadding', 'readRecordingBanner'], {
    KnowledgeRecording: { activeCaptureId: () => 'local' }, FoldOverlayFrame, Tokens: { page: 16 }
  });
  const rows = ['local'];
  const host = Object.assign(new Host(), {
    model: { profile: { id: '' } }, recordings: { otherThan: id => rows.filter(row => row !== id) },
    getUIContext: () => ui, environment: {}, deviceState: {}, isCallPillActive: () => true,
    urgentCalls: { hasMinimizedCall: () => false, remoteLiveCalls: () => [] },
    bannerMetrics: { syncFoldFrame(f) { current = f; }, syncCallOverlay() {} }
  });
  host.syncBannerOverlay();
  assert.equal(current.recordingVisible, false);
  host.model.profile.id = 'hub';
  host.syncBannerOverlay();
  assert.equal(current.recordingVisible, false);
  assert.equal(afterLayout, undefined);
  rows.push('remote');
  host.syncBannerOverlay();
  assert.equal(current.recordingVisible, false, 'on recordings');
  attached = true;
  afterLayout();
  assert.equal(current.recordingVisible, true);
  const rendered = current;
  afterLayout();
  assert.equal(current, rendered, 'no repeat frame writes on an unchanged layout');
  attached = false;
  afterLayout();
  assert.equal(current.recordingVisible, false, 'route-only change');
  host.model.profile.id = '';
  host.syncBannerOverlay();
  assert.equal(afterLayout, undefined);
  const last = current;
  host.getUIContext = () => { throw new Error('detached'); };
  host.syncBannerOverlay();
  assert.equal(current, last);
  host.callClearance = { creaseTopVp: 180, creaseBottomVp: 200, inspectorHeightVp: 180, inspectorWidthVp: 268, callTopVp: 208 };
  assert.equal(host.computeCallReturnPillTopPadding().right, 16);
  host.callClearance.inspectorHeightVp = 773;
  assert.equal(host.computeCallReturnPillTopPadding().right, 16 + 268, 'unsplit inspector still occupies the right side');
  host.callClearance.callTopVp = 12;
  assert.equal(host.computeCallReturnPillTopPadding().right, 16 + 268);
});

test('shell and panel consume the same clearance; both inspector scroll surfaces restore after asynchronous content growth', () => {
  const overlay = read('components/ShellOverlayHost.ets');
  const panel = read('components/FoldInspectorPanel.ets');
  assert.match(overlay, /@Monitor\([^)]*'environment.foldStatus'[^)]*'environment.foldDisplayMode'/);
  assert.match(overlay, /syncFoldFrame\(frame\)/);
  assert.match(overlay, /layout.inspectorWidthVp/);
  assert.match(overlay, /callClearance.callHeightVp/);
  assert.match(panel, /reserveInspector\(/);
  assert.match(panel, /releaseInspector\(/);
  assert.match(panel, /inspectorHeightVp/);
  for (const name of ['pulseScroller', 'machinesScroller']) {
    assert.match(panel, new RegExp(`Scroll\\(this\\.${name}\\)`));
    assert.match(panel, new RegExp(`restoreScroll\\(\\d, this\\.${name}\\)`));
  }
});
