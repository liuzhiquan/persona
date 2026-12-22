import './support/client-model-host.mjs';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { registerHooks } from 'node:module';
import test from 'node:test';
import { resolveArkTSImport } from './support/arkts-import.mjs';
import {
  buildModelOverrideResetRequest, buildModelOverrideRestoreRequest, countPinnedSkips,
  parseModelInheritanceCatalog, parseModelOverrideResetResult, parseModelOverrideRestoreResult,
  parseModelPurposeInheritance, parseModelSwitchAllResult
} from '../entry/src/main/ets/core/ModelSwitchAll.ts';

const hooks = registerHooks({
  resolve(specifier, context, next) {
    if (context.parentURL?.endsWith('/ModelSwitchAllModel.ets') && specifier === '../platform/HubTransport') {
      return { url: 'client-boundary:' + specifier, shortCircuit: true };
    }
    if (context.parentURL?.includes('/entry/src/main/ets/') && specifier.startsWith('.')) {
      return resolveArkTSImport(specifier, context.parentURL);
    }
    return next(specifier, context);
  }
});
const { HttpFailure } = await import('client-boundary:../platform/HubTransport');
const { ModelSwitchAllModel } = await import('../entry/src/main/ets/models/ModelSwitchAllModel.ets');
const { UIPlacementReads } = await import('../entry/src/main/ets/core/UIPlacementReads.ts');
const { projectUIPlacements } = await import('../entry/src/main/ets/core/UIPlacementProjection.ts');
hooks.deregister();

const read = path => readFileSync(new URL(path, import.meta.url), 'utf8');
const fixture = name => JSON.parse(read(`../../spec/fixtures/model-inheritance/${name}.json`));
const catalogs = fixture('catalogs');
const commands = fixture('commands');
const [applied] = commands.ModelOverrideResetResult;
const [restored] = commands.ModelOverrideRestoreResult;
const [catalog] = commands.ModelInheritanceCatalog;
const preview = { ...applied, revision: catalog.overrides_revision, applied: [], undo_receipt: undefined };
const config = '/api/v1/model-config';
const view = config + '?view=inheritance';
const reset = config + '/overrides/reset';
const restore = config + '/overrides/restore';

function setup(respond) {
  const settings = new ModelSwitchAllModel();
  const calls = [];
  const client = {
    profile: { manager: 'chosen' }, language: 'ja-JP', scope: () => 'scope', connectionGeneration: () => 1,
    repo: () => ({ async call(path, method, body, op, admit, ack, check, empty, bytes, headers) {
      calls.push({ path, method, body, headers, admit });
      return respond(path, body, method);
    } })
  };
  return { client, settings, calls };
}

test('model settings decode every versioned purpose, direct parent, target, compatibility and reason from shared fixtures', () => {
  assert.equal(parseModelInheritanceCatalog(catalogs.legacy), null);
  assert.equal(parseModelInheritanceCatalog({ ...catalogs.inheritance, layout_version: 1.1 }), null);
  assert.equal(parseModelInheritanceCatalog({ layout_version: 2, inheritance: catalog }), null);
  const parsed = parseModelInheritanceCatalog(catalogs.inheritance);
  assert.equal(parsed.overrideWrites, false);
  assert.equal(parsed.purposes.length, catalogs.inheritance.purposes.length);
  for (const [index, row] of parsed.purposes.entries()) {
    const wire = catalogs.inheritance.purposes[index];
    const inh = wire.inheritance;
    assert.equal(row.id, wire.id);
    assert.equal(row.rootId, inh.root_id ?? '');
    assert.equal(row.parentId, inh.parent_id ?? '');
    assert.equal(row.kind, inh.kind);
    assert.equal(row.modelState, inh.model_state);
    assert.deepEqual(row.overriddenFields, inh.overridden_fields);
    if (!inh.reset) {
      assert.equal(row.reset, null);
      continue;
    }
    const { effective_resolved: target } = inh.reset;
    assert.equal(row.reset.targetKind, inh.reset.target_kind);
    assert.equal(row.reset.targetId, inh.reset.target_id);
    assert.equal(row.reset.compatible, inh.reset.compatible);
    assert.equal(row.reset.reason, inh.reset.reason ?? '');
    assert.equal(row.reset.reasonCode, inh.reset.reason_code ?? '');
    assert.deepEqual(row.reset.effectiveResolved, {
      model: target.model ?? '', modelName: target.model_name ?? '', provider: target.provider ?? '',
      providerName: target.provider_name ?? '', effort: target.effort ?? '',
      planner: target.orchestrator?.planner ?? '', executor: target.orchestrator?.executor ?? ''
    });
  }
  assert.equal(parseModelPurposeInheritance(catalogs.detail.purpose).id, catalogs.detail.purpose.id);
  assert.equal(parseModelPurposeInheritance({ id: 'future', inheritance: { kind: 'future' } }), null);
});

test('reset and restore match all shared command scopes and reject incomplete previews', () => {
  for (const request of commands.ModelOverrideResetRequest) {
    assert.deepEqual(buildModelOverrideResetRequest(request.scope, request.expected_revision, request.dry_run), request);
  }
  assert.equal(buildModelOverrideResetRequest({ kind: 'root', id: 'bad' }, 'rev', false), null);
  assert.equal(buildModelOverrideResetRequest({ kind: 'purpose' }, 'rev', false), null);
  assert.equal(buildModelOverrideResetRequest({ kind: 'all' }, '', false), null);
  assert.equal(parseModelOverrideResetResult({ ...preview, planned: [{}] }), null);
  assert.equal(parseModelOverrideResetResult({ ...preview, skipped: null }), null);
  const result = parseModelOverrideResetResult(applied);
  assert.equal(result.planned[0].reasonCode, 'supervision_defaults');
  assert.equal(result.applied[0].afterRevision, 4);
  assert.equal(result.skipped[0].reason, applied.skipped[0].reason);
  assert.equal(result.counts.total, applied.counts.total);
  assert.deepEqual(buildModelOverrideRestoreRequest(result.undoReceipt), commands.ModelOverrideRestoreRequest[0]);
  assert.equal(parseModelOverrideRestoreResult(restored).restored[0].afterRevision, 5);
});

test('atomic preview → commit → Undo keeps one revision and Manager, survives collapse, and reloads authoritative counts', async () => {
  let revision = catalog.overrides_revision;
  const gate = Promise.withResolvers();
  const { client, settings, calls } = setup(async (path, body) => {
    if (path === view) return { ...catalog, overrides_revision: revision };
    if (path === reset && body.dry_run) return preview;
    if (path === reset) { await gate.promise; revision = applied.revision; return applied; }
    if (path === restore) { revision = restored.revision; return restored; }
    throw new Error(path);
  });
  await settings.loadCatalogMeta(client);
  assert.equal(settings.switchAllSupported, false, 'reset does not require Switch-All');
  assert.equal(await settings.applyReset(client), false);
  const scope = { kind: 'all' };
  assert.equal(await settings.previewReset(client, scope), true);
  scope.kind = 'plugins'; // the review owns its scope, not the caller's mutable choice
  assert.equal(settings.resetPreview.counts.byRootAssistant, 1);
  const commit = settings.applyReset(client);
  settings.close();
  assert.equal(settings.choicesLocked(), true);
  assert.equal(await settings.applyReset(client), false);
  gate.resolve();
  assert.equal(await commit, true);
  assert.equal(settings.resetResult.undoReceipt, 'opaque-receipt');
  assert.equal(await settings.undoReset(client), true);
  assert.equal(settings.restoreResult.counts.total, 2);
  assert.equal(settings.resetResult, null);
  assert.equal(await settings.undoReset(client), false);
  assert.deepEqual(calls.map(c => c.path), [view, reset, reset, view, restore, view]);
  assert.deepEqual(calls.filter(c => c.method === 'POST').map(c => c.body), [
    commands.ModelOverrideResetRequest[0], { ...commands.ModelOverrideResetRequest[0], dry_run: false },
    commands.ModelOverrideRestoreRequest[0]
  ]);
  for (const call of calls) assert.deepEqual(call.headers, { 'X-Persona-Manager': 'chosen', 'Accept-Language': 'ja' });
});

test('reset refuses old peers, stale or closed reviews, conflict replay and cross-Manager dispatch', async () => {
  let body = catalogs.inheritance;
  const gate = Promise.withResolvers();
  const { client, settings, calls } = setup((path, request) => {
    if (path === view) return body;
    if (request.dry_run) return preview;
    return gate.promise;
  });
  await settings.loadCatalogMeta(client);
  assert.equal(await settings.previewReset(client, { kind: 'plugins' }), false);
  body = catalog;
  await settings.loadCatalogMeta(client);
  await settings.previewReset(client, { kind: 'all' });
  settings.close();
  assert.equal(await settings.applyReset(client), false);
  await settings.previewReset(client, { kind: 'all' });
  body = { ...catalog, overrides_revision: 'updated' };
  await settings.loadCatalogMeta(client);
  assert.equal(await settings.applyReset(client), false);
  body = catalog;
  await settings.loadCatalogMeta(client);
  await settings.previewReset(client, { kind: 'all' });
  const pending = settings.applyReset(client);
  client.profile.manager = 'other';
  assert.equal(calls.at(-1).admit(), false);
  settings.syncOwner(client);
  gate.resolve(applied);
  assert.equal(await pending, false);
  assert.equal(settings.resetResult, null);
  assert.equal(await settings.undoReset(client), false);
  assert.equal(calls.filter(c => c.path === reset && !c.body.dry_run).length, 1);
});

test('revision conflict requires another preview; temporary restore failure retains the receipt until expiration', async () => {
  let conflict = true;
  let failure = 503;
  const { client, settings, calls } = setup((path, request) => {
    if (path === view) return catalog;
    if (path === restore) throw new HttpFailure(failure, 'failed');
    if (request.dry_run) return preview;
    if (conflict) throw new HttpFailure(409, 'conflict');
    return applied;
  });
  await settings.loadCatalogMeta(client);
  await settings.previewReset(client, { kind: 'root', id: 'assistant' });
  assert.equal(await settings.applyReset(client), false);
  assert.equal(settings.resetError, 'wave61_switch_all_conflict');
  assert.equal(await settings.applyReset(client), false);
  assert.equal(calls.filter(c => c.path === reset).length, 2);
  conflict = false;
  await settings.previewReset(client, { kind: 'root', id: 'assistant' });
  assert.equal(await settings.applyReset(client), true);
  assert.equal(await settings.undoReset(client), false);
  assert.equal(settings.resetResult.undoReceipt, 'opaque-receipt');
  failure = 410;
  assert.equal(await settings.undoReset(client), false);
  assert.equal(settings.resetError, 'wave61_switch_all_undo_expired');
  assert.equal(await settings.undoReset(client), false);
  assert.equal(calls.filter(c => c.path === restore).length, 2);
});

test('a failed post-commit catalog refresh leaves the receipt usable but blocks another reset until a fresh read', async () => {
  let reads = 0;
  const { settings, client } = setup(path => {
    if (path === view) {
      if (++reads === 2) throw new HttpFailure(503, 'later');
      return catalog;
    }
    if (path === restore) return restored;
    return settings.busy === 'resetPreview' ? preview : applied;
  });
  await settings.loadCatalogMeta(client);
  await settings.previewReset(client, { kind: 'plugins' });
  assert.equal(await settings.applyReset(client), true);
  assert.equal(settings.canWriteOverrides(), false);
  assert.equal(settings.canUndoReset(), true);
  assert.equal(await settings.undoReset(client), true);
});

test('all model settings copy is present once with matching fields in the four native catalogs', () => {
  const page = read('../entry/src/main/ets/components/PhoneAgentSettingsPage.ets');
  const keys = new Set(page.match(/wave108_model_[a-z_]+/g));
  assert.ok(keys.size > 20);
  const expected = new Map();
  for (const locale of ['base', 'en_US', 'zh_CN', 'ja_JP']) {
    const entries = JSON.parse(read(`../entry/src/main/resources/${locale}/element/string.json`)).string;
    for (const name of keys) {
      const values = entries.filter(row => row.name === name);
      assert.equal(values.length, 1, `${locale}/${name}`);
      const value = values[0].value;
      assert.ok(value.trim());
      const tokens = (value.match(/\{\w+\}/g) || []).sort();
      if (locale === 'base') expected.set(name, tokens);
      assert.deepEqual(tokens, expected.get(name), `${locale}/${name}`);
    }
  }
});

test('Switch-All keeps balanced presets by default, saves handoffs separately, and partitions both pinned outcomes', async () => {
  let mismatch = false;
  const { client, settings, calls } = setup((path, body, method) => {
    if (path === '/api/v1/assistant/segments') return { enabled: false };
    if (method === 'GET') return { follow_defaults_across_agents: false };
    return { ...body, manager: mismatch ? 'another' : 'chosen' };
  });
  await settings.loadFollowAcross(client);
  assert.equal(settings.followAcross, false);
  assert.equal(settings.segmentsOff, true);
  settings.setIncludeTiers(true);
  assert.equal(settings.buildRequest(true, 'r').tiers_mode, 'keep_balanced');
  settings.setReplaceBalancedTiers(true);
  assert.equal(settings.buildRequest(true, 'r').tiers_mode, 'all');
  settings.setIncludeTiers(false);
  assert.equal(settings.replaceBalancedTiers, false);
  settings.pinnedConversationsCount = 3;
  settings.pinnedDirectionsCount = 2;
  assert.deepEqual(settings.willSkip(), { directions: 2, conversations: 0 });
  settings.setFollowDefaults(true);
  assert.deepEqual(settings.willSkip(), { directions: 2, conversations: 3 });
  settings.preview = parseModelSwitchAllResult({ conversations: [{ machine_id: 'work', session_id: 'thread',
    other_engine: true, role: 'main', current: { model: 'old' }, title: 'Current', source: 'tier' }],
    skipped: ['pinned_direction', 'pinned_conversation', 'pinned_conversation', 'incompatible'].map((code, i) => ({ id: String(i), code })) });
  assert.equal(settings.conversationsExpanded, false);
  assert.equal(settings.preview.conversations[0].otherEngine, true);
  assert.deepEqual(countPinnedSkips(settings.preview.skipped), { directions: 1, conversations: 2 });
  settings.conversationsExpanded = true;
  assert.equal(await settings.saveFollowAcross(client, true), true);
  assert.equal(settings.conversationsExpanded, false);
  assert.equal(settings.preview, null);
  assert.equal(calls.at(-1).method, 'PUT');
  assert.deepEqual(calls.at(-1).body, { follow_defaults_across_agents: true });
  assert.equal('follow_defaults_across_agents' in settings.buildRequest(true, 'r'), false);
  mismatch = true;
  assert.equal(await settings.saveFollowAcross(client, false), false);
  assert.equal(settings.followAcross, true);
  const page = read('../entry/src/main/ets/components/PhoneAgentSettingsPage.ets');
  for (const control of ['setReplaceBalancedTiers', 'saveFollowAcross', 'previewReset', 'applyReset', 'undoReset', 'purposeInheritanceRow',
    'conversationsExpanded', 'conversationModelNote', 'countPinnedSkips(this.switchAllModel.applied.skipped)', 'willSkip()']) assert.ok(page.includes(control), control);
});

test('Switch-All refresh keeps each last good preference and its preview through independent transient errors', async () => {
  let assistant = { follow_defaults_across_agents: true };
  let segments = { enabled: false };
  const { settings, client } = setup(path => {
    const response = path.endsWith('/segments') ? segments : assistant;
    if (response instanceof Error) throw response;
    return response;
  });
  const check = async (followAcross, segmentsOff) => {
    await settings.loadFollowAcross(client);
    assert.equal(settings.followAcross, followAcross);
    assert.equal(settings.segmentsOff, segmentsOff);
  };
  await check(true, true);
  const reviewed = parseModelSwitchAllResult({ dry_run: true });
  settings.preview = reviewed;
  settings.previewRevision = 'reviewed';
  assistant = new HttpFailure(503, 'busy');
  await check(true, true);
  segments = new Error('offline');
  await check(true, true);
  assert.equal(settings.preview, reviewed);
  assert.equal(settings.previewRevision, 'reviewed');
  assistant = { follow_defaults_across_agents: false };
  await check(false, true);
  assert.equal(settings.preview, null);
  assistant = new HttpFailure(403, 'denied');
  await check(null, true);
  assistant = { follow_defaults_across_agents: true };
  segments = new HttpFailure(404, 'missing');
  await check(true, false);
  segments = { enabled: false };
  await check(true, true);
  client.profile.manager = 'another';
  segments = assistant = new Error('offline');
  await check(null, false);
});

test('the model queue has its own actionable or read-only group, separate from launcher switches', () => {
  const chip = read('../entry/src/main/ets/components/SessionComposerModeChip.ets');
  const menu = chip.slice(chip.indexOf('@Builder menu()'), chip.indexOf('@Builder permissions()'));
  const queue = menu.match(/if \(this\.modes\.queueState\(this\.model\)\.pending \|\| this\.modes\.hasPendingSwitch\(this\.model\)\) MenuItemGroup\(\{\s*header: this\.queueNote\(\) \|\| this\.description\(\)\s*\}\) \{([\s\S]*?)\n      \}/)?.[1];
  assert.ok(queue);
  assert.match(queue, /if \(this\.modes\.hasPendingSwitch\(this\.model\)\) [\s\S]*model_queue_keep_current[\s\S]*this\.cancelLauncherSwitch\(\)/);
  assert.match(chip, /private cancelLauncherSwitch\(\)[\s\S]*?if \(this\.modes\.queueState\(this\.model\)\.pending\) \{\s*this\.change\('cancel_queued_model', 'keep'\)/);
  assert.match(queue, /else \{\s*MenuItem\([^\n]*model_queue_waiting[^\n]*\s*\.enabled\(false\)/);
  assert.doesNotMatch(queue, /switchableLaunchers|pickLauncherSwitch/);
  const launchers = menu.match(/if \(this\.modes\.canSwitchLauncher\(this\.model\)[^{]*MenuItemGroup\(\{\s*header: tr\('assistant_model_switch_action'\)\s*\}\) \{([\s\S]*?)\n      \}/)?.[1];
  assert.ok(launchers);
  assert.match(launchers, /switchableLaunchers[\s\S]*pickLauncherSwitch/);
  assert.doesNotMatch(launchers, /queueNote|model_queue_keep_current/);
});

test('Assistant queue and pin rows put common attributes on a container, not ComposeListItemV2', () => {
  const sheet = read('../entry/src/main/ets/components/AssistantModelSheet.ets');
  const rows = [...sheet.matchAll(/Row\(\) \{\s*ComposeListItemV2\(\{[\s\S]*?\n                \}\)\s*\}\.enabled\(this\.canReadCatalog\(\)\)\.id\('([^']+)'\)/g)];
  assert.deepEqual(rows.map(row => row[1]), ['assistant.model.keep_current', 'core/composer.pin-conversation-model']);
});

for (const form of ['compact', 'regular']) {
  test(`Compact Focus on ${form} clears both shadows in one batch, leaves the sibling scope intact and restores the protected group`, async () => {
    const owner = { kind: 'hub_public', hub_scope: 'fixture', manager_id: 'active' };
    const id = 'core/message.background-activity';
    const region_id = 'core/message.process-blocks';
    const sibling = form === 'compact' ? 'regular' : 'compact';
    const bucket = (scope, visibility) => ({ scope, region_id, entries: [{ id, visibility }] });
    const baseline = [{ scope: 'global', region_id, entries: [{ id, visibility: 'hidden', binding: { hosts: ['harmony'] } }] }];
    const overrides = [bucket(form, 'pinned'), bucket('harmony:' + form, 'pinned'), bucket(sibling, 'pinned')];
    const layout = { owner, revision: 'first', baseline, overrides };
    const recommendation = { digest: 'digest', baseline, presets: [{ id: 'compact_focus', overrides: [bucket('global', 'hidden')] }] };
    let current;
    const writes = [];
    const reads = new UIPlacementReads(value => { current = value; });
    await reads.connect({ hub_id: 'fixture', ui_placements_owner: owner, features: ['ui_placements_v1'] }, 'fixture',
      async () => ({ layout, recommendation }), async patch => {
        writes.push(patch);
        return writes.length === 1 ? {
          layout: { ...layout, revision: 'second', overrides: [bucket('global', 'hidden'), bucket(sibling, 'pinned')] },
          protected_undo: { revision: 'second', preset_id: 'compact_focus', scopes: ['global', form, 'harmony:' + form] }
        } : { layout: { ...layout, revision: 'third' } };
      });
    const visibility = factor => projectUIPlacements(current.layout, current.recommendation,
      { id: region_id, entries: [id], variants: [] }, factor).entries[0].visibility;
    assert.equal(visibility(form), 'pinned');
    assert.equal(await reads.applyPreset(form), 'applied');
    assert.equal(writes[0].preset_id, 'compact_focus');
    assert.deepEqual(writes[0].operations, [
      { op: 'set_visibility', target: { scope: 'global', region_id, id }, visibility: 'hidden' },
      ...[form, 'harmony:' + form].map(scope => ({ op: 'clear_override', target: { scope, region_id, id }, leaf: 'visibility' }))
    ]);
    assert.equal(visibility(form), 'hidden');
    assert.equal(visibility(sibling), 'pinned');
    assert.equal(await reads.applyPreset(form), 'noop');
    assert.equal(current.protectedUndo.revision, 'second');
    assert.equal(await reads.undoProtected(), 'undone');
    assert.deepEqual(writes[1].operations, [{ op: 'undo_grouped_adoption', revision: 'second' }]);
    assert.equal(visibility(form), 'pinned');
    assert.equal(current.protectedUndo, undefined);
  });
}
