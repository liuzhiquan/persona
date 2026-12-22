import './support/client-model-host.mjs';
import test from 'node:test';
import assert from 'node:assert/strict';
import { randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import { scopeKey, sessionCapabilities } from '../entry/src/main/ets/core/Domain.ts';

const { MutationStore } = await import('../entry/src/main/ets/models/MutationStore.ets');
const { HubRepository } = await import('../entry/src/main/ets/models/HubRepository.ets');
const { ResourceRow } = await import('../entry/src/main/ets/models/Wire.ets');

// Isolate the receipt registry per fixture so restart tests exercise cold durable reads.
const read = name => readFileSync(new URL(`../entry/src/main/ets/models/${name}.ets`, import.meta.url), 'utf8');
function compile(body, names, deps = {}) {
  const js = stripTypeScriptTypes(body.replace(/^import .*;$/gm, '').replace(/^export /gm, '').replace(/@(ObservedV2|Trace)\s*/g, ''));
  return new Function(...Object.keys(deps), `${js}\nreturn {${names}};`)(...Object.values(deps));
}
const { Wire } = compile(read('Wire').match(/export class Wire \{[^]*?^}/m)[0], 'Wire');
const { ChatDraft, ChatDraftStore, draftForwardRows } = compile(read('ChatDraftStore'), 'ChatDraft,ChatDraftStore,draftForwardRows', { Wire });
const { PhoneChatForward } = compile(read('PhoneChatForward'), 'PhoneChatForward', {
  Wire, util: { generateRandomUUID: randomUUID }, withSourceContext: (text, refs) => JSON.parse(refs).contexts[0].msg + ':' + text
});
const client = read('ClientModel');
function method(name) {
  return client.match(new RegExp(`^  (?:private )?${name}\\([^]*?^  }`, 'm'))[0];
}
function fixture(data = new Map()) {
  const timers = [];
  const services = { Wire, ChatDraft, ChatDraftStore, draftForwardRows, setTimeout: fn => timers.push(fn) };
  const { ForwardTransferCleanup } = compile(read('ForwardTransferCleanup'), 'ForwardTransferCleanup', services);
  const { Owner } = compile(`class Owner {${['forwardDirectory', 'composerSession', 'capabilities', 'canForwardTo',
    'async receiveForward', 'suppressForward', 'async quarantineForward', 'async recoverForward', 'async reconcileForwards',
    'async reconcileForwardReceipts', 'async reconcileWrites', 'draftContexts', 'async select'].map(method).join('\n')}}`, 'Owner', { ...services, ForwardTransferCleanup, scopeKey, sessionCapabilities, ResourceRow, segment: encodeURIComponent });
  const local = {
    epoch: 1, revision() { return this.epoch; }, accepts(key, epoch) { return this.epoch === epoch; },
    async get(k) { return data.get(k) || ''; }, async put(k, v) { data.set(k, v); }, async keys(prefix) { return [...data.keys()].filter(k => k.startsWith(prefix)); },
    async remove(key, epoch, expected) { if (this.accepts(key, epoch) && expected === data.get(key)) data.delete(key); },
    async updateRecords(key, epoch, values, remove, current, expected) {
      assert.ok(current() && this.accepts(key, epoch));
      if (expected) for (const [k, v] of expected) assert.equal(data.get(k) || '', v);
      if (remove.length && this.failCleanup) throw Error('storage unavailable');
      for (const [k, v] of values) data.set(k, v);
      for (const k of remove) data.delete(k);
    }
  };
  const row = { id: 'created', machine: 'desktop', manager: 'work', group: 'one', kind: 'session', state: 'idle', data: () => ({}) };
  const profile = { id: 'one', manager: 'work' };
  const scope = () => scopeKey({ groupId: profile.id, managerId: profile.manager });
  const target = JSON.stringify([scope(), row.kind, row.machine, row.id]);
  const owner = Object.assign(new Owner(), {
    profile, local, features: ['client_ops'], connected: true, selected: { id: 'elsewhere' }, views: new Map(), sessions: [], machines: [], conversations: [],
    scope, generation: 1, selectionGeneration: 0, chatVisibilityRevision: 0, echoedMessages: new Set(),
    cancelDraftTimer() {}, async persistDraft() {}, closeTranscript() {}, releaseTerminal() {}, clearPendingDecisions() {},
    feedbackChanged() {}, async restoreOutbox() {}, async loadOfflineQueueForCurrentChat() {}, messaging: { flushDeferredWithdrawnRestore() {} },
    async restoreCachedTranscript() {}, applyPendingShareDraft() {}, isChat: () => true, connectionGeneration: () => 1, pairingRevision: () => 0, owns: (g, s) => g === 1 && s === scope(),
    target(selected = this.selected) { return selected.id === row.id ? target : 'elsewhere'; }, imageLimits: () => ({ requestBytes: 4000000 }), draftTimer: -1,
    draft: '', sourceContext: '', draftRevision: '', repo() { return this.repository; }
  });
  const forward = new PhoneChatForward();
  const ready = forward.newDraft = { transfer: randomUUID(), refs: [{ kind: 'forward', msg: 'first' }],
    images: [{ item: 'first', id: randomUUID(), mime: 'image/png', data: 'AAEC'.repeat(35000) }] };
  const store = new ChatDraftStore(local);
  const run = (visible = () => false) => forward.afterNew(owner, row, ready, 'my note', () => true, visible);
  return { owner, row, ready, forward, local, data, timers, run, store, target, ForwardTransferCleanup, services };
}

test('108 forward: accept the scoped create result before directory refresh, never reopen stale picker or override revoked rights', async () => {
  const { owner, row, run, ready, forward } = fixture();
  assert.equal(owner.canForwardTo(row, true, true), false);
  const accepted = candidate => owner.canForwardTo(candidate, true, true, 'created');
  assert.ok(accepted(row));
  for (const patch of [{ manager: 'foreign' }, { group: 'foreign' }, { kind: 'conversation' }, { machine: '' }]) assert.ok(!accepted({ ...row, ...patch }));
  for (const policy of [{ read_only: true }, { deleted: true }, { archived: true }, { capabilities: { send: false } }]) {
    owner.sessions = [{ ...row, data: () => policy }];
    assert.ok(!accepted(row));
  }
  owner.sessions = [];
  owner.machines = [{ id: row.machine, data: () => ({ online: false }) }];
  assert.ok(!accepted(row));
  owner.machines = [{ id: row.machine, data: () => ({ online: true }) }];
  let sent = 0;
  owner.repository = { async send(to, text, id, context, images, admit) {
    sent++; assert.equal(to, row); assert.equal(text, 'first:my note'); assert.equal(id, ready.transfer);
    assert.equal(images[0].data, ready.images[0].data); assert.ok(admit());
  } };
  await run();
  assert.equal(sent, 1); assert.equal(owner.selected.id, 'elsewhere'); assert.equal(forward.newDraft, undefined);
});

test('108 forward: detached HTTP and local rejection restore only the accepted draft, including note and chunked photos', async () => {
  for (const error of [Object.assign(Error('rejected'), { status: 422 }), Error('local failure')]) {
    const { owner, ready, run, forward, target, store } = fixture();
    const another = { refs: [], images: [] };
    if (error.status) forward.newDraft = another;
    await store.save(target, { text: 'keep', context: '', revision: 'before' });
    owner.repository = { async send() { throw error; } };
    await assert.rejects(run(), error);
    const saved = await store.read(target);
    assert.equal(saved.text, 'keep\n\nmy note');
    assert.equal(draftForwardRows(saved.context).length, 1);
    assert.equal((await store.forwardedImages(target, saved.context, 4, () => true))[0].data, ready.images[0].data);
    assert.equal(owner.selected.id, 'elsewhere'); assert.equal(owner.draft, '');
    assert.equal(forward.newDraft, error.status ? another : undefined);
  }
});

test('108 forward: a computer going offline during rejection cannot strand the accepted draft or bypass revoked rights', async () => {
  for (const revoked of [false, true]) {
    const { owner, row, ready, forward, run, store, target } = fixture();
    owner.repository = { async send() {
      forward.clearNew();
      owner.machines = [{ id: row.machine, data: () => ({ online: false }) }];
      if (revoked) owner.sessions = [{ ...row, data: () => ({ read_only: true }) }];
      throw Object.assign(Error('rejected'), { status: 422 });
    } };
    await assert.rejects(run(), /rejected/);
    assert.equal(owner.canForwardTo(row, true, true, 'created'), false);
    const draft = await store.read(target);
    if (revoked) assert.equal(draft.context, '');
    else {
      assert.equal(draft.text, 'my note');
      assert.equal((await store.forwardedImages(target, draft.context, 4, () => true))[0].data, ready.images[0].data);
    }
  }
});

test('108 forward: uncertain writes never become retry drafts; retaining the tray when local recovery fails', async () => {
  for (const flags of [{ resultUnknown: true }, { resultPending: true }, {}]) {
    const { owner, run, ready, forward, local, target, store } = fixture();
    owner.repository = { async send() { throw Object.assign(Error('rejected'), flags); } };
    if (!Object.keys(flags).length) local.updateRecords = async () => { throw Error('disk full'); };
    await assert.rejects(run(), Object.keys(flags).length ? /rejected/ : /disk full/);
    assert.equal(forward.newDraft, Object.keys(flags).length ? undefined : ready);
    assert.equal((await store.read(target)).context, '');
  }
});

test('108 forward: acknowledged transfer disappears before failed cleanup and stays suppressed after a restart', async () => {
  const { owner, row, run, ready, local, store, target, data, timers, services, forward } = fixture();
  owner.selected = row;
  const older = { kind: 'forward', msg: 'older', local_transfer: 'other' };
  await store.save(target, { text: 'preserved', context: JSON.stringify({ contexts: [older] }), revision: 'older' });
  let visible = true, attempts = 0;
  const receive = owner.receiveForward.bind(owner);
  owner.receiveForward = async (...args) => { const ack = await receive(...args); visible = false; return ack; };
  owner.repository = { async send() { attempts++; } };
  local.failCleanup = true;
  local.put = async (k, v) => {
    if (k.includes(':delivered:')) assert.deepEqual(draftForwardRows(owner.sourceContext), [older]);
    data.set(k, v);
  };
  await run(() => visible);
  assert.equal(forward.newDraft, undefined); assert.equal(attempts, 1); assert.equal(timers.length, 1);
  const marker = [...data.keys()].find(k => k.endsWith(':delivered:' + ready.transfer));
  assert.ok(marker); assert.ok(!data.get(marker).includes(ready.images[0].data));
  assert.equal(owner.draft, 'preserved'); assert.deepEqual(draftForwardRows(owner.sourceContext), [older]);
  const cold = compile(read('ForwardTransferCleanup'), 'ForwardTransferCleanup', services).ForwardTransferCleanup;
  const saved = await store.read(target);
  assert.deepEqual(draftForwardRows(saved.context), [older]);
  await cold.restore(local, target, saved);
  assert.deepEqual(draftForwardRows(saved.context), [older]);
  await new Promise(resolve => setImmediate(resolve));
  assert.ok(data.has(marker)); local.failCleanup = false;
  await store.save(target, { ...saved, text: 'newer edit', revision: 'newer' });
  timers.splice(0).forEach(fn => fn());
  await new Promise(resolve => setImmediate(resolve));
  assert.ok(![...data.keys()].some(k => k.startsWith('draftmedia:')));
  assert.equal((await store.read(target)).text, 'newer edit'); assert.equal(attempts, 1);
});

test('108 forward: Forget and same-ID re-pair retire captured cleanup, including live suppression', async () => {
  const { owner, row, ready, local, store, target } = fixture();
  owner.selected = row;
  const acknowledge = await owner.receiveForward(row, ready.refs, ready.images, ready.transfer, () => true, true, 'created');
  local.epoch++;
  assert.equal(await acknowledge(), false);
  assert.equal(owner.sourceContext, (await store.read(target)).context); assert.ok(owner.sourceContext);
});

test('108 forward: a racing restore cannot republish a transfer whose cleanup finished during the read', async () => {
  const { owner, row, ready, local, target } = fixture();
  const acknowledge = await owner.receiveForward(row, ready.refs, ready.images, ready.transfer, () => true, true, 'created');
  const gate = Promise.withResolvers(), entered = Promise.withResolvers(), get = local.get.bind(local);
  let draftReads = 0;
  local.get = async k => {
    if (k === 'draft:' + target) draftReads++;
    if (k.endsWith(':delivered:' + ready.transfer)) { entered.resolve(); await gate.promise; }
    return get(k);
  };
  const opening = owner.select(row, false);
  await entered.promise;
  await acknowledge();
  gate.resolve();
  await opening;
  assert.ok(draftReads >= 3);
  assert.equal(owner.sourceContext, '');
});

test('108 forward: startup replays delivered obligations with colon-bearing transfer IDs and no live view', async () => {
  const { owner, row, ready, local, data, target, store, services } = fixture();
  ready.transfer = 'transfer:delivered:part';
  const acknowledge = await owner.receiveForward(row, ready.refs, ready.images, ready.transfer, () => true, true, 'created');
  local.failCleanup = true;
  await acknowledge();
  assert.ok([...data.keys()].some(k => k.endsWith(':delivered:' + encodeURIComponent(ready.transfer))));
  local.failCleanup = false;
  const cold = compile(read('ForwardTransferCleanup'), 'ForwardTransferCleanup', services).ForwardTransferCleanup;
  await cold.resume(local);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal((await store.read(target)).context, '');
  assert.ok(![...data.keys()].some(k => k.startsWith('draftmedia:')));
});

const flush = () => new Promise(resolve => setImmediate(resolve));

test('108 forward: visibility loss quarantines before send; pending and unknown reconcile only the original operation', async () => {
  for (const flag of ['resultPending', 'resultUnknown']) {
    const { owner, row, run, forward, ready, target, store, local, data, services } = fixture();
    let visible = true, sent = 0, state = 'pending';
    const paths = [], receive = owner.receiveForward.bind(owner);
    owner.selected = row;
    owner.receiveForward = async (...args) => {
      const ack = await receive(...args);
      assert.equal(draftForwardRows(owner.sourceContext).length, 1);
      visible = false;
      return ack;
    };
    const key = 'draftmedia:' + target + ':delivered:' + ready.transfer;
    const mutations = new MutationStore(local, owner.scope());
    owner.repository = {
      mutations,
      async send(to, text, id) {
        const op = await mutations.begin('/api/v1/sessions/desktop/created/messages', 'POST', '', id);
        await mutations.finish(op, flag === 'resultPending' ? 'pending' : 'unknown');
        ++sent;
        assert.equal(id, ready.transfer);
        assert.equal(forward.newDraft, undefined);
        assert.equal(owner.sourceContext, '');
        assert.equal((await store.read(target)).context, '');
        assert.equal(JSON.parse(data.get(key)).pending, true);
        assert.ok(!data.get(key).includes(ready.images[0].data));
        throw Object.assign(Error('wait'), { [flag]: true });
      },
      async call(path) { paths.push(path); return { state }; }
    };
    await assert.rejects(run(() => visible), /wait/); await flush();
    const cold = compile(read('ForwardTransferCleanup'), 'ForwardTransferCleanup', services).ForwardTransferCleanup;
    await cold.resume(local); await flush();
    assert.equal(JSON.parse(data.get(key)).pending, true);
    assert.equal(mutations.blocked().length, 1);
    await owner.select(row, false);
    assert.equal(owner.sourceContext, '');
    await assert.rejects(run(), /pending_action/);
    await store.save(target, { text: 'later', context: '', revision: 'edit' });
    owner.draft = 'later'; owner.draftRevision = 'edit';
    state = flag === 'resultPending' ? 'failed' : 'done';
    await owner.reconcileForwards(); await owner.reconcileForwards();
    assert.deepEqual(paths, Array(2).fill('/api/v1/ops/' + ready.transfer));
    assert.equal(sent, 1);
    assert.ok(!data.has(key));
    assert.equal(mutations.record(ready.transfer).state, state);
    assert.deepEqual(mutations.blocked(), []);
    const saved = await store.read(target);
    assert.equal(saved.text, state === 'failed' ? 'later\n\nmy note' : 'later');
    assert.equal(saved.context, owner.sourceContext);
    if (state === 'failed') {
      assert.equal(draftForwardRows(saved.context).length, 1);
      assert.equal((await store.forwardedImages(target, saved.context, 4, () => true))[0].data, ready.images[0].data);
    } else assert.ok(![...data.keys()].some(k => k.startsWith('draftmedia:')));
  }
});

test('108 forward: failed first receipt write rejects, survives process loss and settles from the original journal', async () => {
  const { owner, row, ready, run, store, target, local, data, timers } = fixture();
  const put = local.put.bind(local), receive = owner.receiveForward.bind(owner);
  let visible = true, sent = 0;
  owner.selected = row;
  owner.receiveForward = async (...args) => { const ack = await receive(...args); visible = false; return ack; };
  owner.repository = new HubRepository({ hubId: owner.profile.id, managerId: owner.profile.manager }, local,
    () => {}, owner.profile.manager, { async request(path, method, payload, operationId) {
      ++sent;
      assert.equal(operationId, ready.transfer);
      assert.equal(owner.repository.mutations.record(operationId).state, 'pending');
      return '{}';
    } });
  local.put = async (k, v) => { if (k.includes(':delivered:')) throw Error('receipt unavailable'); await put(k, v); };
  await assert.rejects(run(() => visible), /receipt unavailable/);
  assert.equal(sent, 1); assert.equal(timers.length, 1);
  assert.equal(owner.sourceContext, '');
  assert.equal((await store.read(target)).context, '');
  const marker = 'draftmedia:' + target + ':delivered:' + ready.transfer;
  assert.equal(JSON.parse(data.get(marker)).pending, true);
  assert.equal(JSON.parse(data.get(marker)).phase, 'submitted');
  assert.equal(JSON.parse(data.get(marker)).operationId, ready.transfer);
  const cold = fixture(data);
  cold.owner.repository = { mutations: new MutationStore(cold.local, cold.owner.scope()) };
  await cold.owner.repository.mutations.load();
  await cold.owner.reconcileForwards();
  assert.ok(![...data.keys()].some(k => k.startsWith('draftmedia:')));
  assert.equal(sent, 1);
});

test('108 forward: failing the quarantine CAS cannot publish detached refs or orphan photo chunks', async () => {
  const { owner, ready, run, local, data, store, target, forward } = fixture();
  const prior = { text: 'keep', context: JSON.stringify({ kind: 'quote', text: 'original' }), revision: 'edit' };
  await store.save(target, prior);
  const update = local.updateRecords.bind(local), marker = 'draftmedia:' + target + ':delivered:' + ready.transfer;
  local.updateRecords = async (key, epoch, values, ...rest) => {
    if (!values.has(marker)) return update(key, epoch, values, ...rest);
    assert.deepEqual(JSON.parse(data.get('draft:' + target)), prior);
    assert.equal(JSON.parse(values.get(marker)).note, 'my note');
    assert.equal([...values.keys()].filter(k => k.includes(ready.images[0].id)).length, 2);
    throw Error('request_updated');
  };
  owner.repository = { async send() { assert.fail('must not dispatch'); } };
  await assert.rejects(run(), /request_updated/);
  assert.equal(forward.newDraft, ready);
  assert.deepEqual([...data], [['draft:' + target, JSON.stringify(prior)]]);
});

test('108 forward: restart on either side of admission restores only the never-journaled selection', async () => {
  for (const admitted of [false, true]) {
    const { owner, row, local, data, store, target, ready } = fixture();
    const marker = 'draftmedia:' + target + ':delivered:' + ready.transfer;
    await store.save(target, { text: 'keep', context: '', revision: 'old' });
    await owner.quarantineForward(row, ready.refs, ready.images, ready.transfer, 'note', () => true);
    assert.equal(JSON.parse(data.get(marker)).phase, 'staged');
    assert.equal((await store.read(target)).context, '');
    if (admitted) await new MutationStore(local, owner.scope()).begin('/api/v1/sessions/desktop/created/messages', 'POST', '', ready.transfer);
    const cold = fixture(data), mutations = new MutationStore(cold.local, owner.scope());
    cold.owner.repository = { mutations };
    cold.owner.features = [];
    await cold.owner.reconcileForwards();
    if (admitted) {
      assert.equal(JSON.parse(data.get(marker)).phase, 'submitted');
      assert.equal(JSON.parse(data.get(marker)).operationId, ready.transfer);
      assert.equal((await store.read(target)).context, '');
      await mutations.finish(mutations.record(ready.transfer), 'failed');
    }
    await cold.owner.reconcileForwards();
    assert.ok(!data.has(marker));
    const saved = await store.read(target);
    assert.equal(saved.text, 'keep\n\nnote');
    assert.equal(draftForwardRows(saved.context).length, 1);
    assert.equal((await store.forwardedImages(target, saved.context, 4, () => true))[0].data, ready.images[0].data);
  }
});

test('108 forward: settling an interrupted admission cannot expose a delivered transfer when the journal prunes it', async () => {
  const { owner, row, ready, local, target, store, data } = fixture();
  const mutations = new MutationStore(local, owner.scope());
  await owner.quarantineForward(row, ready.refs, ready.images, ready.transfer, 'note', () => true);
  await mutations.begin('/api/v1/sessions/desktop/created/messages', 'POST', '', ready.transfer);
  for (let i = 0; i < 100; i++) await mutations.finish(await mutations.begin('/other', 'POST', '', `other-${i}`), 'done');
  const cold = fixture(data), journal = new MutationStore(cold.local, owner.scope());
  await journal.load();
  const paths = [];
  cold.owner.repository = { mutations: journal, async call(path) { paths.push(path); return { state: 'done' }; } };
  await cold.owner.reconcileWrites();
  assert.deepEqual(paths, ['/api/v1/ops/' + ready.transfer]);
  assert.equal(journal.record(ready.transfer), undefined);
  assert.equal((await store.read(target)).context, '');
  assert.equal((await store.read(target)).text, '');
  assert.deepEqual(await local.keys('draftmedia:'), []);
});

test('108 forward: missing journal and receipt cannot release submitted or legacy transfers', async () => {
  for (const legacy of [false, true]) {
    const { owner, row, ready, target, local, data, store } = fixture();
    const marker = 'draftmedia:' + target + ':delivered:' + ready.transfer;
    const receipt = await owner.quarantineForward(row, ready.refs, ready.images, ready.transfer, 'note', () => true);
    if (legacy) {
      const saved = JSON.parse(data.get(marker)); delete saved.phase; data.set(marker, JSON.stringify(saved));
    } else await receipt.submitted(ready.transfer);
    receipt.release();
    const mutations = new MutationStore(local, owner.scope());
    await mutations.load();
    owner.repository = { mutations, async call() { throw Error('missing'); } };
    await owner.reconcileForwards();
    assert.ok(data.has(marker));
    assert.equal((await store.read(target)).context, '');
  }
});

test('108 forward: a conflicting receipt defers only itself, not later drafts, outbox or offline queue', async () => {
  for (const ops of [false, true]) {
    const { owner, row, ready, local, data, target, store } = fixture();
    const mutations = new MutationStore(local, owner.scope()), calls = [];
    owner.repository = { mutations };
    owner.features = ops ? ['client_ops'] : [];
    owner.restoreOutbox = async () => calls.push('outbox');
    owner.loadOfflineQueueForCurrentChat = async () => calls.push('offline');
    for (const note of ['first', 'second']) {
      const id = note === 'first' ? ready.transfer : randomUUID();
      const receipt = await owner.quarantineForward(row, [{ kind: 'forward', msg: note }], [], id, note, () => true);
      const op = await mutations.begin('/api/v1/sessions/desktop/created/messages', 'POST', '', id);
      await receipt.submitted(op.id);
      await mutations.finish(op, 'failed');
      receipt.release();
    }
    const marker = 'draftmedia:' + target + ':delivered:' + ready.transfer, original = data.get(marker);
    const update = local.updateRecords.bind(local);
    local.updateRecords = async (...args) => {
      if (args[3].includes(marker)) throw Error(ops ? 'request_updated' : 'scope_retired');
      return update(...args);
    };
    await owner.reconcileWrites();
    assert.deepEqual(calls, ['outbox', 'offline']);
    assert.equal(data.get(marker), original);
    assert.equal((await store.read(target)).text, 'second');
    local.updateRecords = update;
    await owner.reconcileForwards();
    assert.equal((await store.read(target)).text, 'second\n\nfirst');
    assert.ok(!data.has(marker));
  }
});

test('108 forward: quarantine commit failure vetoes dispatch even after visible staging', async () => {
  const { owner, row, run, local } = fixture();
  const update = local.updateRecords.bind(local), receive = owner.receiveForward.bind(owner);
  let visible = true, sent = 0;
  owner.selected = row;
  owner.receiveForward = async (...args) => { const ack = await receive(...args); visible = false; return ack; };
  local.updateRecords = async (...args) => {
    if ([...args[2].keys()].some(k => k.includes(':delivered:'))) throw Error('disk full');
    await update(...args);
  };
  owner.repository = { async send() { ++sent; } };
  await assert.rejects(run(() => visible), /disk full/);
  assert.equal(sent, 0);
});

test('108 forward: a different operation blocking dispatch does not strand a never-sent transfer', async () => {
  const { owner, ready, local, target, run, store } = fixture();
  const mutations = new MutationStore(local, owner.scope()), path = '/api/v1/sessions/desktop/created/messages';
  await mutations.begin(path, 'POST', '', 'unrelated');
  owner.repository = { mutations, send: () => mutations.begin(path, 'POST', '', ready.transfer) };
  await assert.rejects(run(), e => e.code === 'pending_action');
  assert.equal(mutations.record(ready.transfer), undefined);
  assert.deepEqual(mutations.blocked().map(op => op.id), ['unrelated']);
  assert.equal(draftForwardRows((await store.read(target)).context)[0].local_transfer, ready.transfer);
});

test('108 forward: racing live edits cannot consume a rejected transfer before it is safely restored', async () => {
  const { owner, row, ready, local, target, run, store, data } = fixture();
  owner.selected = row;
  const update = local.updateRecords.bind(local);
  const key = 'draftmedia:' + target + ':delivered:' + ready.transfer;
  local.updateRecords = async (...args) => {
    if (args[3].includes(key)) {
      owner.draft = 'editing'; owner.draftRevision = 'edited';
      if (!args[4]()) throw Error('draft changed');
    }
    await update(...args);
  };
  owner.repository = { async send() { throw Error('rejected'); }, async call() { return { state: 'failed' }; } };
  await assert.rejects(run(), /draft changed/);
  assert.ok(data.has(key));
  await store.save(target, { text: owner.draft, context: '', revision: owner.draftRevision });
  local.updateRecords = update;
  await owner.reconcileForwards();
  assert.equal(owner.draft, 'editing\n\nmy note');
  assert.equal(draftForwardRows(owner.sourceContext)[0].local_transfer, ready.transfer);
  assert.ok(!data.has(key));
});

test('108 forward: pre-dispatch gate awaits durable submitted phase and blocks send on phase-write failure', async () => {
  const { owner, row, ready, local, target, run, store, data } = fixture();
  const mutations = new MutationStore(local, owner.scope());
  const key = 'draftmedia:' + target + ':delivered:' + ready.transfer;
  let requests = 0, phaseAtDispatch = '';
  const update = local.updateRecords.bind(local);
  let failPhaseWrite = true;
  local.updateRecords = async (...args) => {
    const val = args[2]?.get?.(key);
    if (failPhaseWrite && val && JSON.parse(val).phase === 'submitted') throw Error('phase write failed');
    await update(...args);
  };
  const makeRepo = (withMutations) => ({
    mutations: withMutations ? mutations : undefined,
    async send(to, text, op, _ctx, _images, admit, _bytes, _edit, _reuse, _clear, _apply, _steer, prepare) {
      const path = '/api/v1/sessions/' + to.machine + '/' + (to.session || to.id) + '/messages';
      if (!withMutations) {
        if (prepare) throw Object.assign(Error('request_updated'), { status: 0, code: 'request_updated', resultUnknown: false, resultPending: false });
        if (admit && !admit()) throw Object.assign(Error('request_updated'), { status: 0, code: 'request_updated', resultUnknown: false, resultPending: false });
        requests++;
        return {};
      }
      const record = await mutations.begin(path, 'POST', '', op);
      let ok = true;
      if (prepare) {
        try { ok = await prepare(record.id); } catch (_) { ok = false; }
      }
      if (!ok || (admit && !admit())) {
        await mutations.finish(record, 'failed');
        throw Object.assign(Error('request_updated'), { status: 0, code: 'request_updated', resultUnknown: false, resultPending: false });
      }
      phaseAtDispatch = JSON.parse(data.get(key)).phase;
      requests++;
      await mutations.finish(record, 'done');
      return { ok: true };
    }
  });
  // 1. Phase-write failure blocks dispatch completely, marks journal failed, and restores draft.
  owner.repository = makeRepo(true);
  await assert.rejects(run(), /request_updated/);
  assert.equal(requests, 0);
  assert.equal(mutations.record(ready.transfer).state, 'failed');
  assert.equal(draftForwardRows((await store.read(target)).context)[0].local_transfer, ready.transfer);
  // 2. Missing mutations store fails admission without sending.
  owner.repository = makeRepo(false);
  await assert.rejects(run(), /request_updated/);
  assert.equal(requests, 0);
  // 3. Succeeding phase write commits `submitted` durably BEFORE synchronous admit() and dispatch.
  failPhaseWrite = false;
  ready.transfer = 'transfer-ok-phase';
  const okKey = 'draftmedia:' + target + ':delivered:' + ready.transfer;
  local.updateRecords = update;
  owner.repository = {
    mutations,
    async send(to, text, op, _ctx, _images, admit, _bytes, _edit, _reuse, _clear, _apply, _steer, prepare) {
      const path = '/api/v1/sessions/' + to.machine + '/' + (to.session || to.id) + '/messages';
      const record = await mutations.begin(path, 'POST', '', op);
      assert.equal(await prepare(record.id), true);
      assert.equal(admit(), true); // Synchronous non-yielding check right before dispatch!
      const persisted = JSON.parse(data.get(okKey));
      assert.equal(persisted.phase, 'submitted');
      assert.equal(persisted.operationId, record.id);
      phaseAtDispatch = persisted.phase;
      requests++;
      await mutations.finish(record, 'done');
      return { ok: true };
    }
  };
  await run();
  assert.equal(requests, 1);
  assert.equal(phaseAtDispatch, 'submitted');
});
