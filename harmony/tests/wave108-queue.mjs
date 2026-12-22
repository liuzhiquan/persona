import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { registerHooks, stripTypeScriptTypes } from 'node:module';
import test from 'node:test';
import { resolveArkTSImport } from './support/arkts-import.mjs';
import { pendingModelNote, resolveAgyEffortVariant } from '../entry/src/main/ets/core/QueuedModelChange.ts';

const root = new URL('../entry/src/main/', import.meta.url);
const source = file => readFileSync(new URL(file, root), 'utf8');
const hooks = registerHooks({
  resolve(specifier, ctx, next) {
    if (specifier === '@kit.ArkTS') return { url: 'data:text/javascript,export const util={generateRandomUUID:()=>crypto.randomUUID()}', shortCircuit: true };
    if (ctx.parentURL?.endsWith('/AssistantModelSwitch.ets') && specifier === './HubRepository')
      return { url: 'data:text/javascript,export const segment=encodeURIComponent', shortCircuit: true };
    if (ctx.parentURL?.endsWith('/ManagementModel.ets') && ['./ClientModel', '../platform/HubTransport'].includes(specifier))
      return { url: 'data:text/javascript,export class ClientModel {} export class HttpFailure extends Error {}', shortCircuit: true };
    if (ctx.parentURL?.endsWith('.ets') && specifier.startsWith('.')) return resolveArkTSImport(specifier, ctx.parentURL);
    return next(specifier, ctx);
  },
  load(url, ctx, next) {
    if (!url.endsWith('.ets')) return next(url, ctx);
    const ts = readFileSync(new URL(url), 'utf8').replace(/@ObservedV2\s*|@Trace\s+/g, '');
    return { format: 'module', source: stripTypeScriptTypes(ts), shortCircuit: true };
  }
});
const { ResourceRow, SessionLauncher } = await import('../entry/src/main/ets/models/Wire.ets');
const { SessionComposerModes } = await import('../entry/src/main/ets/models/SessionComposerModes.ets');
const { AssistantModelSwitchController } = await import('../entry/src/main/ets/models/AssistantModelSwitch.ets');
const { ManagementModel } = await import('../entry/src/main/ets/models/ManagementModel.ets');
hooks.deregister();

const caps = { send: true, model: true, model_queue: true, modes: true };
const catalog = [{ id: 'default', resolved: 'claude-opus-5-5' }, { id: 'opus', resolved: 'claude-opus-5-5', name: 'Opus' },
  { id: 'sonnet', name: 'Sonnet', efforts: ['high', 'low'] }, { id: 'haiku' },
  { id: 'gemini-test-high[1m]', efforts: ['high', 'low'] }, { id: 'gemini-test-low[1m]', efforts: ['high', 'low'] }];
function harness(overrides = {}, kind = 'session') {
  const row = ResourceRow.from({ machine_id: 'box A', session_id: 'chat/1', state: 'working', status: 'idle',
    manager: 'owner', agent: 'claude', launcher: 'claude', model: 'claude-opus-5-5', effort: 'high',
    efforts: ['low', 'high'], capabilities: caps, ...overrides }, kind);
  row.group = 'group';
  const writes = [];
  const repo = { mutations: { blocked: () => [] }, async call(path, method = 'GET', body, id, admit) {
    if (method === 'GET') return path.includes('/models') ? { models: catalog } : { launchers: [{ name: 'claude', agent: 'claude' }] };
    repo.beforeAdmission?.();
    if (!admit()) throw Error('not current');
    writes.push({ path, method, body, id });
    return repo.onWrite?.(body) || {};
  } };
  const client = { profile: { manager: 'owner', id: 'group' }, selected: row, sessions: kind === 'session' ? [row] : [],
    conversations: kind === 'conversation' ? [row] : [], connected: true, demo: false, sidebarConfig: '{}', features: [],
    mainMachineId: 'box A', mainId: 'elsewhere', canCompose: () => true, target: () => row.key(), scope: () => 'scope',
    operationBlocked: () => false, repo: () => repo, generation: 1, connectionGeneration() { return this.generation; },
    owns(g, s) { return g === this.generation && s === this.scope(); }, refresh: async () => {} };
  const modes = new SessionComposerModes();
  const pick = (value, field = 'model') => modes.change(client, field, value, () => true);
  return { client, row, writes, modes, repo, pick, bodies: () => writes.map(w => w.body) };
}

test('queued model: strict row decoding, malformed values, failed and dropped picks in both rosters', () => {
  for (const kind of ['session', 'conversation']) {
    const { row } = harness({ pending_model: { model: ' next ', effort: 'low', error: ' unavailable ' } }, kind);
    assert.deepEqual(row.modelQueue(), { enabled: true, busy: true, pending: { model: 'next', effort: 'low', error: 'unavailable' } });
    row.raw = JSON.stringify({ ...row.data(), pending_model: { model: 'next', effort: false, error: {} } });
    assert.deepEqual(row.modelQueue().pending, { model: 'next', effort: '', error: '' });
    for (const pending_model of [null, undefined, 'next', [], { model: 2 }, { model: ' ' }]) {
      row.raw = JSON.stringify({ capabilities: { model_queue: 'true' }, pending_model });
      assert.equal(row.modelQueue().pending, undefined);
      assert.equal(row.modelQueue().enabled, false);
    }
  }
});

test('queued model: working and asking send one queued pick, carry compatible effort, and never disturb the active reply', async () => {
  for (const state of ['working', 'needs_you']) {
    const h = harness({ state });
    if (state === 'needs_you') {
      h.client.features = ['launcher_switch', 'engine_switch'];
      h.client.decision = { id: 'waiting' };
    }
    await h.modes.load(h.client);
    assert.equal(h.modes.acceptsModel(h.client), true);
    assert.deepEqual(h.modes.switchableLaunchers(h.client), []);
    assert.equal(h.modes.queuesEffort(h.client), false);
    assert.equal(await h.pick('opus'), false);
    assert.equal(await h.pick('sonnet'), true);
    assert.equal(await h.pick('haiku'), true);
    assert.equal(await h.pick('provider/other', 'custom_model'), true);
    assert.equal(await h.pick('not valid', 'custom_model'), false);
    assert.deepEqual(h.bodies(), [{ model: 'sonnet', effort: 'high', queue: true }, { model: 'haiku', queue: true },
      { model: 'provider/other', queue: true }]);
    assert.ok(h.writes.every(w => w.path === '/api/v1/sessions/box%20A/chat%2F1/modes' && w.method === 'POST'));
    assert.equal(h.modes.currentModel(h.client), 'claude-opus-5-5');
  }
});

test('queued model: disabled on older nodes, locked/offline and denied rows; at rest apply normally', async () => {
  for (const changes of [{ capabilities: { model: true } }, { capabilities: { ...caps, model_queue: false } },
    { capabilities: { ...caps, model: false } }, { status: 'offline' }, { state: 'offline' }, { starting: true }]) {
    const h = harness(changes);
    await h.modes.load(h.client);
    assert.equal(h.modes.acceptsModel(h.client), false);
    assert.equal(await h.pick('sonnet'), false);
    assert.deepEqual(h.writes, []);
  }
  const h = harness({ state: 'idle' });
  await h.modes.load(h.client);
  assert.equal(await h.pick('sonnet'), true);
  h.modes.locked = true;
  assert.equal(await h.pick('haiku'), false);
  assert.deepEqual(h.bodies(), [{ model: 'sonnet' }]);
});

test('queued model: waiting is a no-op, another effort replaces, current cancels, failure permits retry and Keep at rest', async () => {
  const h = harness({ pending_model: { model: 'sonnet', effort: 'high' } });
  await h.modes.load(h.client);
  assert.equal(h.modes.queuedRow(h.client, 'sonnet'), true);
  assert.equal(await h.pick('sonnet'), false);
  assert.equal(await h.pick('opus'), true);
  h.row.raw = JSON.stringify({ ...h.row.data(), pending_model: { model: 'sonnet', effort: 'low' } });
  assert.equal(h.modes.queuedEffort(h.client), 'low');
  assert.equal(await h.pick('sonnet'), true);
  h.row.raw = JSON.stringify({ ...h.row.data(), pending_model: { model: 'sonnet', effort: 'high', error: 'rejected' } });
  assert.equal(h.modes.queuedRow(h.client, 'sonnet'), false);
  assert.equal(await h.pick('sonnet'), true);
  h.row.state = 'idle';
  assert.equal(await h.pick('keep', 'cancel_queued_model'), true);
  assert.deepEqual(h.bodies(), [{ cancel_queued_model: true }, { model: 'sonnet', queue: true, effort: 'high' },
    { model: 'sonnet', queue: true, effort: 'high' }, { cancel_queued_model: true }]);
});

test('queued model: Antigravity effort is a concrete variant, with no separate effort or fallback to a live change', async () => {
  const h = harness({ agent: 'agy', source_kind: 'runtime', launcher: 'agy', model: 'gemini-test-high[1m]' }, 'conversation');
  await h.modes.load(h.client);
  assert.equal(await h.pick('low', 'effort'), true);
  assert.equal(await h.pick('gemini-test-low[1m]'), true);
  h.row.raw = JSON.stringify({ ...h.row.data(), pending_model: { model: 'gemini-test-low[1m]' } });
  assert.equal(h.modes.queuedEffort(h.client), 'low');
  assert.equal(await h.pick('low', 'effort'), false);
  assert.equal(await h.pick('high', 'effort'), true);
  h.row.raw = JSON.stringify({ ...h.row.data(), model: 'gemini-pro-orchestrator-high' });
  assert.equal(await h.pick('low', 'effort'), false);
  assert.deepEqual(h.bodies(), [{ model: 'gemini-test-low[1m]', queue: true }, { model: 'gemini-test-low[1m]', queue: true },
    { cancel_queued_model: true }]);
  assert.equal(resolveAgyEffortVariant('Gemini-test-MEDIUM[1M]', 'XHIGH'), 'Gemini-test-xhigh[1M]');
  for (const effort of ['auto', '', 'minimal']) assert.equal(resolveAgyEffortVariant('gemini-test-high', effort), '');
});

async function picker(surface, options) {
  const h = harness(options);
  if (surface === 'composer') {
    await h.modes.load(h.client);
  } else {
    const page = new ManagementModel();
    await page.load('session_model', h.client);
    h.pick = value => page.saveMode(h.client, 'model', value);
  }
  return h;
}

function push(h, changes) {
  const row = h.client.sessions[0].copy();
  row.raw = JSON.stringify({ ...row.data(), ...changes });
  h.client.sessions = [row]; // Keep the selected row unchanged, as on a live directory push.
}

test('Default is a choice, not the runtime model; only an absent requested_model falls back to the runtime', async () => {
  for (const surface of ['composer', 'settings']) {
    const h = await picker(surface, { requested_model: '' });
    assert.equal(await h.pick('default'), false);
    assert.equal(await h.pick('opus'), true);
    h.row.raw = JSON.stringify({ ...h.row.data(), pending_model: { model: 'sonnet' } });
    assert.equal(await h.pick('default'), true);
    h.row.raw = JSON.stringify({ ...h.row.data(), requested_model: undefined });
    assert.equal(await h.pick('default'), true);
    assert.deepEqual(h.bodies(), [{ model: 'opus', queue: true }, { cancel_queued_model: true }, { model: 'default', queue: true }]);
  }
  const agy = harness({ agent: 'agy', launcher: 'agy', requested_model: '', model: 'gemini-test-high[1m]' }, 'conversation');
  await agy.modes.load(agy.client);
  assert.equal(await agy.pick('high', 'effort'), false);
  assert.equal(await agy.pick('low', 'effort'), true);
  agy.row.raw = JSON.stringify({ ...agy.row.data(), pending_model: { model: 'gemini-test-low[1m]' } });
  assert.equal(agy.modes.queuedEffort(agy.client), 'low');
  assert.equal(await agy.pick('high', 'effort'), true);
  assert.deepEqual(agy.bodies(), [{ model: 'gemini-test-low[1m]', queue: true }, { cancel_queued_model: true }]);
});

test('a retained Assistant sheet attaches its mode picker when only the backing session starts working', async () => {
  const src = source('ets/components/AssistantModelSheet.ets');
  assert.match(src, /@Monitor\('model.sessions', 'model.conversations', 'model.decision'\)\s+syncQueue/);
  const sync = src.match(/  syncQueue\(\): void \{[^]*?^  }/m)[0];
  const Sheet = Function(`return ${stripTypeScriptTypes(`class Sheet {${sync}}`)}`)();
  const h = harness({ state: 'idle', assistant: true });
  const sheet = Object.assign(new Sheet(), { model: h.client, conversationRow: h.row.copy(), queueModes: h.modes });
  h.client.modelQueue = () => h.row.modelQueue();
  sheet.syncQueue();
  assert.equal(h.modes.acceptsModel(h.client), false);
  h.row.state = 'needs_you';
  sheet.syncQueue();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(await h.pick('sonnet'), true);
  assert.deepEqual(h.bodies(), [{ model: 'sonnet', effort: 'high', queue: true }]);
});

test('queued model: clear waiting launcher first, stop on rejection or scope loss, revalidate exact pick at admission', async () => {
  for (const result of ['ok', 'stale', 'rejected', 'new pick']) {
    const h = harness({ pending_switch: { launcher: 'other' } });
    await h.modes.load(h.client);
    h.repo.onWrite = body => {
      if (!body.launcher) return;
      if (result === 'stale') h.client.generation++;
      if (result === 'rejected') throw Error('refused');
      if (result === 'new pick') h.row.raw = JSON.stringify({ ...h.row.data(), pending_model: { model: 'sonnet', effort: 'high' } });
    };
    assert.equal(await h.pick('sonnet'), result === 'ok');
    assert.deepEqual(h.bodies()[0], { launcher: 'claude', from: 'claude' });
    assert.equal(h.writes.length, result === 'ok' ? 2 : 1);
    if (result === 'ok') {
      assert.notEqual(h.writes[0].id, h.writes[1].id);
      assert.deepEqual(h.bodies()[1], { model: 'sonnet', effort: 'high', queue: true });
    }
  }
  const h = harness({ state: 'idle' });
  await h.modes.load(h.client);
  h.repo.beforeAdmission = () => { h.row.state = 'working'; };
  assert.equal(await h.pick('sonnet'), false);
  assert.deepEqual(h.writes, []);
});

test('reviewed pending intents cannot be replaced during either journal admission, even for identical POST bodies', async () => {
  const pending_switch = { launcher: 'alt', at: 't1' };
  for (const surface of ['composer', 'settings']) {
    for (const pending_model of [{ model: 'sonnet' }, { model: 'haiku', effort: 'high' }, { model: 'haiku', at: 't2' }]) {
      const h = await picker(surface, { pending_model: { model: 'haiku', at: 't1' } });
      h.repo.beforeAdmission = () => push(h, { pending_model });
      assert.equal(await h.pick('opus'), false);
      assert.deepEqual(h.writes, []);
    }
    for (const phase of [0, 1]) {
      for (const replacement of [{ launcher: 'other' }, { ...pending_switch, at: 't2' }, undefined]) {
        const h = await picker(surface, { pending_switch });
        h.repo.beforeAdmission = () => {
          if (h.writes.length === phase) push(h, { pending_switch: replacement });
        };
        const expected = phase === 1 && !replacement;
        assert.equal(await h.pick('sonnet'), expected);
        assert.equal(h.writes.length, expected ? 2 : phase);
      }
    }
    for (const replacement of [{ pending_model: { model: 'haiku' } }, { pending_switch: { launcher: 'other' } }]) {
      const h = await picker(surface, { pending_switch });
      h.repo.onWrite = () => replacement;
      assert.equal(await h.pick('sonnet'), false);
      assert.deepEqual(h.bodies(), [{ launcher: 'claude', from: 'claude' }]);
    }
    const h = await picker(surface, { pending_switch });
    h.repo.onWrite = () => push(h, { pending_switch: undefined, pending_model: { model: 'haiku' } });
    assert.equal(await h.pick('sonnet'), false);
    assert.deepEqual(h.bodies(), [{ launcher: 'claude', from: 'claude' }]);
  }
});

test('staged launcher lasts only through its source revision; cancellation, replacement and stale responses reconcile', async () => {
  const h = harness();
  h.client.features = ['launcher_switch'];
  await h.modes.load(h.client);
  const target = new SessionLauncher('alt', 'claude', 'Alternative', true);
  h.repo.onWrite = () => ({ pending_switch: { launcher: 'alt' } });
  assert.equal(await h.modes.stageLauncherSwitch(h.client, target), true);
  await h.modes.load(h.client);
  assert.equal(h.modes.pendingSwitch(h.client)?.launcher, 'alt');
  push(h, {});
  assert.equal(h.modes.pendingSwitch(h.client), undefined);
  await h.modes.load(h.client);
  assert.equal(h.modes.stagedSwitch, undefined);
  h.client.refresh = async () => push(h, { pending_switch: { launcher: 'replacement' } });
  assert.equal(await h.modes.stageLauncherSwitch(h.client, target), true);
  assert.equal(h.modes.stagedSwitch?.launcher, 'replacement');
  h.repo.beforeAdmission = () => push(h, { pending_switch: { launcher: 'newer' } });
  assert.equal(await h.modes.cancelPendingSwitch(h.client), false);
  assert.equal(h.writes.length, 2);
  h.repo.beforeAdmission = undefined;
  h.repo.onWrite = () => ({});
  h.client.refresh = async () => {};
  assert.equal(await h.modes.cancelPendingSwitch(h.client), true);
  assert.equal(h.modes.pendingSwitch(h.client), undefined, 'an acknowledged clear suppresses the stale roster');
  h.repo.onWrite = () => {
    push(h, { pending_switch: { launcher: 'live' } });
    return { pending_switch: { launcher: 'late' } };
  };
  assert.equal(await h.pick('low', 'effort'), true);
  assert.equal(h.modes.pendingSwitch(h.client)?.launcher, 'live');
  h.repo.onWrite = () => ({});
  assert.equal(await h.pick('low', 'effort'), true);
  assert.equal(h.modes.pendingSwitch(h.client), undefined, 'an absent pending switch in the latest reply clears the stage');
  h.repo.onWrite = () => ({ pending_switch: { launcher: 'alt' } });
  assert.equal(await h.modes.stageLauncherSwitch(h.client, target), true);
  h.client.generation++;
  assert.equal(h.modes.pendingSwitch(h.client)?.launcher, 'live', 'an optimistic override never crosses owners');
});

test('queued model: secondary session settings use the same queue and cancellation protocol', async () => {
  const h = harness({ pending_model: { model: 'haiku' } });
  const page = new ManagementModel();
  await page.load('session_model', h.client);
  assert.equal(await page.saveMode(h.client, 'model', 'haiku'), false);
  assert.equal(await page.saveMode(h.client, 'model', 'opus'), true);
  assert.equal(await page.saveMode(h.client, 'model', 'sonnet'), true);
  assert.deepEqual(h.bodies(), [{ cancel_queued_model: true }, { model: 'sonnet', effort: 'high', queue: true }]);
});

test('conversation pin: opt-in, persisted alone, kept on changing models, rolled back on rejection and disabled for stale owners', async () => {
  const h = harness({ assistant: true, model_pick: { launcher: 'claude', model: 'opus' } }, 'conversation');
  const sheet = new AssistantModelSwitchController();
  await sheet.load(h.client, h.row);
  assert.equal(sheet.canPinCurrentPick(h.client, h.row), false);
  h.client.features = ['assistant_model_pick', 'assistant_model_pick_pin'];
  assert.equal(sheet.canPinCurrentPick(h.client, h.row), true);
  assert.equal(await sheet.setPickPinned(h.client, h.row, true, () => false), false);
  assert.equal(await sheet.setPickPinned(h.client, h.row, true), true);
  assert.equal(await sheet.putModelPick(h.client, h.row, 'claude', 'haiku'), true);
  assert.deepEqual(h.bodies()[0], { pinned: true, machine_id: 'box A' });
  assert.equal(h.bodies()[1].pinned, true);
  assert.ok(h.writes.every(w => w.method === 'PUT' && w.path === '/api/v1/assistant/conversations/chat%2F1/model'));
  h.repo.onWrite = () => { throw Error('refused'); };
  assert.equal(await sheet.setPickPinned(h.client, h.row, false), false);
  assert.equal(sheet.pickPinned, true);
  h.repo.onWrite = undefined;
  assert.equal(await sheet.setPickPinned(h.client, h.row, false), true);
  assert.equal(sheet.pickPinned, false);
  h.client.generation++;
  assert.equal(await sheet.setPickPinned(h.client, h.row, true), false);
  sheet.dispose();
});

test('pending pick status and Keep appear on the chip and sheet; failed notes name both models without leaking runtime errors', () => {
  for (const locale of ['base', 'en_US', 'zh_CN', 'ja_JP']) {
    const texts = new Map(JSON.parse(source(`resources/${locale}/element/string.json`)).string.map(v => [v.name, v.value]));
    const tr = key => texts.get(key);
    assert.ok(tr('model_queue_keep_current') && tr('model_queue_waiting'));
    const pending = { model: 'sonnet', effort: '', error: '' };
    assert.equal(pendingModelNote(pending, 'Opus', catalog, tr), tr('model_queue_after_reply').replace('{model}', 'Sonnet'));
    const failed = pendingModelNote({ ...pending, error: 'NEVER_RENDER' }, 'Opus', catalog, tr);
    assert.match(failed, /Sonnet/);
    assert.match(failed, /Opus/);
    assert.doesNotMatch(failed, /NEVER_RENDER|[{}]/);
    assert.equal(pendingModelNote(undefined, 'Opus', catalog, tr), '');
  }
  for (const name of ['SessionComposerModeChip', 'AssistantModelSheet']) {
    const ui = source(`ets/components/${name}.ets`);
    assert.match(ui, /model_queue_keep_current/);
    assert.match(ui, /cancel_queued_model/);
    assert.match(ui, /queuedRow\(/);
    assert.match(ui, /pendingModelNote\(/);
  }
  const sheet = source('ets/components/AssistantModelSheet.ets');
  assert.match(sheet, /toggle: new OperateCheckV2[\s\S]+isCheck: this.controller.pickPinned[\s\S]+setPickPinned\([\s\S]+core\/composer.pin-conversation-model/);
});
