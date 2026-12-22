import './support/client-model-host.mjs';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { registerHooks, stripTypeScriptTypes } from 'node:module';
import test from 'node:test';
import { setImmediate as flush } from 'node:timers/promises';
import { resolveArkTSImport } from './support/arkts-import.mjs';
import { testFixture, stopClientTimers } from './support/test-resources.mjs';
import {
  computePlanStartReadiness, isOwnerConfirmablePreview, parseTaskPermissionPreview,
  previewToWireObject, unverifiedPlanCopy
} from '../entry/src/main/ets/core/ExecutionPermission.ts';
import { isQuietUnreadRow, isAgentOriginData } from '../entry/src/main/ets/core/UnreadQuietRules.ts';

const main = new URL('../entry/src/main/', import.meta.url);
const read = path => readFileSync(new URL(path, main), 'utf8');
const component = name => read(`ets/components/${name}.ets`);
const { ClientModel } = await import('../entry/src/main/ets/models/ClientModel.ets');
const { HeldAgentMessage, HubProfile, ResourceRow } = await import('../entry/src/main/ets/models/Wire.ets');
const { planPresetApply, presetApplyPatch, protectedUndoPatch } = await import('../entry/src/main/ets/core/UIPlacementProjection.ts');
const recordingHooks = registerHooks({
  resolve(specifier, context, next) {
    if (specifier === '../platform/NativeRecording') return { url: 'data:text/javascript,export class NativeRecording {}', shortCircuit: true };
    if (context.parentURL?.endsWith('.ets') && specifier.startsWith('.')) return resolveArkTSImport(specifier, context.parentURL);
    return next(specifier, context);
  }
});
const { KnowledgeRecording } = await import('../entry/src/main/ets/models/KnowledgeRecording.ets');
const { MeetingHubChoice } = await import('../entry/src/main/ets/models/MeetingHubAudio.ets');
recordingHooks.deregister();
const createClient = testFixture(ClientModel, stopClientTimers);

const preview = { requested: 'auto', revision: 'v1', owner_confirmable: true, reason: 'unverified' };
test('plan permission snapshots preserve the cause; stale owner confirmation cannot start an offline or unresolved task', () => {
  for (const [cause, allowed, why, next] of [
    [undefined, false, 'perm_reason_unverified', 'perm_pick_computer_next'],
    [null, false, 'perm_reason_unverified', 'perm_pick_computer_next'],
    ['', false, 'perm_reason_unverified', 'perm_pick_computer_next'],
    ['agent_unknown', true, 'perm_agent_unknown', 'perm_agent_unknown_next'],
    ['computer_offline', false, 'perm_computer_offline', 'perm_computer_offline_next'],
    ['target_unresolved', false, 'perm_target_unresolved', 'perm_pick_computer_next'],
    ['new_cause', false, 'perm_reason_unverified', 'perm_pick_computer_next'],
    [true, false, 'perm_reason_unverified', 'perm_pick_computer_next']
  ]) {
    const p = parseTaskPermissionPreview({ ...preview, unverified_cause: cause });
    const wire = previewToWireObject(p);
    assert.equal(wire.unverified_cause, typeof cause === 'string' ? cause : '');
    assert.equal(wire.owner_confirmable === true, allowed);
    assert.equal(isOwnerConfirmablePreview({ ...preview, unverified_cause: cause }), allowed);
    assert.equal(isOwnerConfirmablePreview(parseTaskPermissionPreview(wire)), allowed);
    assert.deepEqual(unverifiedPlanCopy(p), { why, next });
    assert.deepEqual(computePlanStartReadiness({ permissions: [p] }, 1, { 0: 'v1' }).confirmedIndices, allowed ? [0] : []);
    assert.deepEqual(computePlanStartReadiness({ permissions: [p] }, 1, { 0: 'old' }).confirmedIndices, []);
    assert.equal(isOwnerConfirmablePreview({ ...p, owner_confirmable: false }), false);
    assert.equal(isOwnerConfirmablePreview({ ...p, requested: 'plan' }), false);
  }
  const legacy = previewToWireObject(parseTaskPermissionPreview(preview));
  assert.ok(!Object.hasOwn(legacy, 'unverified_cause'));
  assert.ok(isOwnerConfirmablePreview(parseTaskPermissionPreview(legacy)));
  assert.equal(unverifiedPlanCopy({ ...preview, launcher: 'wrapper', unverified_cause: 'agent_unknown' }).why, 'perm_agent_unknown_named');
  assert.match(read('ets/models/AssistantPlanController.ets'), /isOwnerConfirmablePreview\(preview\)/);
  const card = component('AssistantPlanCard');
  assert.match(card, /\.why\)[\s\S]*?Colors\.working[\s\S]*?\.next\).*tr\('edit'\)[\s\S]*?Colors\.secondary/);
});

test('Compact Focus settings apply only the reviewed owner and revision, and offer an exact protected undo', () => {
  const source = component('ConversationLayoutSettings');
  const method = source.slice(source.indexOf('  private changeFocus('), source.indexOf('  @Builder focusSection('));
  const Editor = Function('protectedUndoPatch', 'presetApplyPatch',
    `return ${stripTypeScriptTypes(`class Editor {\n${method}\n}`)}`)(protectedUndoPatch, presetApplyPatch);
  const id = 'core/message.background-activity', region_id = 'core/message.process-blocks';
  const baseline = [{ scope: 'global', region_id, entries: [{ id, visibility: 'pinned', binding: { hosts: ['harmony'] } }] }];
  const read = { layout: { owner: { kind: 'hub_public', hub_scope: 'a', manager_id: 'one' }, revision: 'r1', baseline, overrides: [] },
    recommendation: { baseline, digest: 'd', presets: [{ id: 'compact_focus', overrides: [
      { scope: 'global', region_id, entries: [{ id, visibility: 'hidden' }] }
    ] }] } };
  const writes = [], plan = planPresetApply(read, 'compact');
  const editor = Object.assign(new Editor(), { compactFocus: plan, undoFocus: false, editorKey: () => 'owner',
    canEditStyle: () => true, model: { publicPlacementRead: read, movePlacement: patch => writes.push(patch) } });
  editor.changeFocus('stale', plan, false);
  editor.changeFocus('owner', plan, true);
  assert.equal(writes.length, 0);
  editor.changeFocus('owner', plan, false);
  assert.equal(writes[0].preset_id, 'compact_focus');
  read.layout.revision = 'r2';
  editor.changeFocus('owner', plan, false);
  assert.equal(writes.length, 1);
  read.protectedUndo = { revision: 'r2', preset_id: 'compact_focus' };
  editor.undoFocus = true;
  editor.compactFocus = planPresetApply(read, 'compact');
  editor.changeFocus('owner', editor.compactFocus, true);
  assert.deepEqual(writes[1].operations, [{ op: 'undo_grouped_adoption', revision: 'r2' }]);
  assert.equal(writes[1].preset_id, undefined);
});

test('four locale catalogs have parallel plan guidance and count placeholders', () => {
  const keys = { perm_agent_unknown_named: 'launcher', perm_agent_unknown: '', perm_agent_unknown_next: 'edit',
    perm_computer_offline: 'machine', perm_computer_offline_next: 'edit', perm_target_unresolved: '',
    perm_pick_computer_next: 'edit', perm_reason_unverified: 'machine', agents_background_unread_hidden: 'count',
    agents_background_unread_shown: 'count', hide_background_unread: '', hide_background_unread_hint: '' };
  for (const locale of ['base', 'en_US', 'zh_CN', 'ja_JP']) {
    const entries = JSON.parse(read(`resources/${locale}/element/string.json`)).string;
    for (const [name, token] of Object.entries(keys)) {
      const matches = entries.filter(entry => entry.name === name);
      assert.equal(matches.length, 1, `${locale}/${name}`);
      assert.ok(matches[0].value.trim());
      assert.deepEqual(matches[0].value.match(/\{\w+\}/g) ?? [], token ? [`{${token}}`] : []);
    }
  }
});

function client() {
  const model = createClient();
  model.profile = new HubProfile('fixture');
  model.profile.manager = 'work';
  model.connected = true;
  model.refresh = async () => {};
  model.queueRefresh = () => {};
  return model;
}

test('the Agents display preference sends only the selective flag and leaves the old filter, marks and provenance intact', async () => {
  const model = client(), calls = [];
  model.repository = { async call(path, method, body) { calls.push([path, method, body]); return body; } };
  assert.equal(model.hideBackgroundUnread, false);
  assert.equal(model.hideBackgroundUnreadSupported, false);
  model.hideBackgroundUnreadSupported = true;
  model.broadHideAgentIntroducedUnread = true;
  model.keepSeenUnread = true;
  const handoff = Object.freeze({ agent_introduced: true, background_unread: false });
  const unattended = Object.freeze({ background_unread: true });
  assert.equal(await model.setHideBackgroundUnread(true), true);
  assert.equal(isQuietUnreadRow(handoff, model.hasAnyQuietUnreadActive(), true), false);
  assert.equal(isAgentOriginData(handoff), true);
  assert.equal(isQuietUnreadRow(unattended, true, false), true);
  assert.equal(isAgentOriginData(unattended), false);
  assert.equal(isQuietUnreadRow({ agent_introduced: true }, true, false), false);
  assert.equal(await model.setHideBackgroundUnread(false), true);
  assert.equal(model.broadHideAgentIntroducedUnread, true);
  assert.equal(model.keepSeenUnread, true);
  assert.deepEqual(calls, [true, false].map(on => ['/api/v1/agents/display-settings', 'PUT', { hide_background_unread: on }]));
  for (const page of ['PhoneAgentSettingsPage', 'PhoneAppearanceSettings', 'SettingsPage']) {
    assert.match(component(page), /hideBackgroundUnreadSupported/);
    assert.match(component(page), /SelectiveBackgroundUnreadRow\(\{/);
  }
  assert.match(component('PhoneAgentSettingsPage'), /setHideBackgroundUnread\(v\)/);
  assert.match(component('AgentListPage'), /toggleRevealAgentIntroducedUnread\(\)/);
});

// Execute the production eligibility gate without loading an ArkUI runtime.
function heldControls(model, message) {
  const source = component('ConversationInteractionHost');
  const methods = source.slice(source.indexOf('  private offersSendNow()'), source.indexOf('  build()', source.indexOf('  private offersSendNow()')));
  const Host = Function(`return ${stripTypeScriptTypes(`class Host {\n${methods}\n}`)}`)();
  return Object.assign(new Host(), { model, message });
}

test('Send now interrupts the active turn once, without a dialog, resend or deletion, and releases on failure', async () => {
  const model = client(), gate = Promise.withResolvers();
  const kept = { id: 'kept', state: 'waiting', queued: true, text: 'next' };
  for (const override of [{ reason: 'queued' }, { reason: 'awaiting_receipt' }, { computer: 'away' },
    { blocker: 'background_tasks' }, { state: 'failed' }, { queued: false }, { delete_only: true }]) {
    assert.equal(HeldAgentMessage.from({ ...kept, ...override }).waitsForWork(), false);
  }
  const row = ResourceRow.from({ id: 'thread', session_id: 'thread', machine_id: 'machine', state: 'working',
    capabilities: { can_send: true, can_interrupt: true }, undelivered: [kept] }, 'conversation');
  model.selected = row;
  model.conversations = [row];
  model.canInterrupt = () => true;
  model.publishMessages();
  const host = heldControls(model, model.messages[0]);
  let stops = 0;
  model.repository = { async stop(target, admit) { assert.equal(target, row); assert.ok(admit()); ++stops; await gate.promise; } };
  model.failure = () => {};
  assert.ok(host.offersSendNow());
  const sendNow = () => model.actOnHeld(host.message, true, () => true);
  const sending = sendNow(); await sendNow();
  assert.equal(stops, 1);
  assert.ok(model.stopPending());
  gate.reject(new Error('offline'));
  await sending;
  assert.equal(model.stopPending(), false);
  assert.ok(host.offersSendNow());
  assert.equal(model.messages[0].held.id, 'kept');
  model.canInterrupt = () => false;
  assert.equal(host.offersSendNow(), false);
  model.canInterrupt = () => true;
  const old = row.raw;
  row.raw = JSON.stringify({ ...row.data(), undelivered: [{ ...kept, reason: 'awaiting_receipt' }] });
  await sendNow();
  assert.equal(stops, 1);
  row.raw = old;
  model.hasCompactionInFlight = () => true;
  assert.equal(host.offersSendNow(), false);
  await sendNow();
  assert.equal(stops, 1);
  model.hasCompactionInFlight = () => false;
  model.selected = new ResourceRow('other', '', 'conversation');
  assert.equal(host.offersSendNow(), false);
  await sendNow();
  assert.equal(stops, 1);
  assert.match(component('ConversationInteractionHost'), /composer_queue_send_now[\s\S]+?this\.onRetryHeld\(this\.message\)/);
});

async function recording(t, live) {
  const rec = new KnowledgeRecording({ meetingNetworkKey: () => 'wifi:test', meetingNetworkBinding: () => ({}) });
  t.after(() => rec.dispose());
  const model = client();
  model.features = ['meeting_conversation', 'meeting_live_view', 'meeting_transcription'];
  const frames = [];
  model.repository = {
    transport: { meetingCredentialKey: () => 'test', stream: () => ({
      async connect(message, state) { frames.push(frame => message(JSON.stringify(frame))); state('ready'); },
      send: () => true, close() {}
    }) },
    async call(path) {
      if (path === '/api/v1/assistant') return { meeting_transcription_default: 'hub', meeting_transcription_ready: true, meeting_transcription_extension: 'service' };
      return live(path);
    }
  };
  let receive;
  model.observeEvents = fn => { receive = fn; return () => {}; };
  rec.isLocalCurrent = () => true;
  rec.entry = { id: 'rec-1', managerId: 'work', roomRole: 'participant' };
  rec.attachAudio(rec.entry, {}, new MeetingHubChoice(model, 'service', 'Test', false), model, { credentialKey: 'test' });
  const hub = rec.hubAudio;
  hub.effective({ transcription: 'hub' });
  await flush();
  frames[0]({ type: 'ready', from: 0, next: 0, can_speak: true });
  const change = overrides => receive(JSON.stringify({ type: 'meeting_live', recording_id: 'REC-1', changed: ['room'], manager: 'work', ...overrides }));
  return { hub, emit: frames[0], change, rec };
}

test('HTTP backfill consumes placeholders in sequence without erasing the last sentence or moving a detached cursor', async t => {
  const pages = [[{ n: 1, text: '' }], [{ n: 2, text: '' }, { n: 3, text: 'after' }], [{ n: 4, text: '' }]];
  const { hub, emit } = await recording(t, () => ({ lines: pages.shift() }));
  emit({ type: 'line', n: 0, text: 'before' });
  await hub.readLive();
  assert.deepEqual([hub.liveNext, hub.latestLine], [2, 'before']);
  await hub.readLive();
  assert.deepEqual([hub.liveNext, hub.latestLine], [4, 'after']);
  hub.dropSocket();
  await hub.readLive();
  assert.equal(hub.liveNext, 4);
});

test('a failed room refresh backs off and an omitted decision on retry clears stale speech permission', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  let polls = 0;
  const { hub, change, emit } = await recording(t, async () => {
    if (++polls === 1) throw Error('offline');
    return { lines: [] };
  });
  change(); await flush();
  assert.equal(hub.canSpeak, true);
  t.mock.timers.tick(1499); await flush();
  assert.equal(polls, 1);
  t.mock.timers.tick(1); await flush();
  assert.equal(polls, 2);
  assert.equal(hub.canSpeak, false);
  emit({ type: 'room', can_speak: true });
  await hub.readLive();
  assert.equal(hub.canSpeak, true, 'ordinary gap reads do not clear a socket decision');
  t.mock.timers.tick(6000);
  assert.equal(polls, 3);
});

test('room notifications refresh this recording only, coalesce during a gap read and do not overwrite a newer socket decision', async t => {
  const polls = [];
  const { hub, emit, change, rec } = await recording(t, path => {
    const gate = Promise.withResolvers(); polls.push({ path, ...gate }); return gate.promise;
  });
  emit({ type: 'interim', text: 'speaking' });
  for (const event of [{ recording_id: 'other' }, { manager: 'other' }, { changed: ['lines'] }, { type: 'unrelated' }]) change(event);
  assert.equal(polls.length, 0);
  change(); change(); change();
  assert.equal(polls.length, 1);
  polls[0].resolve({ lines: [{ n: 0, text: 'first' }], can_speak: true });
  await flush();
  assert.equal(polls.length, 2);
  assert.equal(polls[1].path, '/api/v1/recordings/rec-1/live?from=1');
  polls[1].resolve({ speak_unavailable: 'realtime_refused' });
  await flush();
  assert.deepEqual([hub.fallbackActive, hub.speakRefusalReason, hub.caption], [true, 'realtime_refused', '']);
  change(); polls[2].resolve({ can_speak: true, interim: { text: 'resumed' } });
  await flush();
  assert.deepEqual([hub.canSpeak, hub.fallbackActive, hub.caption], [true, false, 'resumed']);
  change(); emit({ type: 'room', can_speak: true }); emit({ type: 'interim', text: 'new' });
  polls[3].resolve({ speak_unavailable: 'realtime_refused' });
  await flush();
  assert.deepEqual([hub.canSpeak, hub.caption], [true, 'new']);
  change(); polls[4].resolve({ lines: [] });
  await flush();
  assert.deepEqual([hub.canSpeak, hub.caption, hub.speakRefusalReason], [false, '', '']);
  rec.clearAudio(); change();
  assert.equal(polls.length, 5);
});

test('the message row handles user body taps while the conversation still owns attachment-only timestamps', () => {
  assert.match(component('ConversationMessageRow'), /onBodyTap:this\.line\.message!\.role === 'user'.*toggleMessageTime/);
  assert.match(component('Conversation'), /chat\.attachmentTime\./);
});

// Load feature fixtures sequentially: each uses a scoped ArkTS resolver.
await import('./wave108-settings.mjs');
await import('./wave108-swarm.mjs');
await import('./wave108-forward.mjs');
await import('./wave108-queue.mjs');
