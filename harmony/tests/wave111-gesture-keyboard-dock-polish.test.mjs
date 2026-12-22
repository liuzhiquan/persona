import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import { rubberBandOffset, projectSwipeCommit, KeyboardDockFilter, PullRefreshController,
  BottomAnchorState } from '../entry/src/main/ets/core/GestureKeyboardPhysics.ts';
import { drawerPanTravel } from '../entry/src/main/ets/core/AssistantStripSwipe.ts';
import { computePhoneBottomBarRoomVp } from '../entry/src/main/ets/core/ShellRouteState.ts';
import { DirectionReadingCoordinator } from '../entry/src/main/ets/core/ConversationReading.ts';
import { TranscriptPaginationGuard, historyRetryMs } from '../entry/src/main/ets/core/TranscriptPaginationGuard.ts';

const read = path => readFileSync(new URL('../entry/src/main/ets/' + path, import.meta.url), 'utf8');
const index = read('pages/Index.ets');
const list = read('components/ConversationTranscriptList.ets');
const reader = read('models/ConversationTranscriptReading.ets');
const physics = read('core/GestureKeyboardPhysics.ts');
const invalid = [NaN, Infinity, -Infinity];

test('rubber band is continuous, symmetric and monotone with a finite asymptote', () => {
  for (const width of [1, 100, 380, 4096]) {
    let previous = -Infinity;
    for (let i = -200; i <= 300; i++) {
      const x = width * i / 100;
      const result = rubberBandOffset(x, width);
      assert.ok(result > previous && result > -width / 4 && result < 1.25 * width);
      assert.ok(Math.abs(result + rubberBandOffset(width - x, width) - width) < 1e-9);
      if (i >= 0 && i <= 100) assert.equal(result, x);
      previous = result;
    }
    assert.equal(rubberBandOffset(2 * width, width, 0), width);
    assert.ok(rubberBandOffset(width + 1e-6, width) > width + 0.99e-6);
    assert.equal(drawerPanTravel(width / 2, width, false), width / 2);
    assert.equal(drawerPanTravel(-width / 2, width, true), -width / 2);
    assert.ok(drawerPanTravel(width * 2, width, false) < width);
    assert.ok(drawerPanTravel(-width * 2, width, true) > -width);
  }
  for (const bad of invalid) {
    assert.equal(rubberBandOffset(bad, 10), 0);
    assert.ok(Number.isFinite(rubberBandOffset(Number.MAX_VALUE, 10, bad)));
  }
  for (const bad of [...invalid, -1, 0]) assert.equal(rubberBandOffset(100, bad), 0);
});

test('release projects slow motion, preserves the neutral zone, and respects flick reversals', () => {
  const open = (x, vx, wasOpen = false, options) => projectSwipeCommit(x, vx, 400, wasOpen, options).open;
  for (const wasOpen of [true, false]) {
    assert.equal(open(200, 0, wasOpen), wasOpen);
    assert.equal(open(24, 301, wasOpen), true);
    assert.equal(open(380, -301, wasOpen), false);
    assert.equal(open(180, 240, wasOpen), true);
    assert.equal(open(220, -240, wasOpen), false);
    assert.equal(open(100, 0, wasOpen), false);
    assert.equal(open(300, 0, wasOpen), true);
    assert.equal(open(NaN, 500, wasOpen), wasOpen);
  }
  assert.equal(open(30, 500, false, { flickVpPerSec: 600 }), false);
  assert.equal(open(210, 0, false, { hysteresis: 0 }), true);
  for (const width of [...invalid, -1, 0, 0.001, 380]) {
    for (const speed of [...invalid, -1e20, 0, 1e20]) {
      const d = projectSwipeCommit(10, speed, width, true, { projectionSeconds: NaN, hysteresis: Infinity });
      assert.ok(d.stiffness > 0 && d.stiffness < 1000 && Math.abs(d.damping - 2 * Math.sqrt(d.stiffness)) < 0.1);
      assert.ok(Math.abs(d.velocity) <= 12);
      if (!(width > 0 && Number.isFinite(width))) assert.equal(d.open, true);
    }
  }
});

test('IME jitter is measured from the last accepted height; zeroes cannot extend the deadline', () => {
  const dock = new KeyboardDockFilter();
  assert.equal(dock.update(1, 0), 1);
  assert.equal(dock.update(840, 1), 840);
  for (const px of [841, 839, 841.99]) assert.equal(dock.update(px, 2), 840);
  assert.equal(dock.update(842, 3), 842);
  assert.equal(dock.update(0, 10), 842);
  assert.equal(dock.remainingMs(90), 40);
  assert.equal(dock.update(841, 100), 842);
  assert.equal(dock.pending, false);
  for (const time of [150, 200, 269]) assert.equal(dock.update(0, time), 842);
  assert.equal(dock.remainingMs(269), 1);
  assert.equal(dock.update(0, 270), 0);
  assert.equal(dock.pending, false);
});

test('blur, untracked focus, explicit dismiss, posture reset, and bad samples', () => {
  const dock = new KeyboardDockFilter(40);
  for (const bad of [...invalid, -12]) assert.equal(dock.update(bad, bad), 0);
  dock.observe(500, 0, false);
  assert.equal(dock.observe(0, 1, false), 500);
  dock.reset();
  assert.equal(dock.heightPx, 0);
  assert.equal(dock.remainingMs(5), 0);
  assert.equal(dock.observe(501, 10, true), 501);
  dock.observe(501, 11, false);
  assert.equal(dock.observe(0, 12, false), 0);
  dock.observe(600, 20, true);
  dock.observe(0, 21, true);
  assert.equal(dock.observe(0, 22, false), 0);
  dock.update(500, 30);
  assert.equal(dock.update(NaN, 31), 500);
  assert.equal(dock.update(-1, 71), 0);
  dock.update(500, 80);
  assert.equal(dock.update(500, 81, true), 0);
  const instant = new KeyboardDockFilter(0);
  instant.update(300, 0);
  assert.equal(instant.update(0, 1), 0);
});

test('pull arms once, backs out, cancels away from top, and cannot steal a flight', () => {
  const pull = new PullRefreshController(50);
  assert.equal(pull.pull(49, true), 49);
  assert.equal(pull.release(), false);
  assert.equal(pull.pull(50, true), 50);
  assert.equal(pull.armed, true);
  assert.equal(pull.pull(-1, true), 49);
  assert.equal(pull.armed, false);
  assert.ok(pull.pull(1000, true) < 75);
  assert.equal(pull.pull(1, false), 0);
  assert.equal(pull.release(), false);
  pull.pull(60, true); pull.cancel();
  assert.equal(pull.release(), false);
  pull.pull(60, true); pull.pull(NaN, true);
  assert.equal(pull.release(), false);
  for (let i = 0; i < 3; i++) {
    pull.pull(25, true); pull.pull(25, true);
    assert.equal(pull.release(), true);
    pull.cancel();
    assert.equal(pull.pull(200, true), 0);
    assert.equal(pull.release(), false);
    assert.equal(pull.refreshing, true);
    pull.settle();
    assert.equal(pull.refreshing, false);
    assert.equal(pull.distanceVp, 0);
  }
});

test('a resize or programmatic scroll can neither detach nor reattach a reader', () => {
  const anchor = new BottomAnchorState();
  anchor.scroll(-500, false);
  assert.equal(anchor.shouldFollow, true);
  anchor.scroll(-1, true);
  anchor.scroll(600, false);
  assert.equal(anchor.settle(0), false);
  assert.equal(anchor.userDetached, true);
  for (const distance of [...invalid, -1, 36.01, 200]) {
    anchor.scroll(10, true);
    assert.equal(anchor.settle(distance), false);
    assert.equal(anchor.shouldFollow, false);
  }
  anchor.scroll(1, true);
  assert.equal(anchor.settle(36), true);
  assert.equal(anchor.shouldFollow, true);
  anchor.scroll(-80, true); anchor.reset();
  assert.equal(anchor.userDetached, false);
});

// Run actual ArkTS methods with only native bindings replaced. No device, timers or network needed.
function evaluate(source, name, deps) {
  const js = stripTypeScriptTypes(source.replace(/^import .*$/gm, '').replace(/^export /gm, '').replace(/@ObservedV2|@Trace /g, ''));
  return new Function(...Object.keys(deps), `${js}\nreturn ${name};`)(...Object.values(deps));
}
const ScrollSource = { DRAG: 1, SCROLLER: 2, FLING: 3, EDGE_EFFECT: 4, SCROLLER_ANIMATION: 5 };
const Reader = evaluate(reader, 'ConversationTranscriptReading', {
  BottomAnchorState, KeyboardDockFilter, PullRefreshController, DirectionReadingCoordinator, TranscriptPaginationGuard, historyRetryMs,
  FrameCallback: class {}, Scroller: class {}, ScrollSource, Edge: { Bottom: 'bottom' }, Tokens: { page: 16, gap: 8 },
  Motion: { keyboard: env => { env.animations++; return {}; }, run: (ui, param, action) => action() }
});
function viewport() {
  const frames = [], events = [], row = { y: 0, height: 500 };
  const env = { foreground: true, animations: 0, fontScale: 1, keyboardHeightPx: 0, activeTextInputCount: 1 };
  const model = { selected: { kind: 'session' }, connected: true, holdHistoryRendering: () => () => {},
    hasMoreMessages: true, oldestTranscriptSeq: 10 };
  const lines = [{ readingId: 'tail' }];
  const r = new Reader({ model: () => model, active: () => true, mounted: () => true, environment: () => env,
    lines: () => lines, showWelcome: () => false, photoOpen: () => false, readingHeader: () => undefined,
    getUIContext: () => ({ postFrameCallback: frame => frames.push(frame), vp2px: vp => vp * 2 }), latestDiameter: () => 54,
    searchHitId: () => '', decisionTool: () => undefined, availableWidth: () => 390, assistantDockVisible: () => true,
    fieldFocused: () => false, draftEditorOpen: () => false, stopEditing() {} });
  Object.assign(r.scroller, { scrollEdge: edge => events.push(edge), currentOffset: () => ({ yOffset: 0 }),
    getItemRect: () => row, isAtEnd: () => false });
  Object.assign(r, { readingRestoring: false, transcriptHeight: 500, lastVisibleIndex: 2 });
  r.attachViewport();
  const flush = () => frames.splice(0).forEach(frame => frame.onFrame(0));
  const ime = px => { env.keyboardHeightPx = px; r.keyboardHeightChanged(); };
  return { r, env, row, events, flush, ime, model };
}

const TouchType = { Down: 0, Up: 1, Move: 2, Cancel: 3 };
const List = evaluate(`class List {
  ${list.match(/^  private historyTouch\([^]*?^  }/m)[0]}
  ${list.match(/^  private postureChanged\(.*$/m)[0]}
  ${list.match(/^  private focusChanged\(.*$/m)[0]}
  scroll(offset: number, source: ScrollSource): void {
    ${list.match(/\.onWillScroll\(.*?=> \{([^]*?)\n      }\)/)[1]}
  }
}`, 'List', { TouchType });

test('a linked return or a keyboard-free posture change cannot animate the next stream update', () => {
  const { r, events, env, flush, ime } = viewport();
  const view = Object.assign(new List(), { reading: r });
  flush(); events.length = 0;
  view.postureChanged(); flush();
  assert.deepEqual(events, []);
  r.relationAnchor = { id: 'linked', offset: 10, atEnd: false };
  ime(800);
  r.relationAnchor = undefined;
  r.followReading(); flush();
  assert.deepEqual(events, ['bottom']);
  assert.equal(env.animations, 0);
  r.followReading(); ime(860); r.dockHeightChanged(); flush();
  assert.equal(env.animations, 1, 'a real keyboard transition upgrades an already scheduled frame');
  ime(900);
  r.relationAnchor = { id: 'linked', offset: 10, atEnd: false };
  r.followReading();
  r.relationAnchor = undefined;
  r.followReading(); flush();
  assert.equal(env.animations, 1, 'an interrupted follow cannot donate its keyboard motion');
  assert.equal(events.length, 3);
});

test('mounted reader coalesces dock, viewport, keyboard and stream in one frame; stale follow loses to drag', t => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 10 });
  const { r, row, events, ime, flush } = viewport();
  ime(800); r.dockHeightChanged(); r.transcriptViewportChanged(400); r.followReading(); flush();
  assert.deepEqual(events, ['bottom']);
  ime(0); t.mock.timers.tick(20); ime(801); r.transcriptViewportChanged(400.5); t.mock.timers.tick(200); flush();
  assert.equal(r.transcriptHeight, 400);
  assert.equal(events.length, 1);
  ime(0); t.mock.timers.tick(119); flush(); assert.equal(events.length, 1);
  t.mock.timers.tick(1); flush(); assert.equal(events.length, 2);
  ime(820); r.userScroll(-64, ScrollSource.DRAG); r.finishScroll(); flush();
  assert.equal(r.atEnd, false);
  assert.equal(events.length, 2);
  ime(0); t.mock.timers.tick(120);
  r.userScroll(500, ScrollSource.SCROLLER); r.scroller.isAtEnd = () => true; r.reachedLatest();
  r.dockHeightChanged(); r.transcriptViewportChanged(500); r.followReading(); r.pinLatest(); flush();
  assert.equal(events.length, 2);
  assert.equal(r.atEnd, false);
  r.scroller.isAtEnd = () => false;
  for (const gap of [37, 36]) {
    row.y = gap - r.transcriptEndInset();
    r.userScroll(60, ScrollSource.DRAG); r.finishScroll(); flush();
    assert.equal(r.atEnd, gap <= 36);
  }
  assert.equal(r.lastManualAnchor, undefined);
  assert.equal(events.length, 3);
  ime(900); ime(0); r.detachViewport(); t.mock.timers.tick(150); flush();
  assert.equal(events.length, 3);
});

test('mount replaces stale frames; a short-list overscroll stays pinned and a lost stop releases the rendering hold', () => {
  const { r, events, flush, model } = viewport();
  r.detachViewport();
  r.followReading();
  r.attachViewport();
  r.followReading(); flush();
  assert.deepEqual(events, ['bottom']);
  r.scroller.isAtEnd = () => true;
  r.userScroll(-24, ScrollSource.DRAG); r.sampleDragAnchor(); r.finishScroll();
  assert.equal(r.atEnd, true);
  let releases = 0;
  model.holdHistoryRendering = () => () => releases++;
  r.userScroll(-40, ScrollSource.DRAG);
  r.scroller.isAtEnd = () => false; r.sampleDragAnchor();
  r.scroller.isAtEnd = () => true; r.finishScroll();
  assert.equal(r.atEnd, false, 'resize cannot erase a real movement into history');
  r.userScroll(-50, ScrollSource.DRAG);
  r.detachViewport();
  assert.equal(releases, 2);
  assert.equal(r.userScrolling, false);
  assert.equal(r.scrollingByHand, false);
  r.attachViewport(); r.reachedLatest(); flush();
  assert.equal(r.atEnd, false);
});

test('only a released top drag requests history; edge callbacks and cancellation cannot duplicate it', () => {
  const { r } = viewport();
  const reads = [];
  r.loadEarlier = manual => { reads.push(manual); r.readingLoading = true; };
  const drag = (offset, source = ScrollSource.DRAG) => { r.userScroll(offset, source); r.trackHistoryPull(offset, source); };
  drag(-90, ScrollSource.SCROLLER); r.releaseHistoryPull(false);
  drag(-10); r.reachedEarliest(); r.releaseHistoryPull(false); r.finishScroll();
  drag(-80); r.releaseHistoryPull(true); r.finishScroll();
  drag(-80); r.scroller.currentOffset = () => ({ yOffset: 22 }); drag(15); r.releaseHistoryPull(false); r.finishScroll();
  assert.deepEqual(reads, []);
  r.scroller.currentOffset = () => ({ yOffset: 0 });
  drag(-30); drag(-30); r.reachedEarliest(); r.releaseHistoryPull(false); r.releaseHistoryPull(false);
  r.finishScroll(); drag(-90); r.releaseHistoryPull(false);
  assert.deepEqual(reads, [false]);
});

test('a second finger cancels even an armed pull and cannot release or rearm it', () => {
  const { r } = viewport();
  const view = Object.assign(new List(), { reading: r });
  let reads = 0;
  r.loadEarlier = () => { reads++; };
  const touch = (type, id, ...active) => view.historyTouch({ type, changedTouches: [{ id }],
    touches: active.map(id => ({ id })) });
  for (const join of [true, false]) {
    touch(TouchType.Down, 7, 7);
    view.scroll(-80, ScrollSource.DRAG);
    assert.ok(r.historyPull.armed);
    if (join) touch(TouchType.Down, 8, 7, 8);
    touch(TouchType.Up, 8, 7);
    assert.equal(r.historyPull.armed, false);
    view.scroll(-90, ScrollSource.DRAG);
    touch(TouchType.Up, 7);
    r.finishScroll();
    assert.equal(reads, 0);
  }
  touch(TouchType.Down, 9, 9);
  view.scroll(-80, ScrollSource.DRAG);
  touch(TouchType.Up, 9);
  assert.equal(reads, 1);
});

const shellMethods = ['startShellPan', 'finishShellPan', 'resetDockViewport', 'sampleDockHeight', 'phoneBottomBarRoom', 'onPageHide']
  .map(name => index.match(new RegExp(`^  (?:private )?${name}\\([^]*?^  }`, 'm'))[0]);
const Shell = evaluate(`class Shell {
  ${shellMethods.join('\n')}
  ${index.match(/^  onPageShow\(.*$/m)[0]}
  area(now: Area): void {
    ${index.match(/\.onAreaChange\(\(_old:Area,now:Area\) => \{([^]*?)\n      }\)/)[1]}
  }
  updatePan(event: GestureEvent): void {
    ${index.match(/\.onActionUpdate\(\(event:GestureEvent\) => (this\.phone\.movePhonePan[^]*?)\)\n/)[1]}
  }
}`, 'Shell', { KeyboardDockFilter, projectSwipeCommit, computePhoneBottomBarRoomVp, drawerPanTravel });
function shell() {
  const env = { foreground: true, windowHeightPx: 1600, keyboardHeightPx: 600, activeTextInputCount: 1 };
  const s = Object.assign(new Shell(), { environment: env, dockFilter: new KeyboardDockFilter(), dockTimer: -1,
    wide: () => false, look: { phoneNavigation: 'tabs' }, getUIContext: () => ({ px2vp: px => px / 2 }),
    phone: { updateSize(area) { this.phoneHeight = area.height; return false; } } });
  s.area({ height: 500 });
  s.resetDockViewport();
  return { s, env };
}

test('RESIZE room compensates only measured expansion, without adding another inset or retaining stale timers', t => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 10 });
  const { s, env } = shell();
  assert.equal(s.phoneBottomBarRoom(), 0);
  env.keyboardHeightPx = 0; s.sampleDockHeight();
  assert.equal(s.phoneBottomBarRoom(), 0);
  s.area({ height: 700 });
  assert.equal(s.phoneBottomBarRoom(), 200);
  env.keyboardHeightPx = 601; s.sampleDockHeight();
  assert.equal(s.phoneBottomBarRoom(), 200, 'reopening before contraction still holds the composer');
  s.area({ height: 500 }); t.mock.timers.tick(200);
  assert.equal(s.dockHeightPx, 600);
  assert.equal(s.phoneBottomBarRoom(), 0);
  s.area({ height: 800 });
  env.keyboardHeightPx = 0; s.sampleDockHeight();
  assert.equal(s.phoneBottomBarRoom(), 300, 'area expansion before the zero cannot replace the baseline');
  t.mock.timers.tick(120);
  assert.equal(s.phoneBottomBarRoom(), 0);
  env.keyboardHeightPx = 500; s.sampleDockHeight(); env.keyboardHeightPx = 0; s.sampleDockHeight();
  s.resetDockViewport(); t.mock.timers.tick(120);
  assert.equal(s.dockHeightPx, 0);
});

test('RESIZE before IME zero holds the very first frame through dismissal or reopening', t => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 10 });
  for (const reopen of [false, true]) {
    const { s, env } = shell();
    const bottom = () => s.phone.phoneHeight - s.phoneBottomBarRoom();
    s.area({ height: 800 });
    assert.equal(bottom(), 500, 'first render still has a nonzero IME sample');
    t.mock.timers.tick(16);
    env.keyboardHeightPx = 0; s.sampleDockHeight();
    assert.equal(bottom(), 500);
    t.mock.timers.tick(119);
    assert.equal(bottom(), 500);
    if (reopen) {
      s.area({ height: 500 });
      env.keyboardHeightPx = 600; s.sampleDockHeight();
    }
    t.mock.timers.tick(1);
    assert.equal(bottom(), reopen ? 500 : 800);
    assert.equal(s.dockHeightPx, reopen ? 600 : 0);
    assert.equal(s.dockTimer, -1);
  }
});

test('vertical split resizes rebase in either callback order; an unconfirmed expansion also expires', t => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 10 });
  for (const areaFirst of [false, true]) {
    const { s, env } = shell();
    if (areaFirst) s.area({ height: 640 });
    env.windowHeightPx = 1880; s.resetDockViewport();
    if (!areaFirst) s.area({ height: 640 });
    assert.equal(s.phoneBottomBarRoom(), 0);
    s.area({ height: 940 });
    assert.equal(s.phoneBottomBarRoom(), 300, 'the next IME expansion is not another window resize');
    s.area({ height: 642 });
    assert.equal(s.phoneBottomBarRoom(), 0);
    s.area({ height: 700 });
    assert.equal(s.phoneBottomBarRoom(), 60);
    t.mock.timers.tick(100); s.area({ height: 710 });
    assert.equal(s.phoneBottomBarRoom(), 70);
    t.mock.timers.tick(20);
    assert.equal(s.phoneBottomBarRoom(), 0);
    assert.equal(s.dockHeightPx, 600);
    env.keyboardHeightPx = 0; s.sampleDockHeight(); s.area({ height: 810 });
    assert.equal(s.phoneBottomBarRoom(), 100, 'the old split minimum is gone');
    t.mock.timers.tick(120);
  }
});

test('page hide and background cancel speculative and confirmed grace, including late samples', t => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 10 });
  const { s, env } = shell();
  s.area({ height: 800 });
  assert.notEqual(s.dockTimer, -1);
  s.onPageHide();
  assert.equal(s.dockTimer, -1);
  assert.equal(s.heldViewportVp, 0);
  s.area({ height: 500 }); env.keyboardHeightPx = 0; s.sampleDockHeight();
  assert.equal(s.dockTimer, -1);
  env.keyboardHeightPx = 600; s.onPageShow();
  env.keyboardHeightPx = 0; s.sampleDockHeight();
  const v = viewport(), view = Object.assign(new List(), { reading: v.r });
  v.ime(600); v.ime(0);
  assert.notEqual(v.r.keyboardTimer, -1);
  assert.notEqual(s.dockTimer, -1);
  env.foreground = v.env.foreground = false;
  s.resetDockViewport(); view.focusChanged();
  assert.equal(s.dockTimer, -1);
  assert.equal(v.r.keyboardTimer, -1);
  assert.equal(s.dockHeightPx, 0);
  assert.equal(v.r.keyboardDock.heightPx, 0);
  v.ime(600); v.ime(0);
  assert.equal(v.r.keyboardTimer, -1);
  env.foreground = v.env.foreground = true;
  s.resetDockViewport(); view.focusChanged();
  const dockSample = t.mock.method(s, 'sampleDockHeight');
  const readingSample = t.mock.method(v.r, 'keyboardHeightChanged');
  t.mock.timers.tick(240); v.flush();
  assert.equal(dockSample.mock.callCount(), 0);
  assert.equal(readingSample.mock.callCount(), 0);
  assert.deepEqual(v.events, []);
});

test('fast drawer starts use exactly the update curve in both directions without damping peers', () => {
  for (const open of [false, true]) {
    const moves = [], dx = open ? -350 : 350;
    const phone = { drawerWidth: () => 320, drawerFraction: Number(open), startPhonePan() {},
      movePhonePan(delta) { moves.push(delta); this.drawerFraction = Number(open) + delta / 320; } };
    const s = Object.assign(new Shell(), { phone, spacesShown: open });
    s.startShellPan({ offsetX: dx }); s.updatePan({ offsetX: dx });
    const travel = drawerPanTravel(dx, 320, open);
    assert.deepEqual(moves, [travel, travel]);
    phone.movePhonePan = delta => moves.push(delta);
    s.startShellPan({ offsetX: dx });
    assert.equal(moves.at(-1), dx);
  }
});

test('shell projects only an owned drawer, preserves peer velocity and cancels a crossed origin', () => {
  const ends = [];
  const phone = { drawerFraction: 0, drawerWidth: () => 320, startPhonePan() {}, movePhonePan(dx) { this.drawerFraction += dx / 320; },
    endPhonePan: (...args) => ends.push(args) };
  const s = Object.assign(new Shell(), { phone, spacesShown: false });
  for (const [dx, vx, target] of [[35, 720, 320], [270, -800, 0], [-20, 700, 0], [155, 0, 0]]) {
    s.startShellPan({ offsetX: 14 }); s.finishShellPan({ offsetX: dx, velocityX: vx });
    assert.equal(ends.pop()[0], target);
  }
  s.spacesShown = true; s.startShellPan({ offsetX: -14 }); s.finishShellPan({ offsetX: -25, velocityX: -99999 });
  assert.deepEqual(ends.pop(), [-320, -3840]);
  phone.movePhonePan = () => {};
  s.startShellPan({ offsetX: 23 }); s.finishShellPan({ offsetX: 73, velocityX: 234 });
  assert.deepEqual(ends.pop(), [73, 234]);
});

test('V2 ownership, shell anchors, pure physics and the compact Index budget stay intact', () => {
  assert.ok(index.split('\n').length < 4000);
  assert.doesNotMatch(physics, /^import |Date\.now\(|setTimeout\(|\b(?:any|unknown|delete)\b|\.at\(/m);
  assert.match(index, /from '\.\.\/core\/GestureKeyboardPhysics'/);
  assert.match(index, /\.tag\('phone\.shell\.pan'\)[^]*?startShellPan\(event\)[^]*?drawerPanTravel\([^]*?finishShellPan\(event\)/);
  assert.match(index, /this\.phone\.judgePhonePan\(event, current, peers\)/);
  assert.match(index, /\.id\('spaces\.dismiss'\)/);
  assert.match(index, /KeyboardAvoidMode\.RESIZE/);
  assert.match(reader, /@ObservedV2\s+export class ConversationTranscriptReading/);
  assert.match(list, /@ComponentV2\s+export struct ConversationTranscriptList/);
  assert.doesNotMatch(list, /@(?:State|Prop|Link|Watch)\b/);
  assert.match(list, /\.id\('chat\.transcript'\)/);
  assert.match(list, /\.maintainVisibleContentPosition\(!this\.reading\.atEnd \|\| this\.photoOpen\)/);
  assert.match(list, /trackHistoryPull\(offset, source\)/);
  assert.match(list, /\.onTouch\(.*this\.historyTouch\(event\)/);
  assert.match(list, /@Monitor\('environment\.activeTextInputCount', 'environment\.foreground'\)/);
  assert.match(index, /@Monitor\([^\n]*'environment\.windowHeightPx'[^\n]*'environment\.foreground'\)\s+private resetDockViewport/);
  assert.match(list, /aboutToDisappear\(\).*detachViewport\(\)/);
  assert.match(list, /@Monitor\('environment\.windowWidthPx', 'environment\.foldStatus', 'environment\.foldDisplayMode'\)/);
  assert.equal(list.match(/\.onSizeChange\(\(\): void => this\.reading\.followReading\(\)\)/g)?.length, 14);
});

test('switching to a shorter still-visible keyboard reconciles viewport expansion immediately in both callback orders', t => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 10 });
  for (const areaFirst of [true, false]) {
    const { s, env } = shell();
    if (areaFirst) {
      // Viewport expands first, then smaller positive IME sample arrives, then a second RESIZE frame expands further.
      s.area({ height: 550 });
      assert.equal(s.phoneBottomBarRoom(), 50);
      t.mock.timers.tick(16);
      env.keyboardHeightPx = 300; s.sampleDockHeight();
      assert.equal(s.dockHeightPx, 300);
      assert.equal(s.phoneBottomBarRoom(), 0);
      t.mock.timers.tick(16);
      s.area({ height: 600 });
      assert.equal(s.phoneBottomBarRoom(), 0);
    } else {
      // Smaller positive IME sample arrives first, then two RESIZE callbacks expand viewport: neither starts a hold.
      env.keyboardHeightPx = 300; s.sampleDockHeight();
      t.mock.timers.tick(16);
      s.area({ height: 550 });
      assert.equal(s.phoneBottomBarRoom(), 0);
      t.mock.timers.tick(16);
      s.area({ height: 600 });
      assert.equal(s.dockHeightPx, 300);
      assert.equal(s.phoneBottomBarRoom(), 0);
    }
    // Subsequent unexplained expansion after the shrink is still held normally (capped by 300px keyboard / 2 = 150vp).
    t.mock.timers.tick(200);
    s.area({ height: 800 });
    assert.equal(s.phoneBottomBarRoom(), 150);
    t.mock.timers.tick(120);
    assert.equal(s.phoneBottomBarRoom(), 0);
  }
});

test('leaving the top during a drag clears pullingHistory so reversing back to top pages normally', () => {
  const pages = [];
  let yOffset = 0;
  const reading = {
    historyPull: new PullRefreshController(56),
    pullingHistory: false,
    active: true,
    readingLoading: false,
    userScrolling: true,
    firstVisibleIndex: 0,
    readingPrefix: () => 1,
    scroller: { currentOffset: () => ({ yOffset }) },
    pageHistory: (start, force) => pages.push([start, !!force])
  };
  const track = new Function('ScrollSource', `return function trackHistoryPull(offset, source) {
    const pull = this.historyPull;
    if (!pull || source !== ScrollSource.DRAG || !this.active || this.readingLoading || !this.userScrolling) return;
    let atTop = false;
    if (this.firstVisibleIndex < this.readingPrefix()) {
      try { atTop = this.scroller.currentOffset().yOffset <= 0; } catch (_) {}
    }
    if (atTop && offset < 0) this.pullingHistory = true;
    if (this.pullingHistory) {
      pull.pull(-offset, atTop);
      if (!atTop) this.pullingHistory = false;
    }
  }`)({ DRAG: 0 });
  assert.match(reader, /if \(this\.pullingHistory\) \{\s*pull\.pull\(-offset, atTop\);\s*if \(!atTop\) this\.pullingHistory = false;\s*\}/);
  track.call(reading, -30, 0);
  assert.equal(reading.pullingHistory, true);
  // Drag leaves top -> cancels pull and clears pullingHistory.
  yOffset = 40;
  track.call(reading, 20, 0);
  assert.equal(reading.pullingHistory, false);
  assert.equal(reading.historyPull.distanceVp, 0);
});

test('partial IME shrink only excuses its own vp delta and jitterPx=0 duplicate samples never clear a dismissal hold', () => {
  // 1. Partial shrink (300->280 at 1px/vp) accepts 400->420, but dismissal 420->700 10ms later stays held at 420.
  const f = new KeyboardDockFilter(120, 2);
  f.noteViewport(400, 0, 700);
  f.update(300, 0, false, 300);
  f.noteViewport(420, 10, 700);
  assert.equal(f.heldViewportVp, 400);
  f.update(280, 20, false, 280);
  assert.equal(f.heldViewportVp, 0);
  f.noteViewport(700, 30, 700);
  assert.equal(f.heldViewportVp, 420);
  f.update(0, 40, false, 0);
  assert.equal(f.heldViewportVp, 420);
  assert.equal(f.heightPx, 280);

  // 2. Small 2vp steps debit the shrink budget cumulatively; dismissal after 502..520 holds at 520.
  const s = new KeyboardDockFilter(120, 2);
  s.noteViewport(500, 0, 800);
  s.update(300, 0, false, 300);
  s.update(280, 10, false, 280);
  for (let h = 502, t = 15; h <= 520; h += 2, t += 5) {
    s.noteViewport(h, t, 800);
    assert.equal(s.pending, false);
    assert.equal(s.heldViewportVp, 0);
  }
  s.noteViewport(540, 70, 800);
  assert.equal(s.pending, true);
  assert.equal(s.heldViewportVp, 520);

  // 3. Repeated unchanged positive IME sample preserves baseline across cumulative <=2vp growth.
  const c = new KeyboardDockFilter(120, 2);
  c.noteViewport(500, 0, 800);
  c.update(300, 0, false, 300);
  c.noteViewport(502, 10, 800);
  assert.equal(c.pending, false);
  c.update(300, 15, false, 300);
  c.noteViewport(504, 20, 800);
  assert.equal(c.pending, true);
  assert.equal(c.heldViewportVp, 500);

  // 4. Partial IME rebound subtracts only the rebound from unexpired shrink budget, retaining original expiry.
  const r = new KeyboardDockFilter(120, 2);
  r.noteViewport(500, 0, 800);
  r.update(300, 0, false, 300);
  r.update(250, 10, false, 250);
  r.update(260, 20, false, 260);
  r.noteViewport(540, 30, 800);
  assert.equal(r.pending, false);
  assert.equal(r.heldViewportVp, 0);

  // 5. IME grow/shrink round trip without RESIZE contraction creates zero spurious shrink credit.
  const g = new KeyboardDockFilter(120, 2);
  g.noteViewport(500, 0, 800);
  g.update(300, 1, false, 300);
  g.update(350, 10, false, 350);
  g.update(300, 20, false, 300);
  g.noteViewport(800, 30, 800);
  assert.equal(g.pending, true);
  assert.equal(g.heldViewportVp, 500);

  // 6. Transient zero never promotes unreflected growth (200 -> 300 -> 0 -> 200 -> 550 holds at 500).
  const tz = new KeyboardDockFilter(120, 2);
  tz.noteViewport(500, 0, 800);
  tz.update(200, 1, false, 200);
  tz.update(300, 10, false, 300);
  tz.update(0, 20, false, 0);
  tz.update(200, 30, false, 200);
  tz.noteViewport(550, 40, 800);
  assert.equal(tz.pending, true);
  assert.equal(tz.heldViewportVp, 500);

  // 7. Contraction arriving before IME growth still permits the symmetric rebound back to 500.
  const cf = new KeyboardDockFilter(120, 2);
  cf.noteViewport(500, 0, 800);
  cf.update(200, 1, false, 200);
  cf.noteViewport(450, 10, 800);
  cf.update(250, 20, false, 250);
  cf.update(200, 30, false, 200);
  cf.noteViewport(500, 40, 800);
  assert.equal(cf.pending, false);
  assert.equal(cf.heldViewportVp, 0);

  // 8. Opening IME before or during RESIZE rebases totalVp on contraction across repeated/changed IME, repeated viewport, and partial contraction.
  for (const mode of ['none', 'ime', 'viewport', 'changedIme', 'partialContraction', 'preOpenPartial', 'preOpenFull', 'secondCyclePreOpenPartial', 'staggeredLaggingIme', 'staggeredContraction', 'preOpenOvershootLaggingIme']) {
    const openFirst = new KeyboardDockFilter(120, 2);
    openFirst.noteViewport(800, 0, 800);
    if (mode === 'preOpenOvershootLaggingIme') {
      openFirst.noteViewport(550, 5, 800);
      openFirst.update(150, 10, false, 150);
      openFirst.update(300, 15, false, 300);
      openFirst.noteViewport(500, 20, 800);
      assert.equal(openFirst.pending, false, mode);
      openFirst.noteViewport(800, 100, 800);
    } else if (mode === 'staggeredLaggingIme') {
      openFirst.noteViewport(650, 5, 800);
      openFirst.update(150, 10, false, 150);
      openFirst.noteViewport(550, 15, 800);
      openFirst.update(300, 20, false, 300);
      openFirst.noteViewport(500, 25, 800);
      assert.equal(openFirst.pending, false, mode);
      assert.equal(openFirst.heldViewportVp, 0, mode);
      openFirst.noteViewport(800, 100, 800);
    } else if (mode === 'staggeredContraction') {
      openFirst.noteViewport(650, 5, 800);
      openFirst.update(200, 10, false, 200);
      openFirst.noteViewport(550, 15, 800);
      openFirst.update(300, 20, false, 300);
      openFirst.noteViewport(520, 22, 800);
      assert.equal(openFirst.pending, false, mode);
      openFirst.noteViewport(500, 25, 800);
      assert.equal(openFirst.pending, false, mode);
      openFirst.noteViewport(800, 100, 800);
    } else if (mode === 'secondCyclePreOpenPartial') {
      openFirst.update(300, 2, false, 300);
      openFirst.noteViewport(500, 4, 800);
      openFirst.noteViewport(800, 6, 800);
      openFirst.update(0, 8, false, 0);
      openFirst.update(0, 140, false, 0);
      openFirst.noteViewport(650, 145, 800);
      openFirst.update(300, 150, false, 300);
      openFirst.noteViewport(500, 160, 800);
      openFirst.noteViewport(800, 240, 800);
    } else if (mode === 'preOpenPartial') {
      openFirst.noteViewport(650, 5, 800);
      openFirst.update(300, 10, false, 300);
      openFirst.noteViewport(500, 20, 800);
      openFirst.noteViewport(800, 100, 800);
    } else if (mode === 'preOpenFull') {
      openFirst.noteViewport(500, 5, 800);
      openFirst.update(300, 10, false, 300);
      openFirst.noteViewport(800, 100, 800);
    } else {
      if (mode === 'changedIme') {
        openFirst.update(200, 10, false, 200);
        openFirst.update(300, 15, false, 300);
      } else if (mode === 'partialContraction') {
        openFirst.update(300, 10, false, 300);
        openFirst.noteViewport(650, 14, 800);
        openFirst.update(300, 16, false, 300);
      } else {
        openFirst.update(300, 10, false, 300);
        if (mode === 'ime') openFirst.update(300, 15, false, 300);
        if (mode === 'viewport') openFirst.noteViewport(800, 15, 800);
      }
      openFirst.noteViewport(500, 20, 800);
      openFirst.noteViewport(800, 100, 800);
    }
    assert.equal(openFirst.pending, true, mode);
    assert.equal(openFirst.heldViewportVp, 500, mode);
    assert.equal(openFirst.heightPx, 300, mode);
  }

  // 8b. A shrinking IME update or returning positive sample after transient zero reconciles opening resize.
  for (const preContract of [false, true]) {
    const f2 = new KeyboardDockFilter(120, 2);
    f2.noteViewport(800, 0, 800);
    if (preContract) {
      f2.noteViewport(650, 5, 800);
      f2.update(300, 10, false, 300);
    } else {
      f2.update(300, 5, false, 300);
      f2.noteViewport(650, 10, 800);
    }
    f2.update(150, 15, false, 150);
    assert.equal(f2.pending, false, String(preContract));
    f2.noteViewport(800, 100, 800);
    assert.equal(f2.pending, true, String(preContract));
    assert.equal(f2.heldViewportVp, 650, String(preContract));
    assert.equal(f2.heightPx, 150, String(preContract));
  }
  const fZero = new KeyboardDockFilter(120, 2);
  fZero.noteViewport(800, 0, 800);
  fZero.update(300, 5, false, 300);
  fZero.update(0, 10, false, 0);
  fZero.noteViewport(500, 15, 800);
  fZero.update(300, 20, false, 300);
  assert.equal(fZero.pending, false);
  fZero.noteViewport(800, 100, 800);
  assert.equal(fZero.pending, true);
  assert.equal(fZero.heldViewportVp, 500);
  const fLead = new KeyboardDockFilter(120, 2);
  fLead.noteViewport(800, 0, 800);
  fLead.noteViewport(650, 5, 800);
  fLead.update(300, 10, false, 300);
  fLead.noteViewport(700, 15, 800);
  fLead.update(100, 20, false, 100);
  assert.equal(fLead.pending, false);
  fLead.noteViewport(800, 100, 800);
  assert.equal(fLead.pending, true);
  assert.equal(fLead.heldViewportVp, 700);
  const fCancel = new KeyboardDockFilter(120, 2);
  fCancel.noteViewport(800, 0, 800);
  fCancel.update(300, 5, false, 300);
  fCancel.noteViewport(500, 10, 800);
  fCancel.update(0, 15, false, 0);
  fCancel.noteViewport(600, 20, 800);
  fCancel.update(200, 25, false, 200);
  assert.equal(fCancel.pending, false);
  fCancel.update(0, 30, false, 0);
  assert.equal(fCancel.pending, true);
  assert.equal(fCancel.heldViewportVp, 600);
  const fImeFirst = new KeyboardDockFilter(120, 2);
  fImeFirst.update(300, 0, false, 300);
  fImeFirst.noteViewport(800, 5, 800);
  fImeFirst.noteViewport(500, 10, 800);
  assert.equal(fImeFirst.pending, false);
  fImeFirst.noteViewport(800, 50, 800);
  assert.equal(fImeFirst.pending, true);
  assert.equal(fImeFirst.heldViewportVp, 500);
  fImeFirst.update(0, 60, false, 0);
  assert.equal(fImeFirst.pending, true);
  assert.equal(fImeFirst.heldViewportVp, 500);
  for (const dismissVp of [800, 600]) {
    const fMid = new KeyboardDockFilter(120, 2);
    fMid.update(300, 0, false, 300);
    fMid.noteViewport(650, 5, 800);
    fMid.noteViewport(500, 10, 800);
    assert.equal(fMid.pending, false, String(dismissVp));
    fMid.noteViewport(dismissVp, 50, 800);
    assert.equal(fMid.pending, true, String(dismissVp));
    assert.equal(fMid.heldViewportVp, 500, String(dismissVp));
    fMid.update(0, 60, false, 0);
    assert.equal(fMid.pending, true, String(dismissVp));
    assert.equal(fMid.heldViewportVp, 500, String(dismissVp));
  }
  // 8c. 1vp jitter never falsely confirms opening; gradual 2vp rebound and zero-first reopening keep the 500vp anchor.
  const fJitter = new KeyboardDockFilter(120, 2);
  fJitter.noteViewport(800, 0, 800);
  fJitter.update(300, 5, false, 300);
  fJitter.noteViewport(799, 10, 800);
  fJitter.update(300, 15, false, 300);
  fJitter.noteViewport(500, 20, 800);
  fJitter.noteViewport(800, 50, 800);
  fJitter.update(0, 60, false, 0);
  assert.equal(fJitter.pending, true);
  assert.equal(fJitter.heldViewportVp, 500);
  const fGradual = new KeyboardDockFilter(120, 2);
  fGradual.update(300, 0, false, 300);
  fGradual.noteViewport(650, 5, 800);
  fGradual.noteViewport(500, 10, 800);
  for (let h = 502, t = 15; h <= 600; h += 2, t += 2) fGradual.noteViewport(h, t, 800);
  fGradual.update(0, 120, false, 0);
  assert.equal(fGradual.pending, true);
  assert.equal(fGradual.heldViewportVp, 500);
  const fZeroReopen = new KeyboardDockFilter(120, 2);
  fZeroReopen.update(300, 0, false, 300);
  fZeroReopen.noteViewport(650, 5, 800);
  fZeroReopen.noteViewport(500, 10, 800);
  fZeroReopen.update(0, 15, false, 0);
  fZeroReopen.noteViewport(600, 20, 800);
  fZeroReopen.update(300, 25, false, 300);
  assert.equal(fZeroReopen.pending, true);
  assert.equal(fZeroReopen.heldViewportVp, 500);
  // 8d. Animated IME growth keeps opening reconciliation alive; zero-hold records contractions; shorter reopen consults measured budget first.
  const fAnim = new KeyboardDockFilter(120, 2);
  fAnim.noteViewport(800, 0, 800);
  fAnim.update(100, 5, false, 100);
  fAnim.noteViewport(750, 10, 800);
  fAnim.update(150, 15, false, 150);
  fAnim.noteViewport(650, 20, 800);
  fAnim.noteViewport(800, 50, 800);
  fAnim.update(0, 60, false, 0);
  assert.equal(fAnim.pending, true);
  assert.equal(fAnim.heldViewportVp, 650);
  const fZeroMin = new KeyboardDockFilter(120, 2);
  fZeroMin.noteViewport(800, 0, 800);
  fZeroMin.update(300, 5, false, 300);
  fZeroMin.noteViewport(650, 10, 800);
  fZeroMin.update(0, 15, false, 0);
  fZeroMin.noteViewport(500, 20, 800);
  fZeroMin.noteViewport(800, 25, 800);
  assert.equal(fZeroMin.pending, true);
  assert.equal(fZeroMin.heldViewportVp, 500);
  assert.equal(fZeroMin.remainingMs(25), 110);
  fZeroMin.update(300, 30, false, 300);
  assert.equal(fZeroMin.pending, true);
  assert.equal(fZeroMin.heldViewportVp, 500);
  const fPendingContract = new KeyboardDockFilter(120, 2);
  fPendingContract.noteViewport(800, 0, 800);
  fPendingContract.update(300, 2, false, 300);
  fPendingContract.noteViewport(500, 5, 800);
  fPendingContract.update(400, 10, false, 400);
  fPendingContract.update(0, 15, false, 0);
  fPendingContract.noteViewport(400, 20, 800);
  fPendingContract.noteViewport(800, 25, 800);
  assert.equal(fPendingContract.pending, true);
  assert.equal(fPendingContract.heldViewportVp, 400);
  assert.equal(fPendingContract.remainingMs(25), 110);
  for (const jitter of [2, 0]) {
    const fSameReopen = new KeyboardDockFilter(120, jitter);
    fSameReopen.noteViewport(800, 0, 800);
    fSameReopen.update(300, 2, false, 300);
    fSameReopen.noteViewport(500, 5, 800);
    fSameReopen.update(0, 15, false, 0);
    fSameReopen.noteViewport(400, 20, 800);
    fSameReopen.noteViewport(800, 25, 800);
    assert.equal(fSameReopen.heldViewportVp, 400, String(jitter));
    fSameReopen.update(300, 30, false, 300);
    assert.equal(fSameReopen.pending, true, String(jitter));
    assert.equal(fSameReopen.heldViewportVp, 400, String(jitter));
    fSameReopen.noteViewport(400, 35, 800);
    assert.equal(fSameReopen.pending, false, String(jitter));
    assert.equal(fSameReopen.heldViewportVp, 0, String(jitter));
  }
  for (const wobble of [0, 499]) {
    const fShrinkReopen = new KeyboardDockFilter(120, 2);
    fShrinkReopen.noteViewport(800, 0, 800);
    fShrinkReopen.update(300, 2, false, 300);
    fShrinkReopen.noteViewport(500, 5, 800);
    fShrinkReopen.update(200, 10, false, 200);
    fShrinkReopen.update(0, 15, false, 0);
    if (wobble) fShrinkReopen.noteViewport(wobble, 18, 800);
    fShrinkReopen.noteViewport(800, 20, 800);
    fShrinkReopen.update(200, 25, false, 200);
    fShrinkReopen.noteViewport(600, 30, 800);
    assert.equal(fShrinkReopen.pending, false, String(wobble));
    assert.equal(fShrinkReopen.heldViewportVp, 0, String(wobble));
  }
  for (const order of ['same', 'windowFirst', 'areaFirst', 'multiStep']) {
    const fWinShrink = new KeyboardDockFilter(120, 2);
    fWinShrink.noteViewport(800, 0, 800);
    fWinShrink.update(300, 2, false, 300);
    fWinShrink.noteViewport(500, 5, 800);
    if (order === 'same') {
      fWinShrink.noteViewport(400, 10, 700);
    } else if (order === 'windowFirst') {
      fWinShrink.noteViewport(500, 10, 700);
      fWinShrink.noteViewport(400, 12, 700);
    } else if (order === 'multiStep') {
      fWinShrink.noteViewport(450, 10, 700);
      fWinShrink.noteViewport(400, 12, 700);
    } else {
      fWinShrink.noteViewport(400, 10, 800);
      fWinShrink.noteViewport(400, 12, 700);
    }
    fWinShrink.noteViewport(700, 20, 700);
    assert.equal(fWinShrink.pending, true, order);
    assert.equal(fWinShrink.heldViewportVp, 400, order);
  }
  for (const multi of [false, true]) {
    const fWinGrowFirst = new KeyboardDockFilter(120, 2);
    fWinGrowFirst.noteViewport(800, 0, 800);
    fWinGrowFirst.update(300, 2, false, 300);
    fWinGrowFirst.noteViewport(500, 5, 800);
    fWinGrowFirst.noteViewport(500, 10, 900);
    if (multi) {
      fWinGrowFirst.noteViewport(550, 11, 900);
      assert.equal(fWinGrowFirst.pending, false, 'multi-550');
    }
    fWinGrowFirst.noteViewport(600, 12, 900);
    assert.equal(fWinGrowFirst.pending, false, String(multi));
    assert.equal(fWinGrowFirst.heldViewportVp, 0, String(multi));
    fWinGrowFirst.noteViewport(900, 20, 900);
    assert.equal(fWinGrowFirst.pending, true, String(multi));
    assert.equal(fWinGrowFirst.heldViewportVp, 600, String(multi));
  }
  for (const winFirst of [false, true]) {
    const fZeroWinGrow = new KeyboardDockFilter(120, 2);
    fZeroWinGrow.noteViewport(800, 0, 800);
    fZeroWinGrow.update(300, 2, false, 300);
    fZeroWinGrow.noteViewport(500, 5, 800);
    fZeroWinGrow.update(0, 10, false, 0);
    if (winFirst) fZeroWinGrow.noteViewport(500, 12, 900);
    fZeroWinGrow.noteViewport(600, 15, 900);
    fZeroWinGrow.update(300, 20, false, 300);
    assert.equal(fZeroWinGrow.pending, false, String(winFirst));
    assert.equal(fZeroWinGrow.heldViewportVp, 0, String(winFirst));
    fZeroWinGrow.noteViewport(900, 30, 900);
    assert.equal(fZeroWinGrow.pending, true, String(winFirst));
    assert.equal(fZeroWinGrow.heldViewportVp, 600, String(winFirst));
  }
  const fOmitWin = new KeyboardDockFilter(120, 2);
  fOmitWin.noteViewport(800, 0, 800);
  fOmitWin.update(300, 2, false, 300);
  fOmitWin.noteViewport(500, 5, 800);
  fOmitWin.noteViewport(500, 8);
  fOmitWin.noteViewport(600, 12, 900);
  assert.equal(fOmitWin.pending, false);
  assert.equal(fOmitWin.heldViewportVp, 0);
  const fPendingSplitShrink = new KeyboardDockFilter(120, 2);
  fPendingSplitShrink.noteViewport(800, 0, 800);
  fPendingSplitShrink.update(300, 2, false, 300);
  fPendingSplitShrink.noteViewport(500, 5, 800);
  fPendingSplitShrink.update(0, 10, false, 0);
  fPendingSplitShrink.noteViewport(400, 12, 800);
  fPendingSplitShrink.noteViewport(400, 14, 700);
  fPendingSplitShrink.update(300, 16, false, 300);
  assert.equal(fPendingSplitShrink.pending, false);
  assert.equal(fPendingSplitShrink.heldViewportVp, 0);
  fPendingSplitShrink.noteViewport(700, 20, 700);
  assert.equal(fPendingSplitShrink.pending, true);
  assert.equal(fPendingSplitShrink.heldViewportVp, 400);
  for (const mode of ['areaFirst', 'imeFirst', 'imeFirstDuplicate']) {
    const fHiddenWinShrink = new KeyboardDockFilter(120, 2);
    fHiddenWinShrink.noteViewport(800, 0, 800);
    fHiddenWinShrink.noteViewport(800, 5, 700);
    if (mode === 'imeFirstDuplicate') fHiddenWinShrink.noteViewport(800, 6, 700);
    if (mode === 'areaFirst') fHiddenWinShrink.noteViewport(700, 8, 700);
    fHiddenWinShrink.update(300, 10, false, 300);
    fHiddenWinShrink.noteViewport(400, 12, 700);
    fHiddenWinShrink.noteViewport(700, 20, 700);
    assert.equal(fHiddenWinShrink.pending, true, mode);
    assert.equal(fHiddenWinShrink.heldViewportVp, 400, mode);
  }
  const fHiddenPartialRev = new KeyboardDockFilter(120, 2);
  fHiddenPartialRev.noteViewport(800, 0, 800);
  fHiddenPartialRev.noteViewport(800, 5, 700);
  fHiddenPartialRev.noteViewport(800, 8, 750);
  fHiddenPartialRev.update(300, 10, false, 300);
  fHiddenPartialRev.noteViewport(450, 12, 750);
  fHiddenPartialRev.noteViewport(750, 20, 750);
  assert.equal(fHiddenPartialRev.pending, true);
  assert.equal(fHiddenPartialRev.heldViewportVp, 450);
  const fHiddenAreaFirstGrow = new KeyboardDockFilter(120, 2);
  fHiddenAreaFirstGrow.noteViewport(700, 0, 700);
  fHiddenAreaFirstGrow.noteViewport(800, 5, 700);
  fHiddenAreaFirstGrow.noteViewport(800, 8, 800);
  fHiddenAreaFirstGrow.update(300, 10, false, 300);
  fHiddenAreaFirstGrow.noteViewport(500, 12, 800);
  fHiddenAreaFirstGrow.noteViewport(800, 20, 800);
  assert.equal(fHiddenAreaFirstGrow.pending, true);
  assert.equal(fHiddenAreaFirstGrow.heldViewportVp, 500);
  const fHiddenPartialCatchup = new KeyboardDockFilter(120, 2);
  fHiddenPartialCatchup.noteViewport(800, 0, 800);
  fHiddenPartialCatchup.noteViewport(800, 5, 700);
  fHiddenPartialCatchup.noteViewport(750, 8, 700);
  fHiddenPartialCatchup.update(300, 10, false, 300);
  fHiddenPartialCatchup.noteViewport(400, 12, 700);
  fHiddenPartialCatchup.noteViewport(700, 20, 700);
  assert.equal(fHiddenPartialCatchup.pending, true);
  assert.equal(fHiddenPartialCatchup.heldViewportVp, 400);
  const fHiddenRoundTrip = new KeyboardDockFilter(120, 2);
  fHiddenRoundTrip.noteViewport(800, 0, 800);
  fHiddenRoundTrip.noteViewport(900, 5, 900);
  fHiddenRoundTrip.noteViewport(900, 8, 800);
  fHiddenRoundTrip.update(300, 10, false, 300);
  fHiddenRoundTrip.noteViewport(500, 12, 800);
  fHiddenRoundTrip.noteViewport(800, 20, 800);
  assert.equal(fHiddenRoundTrip.pending, true);
  assert.equal(fHiddenRoundTrip.heldViewportVp, 500);
  for (const areaFirst of [false, true]) {
    const fProvisionalFirst = new KeyboardDockFilter(120, 2);
    fProvisionalFirst.noteViewport(700, 0, 0);
    if (areaFirst) fProvisionalFirst.noteViewport(700, 2, 700);
    fProvisionalFirst.noteViewport(800, 5, 700);
    fProvisionalFirst.noteViewport(800, 8, 800);
    fProvisionalFirst.update(300, 10, false, 300);
    fProvisionalFirst.noteViewport(500, 12, 800);
    fProvisionalFirst.noteViewport(800, 20, 800);
    assert.equal(fProvisionalFirst.pending, true, String(areaFirst));
    assert.equal(fProvisionalFirst.heldViewportVp, 500, String(areaFirst));
  }
  const fRapidReopen = new KeyboardDockFilter(120, 2);
  fRapidReopen.noteViewport(800, 0, 800);
  fRapidReopen.observe(300, 5, true, 300);
  fRapidReopen.observe(300, 8, false, 300);
  fRapidReopen.observe(0, 10, false, 0);
  fRapidReopen.observe(300, 15, true, 300);
  fRapidReopen.noteViewport(500, 18, 800);
  fRapidReopen.noteViewport(800, 25, 800);
  assert.equal(fRapidReopen.pending, true);
  assert.equal(fRapidReopen.heldViewportVp, 500);
  for (const mode of ['direct', 'dup', 'windowStep', 'multiStepPreOpen', 'areaFirstDelayedWindow']) {
    const fProvisionalShrink = new KeyboardDockFilter(120, 2);
    fProvisionalShrink.noteViewport(800, 0, 0);
    if (mode === 'areaFirstDelayedWindow') {
      fProvisionalShrink.noteViewport(800, 2, 800);
      fProvisionalShrink.noteViewport(700, 5, 800);
      fProvisionalShrink.noteViewport(400, 8, 800);
      fProvisionalShrink.update(300, 10, false, 300);
      fProvisionalShrink.noteViewport(400, 12, 700);
    } else {
      if (mode === 'windowStep' || mode === 'multiStepPreOpen') fProvisionalShrink.noteViewport(800, 2, 800);
      fProvisionalShrink.noteViewport(800, 5, 700);
      if (mode === 'dup') fProvisionalShrink.noteViewport(800, 6, 700);
      if (mode === 'multiStepPreOpen') fProvisionalShrink.noteViewport(750, 7, 700);
      fProvisionalShrink.noteViewport(700, 8, 700);
      if (mode === 'multiStepPreOpen') {
        fProvisionalShrink.noteViewport(400, 9, 700);
        fProvisionalShrink.update(300, 10, false, 300);
      } else {
        fProvisionalShrink.update(300, 10, false, 300);
        fProvisionalShrink.noteViewport(400, 12, 700);
      }
    }
    fProvisionalShrink.noteViewport(700, 20, 700);
    assert.equal(fProvisionalShrink.pending, true, mode);
    assert.equal(fProvisionalShrink.heldViewportVp, 400, mode);
  }
  const fSettledThenSecondShrink = new KeyboardDockFilter(120, 2);
  fSettledThenSecondShrink.noteViewport(800, 0, 800);
  fSettledThenSecondShrink.noteViewport(700, 2, 700);
  fSettledThenSecondShrink.noteViewport(400, 5, 700);
  fSettledThenSecondShrink.update(300, 10, false, 300);
  fSettledThenSecondShrink.noteViewport(300, 12, 600);
  fSettledThenSecondShrink.noteViewport(600, 20, 600);
  assert.equal(fSettledThenSecondShrink.pending, true);
  assert.equal(fSettledThenSecondShrink.heldViewportVp, 300);
  for (const dup of [false, true]) {
    const fDupNoCredit = new KeyboardDockFilter(120, 2);
    fDupNoCredit.noteViewport(800, 0, 0);
    fDupNoCredit.noteViewport(800, 2, 800);
    fDupNoCredit.noteViewport(800, 5, 700);
    if (dup) fDupNoCredit.noteViewport(800, 6, 700);
    fDupNoCredit.noteViewport(400, 8, 700);
    fDupNoCredit.update(300, 10, false, 300);
    fDupNoCredit.noteViewport(400, 12, 600);
    fDupNoCredit.noteViewport(600, 20, 600);
    assert.equal(fDupNoCredit.pending, true, String(dup));
    assert.equal(fDupNoCredit.heldViewportVp, 300, String(dup));
  }
  const fGradualHiddenStep = new KeyboardDockFilter(120, 2);
  fGradualHiddenStep.noteViewport(710, 0, 0);
  fGradualHiddenStep.noteViewport(710, 2, 710);
  fGradualHiddenStep.noteViewport(710, 4, 700);
  for (let h = 709, t = 6; h >= 700; h--, t += 2) fGradualHiddenStep.noteViewport(h, t, 700);
  fGradualHiddenStep.noteViewport(300, 30, 700);
  fGradualHiddenStep.update(300, 35, false, 300);
  fGradualHiddenStep.noteViewport(300, 40, 600);
  fGradualHiddenStep.noteViewport(600, 50, 600);
  assert.equal(fGradualHiddenStep.pending, true);
  assert.equal(fGradualHiddenStep.heldViewportVp, 300);
  const fImeFirstReset = new KeyboardDockFilter(120, 2);
  fImeFirstReset.observe(300, 0, true, 300);
  fImeFirstReset.noteViewport(500, 2, 800);
  fImeFirstReset.observe(300, 5, false, 300);
  fImeFirstReset.observe(0, 6, false, 0);
  fImeFirstReset.noteViewport(800, 10, 800);
  fImeFirstReset.observe(300, 15, true, 300);
  fImeFirstReset.noteViewport(500, 18, 800);
  fImeFirstReset.noteViewport(800, 25, 800);
  assert.equal(fImeFirstReset.pending, true);
  assert.equal(fImeFirstReset.heldViewportVp, 500);
  const fShortReopen = new KeyboardDockFilter(120, 2);
  fShortReopen.update(300, 0, false, 300);
  fShortReopen.noteViewport(650, 5, 800);
  fShortReopen.noteViewport(500, 10, 800);
  fShortReopen.update(0, 15, false, 0);
  fShortReopen.noteViewport(550, 20, 800);
  fShortReopen.update(100, 25, false, 100);
  fShortReopen.noteViewport(700, 30, 800);
  assert.equal(fShortReopen.pending, false);
  assert.equal(fShortReopen.heldViewportVp, 0);
  // 8e. Shorter reopen before area event preserves measured budget; IME growth after mid-resize opening updates budget on rebound.
  const fShortDirect = new KeyboardDockFilter(120, 2);
  fShortDirect.update(300, 0, false, 300);
  fShortDirect.noteViewport(650, 5, 800);
  fShortDirect.noteViewport(500, 10, 800);
  fShortDirect.update(0, 15, false, 0);
  fShortDirect.update(100, 20, false, 100);
  fShortDirect.noteViewport(700, 25, 800);
  assert.equal(fShortDirect.pending, false);
  assert.equal(fShortDirect.heldViewportVp, 0);
  const fGrowOpen = new KeyboardDockFilter(120, 2);
  fGrowOpen.update(100, 0, false, 100);
  fGrowOpen.noteViewport(650, 5, 800);
  fGrowOpen.update(300, 10, false, 300);
  fGrowOpen.noteViewport(500, 15, 800);
  fGrowOpen.noteViewport(800, 50, 800);
  assert.equal(fGrowOpen.pending, true);
  assert.equal(fGrowOpen.heldViewportVp, 500);
  const fPartialBounce = new KeyboardDockFilter(120, 2);
  fPartialBounce.noteViewport(800, 0, 800);
  fPartialBounce.update(300, 5, false, 300);
  fPartialBounce.noteViewport(650, 10, 800);
  fPartialBounce.noteViewport(660, 15, 800);
  fPartialBounce.noteViewport(500, 20, 800);
  fPartialBounce.noteViewport(800, 50, 800);
  assert.equal(fPartialBounce.pending, true);
  assert.equal(fPartialBounce.heldViewportVp, 500);
  for (const expandVp of [800, 600]) {
    const fPartialFirst = new KeyboardDockFilter(120, 2);
    fPartialFirst.noteViewport(650, 0, 800);
    fPartialFirst.update(300, 5, false, 300);
    fPartialFirst.noteViewport(500, 10, 800);
    fPartialFirst.noteViewport(expandVp, 50, 800);
    assert.equal(fPartialFirst.pending, true, String(expandVp));
    assert.equal(fPartialFirst.heldViewportVp, 500, String(expandVp));
  }

  // 9. With jitterPx=0, unchanged 300->300 sample does not count as a shrink and preserves the hold.
  const z = new KeyboardDockFilter(120, 0);
  z.noteViewport(400, 0, 700);
  z.update(300, 0, false, 300);
  z.noteViewport(700, 10, 700);
  assert.equal(z.heldViewportVp, 400);
  z.update(300, 20, false, 300);
  assert.equal(z.heldViewportVp, 400);
});
