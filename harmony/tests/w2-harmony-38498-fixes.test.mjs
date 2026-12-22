import test from 'node:test';
import assert from 'node:assert/strict';
import { registerHooks, stripTypeScriptTypes } from 'node:module';
import { readFileSync, existsSync } from 'node:fs';
import { randomUUID } from 'node:crypto';

globalThis.__personaMutationTestUUID = randomUUID;

// Union of the loaders used by task-route-repository-fallback and assistant-feed so this one
// file can exercise the pure route rules, the real HubRepository transport fallback and the
// AssistantFeed directory read with in-memory doubles.
registerHooks({
  resolve(specifier, context, next) {
    if (specifier === 'libpersona_screen_video.so') return { url: 'fix-test:so', shortCircuit: true };
    if (specifier === '@kit.ArkData' || specifier === '@kit.AbilityKit') return { url: 'fix-test:kit', shortCircuit: true };
    if (specifier === '@kit.ArkTS') return { url: 'fix-test:arkts', shortCircuit: true };
    if (specifier.endsWith('/platform/LocalStore')) return { url: 'fix-test:local', shortCircuit: true };
    if (specifier.endsWith('/platform/HubTransport')) return { url: 'fix-test:transport', shortCircuit: true };
    if (context.parentURL?.endsWith('.ets') && ['../core/OutboundSenders', '../core/ChatDiagnostics', '../core/TransportPolicy', '../core/SurfaceStream', '../core/DecisionEvidenceState', '../core/ViewExpr', '../core/FeedTailProtocol', '../core/ExecutionPermission'].includes(specifier)) {
      return { url: new URL(specifier + '.ts', context.parentURL).href, shortCircuit: true };
    }
    if (specifier.startsWith('.') && context.parentURL) {
      const base = new URL(specifier, context.parentURL);
      for (const ext of ['', '.ts', '.ets']) {
        const candidate = new URL(base.pathname + ext, base);
        if (existsSync(candidate)) return { url: candidate.href, shortCircuit: true };
      }
    }
    return next(specifier, context);
  },
  load(url, context, next) {
    if (url === 'fix-test:so') return { format: 'module', source: 'export default {};', shortCircuit: true };
    if (url === 'fix-test:arkts') return { format: 'module', source: 'export const util={generateRandomUUID:globalThis.__personaMutationTestUUID,TextDecoder:class{create(){return this;}decodeToString(){return "";}}};', shortCircuit: true };
    if (url === 'fix-test:kit') return { format: 'module', source: 'export const relationalStore={SecurityLevel:{S3:3},ConflictResolution:{ON_CONFLICT_REPLACE:1},getRdbStore:async()=>{throw new Error("no rdb");}};export const common={};', shortCircuit: true };
    if (url === 'fix-test:local') return { format: 'module', source: 'export class LocalStore {}', shortCircuit: true };
    if (url === 'fix-test:transport') {
      return {
        format: 'module',
        source: `export class EndpointConfig {}
export class HubTransport { async request(...args){return globalThis.__fixRequest(...args);} async requestWithResponse(...args){return globalThis.__fixRequestWithResponse(...args);} async requestBytes(){return new ArrayBuffer(0);} close(){} }
export class HttpFailure extends Error { constructor(status,code,resultUnknown=false,resultPending=false,userMessage='',requestId='',todoId='',todoTitle='',todoUrl='',rawBody=''){super(code);this.name='HttpFailure';this.status=status;this.code=code;this.resultUnknown=resultUnknown;this.resultPending=resultPending;this.userMessage=userMessage;this.requestId=requestId;this.todoId=todoId;this.todoTitle=todoTitle;this.todoUrl=todoUrl;this.rawBody=rawBody;} }`,
        shortCircuit: true
      };
    }
    if (url.endsWith('.ts')) return { format: 'module', source: stripTypeScriptTypes(readFileSync(new URL(url), 'utf8')), shortCircuit: true };
    if (url.endsWith('.ets')) {
      const source = readFileSync(new URL(url), 'utf8').replace(/@ObservedV2\s*/g, '').replace(/@Trace\s+/g, '');
      return { format: 'module', source: stripTypeScriptTypes(source), shortCircuit: true };
    }
    return next(url, context);
  }
});

const compat = await import('../entry/src/main/ets/models/TaskRouteCompat.ets');
const overviewCore = await import('../entry/src/main/ets/core/OverviewCore.ts');
const personal = await import('../entry/src/main/ets/core/PersonalTodos.ts');
const { HubRepository } = await import('../entry/src/main/ets/models/HubRepository.ets');
const { HttpFailure } = await import('../entry/src/main/ets/platform/HubTransport');
const { AssistantFeedModel } = await import('../entry/src/main/ets/models/AssistantFeed.ets');
const { ResourceRow } = await import('../entry/src/main/ets/models/Wire.ets');

const CID = 'conversation-1';
const MGR = 'work';

function route404(code, error) {
  return new HttpFailure(404, code, false, false, '', '', '', '', '', JSON.stringify({ code, error }));
}
function httpError(status, code, rawBody) {
  return new HttpFailure(status, code, false, false, '', '', '', '', '', rawBody || JSON.stringify({ code }));
}

// ---------------------------------------------------------------------------
// P1 #1: strict personal sub-resource fallback — never fold a sub-resource to the bare item route.
// ---------------------------------------------------------------------------

test('P1-1 personal someday/restore marks map to their exact legacy twins, never the bare item', () => {
  const m = compat.legacyPathForTaskPath;
  // The data-loss bug: DELETE …/items/{id}/someday must NOT retry DELETE /todos/{id}.
  assert.equal(
    m('/api/v1/modules/personal-todos/items/p-1/someday', 'DELETE'),
    '/api/v1/todos/p-1/someday'
  );
  assert.equal(
    m('/api/v1/modules/personal-todos/items/p-1/someday?manager=w', 'DELETE'),
    '/api/v1/todos/p-1/someday?manager=w'
  );
  assert.equal(
    m('/api/v1/modules/personal-todos/items/p-1/someday', 'PUT'),
    '/api/v1/todos/p-1/someday'
  );
  assert.equal(
    m('/api/v1/modules/personal-todos/items/p-1/restored', 'PUT'),
    '/api/v1/todos/p-1/restored'
  );
  // Bare item routes keep their exact legacy handler.
  assert.equal(m('/api/v1/modules/personal-todos/items/p-1', 'DELETE'), '/api/v1/todos/p-1');
  assert.equal(m('/api/v1/modules/personal-todos/items/p-1', 'PATCH'), '/api/v1/todos/p-1');
  assert.equal(m('/api/v1/modules/personal-todos/items/p-1', 'GET'), '/api/v1/todos/p-1');
});

test('P1-1 module-only personal sub-resources fail closed instead of collapsing to the bare todo', () => {
  const m = compat.legacyPathForTaskPath;
  assert.equal(m('/api/v1/modules/personal-todos/items/p-1/delegate', 'POST'), undefined);
  assert.equal(m('/api/v1/modules/personal-todos/items/p-1/handoff', 'GET'), undefined);
  assert.equal(m('/api/v1/modules/personal-todos/items/p-1/handoff', 'POST'), undefined);
  assert.equal(m('/api/v1/modules/personal-todos/items/p-1/someday', 'GET'), undefined);
  assert.equal(m('/api/v1/modules/personal-todos/items/p-1/restored', 'DELETE'), undefined);
  assert.equal(m('/api/v1/modules/personal-todos/items/p-1/unknown-action', 'POST'), undefined);
});

test('P1-1 parsePersonalTodoPage understands the legacy {todos} fallback envelope', () => {
  const item = { id: 'p-1', title: 'Reminder', created_at: '2026-12-22T10:00:00Z', updated_at: '2026-12-22T10:00:00Z' };
  assert.deepEqual(personal.parsePersonalTodoPage({ todos: [item] }).items, [item]);
  assert.deepEqual(personal.parsePersonalTodoPage({ todos: null }).items, []);
  assert.throws(() => personal.parsePersonalTodoPage({ todos: 'nope' }), /invalid_personal_todos_response/);
});

// ---------------------------------------------------------------------------
// P2 #7: GET /tasks/{id} strict legacy fallback now exists.
// ---------------------------------------------------------------------------

test('P2-7 bare GET /tasks/{id} maps to /todos/{id} for the verified absence retry', () => {
  assert.equal(compat.legacyPathForTaskPath('/api/v1/tasks/t-1', 'GET'), '/api/v1/todos/t-1');
  assert.equal(compat.legacyPathForTaskPath('/api/v1/tasks/t-1?manager=w', 'GET'), '/api/v1/todos/t-1?manager=w');
  assert.equal(compat.legacyPathForTaskPath('/api/v1/tasks/t-1', 'HEAD'), '/api/v1/todos/t-1');
  // Writes keep their existing mapping.
  assert.equal(compat.legacyPathForTaskPath('/api/v1/tasks/t-1', 'DELETE'), '/api/v1/todos/t-1');
});

test('P2-7 repository retries a bare GET detail at /todos/{id} once on generic 404 and decodes {todo}', async () => {
  const requests = [];
  globalThis.__fixRequest = async (path, method) => {
    requests.push({ path, method });
    if (path.startsWith('/api/v1/tasks/')) throw route404('not_found', 'Not Found');
    return JSON.stringify({ todo: { id: 't-1', origin: CID, title: 'Rich' } });
  };
  const repo = new HubRepository({ managerId: MGR, hubId: 'h' }, undefined, () => {}, MGR);
  const out = await repo.call('/api/v1/tasks/t-1?manager=' + MGR, 'GET');
  assert.deepEqual(requests.map((r) => r.path), ['/api/v1/tasks/t-1?manager=work', '/api/v1/todos/t-1?manager=work']);
  assert.equal(out.todo.origin, CID);
});

// ---------------------------------------------------------------------------
// P2 #3: shared cursor pagination helper.
// ---------------------------------------------------------------------------

test('P2-3 readAllCursorPages follows next_cursor with the same query and bounds loops', async () => {
  const seen = [];
  const pages = await compat.readAllCursorPages('/api/v1/tasks?manager=w', async (path) => {
    seen.push(path);
    if (seen.length === 1) return { tasks: [{ id: 'a' }], next_cursor: 'c1' };
    if (seen.length === 2) return { tasks: [{ id: 'b' }], next_cursor: 'c2' };
    return { tasks: [{ id: 'c' }] };
  });
  assert.deepEqual(seen, [
    '/api/v1/tasks?manager=w',
    '/api/v1/tasks?manager=w&cursor=c1',
    '/api/v1/tasks?manager=w&cursor=c2'
  ]);
  assert.equal(pages.rows.length, 3);
  assert.equal(pages.pageCount, 3);
  assert.equal(pages.capped, false);
});

test('P2-3 readAllCursorPages stops on a repeated cursor and honors the max-page cap', async () => {
  // A cursor equal to the current one means the server is stuck: stop after the second page.
  let repeats = 0;
  const repeated = await compat.readAllCursorPages('/api/v1/tasks', async () => {
    repeats += 1;
    return { tasks: [{ id: String(repeats) }], next_cursor: 'same' };
  }, 10);
  assert.equal(repeats, 2);
  assert.equal(repeated.pageCount, 2);

  // Distinct cursors that never terminate hit the explicit page cap.
  let calls = 0;
  const loop = await compat.readAllCursorPages('/api/v1/tasks', async () => {
    calls += 1;
    return { tasks: [{ id: String(calls) }], next_cursor: 'c' + calls };
  }, 3);
  assert.equal(calls, 3);
  assert.equal(loop.pageCount, 3);
  assert.equal(loop.capped, true);
  assert.equal(loop.rows.length, 3);
});

// ---------------------------------------------------------------------------
// P2 #5/#3: OverviewCore page merge + dedup.
// ---------------------------------------------------------------------------

test('P2-5 overview merges cursor pages and dedups Core over personal rows', () => {
  const pages = [
    { tasks: [{ id: 't1', title: 'Task one', phase: 'open' }], next_cursor: 'c1' },
    { tasks: [{ id: 't2', title: 'Task two', phase: 'done' }] }
  ];
  const merged = overviewCore.parseOverviewTodosList(overviewCore.mergeOverviewTodoPages(pages));
  assert.deepEqual(merged.map((t) => t.id), ['t1', 't2']);
  const personal = overviewCore.parseOverviewTodosList({ items: [{ id: 't1', title: 'Dup', due_date: '2026-12-22' }] });
  const combined = overviewCore.mergeOverviewTodoRows(merged, personal);
  assert.equal(combined.length, 2);
  assert.equal(combined.find((t) => t.id === 't1').title, 'Task one');
  assert.equal(overviewCore.countOpenOverviewTodos(combined), 1);
});

// ---------------------------------------------------------------------------
// P2 #6: HubRepository.todos() pages /tasks and merges personal items by id.
// ---------------------------------------------------------------------------

function makeRepo(handler) {
  const requests = [];
  globalThis.__fixRequest = async (path, method, body) => {
    requests.push({ path, method, body });
    const result = await handler({ path, method });
    if (result instanceof Error) throw result;
    return JSON.stringify(result);
  };
  const repo = new HubRepository({ managerId: MGR, hubId: 'h' }, undefined, () => {}, MGR);
  return { repo, requests };
}

test('P2-6 HubRepository.todos pages all tasks and merges personal module rows when probed on', async () => {
  const { repo, requests } = makeRepo(async ({ path }) => {
    if (path.startsWith('/api/v1/tasks')) {
      if (path.includes('cursor=c1')) return { tasks: [{ id: 't2', title: 'Two', phase: 'open' }] };
      return { tasks: [{ id: 't1', title: 'One', phase: 'open' }], next_cursor: 'c1' };
    }
    if (path.startsWith('/api/v1/modules/personal-todos/items')) {
      return { items: [{ id: 'p1', title: 'Reminder', created_at: '2026-12-22T10:00:00Z', updated_at: '2026-12-22T10:00:00Z' }] };
    }
    return {};
  });
  repo.setPersonalModuleProbe(() => true);
  const rows = await repo.todos();
  assert.deepEqual(rows.map((r) => r.id).sort(), ['p1', 't1', 't2']);
  assert.ok(requests.some((r) => r.path.includes('cursor=c1')));
  assert.ok(requests.some((r) => r.path.startsWith('/api/v1/modules/personal-todos/items')));
  const personal = rows.find((r) => r.id === 'p1');
  assert.equal(personal.data().item_type, 'personal');
});

test('P2-6 HubRepository.todos keeps Core precedence on a shared id and degrades when personal fails', async () => {
  const { repo } = makeRepo(async ({ path }) => {
    if (path.startsWith('/api/v1/tasks')) return { tasks: [{ id: 'shared', title: 'Core title', phase: 'open' }] };
    if (path.startsWith('/api/v1/modules/personal-todos/items')) throw httpError(500, 'internal');
    return {};
  });
  repo.setPersonalModuleProbe(() => true);
  const rows = await repo.todos();
  assert.deepEqual(rows.map((r) => r.id), ['shared']);
  assert.equal(rows[0].title, 'Core title');
});

test('P2-6 HubRepository.todos does not read personal when the probe is off', async () => {
  const { repo, requests } = makeRepo(async ({ path }) => {
    if (path.startsWith('/api/v1/tasks')) return { tasks: [{ id: 't1', title: 'One' }] };
    return { items: [{ id: 'p1', title: 'P' }] };
  });
  repo.setPersonalModuleProbe(() => false);
  const rows = await repo.todos();
  assert.deepEqual(rows.map((r) => r.id), ['t1']);
  assert.equal(requests.some((r) => r.path.includes('personal-todos')), false);
});

// ---------------------------------------------------------------------------
// AssistantFeed readTodos: P1 origin retention, P2 #4 non-absence module failure, P2 #3 paging.
// ---------------------------------------------------------------------------

function feedFixture(handler, options = {}) {
  const state = { epoch: 7, manager: MGR, selected: undefined };
  const repository = {
    owner: MGR,
    calls: [],
    async call(path, method = 'GET', body = {}, op = '', admit) {
      const call = { path, method, body, op };
      this.calls.push(call);
      return handler(call, state);
    }
  };
  const selected = new ResourceRow(CID, 'Conversation', 'conversation');
  selected.manager = MGR;
  state.selected = selected;
  const model = {
    selected,
    profile: { id: 'group', manager: MGR },
    features: options.features ?? ['tasks_contracts_v1'],
    managers: options.managers ?? [],
    rosterDefaultId: MGR,
    sessions: [],
    machines: [],
    scope() { return 'hub:' + MGR; },
    connectionGeneration() { return state.epoch; },
    owns(generation, scope) { return generation === state.epoch && scope === this.scope(); },
    target(row = state.selected) { return JSON.stringify([this.scope(), row.kind, row.machine, row.id]); },
    repo() { return repository; },
    canApprove() { return true; },
    operationBlocked() { return false; },
    machineName(id) { return id; },
    observeEvents() { return () => {}; }
  };
  return { model, repository, state };
}

async function openFeed(model) {
  const feed = new AssistantFeedModel();
  await feed.open(model, model.selected, false);
  return feed;
}

test('P1-2 AssistantFeed restores origin/rich fields via the wide ledger merge instead of emptying todos', async () => {
  const rich = {
    id: 't1', manager: MGR, origin: CID, title: 'Chat task',
    ask: { asked_at: '2026-12-22T09:00:00Z' },
    agents: [{ machine_id: 'm1', session_id: 's1' }],
    plan_id: 'plan-1', start_error: 'boom'
  };
  const fx = feedFixture(async ({ path }) => {
    if (path.startsWith('/api/v1/tasks')) {
      // Sparse TaskSummary: no origin/ask/agents/plan_id/start_error.
      return { tasks: [{ id: 't1', manager: MGR, title: 'Chat task', phase: 'working' }] };
    }
    if (path.includes('related_conversation_id=' + CID)) return { todos: [rich] };
    if (path.startsWith('/api/v1/todos')) return { todos: [rich] };
    if (path.startsWith('/api/v1/modules/personal-todos/items')) return { items: [] };
    if (path.includes('/feed')) return { items: [], plans: {} };
    return {};
  }, { features: ['tasks_contracts_v1', 'module.personal-todos'] });
  const feed = new AssistantFeedModel();
  await feed.open(fx.model, fx.model.selected, false);
  await feed.refresh();
  assert.equal(feed.todosReady, true);
  assert.equal(feed.todos.length, 1, 'the conversation task must survive the sparse summary');
  const row = feed.todos[0];
  assert.equal(row.id, 't1');
  assert.equal(row.origin, CID);
  assert.equal(row.plan_id, 'plan-1');
  assert.equal(row.start_error, 'boom');
  assert.ok(row.ask && row.ask.asked_at);
  assert.equal(row.agents.length, 1);
  // openTodo ownership attribution must accept the enriched row.
  assert.ok(feed.openTodo('t1'));
});

test('P2-4 a non-absence personal module failure keeps the successfully read Core directory', async () => {
  const fx = feedFixture(async ({ path }) => {
    if (path.startsWith('/api/v1/tasks')) {
      return { tasks: [{ id: 't1', manager: MGR, origin: CID, title: 'Core task', phase: 'open' }] };
    }
    if (path.startsWith('/api/v1/modules/personal-todos/items')) {
      throw httpError(403, 'forbidden', JSON.stringify({ code: 'forbidden', error: 'denied' }));
    }
    return {};
  }, { features: ['tasks_contracts_v1', 'module.personal-todos'] });
  const feed = new AssistantFeedModel();
  await feed.open(fx.model, fx.model.selected, false);
  await feed.refresh();
  assert.equal(feed.todosReady, true);
  assert.equal(feed.directoryTodos.some((t) => t.id === 't1'), true);
  assert.equal(feed.todos.some((t) => t.id === 't1'), true);
});

test('P2-3 AssistantFeed pages all /tasks rows before the origin filter', async () => {
  const fx = feedFixture(async ({ path }) => {
    if (path.startsWith('/api/v1/tasks')) {
      if (path.includes('cursor=c1')) return { tasks: [{ id: 't2', manager: MGR, origin: CID, title: 'Two' }] };
      return { tasks: [{ id: 't1', manager: MGR, origin: CID, title: 'One' }], next_cursor: 'c1' };
    }
    if (path.startsWith('/api/v1/modules/personal-todos/items')) return { items: [] };
    return {};
  }, { features: ['tasks_contracts_v1'] });
  const feed = new AssistantFeedModel();
  await feed.open(fx.model, fx.model.selected, false);
  await feed.refresh();
  const taskCalls = fx.repository.calls.filter((c) => c.path.startsWith('/api/v1/tasks'));
  assert.equal(taskCalls.length, 2);
  assert.ok(taskCalls[1].path.includes('cursor=c1'));
  assert.deepEqual(feed.todos.map((t) => t.id).sort(), ['t1', 't2']);
});

test('P1-2 without rich attribution reachable the sparse directory is still retained and never throws', async () => {
  const fx = feedFixture(async ({ path }) => {
    if (path.startsWith('/api/v1/tasks')) return { tasks: [{ id: 't1', manager: MGR, title: 'Sparse' }] };
    if (path.includes('related_conversation_id')) return { todos: [] };
    if (path.startsWith('/api/v1/todos')) return { todos: [] };
    return {};
  }, { features: ['tasks_contracts_v1'] });
  const feed = new AssistantFeedModel();
  await feed.open(fx.model, fx.model.selected, false);
  await feed.refresh();
  assert.equal(feed.todosReady, true);
  assert.equal(feed.directoryTodos.some((t) => t.id === 't1'), true);
  // No origin → not in the conversation filter, but the directory is not lost.
  assert.equal(feed.todos.length, 0);
});
