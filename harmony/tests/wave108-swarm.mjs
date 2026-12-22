import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { registerHooks, stripTypeScriptTypes } from 'node:module';
import test from 'node:test';

const root = new URL('../entry/src/main/ets/', import.meta.url);
const source = path => readFileSync(new URL(path, root), 'utf8');
const failureURL = 'data:text/javascript,export class HttpFailure extends Error { constructor(status) { super(); this.status = status; } }';
const hooks = registerHooks({
  resolve(specifier, context, next) {
    if (context.parentURL?.endsWith('?swarm108')) {
      if (specifier === '../platform/HubTransport') return { shortCircuit: true, url: failureURL };
      if (specifier.startsWith('.')) {
        const ext = specifier.includes('core/') || specifier === './SwarmBoard' ? '.ts' : '.ets';
        return { shortCircuit: true, url: new URL(specifier + ext + '?swarm108', context.parentURL).href };
      }
    }
    return next(specifier, context);
  },
  load(url, context, next) {
    if (!url.endsWith('?swarm108')) return next(url, context);
    const raw = readFileSync(new URL(url), 'utf8').replace(/@(?:ObservedV2|Trace)\s*/g, '');
    return { shortCircuit: true, format: 'module', source: stripTypeScriptTypes(raw) };
  }
});
const { SwarmCompact, compactSwarmDigest } = await import('../entry/src/main/ets/models/SwarmCompact.ets?swarm108');
const { ResourceRow } = await import('../entry/src/main/ets/models/Wire.ets?swarm108');
const { HttpFailure } = await import(failureURL);
hooks.deregister();

const settle = () => new Promise(resolve => setImmediate(resolve));
const worker = { name: 'Review', role: 'worker', state: 'working', machine_id: 'remote', session_id: 'child' };
const board = (overrides = {}) => ({
  present: true, active: true, latest_seq: 0, has_more: false, truncated: false, messages: [],
  machine_id: 'desk', session_id: 'root', swarm: { swarm_id: 'project' },
  members: [{ name: 'Lead', role: 'coordinator', session_id: 'root' }, worker, { name: 'Notes', state: 'waiting' }],
  ...overrides
});

function owner(kind = 'session', fields = { agent: 'agy2' }) {
  const requests = [];
  return {
    connected: true, demo: false, working: false, gen: 1,
    selected: ResourceRow.from({ ...fields, id: 'root', machine_id: 'desk' }, kind),
    sessions: [], requests, profile: { id: 'group', manager: 'manager' },
    repo: () => ({ call: (path, method, body, manager, current) => {
      const result = Promise.withResolvers();
      requests.push({ ...result, path, method, current });
      return result.promise;
    } }),
    owns(gen, scope) { return this.gen === gen && scope === this.scope(); },
    connectionGeneration() { return this.gen; },
    scope() { return JSON.stringify(this.profile); },
    target() { return this.scope() + this.selected.key(); },
    turnWorking() { return this.working; },
    revisionConversationRow() { return this.selected; },
    revisionSessionRow() { return this.selected; }
  };
}

function setup(t) {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const state = new SwarmCompact();
  t.after(() => state.dispose());
  return state;
}

test('compact Swarm probes only eligible sessions or Assistant conversations; absent, forbidden and unsupported stay silent', async t => {
  const state = setup(t);
  const ordinary = owner('session', { agent: 'other' });
  state.bind(ordinary);
  assert.equal(ordinary.requests.length, 0);
  assert.equal(state.counts(ordinary), undefined);
  ordinary.selected.raw = JSON.stringify({ swarm: { present: true, worker_count: 4 } });
  state.bind(ordinary);
  assert.equal(ordinary.requests[0].path, '/api/v1/sessions/desk/root/swarm?summary=1');
  ordinary.requests[0].resolve({ present: false });
  await settle();
  assert.equal(state.counts(ordinary), undefined);
  for (const status of [403, 404, 501]) {
    const assistant = owner('conversation', {});
    assistant.working = true;
    state.bind(assistant);
    assert.equal(assistant.requests[0].path, '/api/v1/assistant/conversations/root/swarm?summary=1&machine_id=desk');
    assistant.requests[0].reject(new HttpFailure(status));
    await settle();
    state.expand(assistant);
    t.mock.timers.tick(60000);
    assert.equal(assistant.requests.length, 1);
    assert.equal(state.expanded, false);
    assert.equal(state.counts(assistant), undefined);
  }
});

test('compact Swarm discovers a team mid-reply, expands to a full board, follows the cursor and cancels reads on dismissal', async t => {
  const state = setup(t);
  const client = owner('conversation');
  const digest = compactSwarmDigest(client);
  client.working = true;
  assert.notEqual(compactSwarmDigest(client), digest);
  state.bind(client);
  client.requests[0].resolve({ present: false });
  await settle();
  t.mock.timers.tick(8000);
  client.requests[1].resolve(board());
  await settle();
  assert.deepEqual(state.counts(client), { active: true, memberCount: 3, workerCount: 2, workingCount: 1, waitingCount: 1, stoppedCount: 0 });
  state.expand(client);
  assert.equal(state.expanded, true);
  assert.match(client.requests[2].path, /root\/swarm\?limit=200&machine_id=desk$/);
  client.requests[2].resolve(board({ latest_seq: 1, messages: [{ seq: 1, text: 'First' }] }));
  await settle();
  t.mock.timers.tick(3000);
  assert.match(client.requests[3].path, /since_seq=1&limit=200/);
  client.requests[3].resolve(board({ latest_seq: 2, messages: [{ seq: 2, text: 'Second' }] }));
  await settle();
  assert.deepEqual(state.model.board.messages.map(m => m.text), ['First', 'Second']);
  t.mock.timers.tick(3000);
  state.collapse(client);
  assert.equal(client.requests[4].current(), false);
  client.requests[4].resolve({ present: false });
  await settle();
  assert.equal(state.counts(client).workerCount, 2);
  t.mock.timers.tick(10000);
  assert.match(client.requests[5].path, /summary=1/);
  client.requests[5].resolve({ present: false });
  await settle();
  assert.equal(state.counts(client), undefined);
  assert.ok(client.requests.every(request => request.method === 'GET'));
});

test('a live board target change retires old counts, in-flight reads and polling without replacing selection', async t => {
  const state = setup(t), client = owner('conversation'), selected = client.selected;
  let live = selected;
  client.revisionConversationRow = () => live;
  const initial = compactSwarmDigest(client);
  state.bind(client);
  client.requests[0].resolve(board()); await settle();
  state.expand(client);
  live = ResourceRow.from({ id: 'root', machine_id: 'laptop', session_id: 'other' }, 'conversation');
  assert.equal(client.selected, selected);
  assert.notEqual(compactSwarmDigest(client), initial);
  assert.equal(state.counts(client), undefined);
  state.bind(client);
  assert.equal(state.expanded, false);
  assert.equal(client.requests[1].current(), false);
  const newPath = '/api/v1/assistant/conversations/other/swarm?summary=1&machine_id=laptop';
  assert.equal(client.requests[2].path, newPath);
  client.requests[2].resolve(board({ members: [worker] })); await settle();
  client.requests[1].resolve(board()); await settle();
  assert.equal(state.counts(client).memberCount, 1);
  t.mock.timers.tick(10000);
  assert.equal(client.requests[3].path, newPath);
});

test('compact Swarm retires late reads and sheet state on equal-key owner replacement, scope loss and unmount', async t => {
  const state = setup(t);
  const a = owner(), b = owner();
  state.bind(a);
  state.bind(b);
  assert.equal(a.requests[0].current(), false);
  a.requests[0].resolve(board());
  await settle();
  assert.equal(state.counts(b), undefined);
  b.requests[0].resolve(board());
  await settle();
  assert.equal(state.counts(a), undefined);
  state.expand(b);
  b.gen++;
  state.bind(b);
  assert.equal(state.expanded, false);
  assert.equal(b.requests[1].current(), false);
  b.requests[1].resolve(board());
  b.requests[2].resolve(board({ active: false }));
  await settle();
  assert.equal(state.counts(b).active, false);
  b.selected.manager = 'different';
  state.bind(b);
  assert.equal(state.counts(b), undefined);
  state.bind(a);
  state.dispose();
  assert.equal(a.requests[1].current(), false);
  a.requests[1].resolve(board());
  await settle();
  t.mock.timers.tick(60000);
  assert.equal(a.requests.length, 2);
  assert.equal(state.model.board, null);
});

test('worker jumps require live session IDs, exact machines, an unchanged roster and the owning profile', async t => {
  const state = setup(t), client = owner();
  const members = [worker, { ...worker, machine_id: '' }, { ...worker, session_id: '', conversation_id: 'private' },
    { ...worker, role: 'coordinator' }, { ...worker, session_id: '../bad' }, { ...worker, session_id: 'root', machine_id: 'desk' }];
  client.sessions.push(ResourceRow.from({ session_id: 'child', machine_id: 'desk', title: 'Local' }, 'session'));
  state.bind(client);
  client.requests[0].resolve(board({ members }));
  await settle();
  const model = state.model, revision = model.revision, roster = model.board.members;
  const jump = index => model.workerRow(client, roster[index], revision);
  const remote = jump(0);
  assert.deepEqual([remote.machine, remote.session, remote.group, remote.manager, remote.kind], ['remote', 'child', 'group', 'manager', 'session']);
  assert.equal(jump(1).title, 'Local');
  assert.equal(client.sessions[0].group, '');
  for (const index of [2, 3, 4, 5]) assert.equal(jump(index), undefined);
  assert.equal(model.workerRow(owner(), roster[0], revision), undefined);
  client.selected.id = 'other';
  client.selected.session = 'other';
  assert.equal(jump(0), undefined);
  client.selected.id = client.selected.session = 'root';
  state.expand(client);
  client.requests[1].resolve(board({ members: [{ ...worker, machine_id: 'changed' }] }));
  await settle();
  assert.equal(jump(0), undefined);
  assert.ok(model.revision > revision);
  client.profile.manager = 'other';
  assert.equal(model.workerRow(client, model.board.members[0], model.revision), undefined);
});

test('phone and fold use the same board and close the phone sheet before guarded navigation', () => {
  const index = source('pages/Index.ets'), links = source('components/SessionLinks.ets');
  assert.match(index, /this\.environment\.foreground && this\.phoneChatActionsReady/);
  assert.match(index, /if \(this\.compactSwarmStatus\)[\s\S]*?showDot: true[\s\S]*?workerCount[\s\S]*?compactSwarm\.expand\(owner\)/);
  assert.equal(index.match(/this\.swarmStatus\(\)/g).length, 2);
  assert.match(source('components/Conversation.ets'), /SessionLinks\(\{\s+swarm: this\.compactSwarm/);
  assert.match(links, /\.bindSheet\(this\.sheet \|\| this\.swarmExpanded/);
  assert.match(links, /SwarmBoardPanel\(\{ swarmModel: this\.swarm\.model/);
  assert.match(source('components/FoldInspectorPanel.ets'), /SwarmBoardPanel\(\{[\s\S]*?this\.onOpenSession\(row\)/);
  assert.match(source('components/SwarmBoardPanel.ets'), /this\.swarmModel\.workerRow\(this\.owner, member, revision\)/);
  const method = (text, name) => text.match(new RegExp(`  private ${name}\\([^]*?\\n  }`))[0];
  const Navigation = Function('return ' + stripTypeScriptTypes(`class Navigation {\n${method(links, 'openWorker')}\n${method(index, 'openSwarmWorker')}\n}`))();
  const nav = new Navigation(), events = [], client = owner();
  let beforePush;
  Object.assign(nav, { swarmExpanded: true, swarm: { collapse: () => events.push('collapse') },
    model: client, swarmOwner: () => client, onSwarmWorker: row => nav.openSwarmWorker(row),
    openLinkedResource: (_, guard) => { events.push('open'); beforePush = guard; } });
  nav.openWorker({ group: 'other', manager: 'manager' });
  assert.deepEqual(events, []);
  nav.openWorker({ group: 'group', manager: 'manager' });
  assert.deepEqual(events, ['collapse', 'open']);
  assert.equal(beforePush(), true);
  client.gen++;
  assert.equal(beforePush(), false);
});
