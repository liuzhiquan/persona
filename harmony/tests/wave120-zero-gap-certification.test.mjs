import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { readFileSync, statSync } from 'node:fs';
import { registerHooks, stripTypeScriptTypes } from 'node:module';
import test from 'node:test';
import { resolveArkTSImport } from './support/arkts-import.mjs';

const root = new URL('../../', import.meta.url);
const read = path => readFileSync(new URL(path, root), 'utf8');

function trackingItems() {
  const options = { cwd: root, input: read('spec/cross-client-tracking.yaml'), encoding: 'utf8' };
  const parser = `import json, sys
from scripts.ci.cross_client_tracking import load_yaml_text
print(json.dumps(load_yaml_text(sys.stdin.read())['items']))`;
  let result = spawnSync('python3', ['-c', parser], options);
  // Like the CI gate test, support macOS hosts without PyYAML, without downloading packages.
  if (result.stderr?.includes("No module named 'yaml'")) {
    result = spawnSync('ruby', ['-ryaml', '-rjson', '-e', "puts JSON.generate(YAML.safe_load(STDIN.read).fetch('items'))"], options);
  }
  assert.ifError(result.error);
  assert.equal(result.status, 0, result.stderr);
  return JSON.parse(result.stdout);
}

const WAVE120_CERTIFIED_IDS = new Set([
  'selective-background-unread', 'extension-page-uploads', 'extension-side-panel', 'scheduled-run-outcomes',
  'scheduled-task-tags', 'progressive-context-inspector', 'persona-chat-total', 'subscription-quota-account-label',
  'quiet-relay-deliver-now', 'park-watch-auto-approve', 'task-dependencies-and-one-todo-home',
  'automatic-memory-organization', 'agent-communication-grants', 'assistant-view-v15', 'assistant-view-v17-charts',
  'labeled-task-deliverables', 'settings-v2', 'tasks-kernel', 'todos-v2', 'integrations-v2', 'counts-view',
  'question-reads-sync', 'archived-agent-deeplink-search', 'remote-file-conflict-edit-zip', 'agent-engine-switch',
  'scheduled-cron-editor', 'sidebar-navigation-sync', 'inbox-folders', 'rust-core-continuity',
  'extension-client-platforms', 'extension-compose-handoff', 'new-agent-pin-default-model',
  'reply-language-translate-button', 'voice-playout-reports', 'main-accept-all-verifications', 'assistant-watches',
  'file-archive-preview', 'home-terminal-space', 'withdrawn-messages', 'card-reply-plan-b', 'sent-quote-bar',
  'machine-remove', 'assistant-conversation-delete', 'extension-hosted-connectors', 'model-names-and-reply-model',
  'model-inheritance-catalog', 'model-override-reset-restore', 'model-switch-all', 'model-pick-pin',
  'share-first-use-and-one-dialog', 'share-default-hub-address', 'question-option-previews',
  'published-pages-in-place-versions', 'published-pages-owner-device-enrollment', 'meeting-bot-attendance-switch',
  'cursor-agent-acp-runtime', 'accept-landing-guards', 'collaboration-role-contract', 'assistant-direction-mentions',
  'assistant-conversation-pins', 'new-conversation-call', 'lark-bot-token-source', 'meetings-booking',
  'meetings-auto-join-rules', 'lark-meeting-join', 'live-swarm-board', 'long-picture-slices',
  'main-background-to-notifications', 'plan-owner-confirm-unverified', 'queued-model-change'
]);

test('Wave 120: no Harmony gaps in the 70-item Wave 120 baseline and all Harmony evidence exists', () => {
  assert.equal(WAVE120_CERTIFIED_IDS.size, 70, 'Wave 120 baseline set must freeze all 70 certified IDs');
  const items = trackingItems();
  const byId = new Map(items.map(item => [item.id, item]));
  const missingBaseline = [...WAVE120_CERTIFIED_IDS].filter(id => !byId.has(id));
  assert.deepEqual(missingBaseline, [], 'missing Wave 120 certified baseline items');

  const promoted = new Set(['selective-background-unread', 'voice-playout-reports', 'model-inheritance-catalog',
    'model-override-reset-restore', 'model-switch-all', 'model-pick-pin', 'live-swarm-board', 'long-picture-slices',
    'main-background-to-notifications', 'queued-model-change', 'new-conversation-call']);
  const experimentAllowed = new Set(['selective-background-unread', 'main-background-to-notifications']);

  const certified = [...WAVE120_CERTIFIED_IDS].map(id => byId.get(id));
  const gaps = certified.filter(item => item.clients.harmony.status === 'gap');
  const mobileGaps = gaps.filter(({ clients }) => [clients.ios.status, clients.android.status].includes('shipped'));
  assert.deepEqual(mobileGaps.map(item => item.id), [], 'shipped on iOS or Android but missing on Harmony');
  assert.deepEqual(gaps.map(item => item.id), [], 'remaining Wave 120 baseline Harmony gaps');

  for (const { id, clients, evidence } of items) {
    const paths = evidence.paths.filter(path => path.startsWith('harmony/'));
    if (promoted.delete(id)) {
      const allowed = experimentAllowed.has(id) ? ['experiment', 'shipped'] : ['shipped'];
      assert.ok(allowed.includes(clients.harmony.status), `${id}: ${clients.harmony.status}`);
      assert.ok(paths.length > 0, `${id}: missing Harmony evidence`);
    }
    for (const path of paths) {
      assert.ok(statSync(new URL(path, root), { throwIfNoEntry: false })?.isFile(), `${id}: ${path}`);
    }
  }
  assert.deepEqual([...promoted], [], 'missing Wave 120 items');
});

test('Wave 120: Scheduled Tasks routine outcome projection and routines_seen_at wiring', async () => {
  const { ackableTimestampForRoutineRun, projectRoutineRunOutcomes } = await import('../entry/src/main/ets/core/MainChatBackgroundDetach.ts');
  const runs = [
    { id: 'seen-ok', settledSuccess: true, completedAt: '2026-12-20T08:00:00Z' },
    { id: 'quiet-ok', quiet: true, settledSuccess: true, completedAt: '2026-12-22T10:00:00Z' },
    { id: 'running-now', settledSuccess: false, completedAt: '2026-12-22T12:00:00Z' },
    { id: 'unseen-ok', settledSuccess: true, completedAt: '2026-12-22T09:30:00.500000000Z' },
    { id: 'failed-older', failed: true, completedAt: '2026-12-21T07:00:00Z' }
  ];

  const initial = projectRoutineRunOutcomes(runs, '2026-12-21T00:00:00Z');
  assert.equal(initial.orderedIds[0], 'failed-older', 'failed runs stay pinned first');
  assert.equal(initial.failedCount, 1);
  assert.equal(initial.unseenAckableCount, 1, 'only settled non-quiet success newer than routines_seen_at is ackable');
  assert.equal(initial.latestAckableIso, '2026-12-22T09:30:00.500000000Z', 'in-flight and failed runs never advance routines_seen_at');

  assert.equal(ackableTimestampForRoutineRun(runs[0], '2026-12-21T00:00:00Z'), '', 'already-seen run does not re-ack');
  assert.equal(ackableTimestampForRoutineRun(runs[1], '2026-12-21T00:00:00Z'), '', 'quiet run does not advance routines_seen_at');
  assert.equal(ackableTimestampForRoutineRun(runs[2], '2026-12-21T00:00:00Z'), '', 'in-flight run does not advance routines_seen_at');
  assert.equal(ackableTimestampForRoutineRun(runs[3], '2026-12-21T00:00:00Z'), '2026-12-22T09:30:00.500000000Z');
  assert.equal(ackableTimestampForRoutineRun(runs[4], '2026-12-21T00:00:00Z'), '', 'failed run never advances routines_seen_at');

  const afterSeen = projectRoutineRunOutcomes(runs, initial.latestAckableIso);
  assert.equal(afterSeen.orderedIds[0], 'failed-older', 'acknowledging routines_seen_at never hides failed runs');
  assert.equal(afterSeen.unseenAckableCount, 0);
  assert.equal(afterSeen.latestAckableIso, '');

  const incomplete = projectRoutineRunOutcomes(runs, '2026-12-23T00:00:00Z', { scheduleIncomplete: true });
  assert.equal(incomplete.partition.failOpenAllVisible, true);
  assert.equal(incomplete.attentionCount, runs.length, 'incomplete schedule read fails open with all runs visible');
  assert.equal(incomplete.unseenAckableCount, 0, 'already-seen runs do not re-trigger unseen count on incomplete read');

  const settings = read('harmony/entry/src/main/ets/components/SettingsPage.ets');
  assert.match(settings, /projectRoutineRunOutcomes\(/);
  assert.match(settings, /ackableTimestampForRoutineRun\(/);
  assert.match(settings, /routinesBackgroundSeenAt\(/);
  assert.match(settings, /markBackgroundActivitySeen\('routines',\s*ackIso/);
  assert.match(settings, /!projection\.partition\.failOpenAllVisible[\s\S]{0,120}background_activity_all_seen/);

  const client = read('harmony/entry/src/main/ets/models/ClientModel.ets');
  assert.match(client, /routinesBackgroundSeenAt\(managerId: string = ''\): string/);
});

test('Wave 120: modularized Harmony components and models stay below their line budgets', () => {
  for (const [file, limit] of Object.entries({
    'components/AssistantCards': 2600,
    'components/Conversation': 3600,
    'pages/Index': 4000,
    'models/ClientModel': 6000,
    'models/AssistantFeed': 2000
  })) {
    const lines = read(`harmony/entry/src/main/ets/${file}.ets`).trimEnd().split('\n').length;
    assert.ok(lines < limit, `${file}.ets: ${lines} lines, expected < ${limit}`);
  }
});

test('Wave 120: TestAbility dispatches eight mock hub suites and registers 11 performance cases', async () => {
  const keys = ['planOwnerConfirm', 'chatQueueSteer', 'approvalsDecisions', 'modelCatalogSwitchAll',
    'coreTasksBoardReview', 'shareHubAddressStarterCall', 'meetingsAutoJoinBot', 'foldableSwarmMatrix'];
  const names = keys.map(key => key[0].toUpperCase() + key.slice(1) + 'E2E');
  const suites = new Set([...names, 'PerformanceAndLeaks'].map(name => `../test/${name}.test`));
  // Run the actual TestAbility and runner dispatch. Only load the Hypium registration
  // functions from native suites; their case bodies must never run on the host.
  const hooks = registerHooks({
    resolve(specifier, context, next) {
      if (!context.parentURL?.endsWith('.ets')) return next(specifier, context);
      if (specifier === '../testrunner/OpenHarmonyTestRunner' || suites.has(specifier)) {
        return resolveArkTSImport(specifier, context.parentURL);
      }
      return { url: 'wave120:platform', shortCircuit: true };
    },
    load(url, context, next) {
      if (url === 'wave120:platform') return { format: 'module', shortCircuit: true, source: `
        export const args = {}, registered = [], cases = [];
        export const fixtureArgument = key => args[key] || '';
        export const abilityDelegatorRegistry = { getArguments: () => ({ parameters: args }), getAbilityDelegator: () => ({}) };
        export const Hypium = { hypiumTest: (_, options, register) => register() };
        export function describe(name, register) { registered.push(name); register(); }
        export function it(name, flags, run) { if (typeof run === 'function') cases.push(name); }
        export class UIAbility {}
        export const TEST_MODULE = 'entry_test', ConfigurationConstant = {}, TestRunner = {}, bindNativeTestContext = () => {};
        export default function unrelated() { throw new Error('unexpected native suite'); }
        export const mockHubSmokeTests = unrelated, nativeIPv6TransportTests = unrelated, nativeXiaoYiHubE2ETests = unrelated,
          nativeXiaoYiPreviewHold = unrelated, wave79CoreTests = unrelated, wave79VisualTests = unrelated;
      ` };
      if (!url.endsWith('.ets')) return next(url, context);
      let source = read(url);
      if (url.endsWith('.test.ets')) {
        const registration = source.match(/^export default function [\s\S]*?^}/m);
        assert.ok(registration, `missing suite registration: ${url}`);
        source = `import { describe, it } from '@ohos/hypium';\n${registration[0]}`;
      }
      return { format: 'module', shortCircuit: true, source: stripTypeScriptTypes(source) };
    }
  });
  try {
    const { args, registered, cases } = await import('wave120:platform');
    const { default: TestAbility } = await import('../entry/src/ohosTest/ets/testability/TestAbility.ets');
    function register(key, name) {
      args.mockHubSuite = key;
      args.class = key ? '' : name;
      registered.length = cases.length = 0;
      new TestAbility().onCreate();
      assert.deepEqual(registered, [name], key || name);
      assert.ok(cases.length > 0, `${name} has no cases`);
    }
    keys.forEach((key, index) => register(key, names[index]));
    register('', 'PerformanceAndLeaks');
    assert.equal(cases.length, 11);
    assert.equal(new Set(cases).size, 11, 'performance case names must be unique');
  } finally {
    hooks.deregister();
  }
});
