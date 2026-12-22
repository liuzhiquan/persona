import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { registerHooks, stripTypeScriptTypes } from 'node:module';
import test from 'node:test';
import * as layout from '../entry/src/main/ets/core/WorkstationLayout.ts';
import * as windows from '../entry/src/main/ets/core/MultiWindowState.ts';
import * as input from '../entry/src/main/ets/core/TriFoldPeripherals.ts';
import * as keys from '../entry/src/main/ets/core/KeyboardShortcuts.ts';
import { resolveFoldLayout } from '../entry/src/main/ets/core/FoldPosture.ts';

const single = 'cover';
const dual = 'dual_unfolded';
const triple = 'trifold_unfolded';
const roundTrip = state => layout.deserializeWorkstationLayout(layout.serializeWorkstationLayout(state));

function budget(width, posture, scale = 1, master = 288, inspector = 320, collapsed = false, wants = true, inspectorMaxVp) {
  return layout.solveThreePaneBudget({
    windowWidthVp: width, posture, fontScale: scale, railWidthVp: 64, userCollapsed: collapsed,
    preferredMasterWidthVp: master, masterMinVp: 244, masterMaxVp: 420, detailMinVp: 340,
    preferredInspectorWidthVp: inspector, inspectorMaxVp, wantsInspector: wants, supportsInspector: true
  });
}

test('Mate XT uses the measured panels, including stale triple hardware reports on cover and portrait', () => {
  for (const [width, status, expected] of [[360, 22, 'trifold_single'], [744, 11, 'trifold_dual'],
    [1060, 11, 'trifold_triple'], [1080, 13, 'trifold_triple'], [559, 11, 'trifold_single']]) {
    const fold = resolveFoldLayout({ widthClass: 'lg', windowWidthVp: width, isFoldable: true,
      foldStatus: status, foldDisplayMode: 5, nativeHoverAvailable: false });
    assert.equal(layout.triFoldPanelMode(fold.posture, width), expected);
  }
  assert.equal(budget(360, single).detailWidth, 360);
  assert.equal(layout.triFoldPanelMode(triple, 819), 'trifold_dual');
  assert.equal(budget(819, triple).showInspector, false);
  assert.equal(budget(744, dual, 1, 288, 320, false, false).masterWidth, 288);
  assert.equal(budget(744, dual).collapsedRail, true);
  assert.equal(budget(900, triple).masterWidth, 244);
  assert.equal(budget(900, triple).inspectorWidth, 316);
  assert.equal(budget(1060, triple).masterWidth, 288);
  assert.equal(budget(1060, triple, 2).collapsedRail, true);
  for (const invalid of [NaN, Infinity, -Infinity, -100, 0]) {
    const b = budget(invalid, triple);
    assert.equal(b.masterWidth + b.detailWidth + b.inspectorWidth, 0);
    assert.equal(b.showInspector, false);
    assert.ok(Number.isFinite(layout.snapInspectorWidthOnRelease(invalid, 1060, 288, 340)));
  }
});

test('fractional live drags conserve every whole vp and protect scaled content before optional panes', () => {
  const samples = [0.85, 1, 1.15, 1.3, 1.6, 1.999, 2, 4, NaN, Infinity];
  for (const font of samples) {
    const growth = Number.isFinite(font) ? Math.max(0, Math.min(1, font - 1)) : 0;
    for (let w = 1; w <= 1680; w++) {
      for (const mode of [single, dual, triple, 'trifold_angled']) {
        const collapse = w % 11 === 0;
        const b = budget(w + 0.98, mode, font, w % 7 === 0 ? NaN : w / 2, w % 17 === 0 ? Infinity : 800 - w / 2, collapse);
        const widths = [b.masterWidth, b.detailWidth, b.inspectorWidth];
        assert.ok(widths.every(n => Number.isInteger(n) && n >= 0));
        assert.equal(widths.reduce((sum, n) => sum + n), w);
        assert.equal(b.showInspector, b.inspectorWidth > 0);
        assert.ok(b.detailWidth >= Math.min(w, 340 + Math.ceil(120 * growth)));
        if (w < 560 || mode === single) assert.equal(b.detailWidth, w);
        else if (collapse || b.collapsedRail) assert.equal(b.masterWidth, 64);
        else assert.ok(b.masterWidth >= 244 + Math.ceil(64 * growth) && b.masterWidth <= 420);
        if (b.showInspector) assert.ok(b.inspectorWidth >= 240 + Math.ceil(80 * growth) && b.inspectorWidth <= 640);
      }
    }
  }
});

test('an explicit inspector ceiling below the scaled floor hides it without sacrificing the sidebar', () => {
  for (const max of [0, 300, 319.99]) {
    const hidden = budget(1400, triple, 2, 360, 500, false, true, max);
    assert.deepEqual(hidden, budget(1400, triple, 2, 360, 500, false, false));
    assert.equal(hidden.inspectorWidth, 0);
    assert.equal(hidden.showInspector, false);
  }
  for (const max of [320, 333.9]) {
    assert.equal(budget(1400, triple, 2, 360, 500, false, true, max).inspectorWidth, Math.floor(max));
  }
});

test('ratios survive folds, restore, asynchronous hydration and hostile v2 maps without drift', () => {
  let state = layout.createDefaultWorkstationLayout();
  state = layout.applyMasterDragWidth(state, triple, 300, 244, 420, 1200);
  state = layout.applyInspectorDragWidth(state, triple, 360, 1200, 300, 340);
  state = layout.applyMasterDragWidth(state, dual, 280, 244, 360, 700);
  state = layout.applyInspectorDragWidth(state, dual, 260, 700, 64, 320);
  for (let fold = 0; fold < 300; fold++) {
    state = roundTrip(state);
    assert.equal(layout.resolvePreferredMasterWidth(state, single, 0, 360), 0);
    assert.equal(layout.resolvePreferredMasterWidth(state, dual, 0, 750), 300);
    assert.equal(layout.resolvePreferredMasterWidth(state, triple, 0, 1400), 350);
    assert.equal(layout.resolvePreferredInspectorWidth(state, triple, 0, 1400), 420);
    assert.equal(layout.resolveInspectorWidth(state, triple, 0, 1200, 300, 340), 360);
  }
  const max = layout.toggleInspectorMaximize(state, triple, 360, 1200, 300, 340);
  const restored = layout.toggleInspectorMaximize(roundTrip(max.state), triple, 640, 1400, 350, 340);
  assert.equal(restored.width, 420);
  const dirty = layout.createWorkstationHydrationDirty();
  dirty.widths[triple] = true;
  const local = layout.applyInspectorDragWidth(layout.createDefaultWorkstationLayout(), triple, 400, 1200, 300, 340);
  const merged = layout.mergeWorkstationLayoutHydration(state, local, dirty);
  assert.equal(layout.resolvePreferredInspectorWidth(merged, triple, 0, 1500), 500);
  assert.equal(layout.resolvePreferredMasterWidth(merged, dual, 0, 750), 300);
  assert.equal(layout.applyInspectorDragWidth(merged, triple, 0, 530, 288, 340), merged);
  assert.equal(layout.applyInspectorDragWidth(merged, triple, NaN, 1200, 288, 340), merged);
  const hostile = layout.deserializeWorkstationLayout('{"v":2,"masterRatios":{"__proto__":500000,"constructor":1,"cover":-1},"inspectorRatios":{"cover":1000000,"dual_unfolded":1.9}}');
  assert.deepEqual(hostile, layout.createDefaultWorkstationLayout());
});

function descriptor(kind, openedAtMs, hubId = 'hub', scope = 'primary') {
  return { kind, windowName: windows.subwindowNameForKind(kind), openedAtMs, hubId, scope,
    machineId: 'computer', sessionId: kind === 'screen' ? '' : 'session', manager: 'manager', tab: 0, title: kind };
}

test('detached windows isolate keyboard rings, reject old callbacks and retire generations after redock', () => {
  let state = windows.createInitialMultiWindowSnapshot();
  const screen = descriptor('screen', 1);
  state = windows.registerDetachedSubwindow(state, screen);
  state = windows.focusSecondaryPane(state, screen, 'chat', true);
  for (let generation = 1; generation <= 500; generation++) {
    const code = descriptor('code', generation);
    const stale = descriptor('code', generation - 1);
    const foreign = descriptor('code', generation, 'other');
    const old = state;
    state = windows.registerDetachedSubwindow(state, code);
    assert.equal(old.activeSubwindows.code, undefined);
    state = windows.focusSecondaryPane(state, code, 'workbench', false);
    assert.equal(state.focusByWindow.code.ringVisible, false);
    assert.equal(state.focusByWindow.screen.ringVisible, true);
    for (const wrong of [foreign, stale, screen]) {
      assert.equal(windows.unregisterDetachedSubwindow(state, 'code', wrong), state);
    }
    assert.equal(windows.focusSecondaryPane(state, foreign, 'master', true), state);
    assert.equal(windows.registerDetachedSubwindow(state, descriptor('code', generation + 10, 'other')), state);
    state = windows.unregisterDetachedSubwindow(state, 'code', code);
    assert.equal(state.focusByWindow.code, undefined);
    assert.equal(windows.registerDetachedSubwindow(state, code), state);
    assert.equal(windows.focusSecondaryPane(state, code, 'master', true), state);
    assert.equal(state.activeSubwindows.screen, screen);
  }
  assert.equal(windows.registerDetachedSubwindow(state, descriptor('__proto__', 900)), state);
  assert.equal(windows.registerDetachedSubwindow(state, descriptor('code', NaN)), state);
  assert.equal(windows.isDetachedOwnerStillValid('', 'primary', 'hub', 'primary', true, false), false);
  assert.equal(windows.isDetachedOwnerStillValid('demo', 'primary', '', 'primary', false, true), true);
});

test('directory ownership distinguishes primary hub changes from independent owner disconnects', () => {
  const code = descriptor('code', 1, 'secondary', 'other-scope');
  code.primaryScope = 'primary';
  code.primaryHubId = 'hub';
  let state = windows.registerDetachedSubwindow(windows.createInitialMultiWindowSnapshot(), code);
  state = windows.registerDetachedSubwindow(state, descriptor('terminal', 2));
  assert.deepEqual(windows.subwindowsToCloseOnScopeChange(state, 'primary', 'hub'), []);
  assert.equal(windows.subwindowsToCloseOnScopeChange(state, 'primary', 'replacement').length, 2);
  assert.deepEqual(windows.subwindowsToCloseOnDisconnect(state, 'other', 'other-scope', false), []);
  assert.deepEqual(windows.subwindowsToCloseOnDisconnect(state, 'secondary', 'other-scope', false), [code]);
  assert.deepEqual(windows.subwindowsToCloseOnForgetHub(state, 'secondary'), [code]);
});

test('Pulse hide, resume, teardown and stale generations preserve the independent code pane', () => {
  const code = descriptor('code', 3);
  let state = windows.registerDetachedSubwindow(windows.createInitialMultiWindowSnapshot(), code);
  const pulse = { kind: 'pulse', openedAtMs: 7, hubId: 'hub', scope: 'primary' };
  state = windows.reconcilePulseWindow(state, pulse, 'running');
  state = windows.focusSecondaryPane(state, pulse, 'workbench', true);
  assert.equal(state.focusByWindow.pulse.ringVisible, true);
  state = windows.reconcilePulseWindow(state, pulse, 'hidden');
  assert.equal(state.focusByWindow.pulse, undefined);
  assert.equal(windows.focusSecondaryPane(state, pulse, 'workbench', true), state);
  state = windows.reconcilePulseWindow(state, pulse, 'running');
  const foreign = { kind: 'pulse', openedAtMs: 7, hubId: 'other', scope: 'primary' };
  assert.equal(windows.reconcilePulseWindow(state, foreign, 'idle'), state);
  state = windows.reconcilePulseWindow(state, pulse, 'idle');
  assert.equal(state.floatViewScope, '');
  assert.equal(state.floatViewHubId, '');
  assert.equal(windows.reconcilePulseWindow(state, pulse, 'running'), state);
  assert.equal(state.activeSubwindows.code, code);
});

test('shortcuts cycle only visible panes, preserve typing and expose searchable, localized hints', () => {
  for (const panes of [['chat'], ['master', 'chat'], ['master', 'chat', 'workbench']]) {
    for (const pane of panes) {
      const next = input.cycleVisiblePane(pane, 1, panes);
      assert.equal(keys.cycleWorkstationPane(next, -1, panes), pane);
    }
  }
  for (const key of [' ', 'j', 'k', 'e', 'tab', '1', '/', '[']) {
    assert.equal(keys.resolveGlobalShortcut({ key, ctrlOrMeta: false, textInputFocused: true, listActive: true }), 'none');
  }
  for (const [key, expected] of [['1', 'toggle_pulse_window'], ['2', 'toggle_code_window'], ['3', 'toggle_screen_window'], ['tab', 'cycle_pane_prev']]) {
    const stroke = { key, ctrlOrMeta: true, shift: true, supportsInspector: true, textInputFocused: true };
    assert.equal(keys.resolveGlobalShortcut(stroke), expected);
    stroke.paletteOpen = true;
    assert.equal(keys.resolveGlobalShortcut(stroke), 'none');
    stroke.paletteOpen = false;
    stroke.alt = true;
    assert.equal(keys.resolveGlobalShortcut(stroke), 'none');
  }
  assert.equal(keys.resolveGlobalShortcut({ key: 'k', ctrlOrMeta: true, textInputFocused: true }), 'open_palette');
  const catalog = keys.groupedShortcutCatalog(true);
  assert.equal(keys.filterShortcutCatalog(catalog, 'dock shift', key => key)[0].items.length, 2);
  assert.deepEqual(keys.filterShortcutCatalog(catalog, 'eraser', key => key), []);
  const unavailable = { code: false, screen: false, pulse: false };
  assert.ok(keys.groupedShortcutCatalog(true, true, unavailable).flatMap(group => group.items)
    .every(item => !item.id.startsWith('window.')));
  const dockOnly = { code: true, screen: false, pulse: false };
  assert.deepEqual(keys.groupedShortcutCatalog(false, false, dockOnly).flatMap(group => group.items)
    .filter(item => item.wideOnly).map(item => item.id), ['window.code']);
  assert.ok(keys.groupedShortcutCatalog(false, true).flatMap(group => group.items).some(item => item.id === 'pane.next'));
  assert.ok(keys.groupedShortcutCatalog(false).flatMap(group => group.items).every(item => !item.wideOnly));
});

test('pointer hit testing has one owner on each divider; hover clamps and off-window context clicks fail closed', () => {
  const b = budget(1060, triple);
  for (let x = -10; x <= 1070; x += 0.5) {
    const hit = input.resolvePanePointer(b, 700, x, 60, true);
    if (x < 0 || x >= 1060) assert.equal(hit, null);
    else {
      assert.equal(hit.pane, x < 288 ? 'master' : x < 740 ? 'chat' : 'workbench');
      assert.equal(hit.action, 'context');
      assert.ok(hit.localX >= 0);
    }
  }
  assert.equal(input.resolvePanePointer(b, 700, -5, 710, false).y, 699);
  assert.equal(input.resolvePanePointer(b, 700, 740, 0, true).localX, 0);
  assert.equal(input.resolvePanePointer(budget(360, single), 300, 900, 50, false).pane, 'chat');
  assert.equal(input.resolvePanePointer(b, 700, 64, 700, true), null);
  for (const bad of [NaN, Infinity, -Infinity]) {
    assert.equal(input.resolvePanePointer(b, 700, 100, bad, false), null);
    assert.equal(input.resolvePanePointer(b, 700, bad, 100, true), null);
  }
});

test('trackpad rejects diagonal scroll, coasting, other finger counts and invalid coordinates before cycling', () => {
  const swipe = (dxVp, dyVp, velocityXVpPerSec, pinchFactor = 1, fingers = 2) =>
    input.trackpadIntent({ fingers, dxVp, dyVp, velocityXVpPerSec, pinchFactor });
  assert.equal(swipe(18, 1, 160), 'pane_next');
  assert.equal(swipe(-18, 1, -160), 'pane_prev');
  assert.equal(swipe(17, 0, 800), 'none');
  assert.equal(swipe(22, 18, 300), 'scroll');
  assert.equal(swipe(22, 0, 159), 'none');
  assert.equal(swipe(22, 0, -300), 'none');
  assert.equal(swipe(22, 0, 300, 1.1), 'pinch');
  assert.equal(swipe(22, 0, 300, 1, 3), 'none');
  assert.equal(input.pinchZoom(1, 0.1), 0.85);
  assert.equal(input.pinchZoom(1.5, 10), 2);
  assert.equal(input.pinchZoom(4, 10, true), 8);
  for (const bad of [NaN, Infinity, -Infinity]) {
    assert.equal(swipe(48, bad, 500), 'none');
    assert.equal(swipe(48, 1, bad), 'none');
    assert.equal(swipe(48, 1, 500, bad), 'none');
    assert.equal(input.pinchZoom(1.25, bad), 1.25);
    assert.equal(input.pinchZoom(bad, 1), 1);
  }
});

test('M-Pencil preserves tool during a stroke, suppresses trailing palms and normalizes pressure monotonically', () => {
  const pencil = new input.PencilInteraction();
  const hover = input.resolvePanePointer(budget(1060, triple), 640, 920, 55, false);
  pencil.hover(hover);
  assert.equal(pencil.hoverPreview, hover);
  assert.equal(pencil.doubleTap(100), true);
  for (const stamp of [NaN, Infinity, 90, 101, 319]) assert.equal(pencil.doubleTap(stamp), false);
  assert.equal(pencil.tool, 'eraser');
  pencil.beginStroke();
  pencil.hover(hover);
  assert.equal(pencil.hoverPreview, null);
  assert.equal(pencil.doubleTap(500), false);
  assert.equal(pencil.rejectPalm(Infinity), true);
  pencil.endStroke(600);
  assert.equal(pencil.rejectPalm(650), true);
  assert.equal(pencil.rejectPalm(700), false);
  assert.equal(pencil.doubleTap(710), true);
  assert.equal(pencil.tool, 'pen');
  let last = 0;
  for (let n = -500; n <= 1500; n++) {
    const p = input.pencilPressure(n / 1000);
    assert.ok(Number.isFinite(p) && p >= last && p <= 1);
    last = p;
  }
  for (const bad of [NaN, Infinity, -Infinity]) assert.equal(input.pencilPressure(bad), 0);
});

// Execute the model with the production core modules. Only the platform boundary
// and the services unrelated to this test are supplied by the host.
registerHooks({
  resolve(specifier, context, next) {
    if (specifier.startsWith('.') && !specifier.endsWith('.ts') && context.parentURL?.startsWith('file:')) {
      const file = new URL(specifier + '.ts', context.parentURL);
      if (existsSync(file)) return { url: file.href, shortCircuit: true };
    }
    return next(specifier, context);
  }
});

const ets = path => readFileSync(new URL('../entry/src/main/ets/' + path + '.ets', import.meta.url), 'utf8');
const modelSource = ets('models/ShellWorkstation');
const modelBody = modelSource.slice(modelSource.indexOf('export class ShellWorkstation'))
  .replace('export class', 'class').replace(/@(Trace|Computed) /g, '');
const bindings = Object.assign({
  WidthBreakpoint: { WIDTH_SM: 1, WIDTH_LG: 3, WIDTH_XL: 4 }, KeyType: { Down: 0 },
  Tokens: { collapsed: 64 }, Haptics: { tick() {}, selection() {}, tap() {} }, hilog: { info() {} },
  Motion: { run: (_ui, _motion, apply) => apply(), layout() {} }
}, layout, keys, windows, await import('../entry/src/main/ets/core/FoldPosture.ts'),
await import('../entry/src/main/ets/core/ShellRouteState.ts'), await import('../entry/src/main/ets/core/HoverFlexContinuity.ts'),
await import('../entry/src/main/ets/core/TriFoldCockpit.ts'));
const Shell = new Function(...Object.keys(bindings), stripTypeScriptTypes(modelBody) + '; return ShellWorkstation;')(...Object.values(bindings));

const nativeSource = ets('platform/NativeFloatWindow');
const nativeBody = nativeSource.slice(nativeSource.indexOf('export class NativeFloatWindow'),
  nativeSource.indexOf('export const nativeFloatWindow')).replace('export class', 'class').replace(/@Trace /g, '');
const nativeBindings = Object.assign({
  DefaultFloatWindowPlatformAdapter: class {}, LocalStorage: class { setOrCreate() {} },
  DETACHED_WINDOW_PAGE_PATH: 'pages/DetachedWindowPage'
}, windows, await import('../entry/src/main/ets/core/DetachedWindowSync.ts'));
const NativeWindows = new Function(...Object.keys(nativeBindings),
  stripTypeScriptTypes(nativeBody) + '; return NativeFloatWindow;')(...Object.values(nativeBindings));

function directoryWindows() {
  const native = new NativeWindows();
  const handles = [];
  native.setAdapterForTest({
    isFloatViewEnabled: () => false, getDeviceType: () => 'tablet',
    getDisplayMetrics: () => ({ widthPx: 1920, heightPx: 1080, density: 2 }),
    async createSubWindow(_stage, name) {
      if (handles.some(handle => handle.name === name && !handle.destroyed)) return undefined;
      const handle = {
        name,
        async loadContent() {}, async resize() {}, async moveWindowTo() {}, async showWindow() {},
        async destroyWindow() { this.destroyed = true; },
        onSubWindowClose(cb) { this.close = cb; }, offSubWindowClose() { this.close = undefined; }
      };
      handles.push(handle);
      return handle;
    }
  });
  native.bindWindowStage({});
  const owner = { profile: { id: 'secondary' }, scope: () => 'directory', connected: true };
  const open = (primaryHubId = 'hub') => native.openSubWindow({
    kind: 'code', owner, row: { id: 'session', machine: 'computer' }, primaryScope: 'primary', primaryHubId
  });
  return { native, handles, open };
}

test('native teardown and a queued close from A cannot unregister B or remove its close listener', async () => {
  const { native, handles, open } = directoryWindows();
  assert.equal(await open(), true);
  const first = native.currentSnapshot().activeSubwindows.code;
  assert.equal(first.primaryHubId, 'hub');
  const delayedClose = handles[0].close;
  const destroy = Promise.withResolvers();
  handles[0].destroyWindow = () => destroy.promise;
  const closing = native.closeSubWindow('code');
  assert.equal(await open(), true);
  const live = native.currentSnapshot();
  assert.ok(live.activeSubwindows.code.openedAtMs > first.openedAtMs);
  assert.equal(windows.unregisterDetachedSubwindow(live, 'code'), live);
  assert.equal(windows.unregisterDetachedSubwindow(live, 'code', first), live);
  delayedClose();
  destroy.resolve();
  await closing;
  assert.equal(native.currentSnapshot(), live);
  assert.equal(native.codeSubWindowOpen, true);
  handles[1].close();
  assert.equal(native.codeSubWindowOpen, false);
  assert.equal(native.currentSnapshot().activeSubwindows.code, undefined);
});

test('directory windows close on a primary hub switch with the same scope and on primary forget', async () => {
  const { native, handles, open } = directoryWindows();
  assert.equal(await open(), true);
  await native.reconcileScope('primary', 'hub', true);
  assert.equal(native.codeSubWindowOpen, true);
  await native.reconcileScope('primary', 'new-hub', true);
  assert.equal(handles[0].destroyed, true);
  assert.equal(await open('new-hub'), true);
  await native.forgetProfile('new-hub');
  assert.equal(handles[1].destroyed, true);
  assert.equal(native.codeSubWindowOpen, false);
});

test('scope replacement during native show lets B open immediately and retires only the orphan', async () => {
  const { native, handles, open } = directoryWindows();
  const showing = Promise.withResolvers();
  const finish = Promise.withResolvers();
  const first = open();
  handles[0].showWindow = () => { showing.resolve(); return finish.promise; };
  await showing.promise;
  const staleClose = handles[0].close;
  await native.reconcileScope('primary', 'replacement', true);
  assert.equal(await open('replacement'), true);
  staleClose();
  finish.resolve();
  assert.equal(await first, false);
  assert.equal(handles[0].destroyed, true);
  assert.equal(native.currentSnapshot().activeSubwindows.code.primaryHubId, 'replacement');
  await native.closeSubWindow('code');
  assert.equal(handles[1].destroyed, true);
});

test('an offline primary switch cancels a pending directory open, unlike an unrelated detail disconnect', async () => {
  const { native, handles, open } = directoryWindows();
  const { shell, host } = workstation();
  host.floatWindow = native;
  const showing = Promise.withResolvers();
  const finish = Promise.withResolvers();
  const pending = open();
  handles[0].showWindow = () => { showing.resolve(); return finish.promise; };
  await showing.promise;
  host.model().scope = () => 'offline';
  host.model().connected = false;
  shell.clearContinuity();
  await native.reconcileScope('offline', 'hub', false);
  finish.resolve();
  assert.equal(await pending, false);
  assert.equal(handles[0].destroyed, true);
  assert.equal(native.codeSubWindowOpen, false);
  const related = open();
  await native.reconcileScope('other-detail', 'other', false);
  assert.equal(await related, true);
  shell.dispose();
});

test('native Pulse permission from a retired scope cannot block or close the replacement', async () => {
  const native = new NativeWindows();
  const oldPermission = Promise.withResolvers();
  const newPermission = Promise.withResolvers();
  let attempts = 0;
  native.setAdapterForTest({
    isFloatViewEnabled: () => true, getFloatViewLimits: () => undefined,
    getDisplayMetrics: () => ({ density: 2 }),
    requestFloatViewPermission: () => (++attempts === 1 ? oldPermission : newPermission).promise,
    createFloatView: async () => ({
      async setUIContext() {}, async setWindowSize() {}, async start() {}, async stop() {},
      onStateChange() {}, offStateChange() {}
    })
  });
  native.bindWindowStage({}, {});
  const old = native.toggleFloatPulse({ hubId: 'hub', scope: 'first' });
  await native.reconcileScope('second', 'hub', true);
  const current = native.toggleFloatPulse({ hubId: 'hub', scope: 'second' });
  assert.equal(attempts, 2);
  oldPermission.resolve(true);
  assert.equal(await old, false);
  assert.equal(await native.openFloatPulse(), false);
  assert.equal(attempts, 2);
  newPermission.resolve(true);
  assert.equal(await current, true);
  assert.equal(native.currentSnapshot().floatViewScope, 'second');
  await native.closeFloatPulse();
});

function workstation() {
  const saved = [];
  const focused = [];
  const closed = [];
  const env = { windowWidthPx: 1200, windowHeightPx: 840, fontScale: 1, isFoldable: true, foldStatus: 11,
    foldDisplayMode: 5, syncPosture() {} };
  const model = { profile: { id: 'hub' }, connected: true, scope: () => 'primary', directoryOwnerFor: () => model,
    selected: { kind: 'session', id: 'new', machine: 'computer', key: () => 'new' },
    saveView: async (_key, raw) => saved.push(layout.deserializeWorkstationLayout(raw)), loadView: async () => '' };
  const ui = { getWindowWidthBreakpoint: () => env.windowWidthPx > 800 ? 3 : 1, px2vp: value => value,
    getFocusController: () => ({ requestFocus: id => focused.push(id) }) };
  const native = { snapshot: windows.createInitialMultiWindowSnapshot(), currentSnapshot: () => native.snapshot,
    isPCOrTablet: () => false, hasWindowStage: () => true, floatViewSupported: true, reconcilePrimaryOwner() {},
    closeSubWindowIfIdentityMatches: async (kind, expected) => {
      closed.push(expected.openedAtMs);
      native.snapshot = windows.unregisterDetachedSubwindow(native.snapshot, kind, expected);
    } };
  const host = { environment: env, model: () => model, detailModel: () => model, ui: () => ui,
    phoneWidth: () => env.windowWidthPx, phoneHeight: () => env.windowHeightPx,
    floatWindow: native, desktopStatusBar: { setCodeDetached() {} }, screenRow: () => undefined,
    sidebarMounted: () => true, narrowFullscreen: () => false, clearPhoneHeaderHeight() {}, clearNarrowFullscreen() {},
    textInputFocused: () => false, listActive: () => true, keyName: key => key, paletteOpen: () => false };
  const shell = new Shell(host);
  function key(keyCode, ctrl = false, shift = false, alt = false) {
    let stopped = false;
    shell.handleFoldKeyEvent({ keyCode, type: 0, metaKey: 0, stopPropagation: () => { stopped = true; },
      getModifierKeyState: ([name]) => ({ Ctrl: ctrl, Shift: shift, Alt: alt })[name] });
    return stopped;
  }
  return { shell, key, env, host, native, saved, focused, closed };
}

test('Escape dismisses only an overlay while editing and F6 can leave chat in either direction', () => {
  const { shell, host, focused, key } = workstation();
  let overlay = true;
  host.dismissTopOverlay = () => {
    const dismissed = overlay;
    overlay = false;
    return dismissed;
  };
  host.textInputFocused = () => true;
  assert.equal(key('escape', false, true), false);
  assert.equal(key('escape', true), false);
  assert.equal(key('escape', false, false, true), false);
  assert.equal(key('escape'), true);
  assert.equal(overlay, false);
  assert.equal(key('esc'), false);
  assert.equal(shell.listKeyboardSeq, 0);
  assert.equal(key('f6', true), false);
  assert.equal(key('f6', false, false, true), false);
  assert.equal(key('f6'), true);
  assert.equal(key('f6', false, true), true);
  assert.equal(key('f6', false, true), true);
  assert.equal(key('f6'), true);
  assert.deepEqual(focused, ['fold.workbench.tab.pulse', 'chat.input', 'shell.peer', 'chat.input']);
  host.paletteOpen = () => true;
  assert.equal(key('f6'), false);
  assert.equal(key('f6', false, true), false);
  overlay = true;
  assert.equal(key('escape'), true);
  shell.dispose();
});

test('HUD handles Escape before the filter IME and on bubbling, and pages only visible results', () => {
  const source = ets('components/ShortcutCheatSheetHud');
  assert.match(source, /Search\([\s\S]*?\.onKeyPreIme\(.*!this\.composing && this\.handleHudKey\(event\)/);
  assert.match(source, /\.onAppear\(.*focusHudControl\('shortcut.hud.filter'\)/);
  assert.match(source, /\.onKeyEvent\(.*this\.handleHudKey\(event\)/);
  assert.match(source, /Scroll\(this\.results\)/);
  const body = source.slice(source.indexOf('  private handleHudKey('), source.indexOf('  private setFilterFocus('));
  const codes = { KEYCODE_ESCAPE: 1, KEYCODE_PAGE_UP: 2, KEYCODE_PAGE_DOWN: 3, KEYCODE_F6: 4, KEYCODE_TAB: 5 };
  const Hud = new Function('KeyCode', 'KeyType', stripTypeScriptTypes('class Hud { ' + body + ' }') + ';return Hud;')(codes, { Down: 0 });
  const hud = new Hud();
  const calls = [];
  hud.onClose = () => calls.push('close');
  hud.focusHudControl = id => calls.push(id);
  hud.results = { scrollPage: ({ next }) => calls.push(next ? 'next' : 'prev') };
  hud.filteredGroups = [];
  const send = (keyCode, modifier = '', type = 0) => hud.handleHudKey({ keyCode, type,
    metaKey: Number(modifier === 'Meta'), getModifierKeyState: ([key]) => modifier === key,
    stopPropagation: () => calls.push('stop') });
  for (const mod of ['Shift', 'Ctrl', 'Alt', 'Meta']) assert.equal(send(1, mod), false);
  assert.equal(send(1, '', 1), false);
  assert.equal(send(3), false);
  hud.filteredGroups = keys.groupedShortcutCatalog(true);
  hud.composing = true;
  assert.equal(send(3), false);
  hud.composing = false;
  hud.filterFocused = true;
  assert.equal(send(4), true);
  hud.filterFocused = false;
  assert.equal(send(4, 'Shift'), true);
  assert.equal(send(5), false);
  assert.equal(send(5, 'Ctrl'), true);
  assert.deepEqual(calls.splice(0), ['stop', 'shortcut.hud.close', 'stop', 'shortcut.hud.filter', 'stop', 'shortcut.hud.filter']);
  assert.equal(send(3), true);
  assert.equal(send(2), true);
  assert.equal(send(1), true);
  assert.deepEqual(calls, ['next', 'stop', 'prev', 'stop', 'stop', 'close']);
});

test('every HUD entry names a bound keyboard path, including both directions of each window toggle', async () => {
  const { shell, host, native, key } = workstation();
  const calls = [];
  host.screenRow = () => ({ id: 'screen-machine' });
  native.toggleSubWindow = async request => {
    calls.push(request.kind);
    assert.equal(request.primaryHubId, 'hub');
    const live = descriptor(request.kind, 4);
    live.sessionId = request.kind === 'screen' ? '' : 'new';
    native.snapshot = windows.registerDetachedSubwindow(native.snapshot, live);
    return true;
  };
  native.toggleFloatPulse = async () => {
    const active = !native.floatPulseActive;
    calls.push(active ? 'pulse' : 'stop');
    native.floatPulseActive = active;
    native.snapshot = windows.reconcilePulseWindow(native.snapshot,
      { kind: 'pulse', openedAtMs: 1, scope: 'primary', hubId: 'hub' }, active ? 'running' : 'idle');
    return active;
  };
  for (const item of keys.KEYBOARD_SHORTCUT_CATALOG) {
    assert.ok(item.keys.length && !item.id.startsWith('pointer.'), item.id);
    if (item.category === 'composer') {
      assert.ok(['composer.send', 'composer.newline'].includes(item.id));
      assert.match(ets('components/Conversation'), /onKeyPreIme.*observeReturnModifiers/);
      assert.match(ets('models/ConversationDecisionDockModel'), /KEYCODE_ENTER[\s\S]*triggerShortcutSend\(\)[\s\S]*modified\('Shift'\)/);
      continue;
    }
    if (item.category === 'palette') {
      const aliases = { '↑': 'arrowup', '↓': 'arrowdown' };
      for (const label of item.keys) assert.notEqual(keys.resolvePaletteKeyAction(aliases[label] || label), 'none');
      continue;
    }
    for (const label of item.id === 'list.jk' ? item.keys : item.keys.slice(-1)) {
      const stroke = { key: label, ctrlOrMeta: item.keys.includes('⌘/Ctrl'), shift: item.keys.includes('Shift'),
        supportsInspector: true, listActive: true };
      assert.notEqual(keys.resolveGlobalShortcut(stroke), 'none', item.id);
      if (item.id.startsWith('window.')) {
        for (let i = 0; i < 2; i++) {
          assert.equal(key(label, stroke.ctrlOrMeta, stroke.shift), true);
          await new Promise(resolve => setImmediate(resolve));
        }
      }
    }
  }
  assert.deepEqual(calls, ['pulse', 'stop', 'code', 'screen']);
  assert.deepEqual(windows.listActiveSubwindows(native.snapshot), []);
  shell.dispose();
});

test('maximize and rejected drag before hydration preserve the saved inspector ratio', async () => {
  for (const maximize of [true, false]) {
    const { shell, host, saved } = workstation();
    const loaded = layout.applyInspectorDragWidth(layout.createDefaultWorkstationLayout(), triple, 390, 1200, 300, 340);
    const load = Promise.withResolvers();
    host.model().loadView = () => load.promise;
    const hydration = shell.hydrateWorkstationLayout();
    if (maximize) shell.handleInspectorMaximizeToggle();
    else {
      // The measured width disappears between preview and commit.
      Object.defineProperty(shell, 'cockpitBudget', { value: shell.cockpitBudget });
      Object.defineProperty(shell, 'foldLayout', { value: shell.foldLayout });
      shell.effectiveWindowWidthVp = () => 0;
      shell.handleInspectorResize(410, true);
    }
    assert.equal(saved.length, 0);
    load.resolve(layout.serializeWorkstationLayout(loaded));
    await hydration;
    assert.equal(shell.workstationLayout.inspectorRatios[triple], loaded.inspectorRatios[triple]);
    assert.equal(saved.length, maximize ? 1 : 0);
    if (maximize) {
      assert.equal(saved[0].maximizedByPosture[triple], true);
      shell.handleInspectorMaximizeToggle();
      assert.equal(shell.effectiveInspectorWidth(), 390);
    }
    shell.dispose();
  }
});

test('maximize then restore before hydration still uses the saved ratio rather than a transient default', async () => {
  const { shell, host } = workstation();
  const loaded = layout.applyInspectorDragWidth(layout.createDefaultWorkstationLayout(), triple, 390, 1200, 300, 340);
  host.model().loadView = async () => layout.serializeWorkstationLayout(loaded);
  const hydration = shell.hydrateWorkstationLayout();
  shell.handleInspectorMaximizeToggle();
  shell.handleInspectorMaximizeToggle();
  await hydration;
  assert.equal(shell.workstationLayout.maximizedByPosture[triple], false);
  assert.equal(shell.effectiveInspectorWidth(), 390);
  shell.dispose();
});

test('pending toggles deduplicate per epoch and a stale completion cannot unlock the newer operation', async () => {
  for (const pulse of [false, true]) {
    const { shell, host, native } = workstation();
    const pending = [Promise.withResolvers(), Promise.withResolvers()];
    let attempts = 0;
    native[pulse ? 'toggleFloatPulse' : 'toggleSubWindow'] = () => pending[attempts++].promise;
    const toggle = () => pulse ? shell.toggleFloatPulseWindow() : shell.togglePopOutWindow('code');
    const old = toggle();
    host.model().scope = () => 'replacement';
    shell.clearContinuity();
    const current = toggle();
    assert.equal(attempts, 2);
    pending[0].resolve(false);
    await old;
    await toggle();
    assert.equal(attempts, 2);
    pending[1].resolve(false);
    await current;
    shell.dispose();
  }
});

test('real shell saves committed ratios only, resets disappearing focus and never leaks a preview across folds', async () => {
  const { shell, env, saved, focused, key, host } = workstation();
  await shell.hydrateWorkstationLayout();
  shell.handleInspectorResize(360, true);
  assert.equal(saved.length, 1);
  assert.equal(layout.resolvePreferredMasterWidth(saved[0], triple, 0, 1500), 390);
  assert.equal(layout.resolvePreferredInspectorWidth(saved[0], triple, 0, 1500), 450);
  shell.handleInspectorResize(410, false);
  assert.equal(shell.effectiveInspectorWidth(), 410);
  shell.persistFoldWorkbenchTab(1);
  assert.equal(saved.at(-1).widthsByPosture[triple], 360);
  assert.equal(key('f6'), true);
  assert.deepEqual(focused, ['fold.workbench.tab.code']);
  assert.equal(shell.paneFocusRingVisible, true);
  env.windowWidthPx = 360;
  shell.updateBreakpoint();
  assert.equal(shell.focusedPane, 'chat');
  assert.equal(shell.paneFocusRingVisible, false);
  assert.equal(shell.cockpitBudget.detailWidth, 360);
  shell.handleInspectorResize(410, true);
  assert.equal(saved.length, 2);
  host.textInputFocused = () => true;
  assert.equal(key('j'), false);
  assert.equal(key('f6'), false);
  assert.equal(key('2', true, true, true), false);
  assert.equal(key('k', true, false, true), false);
  assert.equal(shell.listKeyboardSeq, 0);
  shell.dispose();
});

test('real shell docks an existing generation even on cover and ignores a stale open after owner reset', async () => {
  const { shell, env, native, closed, key } = workstation();
  const other = workstation();
  assert.equal(other.key('tab', true), true);
  const old = descriptor('code', 1);
  native.snapshot = windows.registerDetachedSubwindow(native.snapshot, old);
  native.codeSubWindowOpen = true;
  env.windowWidthPx = 360;
  assert.equal(key('2', true, true), true);
  await Promise.resolve();
  assert.deepEqual(closed, [1]);
  native.codeSubWindowOpen = false;
  assert.equal(key('2', true, true), false);
  env.windowWidthPx = 1200;
  const open = Promise.withResolvers();
  let attempts = 0;
  native.toggleSubWindow = () => { attempts++; return open.promise; };
  const pending = shell.togglePopOutWindow('code');
  await shell.togglePopOutWindow('code');
  assert.equal(attempts, 1);
  shell.clearContinuity();
  const replacement = descriptor('code', 2);
  replacement.sessionId = 'new';
  native.snapshot = windows.registerDetachedSubwindow(native.snapshot, replacement);
  assert.equal(key('tab', true), true);
  open.resolve(true);
  await pending;
  assert.equal(native.snapshot.activeSubwindows.code, replacement);
  assert.deepEqual(closed, [1]);
  assert.equal(shell.paneFocusRingVisible, true);
  shell.dispose();
  assert.equal(other.shell.focusedPane, 'workbench');
  assert.equal(other.shell.paneFocusRingVisible, true);
  other.shell.dispose();
});


test('standalone peripheral surfaces isolate pen capture and classify gestures without a UI binding', () => {
  const b = budget(1200, triple);
  const surface = new input.PaneSurface(b, 840);
  assert.equal(surface.pointer(b.masterWidth, 50, true).pane, 'chat');
  surface.pencilHover(1199, 60);
  assert.equal(surface.pencil.hoverPreview.pane, 'workbench');
  surface.pencil.beginStroke();
  assert.equal(surface.pencil.rejectPalm(1), true);
  assert.equal(new input.PaneSurface(b, 840).pencil.rejectPalm(1), false);
  assert.equal(surface.zoom(1.5, 1.9, false), 2);
  assert.equal(surface.pressure(0.5), 0.5);
  assert.equal(surface.gesture({ fingers: 2, dxVp: -48, dyVp: 1, velocityXVpPerSec: -220, pinchFactor: 1 }), 'pane_prev');
});

test('Pulse completion after an owner change cannot close a replacement or clear a newer focus ring', async () => {
  const { shell, native, key } = workstation();
  const open = Promise.withResolvers();
  native.toggleFloatPulse = () => open.promise;
  const pending = shell.toggleFloatPulseWindow();
  shell.clearContinuity();
  key('tab', true);
  const pulse = { kind: 'pulse', hubId: 'hub', scope: 'primary', openedAtMs: 99 };
  native.snapshot = windows.reconcilePulseWindow(native.snapshot, pulse, 'running');
  open.resolve(true);
  await pending;
  assert.equal(native.snapshot.floatViewState, 'running');
  assert.equal(shell.paneFocusRingVisible, true);
  shell.dispose();
});
