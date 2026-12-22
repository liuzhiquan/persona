import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import {
  PLAYOUT_FEATURE, PLAYOUT_REPORT_MS, VoicePlayoutTracker, VoiceRendererClock, buildVoicePlayoutFrame, parseVoiceReplyId
} from '../entry/src/main/ets/core/VoicePlayoutReport.ts';
import { contrastRatio } from '../entry/src/main/ets/core/DeviceLook.ts';
import { BANNER_STACK_GAP_VP } from '../entry/src/main/ets/core/ShellBannerLayout.ts';
import { voiceBarSummaryBasisVp } from '../entry/src/main/ets/core/VoiceBarLogic.ts';
import { audioHarness, makeClient, native, waitFor } from './support/device-runtime.mjs';

const { Tokens } = await import('../entry/src/main/ets/design/Tokens.ets');
const { ShellBannerMetrics } = await import('../entry/src/main/ets/models/ShellBannerMetrics.ets');

const { DeviceFeatures } = await import('../entry/src/main/ets/models/DeviceFeatures.ets');
const { VoiceAudioBridge } = await import('../entry/src/main/ets/platform/device/VoiceAudioBridge.ets');
const source = path => readFileSync(new URL(`../entry/src/main/ets/${path}`, import.meta.url), 'utf8');
const frame = (reply_id, played_ms) => ({ type: 'playout', reply_id, played_ms });
const reports = socket => socket.sent.filter(message => message.type === 'playout');
const begin = (socket, id) => socket.emitText({ type: 'reply', state: 'start', id });
const end = socket => socket.emitText({ type: 'reply', state: 'end' });

function ready(socket, features, rate) {
  const { target } = socket.sent.find(message => message.type === 'start');
  socket.emitText({ type: 'ready', protocol: 2, target, features, output_rate: rate });
}

async function call(t, features = ['resume', 'playout'], rate = 16000) {
  native.reset();
  const { model, state } = makeClient();
  const device = new DeviceFeatures();
  t.after(() => device.background());
  device.bind(model, {}, () => {});
  await device.sync();
  await device.refreshVoice();
  await device.startVoice();
  const socket = state.transport.streams.at(-1);
  ready(socket, features, rate);
  await waitFor(() => device.voiceAudioStarted);
  t.mock.timers.enable({ apis: ['setInterval', 'Date'], now: Date.now() });
  return { device, socket, transport: state.transport, renderer: audioHarness.renderers.at(-1) };
}

test('wire format and ids are strict, even if a caller bypasses parsing', () => {
  assert.equal(PLAYOUT_FEATURE, 'playout');
  assert.equal(PLAYOUT_REPORT_MS, 500);
  assert.deepEqual(buildVoicePlayoutFrame(3, 2140), frame(3, 2140));
  const tracker = new VoicePlayoutTracker();
  assert.equal(tracker.active, false);
  for (const id of [1, 3, Number.MAX_SAFE_INTEGER]) {
    assert.equal(parseVoiceReplyId(id), id);
    tracker.begin(id);
    assert.equal(tracker.replyId(), id);
    assert.ok(tracker.active);
  }
  for (const invalid of [undefined, null, false, true, '1', [1], {}, 0, -1, 0.5, NaN, Infinity, -Infinity, 2 ** 53]) {
    assert.equal(parseVoiceReplyId(invalid), undefined);
    tracker.begin(invalid);
    assert.equal(tracker.active, false);
    assert.equal(tracker.replyId(), undefined);
    tracker.addAudioSeconds(1);
    tracker.addAudioBytes(48000, 24000);
    assert.equal(tracker.report(0, true), undefined);
  }
});

test('PCM16 mono accounting rounds only at report time, clamps backlog and suppresses duplicate positions', () => {
  const tracker = new VoicePlayoutTracker();
  tracker.begin(3);
  for (const bad of [0, -1, NaN, Infinity, -Infinity]) {
    tracker.addAudioSeconds(bad);
    tracker.addAudioBytes(bad, 24000);
    tracker.addAudioBytes(48000, bad);
  }
  tracker.addAudioBytes(48000, 24000);
  tracker.addAudioSeconds(0.0006);
  assert.deepEqual(tracker.report(2), frame(3, 0));
  assert.equal(tracker.report(1.1), undefined);
  assert.deepEqual(tracker.report(0.5), frame(3, 501));
  assert.equal(tracker.report(0.5), undefined);
  assert.deepEqual(tracker.report(0.5, true), frame(3, 501));
  for (const bad of [-1, NaN, Infinity, -Infinity]) {
    assert.deepEqual(tracker.report(bad, true), frame(3, 1001));
  }
  tracker.begin(4);
  assert.equal(tracker.report(0), undefined);
  assert.deepEqual(tracker.report(0, true), frame(4, 0));
  tracker.begin(5);
  assert.equal(tracker.report(0), undefined);
  assert.deepEqual(tracker.report(0, true), frame(5, 0));
  tracker.reset();
  assert.equal(tracker.replyId(), undefined);
  assert.equal(tracker.report(0, true), undefined);
});

test('bridge reports the remaining PCM queue at the negotiated rate, including a partial head', async t => {
  native.reset();
  const bridge = new VoiceAudioBridge();
  t.after(() => bridge.stop());
  assert.equal(bridge.pendingPlaybackSeconds(), 0);
  await bridge.start(16000, 48000, () => {}, true);
  bridge.enqueue(new ArrayBuffer(48000));
  bridge.enqueue(new ArrayBuffer(24000));
  bridge.enqueue(new ArrayBuffer(3));
  assert.equal(bridge.pendingPlaybackSeconds(), 0.75);
  const renderer = audioHarness.renderers[0];
  let framePos = 0;
  renderer.getAudioTimestampInfoSync = () => ({ framePos });
  renderer.drain(60000);
  assert.equal(bridge.pendingPlaybackSeconds(), 0.75);
  framePos = 12000;
  assert.equal(bridge.pendingPlaybackSeconds(), 0.5);
  framePos = 30000;
  assert.equal(bridge.pendingPlaybackSeconds(), 0.125);
  renderer.drain(24000); // 6,000 PCM frames, then 6,000 frames of silence.
  bridge.enqueue(new ArrayBuffer(9600));
  renderer.drain(9600);
  framePos = 36000;
  assert.equal(bridge.pendingPlaybackSeconds(), 0.1);
  framePos = 41000;
  assert.equal(bridge.pendingPlaybackSeconds(), 0.1);
  framePos = 44400;
  assert.equal(bridge.pendingPlaybackSeconds(), 0.05);
  bridge.clear();
  assert.equal(bridge.pendingPlaybackSeconds(), 0);
  framePos = 0;
  bridge.enqueue(new ArrayBuffer(9600));
  renderer.drain(9600);
  assert.equal(bridge.pendingPlaybackSeconds(), 0.1);
  bridge.setPlaybackRate(16000);
  assert.equal(bridge.pendingPlaybackSeconds(), 0);
  bridge.enqueue(new ArrayBuffer(3200));
  renderer.drain(3200);
  assert.equal(bridge.pendingPlaybackSeconds(), 0.1);
  await bridge.stop();
  assert.equal(bridge.pendingPlaybackSeconds(), 0);
  await bridge.start(16000, 16000, () => {}, true);
  assert.equal(bridge.pendingPlaybackSeconds(), 0);
});

test('a stationary renderer head beats the fallback clock and its backlog estimate', async t => {
  const { device, socket, renderer } = await call(t);
  let framePos = 0;
  renderer.getAudioTimestampInfoSync = () => ({ framePos });
  begin(socket, 1);
  socket.emitBinary(new ArrayBuffer(19200));
  renderer.drain(9600);
  renderer.drain(9600);
  t.mock.timers.tick(500);
  assert.equal(device.voiceAudio.pendingPlaybackSeconds(), 0.6);
  assert.deepEqual(reports(socket), [frame(1, 0)]);
  framePos = 4000;
  t.mock.timers.tick(500);
  t.mock.timers.tick(500);
  assert.deepEqual(reports(socket), [frame(1, 0), frame(1, 250)]);
  assert.notEqual(device.voicePlayoutTimer, -1);
  framePos = 9600;
  t.mock.timers.tick(500);
  assert.deepEqual(reports(socket).at(-1), frame(1, 600));
  assert.equal(device.voicePlayoutTimer, -1);
});

test('losing and recovering device uptime never drains PCM across different time bases', t => {
  t.mock.timers.enable({ apis: ['Date'], now: Date.now() });
  const clock = new VoiceRendererClock();
  clock.advance(100, undefined, 16000);
  clock.write(4000, 4000, 16000);
  clock.advance(undefined, undefined, 16000);
  assert.equal(clock.pendingFrames(), 4000);
  t.mock.timers.tick(50);
  clock.advance(NaN, undefined, 16000);
  assert.equal(clock.pendingFrames(), 3200);
  clock.advance(150, undefined, 16000);
  assert.equal(clock.pendingFrames(), 3200);
  clock.advance(350, undefined, 16000);
  assert.equal(clock.pendingFrames(), 0);
});

test('fallback drains PCM at the negotiated rate, freezes on focus loss and bounds rapid writes', async t => {
  const { device, renderer } = await call(t);
  const bridge = device.voiceAudio;
  renderer.getAudioTimestampInfoSync = () => { throw new Error('not running'); };
  bridge.enqueue(new ArrayBuffer(16000));
  renderer.drain(8000);
  assert.equal(bridge.pendingPlaybackSeconds(), 0.5);
  t.mock.timers.tick(125);
  bridge.notifyHold(true, false);
  t.mock.timers.tick(3000);
  assert.equal(bridge.pendingPlaybackSeconds(), 0.375);
  bridge.notifyHold(false, false);
  assert.equal(bridge.pendingPlaybackSeconds(), 0.375);
  t.mock.timers.tick(125);
  assert.equal(bridge.pendingPlaybackSeconds(), 0.25);
  renderer.getAudioTimestampInfoSync = () => ({ framePos: NaN });
  renderer.drain(16000);
  assert.equal(bridge.pendingPlaybackSeconds(), 0.25);
  t.mock.timers.tick(250);
  assert.equal(bridge.pendingPlaybackSeconds(), 0);
  bridge.clear();
  bridge.enqueue(new ArrayBuffer(96000));
  for (let i = 0; i < 30; i++) renderer.drain(3200);
  assert.equal(bridge.pendingPlaybackSeconds(), 0.5);
  t.mock.timers.tick(500);
  assert.equal(bridge.pendingPlaybackSeconds(), 0);
});

test('500 ms ticks survive reply.end until drain, stop on gaps and restart for late audio', async t => {
  const { device, socket, renderer } = await call(t);
  begin(socket, 8);
  socket.emitBinary(new ArrayBuffer(1025));
  socket.emitBinary(new ArrayBuffer(0));
  device.voiceAudio.notifyHold(true, false);
  device.voiceAudio.notifyHold(false, false);
  assert.equal(device.voicePlayoutTimer, -1);
  t.mock.timers.tick(1500);
  assert.deepEqual(reports(socket), []);
  socket.emitBinary(new ArrayBuffer(16000));
  const timer = device.voicePlayoutTimer;
  assert.notEqual(timer, -1);
  socket.emitBinary(new ArrayBuffer(16000));
  assert.equal(device.voicePlayoutTimer, timer);
  renderer.drain(8000);
  t.mock.timers.tick(499);
  assert.deepEqual(reports(socket), []);
  t.mock.timers.tick(1);
  assert.deepEqual(reports(socket), [frame(8, 250)]);
  t.mock.timers.tick(500);
  assert.equal(reports(socket).length, 1);
  renderer.drain(24000);
  t.mock.timers.tick(500);
  assert.deepEqual(reports(socket).at(-1), frame(8, 750));
  assert.notEqual(device.voicePlayoutTimer, -1);
  t.mock.timers.tick(500);
  assert.equal(device.voicePlayoutTimer, -1);
  socket.emitBinary(new ArrayBuffer(16000));
  end(socket);
  assert.notEqual(device.voicePlayoutTimer, -1);
  renderer.drain(8000);
  t.mock.timers.tick(500);
  renderer.drain(8000);
  t.mock.timers.tick(500);
  assert.equal(device.voicePlayoutTimer, -1);
  t.mock.timers.tick(1500);
  assert.deepEqual(reports(socket), [frame(8, 250), frame(8, 750), frame(8, 1000), frame(8, 1250), frame(8, 1500)]);
});

test('a new reply waits behind earlier PCM; a drained short reply flushes immediately and only once', async t => {
  const { device, socket, renderer } = await call(t);
  begin(socket, 1);
  socket.emitBinary(new ArrayBuffer(24000));
  renderer.drain(8000);
  t.mock.timers.tick(125);
  end(socket);
  begin(socket, 2);
  assert.deepEqual(reports(socket), [frame(1, 125)]);
  assert.equal(device.voicePlayoutTimer, -1);
  socket.emitBinary(new ArrayBuffer(3200));
  t.mock.timers.tick(500);
  assert.deepEqual(reports(socket), [frame(1, 125), frame(2, 0)]);
  renderer.drain(19200);
  end(socket);
  t.mock.timers.tick(500);
  assert.deepEqual(reports(socket).at(-1), frame(2, 0));
  t.mock.timers.tick(100);
  end(socket);
  assert.equal(device.voicePlayoutTimer, -1);
  begin(socket, 3);
  t.mock.timers.tick(500);
  end(socket);
  assert.deepEqual(reports(socket), [frame(1, 125), frame(2, 0), frame(2, 100)]);
});

test('reply rollover flushes a just-drained end, but not a duplicate or empty reply', async t => {
  const { socket, renderer } = await call(t);
  begin(socket, 1);
  socket.emitBinary(new ArrayBuffer(3200));
  end(socket);
  renderer.drain(3200);
  t.mock.timers.tick(100);
  assert.deepEqual(reports(socket), []);
  begin(socket, 2);
  assert.deepEqual(reports(socket), [frame(1, 100)]);
  begin(socket, 3);
  socket.emitBinary(new ArrayBuffer(1600));
  renderer.drain(1600);
  t.mock.timers.tick(500);
  begin(socket, 4);
  assert.deepEqual(reports(socket), [frame(1, 100), frame(3, 50)]);
});

test('overflow cannot count a previous renderer tail as PCM received by the next reply', async t => {
  const { socket, renderer } = await call(t);
  begin(socket, 1);
  socket.emitBinary(new ArrayBuffer(8000));
  renderer.drain(8000);
  begin(socket, 2);
  socket.emitBinary(new ArrayBuffer(128000));
  t.mock.timers.tick(500);
  assert.deepEqual(reports(socket), [frame(1, 0), frame(2, 0)]);
  renderer.drain(4000);
  t.mock.timers.tick(500);
  assert.deepEqual(reports(socket).at(-1), frame(2, 125));
});

test('overflow never claims dropped PCM as played and discards an older reply tail first', async t => {
  const { device, socket, renderer } = await call(t, ['playout'], 24000);
  begin(socket, 1);
  socket.emitBinary(new ArrayBuffer(192000)); // The queue admits only three of these four seconds.
  device.interrupt();
  assert.deepEqual(reports(socket), [frame(1, 0)]);
  begin(socket, 2);
  socket.emitBinary(new ArrayBuffer(144000));
  begin(socket, 3);
  socket.emitBinary(new ArrayBuffer(48000));
  renderer.drain(120000); // Two seconds of reply 2, then half a second of reply 3.
  t.mock.timers.tick(2500);
  assert.deepEqual(reports(socket).at(-1), frame(3, 500));
  socket.emitBinary(new ArrayBuffer(144000)); // Evicts the remaining half without playing it.
  device.interrupt();
  assert.deepEqual(reports(socket).at(-1), frame(3, 500));
});

for (const cut of ['interrupt', 'clear']) {
  test(`${cut} reports zero without PCM and the frozen audible position during focus loss`, async t => {
    const { device, socket, renderer } = await call(t);
    const applyCut = () => cut === 'interrupt' ? device.interrupt() : socket.emitText({ type: 'clear' });
    begin(socket, 10);
    t.mock.timers.tick(1000);
    assert.deepEqual(reports(socket), []);
    applyCut();
    assert.deepEqual(reports(socket), [frame(10, 0)]);
    begin(socket, 11);
    socket.emitBinary(new ArrayBuffer(16000));
    renderer.drain(8000);
    t.mock.timers.tick(100);
    device.voiceAudio.notifyHold(true, false);
    t.mock.timers.tick(1000);
    assert.deepEqual(reports(socket), [frame(10, 0)]);
    applyCut();
    device.voiceAudio.notifyHold(false, false);
    assert.equal(device.voicePlayoutTimer, -1);
    assert.deepEqual(reports(socket), [frame(10, 0), frame(11, 100)]);
  });

  test(`${cut} forces the last position before either interrupt or clearing the live queue`, async t => {
    const { device, socket, renderer } = await call(t);
    begin(socket, 9);
    socket.emitBinary(new ArrayBuffer(32000));
    renderer.drain(4000);
    t.mock.timers.tick(500);
    const events = [];
    const send = socket.send.bind(socket), clear = device.voiceAudio.clear.bind(device.voiceAudio);
    t.mock.method(socket, 'send', text => { events.push(JSON.parse(text)); return send(text); });
    t.mock.method(device.voiceAudio, 'clear', () => { events.push('clear'); clear(); });
    if (cut === 'interrupt') device.interrupt();
    else socket.emitText({ type: 'clear' });
    assert.deepEqual(events, cut === 'interrupt' ? [frame(9, 125), { type: 'interrupt' }, 'clear'] : [frame(9, 125), 'clear']);
    assert.equal(device.voicePlayoutTimer, -1);
    assert.equal(device.voicePlayout.active, false);
    assert.equal(device.voiceAudio.pendingPlaybackSeconds(), 0);
    end(socket);
    t.mock.timers.tick(1000);
    assert.deepEqual(reports(socket), [frame(9, 125), frame(9, 125)]);
  });
}

for (const mode of ['legacy features', 'demo', 'invalid id']) {
  test(`no periodic, final or forced playout for ${mode}`, async t => {
    const { device, socket, renderer } = await call(t, mode === 'legacy features' ? ['resume'] : ['playout']);
    if (mode === 'demo') device.voiceDemoMode = true;
    for (const id of mode === 'invalid id' ? [undefined, 0, -1, 1.5, '2', 2 ** 53] : [1]) {
      begin(socket, id);
      socket.emitBinary(new ArrayBuffer(3200));
      assert.equal(device.voicePlayoutTimer, -1);
      assert.equal(device.voicePlayout.active, false);
      renderer.drain(3200);
      t.mock.timers.tick(500);
      end(socket);
      socket.emitText({ type: 'clear' });
      begin(socket, id);
      device.interrupt();
    }
    assert.deepEqual(reports(socket), []);
  });
}

test('focus hold pauses periodic reports without losing buffered PCM', async t => {
  const { device, socket, renderer } = await call(t);
  const focus = device.voiceAudio.notifyHold.bind(device.voiceAudio);
  begin(socket, 5);
  socket.emitBinary(new ArrayBuffer(16000));
  focus(true, false);
  socket.emitBinary(new ArrayBuffer(16000));
  end(socket);
  assert.equal(device.voicePlayoutTimer, -1);
  t.mock.timers.tick(1000);
  assert.deepEqual(reports(socket), []);
  focus(false, false);
  renderer.drain(32000);
  t.mock.timers.tick(500);
  assert.deepEqual(reports(socket), [frame(5, 500)]);
  t.mock.timers.tick(500);
  assert.deepEqual(reports(socket), [frame(5, 500), frame(5, 1000)]);
  assert.equal(device.voicePlayoutTimer, -1);
});

test('disconnect, timbre reconnect and stop retire timers and require fresh negotiation', async t => {
  const { device, socket, transport } = await call(t);
  const retired = () => {
    assert.equal(device.voicePlayoutTimer, -1);
    assert.equal(device.voicePlayout.active, false);
    assert.equal(device.voicePlayoutFeature, false);
  };
  begin(socket, 11);
  socket.emitBinary(new ArrayBuffer(16000));
  socket.close();
  retired();
  await waitFor(() => transport.streams.length === 2, 3000);
  const next = transport.streams.at(-1);
  ready(next, ['playout', 'resume'], 24000);
  await waitFor(() => device.voiceAudioStarted);
  socket.emitBinary(new ArrayBuffer(48000));
  begin(socket, 12);
  assert.equal(device.voicePlayout.active, false);
  begin(next, 13);
  next.emitBinary(new ArrayBuffer(24000));
  await device.changeVoiceTimbre('cedar');
  retired();
  const last = transport.streams.at(-1);
  assert.notEqual(last, next);
  ready(last, ['resume'], 24000);
  begin(last, 14);
  retired();
  t.mock.timers.tick(1000);
  for (const stream of transport.streams) assert.deepEqual(reports(stream), []);
  await device.endVoice();
  retired();
});

test('stop during an active reply cancels the interval before audio teardown', async t => {
  const { device, socket } = await call(t);
  begin(socket, 23);
  socket.emitBinary(new ArrayBuffer(3200));
  const timer = device.voicePlayoutTimer;
  assert.notEqual(timer, -1);
  const cleared = t.mock.method(globalThis, 'clearInterval');
  await device.endVoice();
  assert.ok(cleared.mock.calls.some(c => c.arguments[0] === timer));
  assert.equal(device.voicePlayoutTimer, -1);
  assert.equal(device.voicePlayoutFeature, false);
  assert.equal(device.voicePlayout.active, false);
  t.mock.timers.tick(1000);
  assert.deepEqual(reports(socket), []);
});

test('the live socket counts admitted PCM only and negotiates the capability from ready', () => {
  const device = source('models/DeviceFeatures.ets');
  assert.match(device, /this\.voicePlayoutFeature = this\.voiceFeatures\.includes\(PLAYOUT_FEATURE\)/);
  const binary = device.slice(device.indexOf('}, (payload: ArrayBuffer) => {'), device.indexOf('  private voiceStartFrame('));
  assert.match(binary, /this\.voicePcmAccepted === this\.voicePcmGen[^}]*this\.voiceAudio\.enqueue\(payload\);[^}]*this\.voicePlayout\.addAudioBytes\(payload\.byteLength, this\.voiceOutputRate, queuedBefore,/);
  assert.match(device, /parseVoiceReplyId\(frame\['id'\]\)/);
  assert.match(source('platform/device/VoiceAudioBridge.ets'), /pendingPlaybackSeconds\(\): number/);
  assert.doesNotMatch(source('core/VoicePlayoutReport.ts'), /@kit\.|@Component|@Observed|\bany\b|\bunknown\b/);
});

const shell = source('components/ShellBannerOverlayHost.ets');
const bar = source('components/VoiceBar.ets');
const offline = source('components/OfflineQueueBanner.ets');

test('measured demo, call and recording slots preserve the stack gap without compressing controls', () => {
  assert.match(shell, /this\.demo\(\)\s+this\.activeRecording\(\)[^}]*\}\s*\.width\('100%'\)\s*\.flexShrink\(0\)\s*\.accessibilityGroup\(false\)/);
  assert.match(shell, /\.hitTestBehavior\(HitTestMode\.None\)[^}]*\.id\('workstation\.pane\.focus_ring'\)/);
  const metrics = new ShellBannerMetrics();
  for (const width of [390, 720, 840, 1024]) {
    for (const scale of [0.85, 1, 1.3, 1.5, 2]) {
      metrics.syncCallOverlay(true, width >= 720, true, 24);
      const demo = Math.max(44, 36 * scale + 12), pill = Math.max(44, 28 * scale + 16);
      metrics.setDemoStripHeight(demo);
      metrics.setCallPillHeight(pill);
      const top = metrics.callReturnPillTopPadding();
      assert.ok(top >= demo + BANNER_STACK_GAP_VP);
      assert.ok(demo + metrics.activeRecordingBannerTopPadding() >= top + pill + BANNER_STACK_GAP_VP);
      metrics.syncCallOverlay(false, width >= 720, true, 24);
      assert.equal(metrics.activeRecordingBannerTopPadding(), 4);
    }
  }
});

test('the clock always fits, with the same control wrap threshold while speaking or listening', () => {
  const { touch, spaceXs: gap } = Tokens;
  assert.ok(touch >= 44 && Tokens.controlBar >= 44);
  assert.match(bar, /FlexWrap\.Wrap[^]*\.flexBasis\(voiceBarSummaryBasisVp\(Tokens\.effectiveFontVp\('caption', this\.env\.fontScale/);
  assert.match(bar, /\.id\('voicebar\.end'\)\s*\}\s*\.flexShrink\(0\)/);
  assert.match(bar, /Text\(this\.formattedStatusText[^}]*\.maxLines\(2\)/);
  assert.match(bar, /\.fontFeature\(Tokens\.tabularNumerals\)/);
  for (const width of [390, 720, 840, 1024]) {
    const available = width - 2 * (Tokens.spaceM + Tokens.spaceS);
    for (const scale of [0.85, 1, 1.3, 1.5, 2]) {
      const caption = Tokens.effectiveFontVp('caption', scale, false);
      const required = [true, false].map(speaking => {
        const summary = voiceBarSummaryBasisVp(caption, touch, gap, speaking);
        const controls = (speaking ? 3 : 2) * (touch + gap) - gap;
        assert.ok(summary >= 2 * (touch + gap) + 6 * caption);
        assert.ok(summary <= available && controls <= available);
        return summary + gap + controls;
      });
      assert.equal(required[0], required[1]);
      if (width > 390 || scale <= 1) assert.ok(required[0] <= available);
      if (width === 390 && scale === 2) assert.ok(required[0] > available);
    }
  }
});

test('banner actions retain stable ids, labels, minimum hit areas and scalable type', () => {
  for (const component of [shell, bar, offline]) {
    assert.match(component, /@ComponentV2/);
    assert.doesNotMatch(component, /@(?:Component|State|Prop|Link)\b|#[0-9a-f]{3,8}\b/i);
    assert.doesNotMatch(component, /SymbolGlyph\([^\n]*\)\s*\.fontSize\(\d+\)/);
  }
  for (const action of ['orb', 'mute', 'interrupt', 'more', 'end']) {
    const before = bar.split(`.id('voicebar.${action}')`)[0];
    assert.notEqual(before, bar);
    const button = before.slice(before.lastIndexOf('Button({'));
    assert.match(button, /\.width\(Tokens\.touch\)\s*\.height\(Tokens\.touch\)/);
    assert.match(button, /\.accessibilityText\(/);
  }
  assert.match(bar, /\.accessibilitySelected\(this\.device\.voiceMuted\)/);
  assert.match(bar, /\.accessibilityText\(tr\('voicebar_type_a_line'\)\)/);
  assert.match(offline, /\.accessibilitySelected\(this\.optIn\)/);
  assert.match(offline, /\.responseRegion\([^)]*width: Tokens\.controlBar, height: Tokens\.controlBar[^)]*\)\s*\.accessibilityText\(tr\('offline_queue_auto_send'\)\)/);
  assert.ok(offline.match(/FlexWrap\.Wrap/g).length >= 2);
  assert.match(offline, /Scroll\(\)\s*\{[^]*ForEach\(this\.items,[^]*\.constraintSize\(\{ maxHeight: Tokens\.controlBar \* 4 \}\)/);
  assert.match(offline, /\.nestedScroll\(\{ scrollForward: NestedScrollMode\.SELF_FIRST, scrollBackward: NestedScrollMode\.SELF_FIRST/);
  const settings = bar.split("Button(tr('open_settings')")[1].split(".id('voicebar.notice.settings')")[0];
  assert.match(settings, /minWidth: Tokens\.controlBar, minHeight: Tokens\.controlBar, maxWidth: '100%'/);
  assert.match(settings, /\.padding\(\{ left: Tokens\.spaceM, right: Tokens\.spaceM, top: Tokens\.spaceSm, bottom: Tokens\.spaceSm \}\)/);
  assert.match(settings, /\.responseRegion\(ButtonStyles\.barTouchRegion\(Tokens\.controlBar\)\)/);
  for (const label of ['this.headerTitle()', "tr('offline_queue_opt_in_toggle')", "tr('offline_queue_auto_send')"]) {
    const text = offline.split(` Text(${label})`)[1].split(/\n\s*\}/)[0];
    assert.match(text, /\.flexShrink\(1\)[^}]*\.maxLines\([12]\)\s*\.textOverflow\(\{ overflow: TextOverflow\.Ellipsis \}\)/);
  }
  for (const action of ['stage', 'optIn', 'edit.', 'remove.', 'send.']) {
    const before = offline.split(`.id('chat.offlineQueue.${action}'`)[0];
    assert.notEqual(before, offline);
    assert.match(before.slice(before.lastIndexOf('Button(')), /minWidth: Tokens\.controlBar, minHeight: Tokens\.controlBar, maxWidth: '100%'/);
  }
  for (const component of [bar, offline]) {
    assert.match(component, /\.minFontScale\(Tokens\.typeMinScale\('caption'\)\)\s*\.maxFontScale\(Tokens\.typeMaxScale\('caption'\)\)/);
  }
});

test('banner text and action token pairs meet WCAG AA in the base and dark palettes', () => {
  assert.match(offline, /\.fontColor\(Colors\.surface\)\s*\.backgroundColor\(Colors\.ink\)/);
  assert.match(bar, /\.backgroundColor\(Colors\.selection\)\s*\.fontColor\(Colors\.ink\)/);
  for (const mode of ['base', 'dark']) {
    const path = new URL(`../entry/src/main/resources/${mode}/element/color.json`, import.meta.url);
    const colors = new Map(JSON.parse(readFileSync(path, 'utf8')).color.map(entry => [entry.name, entry.value]));
    for (const [fg, bg] of [['ink', 'surface'], ['ink', 'sheet_card'], ['ink', 'selection'], ['ink', 'control'],
      ['secondary', 'surface'], ['secondary', 'control'], ['danger', 'control'], ['surface', 'danger'], ['needs', 'surface']]) {
      assert.ok(contrastRatio(colors.get('persona_' + fg), colors.get('persona_' + bg)) >= 4.5, `${mode}: ${fg}/${bg}`);
    }
  }
});

test('VoiceRendererClock stops extrapolating when valid stationary head reads resume after a transient read failure', () => {
  const clock = new VoiceRendererClock();
  clock.write(16000, 16000, 16000);
  clock.advance(1000, 0, 16000);
  // Transient failed read (undefined) allows elapsed-time extrapolation to 4000 frames (250ms).
  clock.advance(1250, undefined, 16000);
  assert.equal(clock.pendingFrames(), 12000);
  // Valid stationary head (2000 frames) resumes: must NOT be rejected and must stop further extrapolation.
  clock.advance(1750, 2000, 16000);
  assert.equal(clock.pendingFrames(), 12000);
  // Once real head catches up past 4000 to 6000, played advances cleanly.
  clock.advance(2000, 6000, 16000);
  assert.equal(clock.pendingFrames(), 10000);
});
