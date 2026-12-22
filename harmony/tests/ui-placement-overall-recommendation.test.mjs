import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { registerHooks } from 'node:module';
import { resolveArkTSImport } from './support/arkts-import.mjs';

registerHooks({
  resolve(specifier, context, next) {
    if (context.parentURL?.includes('/entry/src/main/ets/') && specifier.startsWith('.')) {
      return resolveArkTSImport(specifier, context.parentURL);
    }
    return next(specifier, context);
  }
});

const { planOverallLayoutAdoption, buildOverallAdoptionPatch, overallDefaultSelectedKeys,
  overallRecommendationDismissKey, isOverallRecommendationDismissed, OVERALL_ADOPTION_MAX_OPERATIONS } =
  await import('../entry/src/main/ets/core/UIPlacementProjection.ts');
const { UIPlacementReads } = await import('../entry/src/main/ets/core/UIPlacementReads.ts');
const { layoutSectionTitleKey } = await import('../entry/src/main/ets/core/LayoutSections.ts');
const { secondaryPlacementSections, secondarySectionLabel } =
  await import('../entry/src/main/ets/core/SecondaryPlacements.ts');

const OWNER = { kind: 'hub_public', hub_scope: 'example-hub', manager_id: 'shared-owner' };
const REGION = 'core/conversation.header';
const OTHER_REGION = 'core/tasks.detail-toolbar';
const A = 'core/conversation.new-chat';
const B = 'core/conversation.share';
const C = 'core/conversation.topics';
const SCOPE = 'harmony:compact';
const region = (id = REGION, entries = [A, B, C], variants = ['dense']) => ({ id, entries, variants });
const entry = (id, visibility, extra = {}) => ({ id, visibility, binding: { hosts: ['harmony'] }, ...extra });
const bucket = (scope, regionId, extra = {}) => ({ scope, region_id: regionId, ...extra });

function fixture(options = {}) {
  const recBuckets = options.recBaseline ?? [
    bucket('global', REGION, {
      limit: 4, variant: 'dense',
      entries: [entry(A, 'pinned'), entry(B, 'more'), entry(C, 'hidden')],
    }),
  ];
  const baseline = options.baseline ?? [
    bucket('global', REGION, {
      limit: 2, variant: 'standard',
      entries: [entry(A, 'more'), entry(B, 'more')],
    }),
  ];
  const overrides = options.overrides ?? [
    bucket(SCOPE, REGION, { limit: 6, entries: [entry(A, 'hidden')] }),
  ];
  const recommendation = { digest: options.digest ?? 'digest-1', baseline: recBuckets };
  if (options.entryChoices) recommendation.entry_choices = options.entryChoices;
  if (options.indentChoices) recommendation.indent_choices = options.indentChoices;
  if (options.variantChoices) recommendation.variant_choices = options.variantChoices;
  const read = {
    layout: { owner: OWNER, revision: options.revision ?? 'rev-1', baseline, overrides },
    recommendation,
  };
  if (options.entryPresentation) read.entryPresentation = true;
  if (options.protectedUndo) read.protectedUndo = options.protectedUndo;
  return read;
}

const byLeaf = (plan, leaf) => plan.changes.filter(change => change.leaf === leaf);
const change = (plan, id, leaf) => plan.changes.find(row => row.entryId === id && row.leaf === leaf);

test('overall planning reports real multi-leaf diffs and protects exact-scope overrides by default', () => {
  const read = fixture();
  const plan = planOverallLayoutAdoption(read, 'compact', [region()]);
  assert.equal(plan.available, true);
  assert.equal(plan.noop, false);
  assert.equal(plan.scope, SCOPE);
  assert.equal(plan.revision, 'rev-1');
  assert.equal(plan.recommendationDigest, 'digest-1');
  assert.deepEqual(plan.changes.map(row => row.key), [
    `${REGION}:${A}:visibility`,
    `${REGION}:${C}:binding`,
    `${REGION}::limit`,
    `${REGION}::variant`,
  ]);
  assert.equal(change(plan, A, 'visibility').overwritesUserOverride, true);
  assert.equal(change(plan, A, 'visibility').defaultSelected, false);
  assert.equal(change(plan, C, 'binding').overwritesUserOverride, false);
  assert.equal(change(plan, C, 'binding').defaultSelected, true);
  assert.equal(byLeaf(plan, 'limit')[0].overwritesUserOverride, true);
  assert.equal(byLeaf(plan, 'variant')[0].overwritesUserOverride, false);
  assert.equal(plan.safeCount, 2);
  assert.equal(plan.overrideCount, 2);
  assert.equal(plan.regions.length, 1);
  assert.equal(plan.regions[0].regionId, REGION);
});

test('the default atomic batch adopts only safe baseline updates and never carries preset_id', () => {
  const plan = planOverallLayoutAdoption(fixture(), 'compact', [region()]);
  const selected = overallDefaultSelectedKeys(plan);
  assert.deepEqual([...selected], [`${REGION}:${C}:binding`, `${REGION}::variant`]);
  const patch = buildOverallAdoptionPatch(plan, selected);
  assert.equal(patch.owner, OWNER);
  assert.equal(patch.revision, 'rev-1');
  assert.equal(patch.preset_id, undefined);
  assert.equal(patch.operations.length, 1);
  assert.equal(patch.operations[0].op, 'adopt_recommendation');
  assert.equal(patch.operations[0].revision, 'rev-1');
  assert.equal(patch.operations[0].recommendation_digest, 'digest-1');
  assert.deepEqual(patch.operations[0].confirmed, [
    { target: { scope: SCOPE, region_id: REGION, id: C }, leaf: 'binding' },
    { target: { scope: SCOPE, region_id: REGION }, leaf: 'variant' },
  ]);
  assert.equal(buildOverallAdoptionPatch(plan, new Set()), undefined);
});

test('explicitly selected overrides append same-target clear_override operations after one adoption', () => {
  const plan = planOverallLayoutAdoption(fixture(), 'compact', [region()]);
  const selected = new Set(plan.changes.map(row => row.key));
  const patch = buildOverallAdoptionPatch(plan, selected);
  assert.equal(patch.operations.length, 3, 'one adoption plus visibility and limit clears');
  assert.equal(patch.operations[0].op, 'adopt_recommendation');
  assert.equal(patch.operations[0].confirmed.length, 4);
  assert.deepEqual(patch.operations.slice(1), [
    { op: 'clear_override', target: { scope: SCOPE, region_id: REGION, id: A }, leaf: 'visibility' },
    { op: 'clear_override', target: { scope: SCOPE, region_id: REGION }, leaf: 'limit' },
  ]);
  const onlyOverride = buildOverallAdoptionPatch(plan, new Set([`${REGION}:${A}:visibility`]));
  assert.equal(onlyOverride.operations.length, 2);
  assert.equal(onlyOverride.operations[0].confirmed.length, 1);
  assert.equal(onlyOverride.operations[1].op, 'clear_override');
});

test('a leaf masked by a global or form-factor override is not offered as a Harmony-scope change', () => {
  const read = fixture({
    overrides: [
      bucket('global', REGION, { limit: 6, entries: [entry(A, 'hidden')] }),
      bucket('compact', REGION, { variant: 'dense' }),
    ],
  });
  const plan = planOverallLayoutAdoption(read, 'compact', [region()]);
  assert.equal(change(plan, A, 'visibility'), undefined);
  assert.equal(byLeaf(plan, 'limit').length, 0);
  assert.equal(byLeaf(plan, 'variant').length, 0);
  assert.ok(change(plan, C, 'binding'));
});

test('recommended region variant needs no region or choice whitelist and stops at ancestor overrides', () => {
  const rec = [bucket('global', REGION, {
    limit: 4, variant: 'standard',
    entries: [entry(A, 'pinned'), entry(B, 'more'), entry(C, 'hidden')],
  })];
  const base = [bucket('global', REGION, {
    limit: 2, variant: 'dense',
    entries: [entry(A, 'more'), entry(B, 'more')],
  })];
  const regionWithoutVariants = region(REGION, [A, B, C], []);
  const read = fixture({
    recBaseline: rec, baseline: base, overrides: [],
    variantChoices: [{ scope: 'global', region_id: REGION, variants: ['compact'] }],
  });
  const plan = planOverallLayoutAdoption(read, 'compact', [regionWithoutVariants]);
  const variant = byLeaf(plan, 'variant')[0];
  assert.equal(variant.currentValue, 'dense');
  assert.equal(variant.recommendedValue, 'standard');
  assert.equal(variant.overwritesUserOverride, false);
  assert.equal(variant.defaultSelected, true);
  const adoptPatch = buildOverallAdoptionPatch(plan, overallDefaultSelectedKeys(plan));
  assert.equal(adoptPatch.operations[0].op, 'adopt_recommendation');
  assert.ok(adoptPatch.operations[0].confirmed.some(confirmation =>
    confirmation.leaf === 'variant' && confirmation.target.region_id === REGION && confirmation.target.scope === SCOPE));
  assert.equal(adoptPatch.operations.some(op => op.op === 'clear_override'), false);

  read.layout.overrides = [bucket(SCOPE, REGION, { variant: 'dense' })];
  const overridden = planOverallLayoutAdoption(read, 'compact', [regionWithoutVariants]);
  const exactVariant = byLeaf(overridden, 'variant')[0];
  assert.equal(exactVariant.overwritesUserOverride, true);
  assert.equal(exactVariant.defaultSelected, false);
  const overridePatch = buildOverallAdoptionPatch(overridden, new Set([`${REGION}::variant`]));
  assert.equal(overridePatch.operations[0].op, 'adopt_recommendation');
  assert.deepEqual(overridePatch.operations[0].confirmed, [
    { target: { scope: SCOPE, region_id: REGION }, leaf: 'variant' },
  ]);
  assert.deepEqual(overridePatch.operations[1], {
    op: 'clear_override', target: { scope: SCOPE, region_id: REGION }, leaf: 'variant',
  });

  read.layout.overrides = [
    bucket('compact', REGION, { variant: 'dense' }),
    bucket(SCOPE, REGION, { variant: 'dense' }),
  ];
  assert.equal(byLeaf(planOverallLayoutAdoption(read, 'compact', [regionWithoutVariants]), 'variant').length, 0);
});

test('slot and entry-variant diffs require the negotiated presentation view and offered choices', () => {
  const choices = [{
    scope: 'global', region_id: REGION, id: A,
    slots: ['in-header'], variants: ['compact'], visibilities: ['pinned', 'more', 'hidden'],
  }];
  const rec = [bucket('global', REGION, { entries: [entry(A, 'pinned', { slot: 'in-header', variant: 'compact' })] })];
  const base = [bucket('global', REGION, { entries: [entry(A, 'pinned', { slot: 'old-slot', variant: 'full' })] })];
  const withoutView = planOverallLayoutAdoption(fixture({ recBaseline: rec, baseline: base, overrides: [], entryChoices: choices }),
    'compact', [region()]);
  assert.equal(byLeaf(withoutView, 'slot').length, 0);
  assert.equal(byLeaf(withoutView, 'entry_variant').length, 0);

  const read = fixture({ recBaseline: rec, baseline: base, overrides: [], entryChoices: choices, entryPresentation: true });
  const plan = planOverallLayoutAdoption(read, 'compact', [region()]);
  assert.equal(byLeaf(plan, 'slot')[0].currentValue, 'old-slot');
  assert.equal(byLeaf(plan, 'slot')[0].recommendedValue, 'in-header');
  assert.equal(byLeaf(plan, 'entry_variant')[0].recommendedValue, 'compact');

  read.layout.overrides = [bucket(SCOPE, REGION, { entries: [entry(A, 'pinned', { slot: 'old-slot', variant: 'full' })] })];
  const overridden = planOverallLayoutAdoption(read, 'compact', [region()]);
  assert.equal(byLeaf(overridden, 'slot')[0].overwritesUserOverride, true);
  assert.equal(byLeaf(overridden, 'entry_variant')[0].overwritesUserOverride, true);
});

test('indent uses exact-scope choices and clears only an explicitly selected exact override', () => {
  const indentChoice = {
    scope: SCOPE, region_id: REGION,
    min_heading_units: 0, max_heading_units: 4, default_heading_units: 1,
    min_row_units: 0, max_row_units: 4, default_row_units: 1,
    anchors: ['disclosure', 'dot'], default_anchor: 'disclosure',
  };
  const rec = [bucket('global', REGION, {
    entries: [entry(A, 'pinned')], indent: { heading_units: 2, row_units: 1, anchor: 'dot' },
  })];
  const base = [bucket('global', REGION, { entries: [entry(A, 'pinned')] })];
  const read = fixture({ recBaseline: rec, baseline: base, overrides: [], indentChoices: [indentChoice] });
  const plan = planOverallLayoutAdoption(read, 'compact', [region(REGION, [A], [])]);
  const indent = byLeaf(plan, 'indent')[0];
  assert.equal(indent.currentValue, '1:1:disclosure');
  assert.equal(indent.recommendedValue, '2:1:dot');
  assert.equal(indent.overwritesUserOverride, false);

  read.layout.overrides = [bucket(SCOPE, REGION, { indent: { heading_units: 3 } })];
  const overridden = planOverallLayoutAdoption(read, 'compact', [region(REGION, [A], [])]);
  assert.equal(byLeaf(overridden, 'indent')[0].overwritesUserOverride, true);
  const patch = buildOverallAdoptionPatch(overridden, new Set([`${REGION}::indent`]));
  assert.deepEqual(patch.operations[1], { op: 'clear_override', target: { scope: SCOPE, region_id: REGION }, leaf: 'indent' });

  const globalChoice = { ...indentChoice, scope: 'global' };
  const missing = planOverallLayoutAdoption(
    fixture({ recBaseline: rec, baseline: base, overrides: [], indentChoices: [globalChoice] }),
    'compact', [region(REGION, [A], [])]);
  assert.equal(byLeaf(missing, 'indent').length, 0, 'the server offers indent only at the exact target location');
});

test('order planning restores the recommended sequence and marks exact order entries as overrides', () => {
  const rec = [bucket('global', REGION, { entries: [entry(A, 'pinned'), entry(B, 'more'), entry(C, 'more')], order: [A, B, C] })];
  const base = [bucket('global', REGION, { entries: [entry(A, 'pinned'), entry(B, 'more'), entry(C, 'more')], order: [A, B, C] })];
  const overrides = [bucket(SCOPE, REGION, { order: [C, A, B] })];
  const plan = planOverallLayoutAdoption(fixture({ recBaseline: rec, baseline: base, overrides }),
    'compact', [region()]);
  const orderChanges = byLeaf(plan, 'order');
  assert.ok(orderChanges.length > 0, 'the permuted effective order has real order diffs');
  assert.ok(orderChanges.every(row => row.overwritesUserOverride));
  const selected = new Set(orderChanges.map(row => row.key));
  const patch = buildOverallAdoptionPatch(plan, selected);
  assert.equal(patch.operations[0].op, 'adopt_recommendation');
  assert.equal(patch.operations.length, 1 + orderChanges.length);
  assert.ok(patch.operations.slice(1).every(op => op.op === 'clear_override' && op.leaf === 'order'));
});

test('multi-region plans preserve managed order and skip regions absent from the recommendation', () => {
  const other = region(OTHER_REGION, [A], []);
  const rec = [
    bucket('global', OTHER_REGION, { limit: 3, entries: [entry(A, 'pinned')] }),
  ];
  const base = [bucket('global', OTHER_REGION, { limit: 1, entries: [entry(A, 'pinned')] })];
  const plan = planOverallLayoutAdoption(fixture({ recBaseline: rec, baseline: base, overrides: [] }),
    'regular', [region(), other]);
  assert.deepEqual(plan.regions.map(group => group.regionId), [OTHER_REGION]);
  assert.equal(byLeaf(plan, 'limit')[0].regionId, OTHER_REGION);
});

test('missing reads, empty digests and empty selections fail closed', () => {
  assert.equal(planOverallLayoutAdoption(undefined, 'compact').available, false);
  const emptyDigest = fixture({ digest: '' });
  assert.equal(planOverallLayoutAdoption(emptyDigest, 'compact').available, false);
  const noop = planOverallLayoutAdoption(fixture({
    baseline: [bucket('global', REGION, { limit: 4, variant: 'dense', entries: [entry(A, 'pinned'), entry(B, 'more'), entry(C, 'hidden')] })],
    overrides: [],
  }), 'compact', [region()]);
  assert.equal(noopa(noop), true);
  function noopa(value) { return value.noop && value.changes.length === 0; }
});

test('batch caps reject an over-limit selection instead of silently dropping leaves', () => {
  const plan = planOverallLayoutAdoption(fixture(), 'compact', [region()]);
  const inflated = {
    ...plan,
    changes: Array.from({ length: 300 }, (_, index) => ({
      ...plan.changes[0], key: `${REGION}:entry-${index}:visibility`,
      confirmations: [{ target: { scope: SCOPE, region_id: REGION, id: `entry-${index}` }, leaf: 'visibility' }],
    })),
  };
  const selected = new Set(inflated.changes.map(row => row.key));
  assert.equal(buildOverallAdoptionPatch(inflated, selected), undefined);

  const tooManyClears = {
    ...plan,
    changes: Array.from({ length: OVERALL_ADOPTION_MAX_OPERATIONS }, (_, index) => ({
      ...plan.changes[0], key: `${REGION}:entry-${index}:visibility`, overwritesUserOverride: true,
      confirmations: [{ target: { scope: SCOPE, region_id: REGION, id: `entry-${index}` }, leaf: 'visibility' }],
    })),
  };
  assert.equal(buildOverallAdoptionPatch(tooManyClears, new Set(tooManyClears.changes.map(row => row.key))), undefined);
});

test('dismissal keys bind the owner scope, form factor and exact digest', () => {
  const key = overallRecommendationDismissKey('hub-a/manager', 'compact', 'digest-1');
  assert.equal(key, JSON.stringify(['hub-a/manager', 'compact', 'digest-1']));
  assert.notEqual(key, overallRecommendationDismissKey('hub-b/manager', 'compact', 'digest-1'));
  assert.notEqual(key, overallRecommendationDismissKey('hub-a/manager', 'regular', 'digest-1'));
  assert.notEqual(key, overallRecommendationDismissKey('hub-a/manager', 'compact', 'digest-2'));
  assert.equal(isOverallRecommendationDismissed([key], key), true);
  assert.equal(isOverallRecommendationDismissed([key], overallRecommendationDismissKey('hub-a/manager', 'compact', 'digest-2')), false);
});

// ---- UIPlacementReads submission and protected undo ----

const feature = 'ui_placements_v1';
const hello = () => ({ hub_id: OWNER.hub_scope, ui_placements_owner: OWNER, features: [feature] });
const wireLayout = read => read.layout;

function readResponse(read, revision, protectedUndo) {
  const response = {
    layout: { ...wireLayout(read), revision },
    recommendation: read.recommendation,
  };
  if (protectedUndo) response.protected_undo = protectedUndo;
  return response;
}

test('applyRecommendationAdoption submits one atomic patch and retains the protected-undo receipt', async () => {
  const initial = fixture();
  const writes = [];
  let gets = 0;
  const reads = new UIPlacementReads(() => {});
  const get = async () => { gets++; return readResponse(initial, gets === 1 ? 'rev-1' : 'rev-2'); };
  const write = async request => {
    writes.push(request);
    if (request.operations[0].op === 'undo_grouped_adoption') return readResponse(initial, 'rev-3');
    return readResponse(initial, 'rev-2', { revision: 'rev-2', scopes: [SCOPE] });
  };
  await reads.connect(hello(), OWNER.hub_scope, get, write);
  const plan = planOverallLayoutAdoption(initial, 'compact', [region()]);
  const selected = [...new Set(plan.changes.map(row => row.key))];
  const outcome = await reads.applyRecommendationAdoption('compact', selected, [region()]);
  assert.equal(outcome, 'applied');
  assert.equal(writes.length, 1);
  assert.equal(writes[0].preset_id, undefined);
  assert.equal(writes[0].operations[0].op, 'adopt_recommendation');
  assert.ok(writes[0].operations.length > 1);

  const undo = await reads.undoProtected();
  assert.equal(undo, 'undone');
  assert.equal(writes.length, 2);
  assert.deepEqual(writes[1], {
    owner: OWNER, revision: 'rev-2', operations: [{ op: 'undo_grouped_adoption', revision: 'rev-2' }],
  });
});

test('a 409 rereads once, reports conflict and never replays the adoption', async () => {
  const initial = fixture();
  let writes = 0, gets = 0;
  const reads = new UIPlacementReads(() => {});
  const get = async () => {
    gets++;
    return readResponse(initial, gets === 1 ? 'rev-1' : 'rev-2');
  };
  const write = async () => {
    writes++;
    throw Object.assign(new Error('conflict'), { status: 409 });
  };
  await reads.connect(hello(), OWNER.hub_scope, get, write);
  const plan = planOverallLayoutAdoption(initial, 'compact', [region()]);
  const outcome = await reads.applyRecommendationAdoption('compact',
    [...overallDefaultSelectedKeys(plan)], [region()]);
  assert.equal(outcome, 'conflict');
  assert.equal(writes, 1);
  assert.equal(gets, 2, 'initial read plus exactly one reconciliation read');
});

test('a preview for a different recommendation version rereads without writing', async () => {
  const initial = fixture();
  let writes = 0, gets = 0;
  const reads = new UIPlacementReads(() => {});
  const get = async () => {
    gets++;
    return readResponse(initial, 'rev-1');
  };
  const write = async () => { writes++; return readResponse(initial, 'rev-2'); };
  await reads.connect(hello(), OWNER.hub_scope, get, write);
  const plan = planOverallLayoutAdoption(initial, 'compact', [region()]);
  const outcome = await reads.applyRecommendationAdoption('compact',
    [...overallDefaultSelectedKeys(plan)], [region()],
    { revision: plan.revision, recommendationDigest: 'older-digest' });
  assert.equal(outcome, 'conflict');
  assert.equal(writes, 0);
  assert.equal(gets, 2, 'the stale preview triggers one reconciliation read');
});

test('read-only and legacy connections never synthesize an adoption write', async () => {
  const initial = fixture();
  let writes = 0;
  const read = async () => readResponse(initial, 'rev-1');
  const write = async () => { writes++; return readResponse(initial, 'rev-2'); };
  const readOnly = new UIPlacementReads(() => {});
  await readOnly.connect(hello(), OWNER.hub_scope, read);
  const plan = planOverallLayoutAdoption(initial, 'compact', [region()]);
  assert.equal(await readOnly.applyRecommendationAdoption('compact', [...overallDefaultSelectedKeys(plan)]), 'unavailable');
  assert.equal(await readOnly.undoProtected(), 'unavailable');

  const legacy = new UIPlacementReads(() => {});
  await legacy.connect({ ...hello(), features: [] }, OWNER.hub_scope, read, write);
  assert.equal(await legacy.applyRecommendationAdoption('compact', ['any']), 'unavailable');
  assert.equal(writes, 0);
});

test('region title mapping covers prompts, device and every strictly narrowed secondary section', () => {
  assert.equal(layoutSectionTitleKey('header'), 'conversation_layout_header');
  assert.equal(layoutSectionTitleKey('messages'), 'conversation_layout_messages');
  assert.equal(layoutSectionTitleKey('composer'), 'conversation_layout_composer');
  assert.equal(layoutSectionTitleKey('prompts'), 'conversation_layout_prompt_shortcuts');
  assert.equal(layoutSectionTitleKey('device'), 'meeting_this_device');

  const groups = ['sidebar', 'inbox', 'tasks', 'agents', 'terminal', 'files'];
  let secondaryCount = 0;
  for (const group of groups) {
    for (const section of secondaryPlacementSections(group)) {
      assert.equal(layoutSectionTitleKey(section), secondarySectionLabel(section));
      secondaryCount++;
    }
  }
  assert.equal(secondaryCount, 13);

  for (const locale of ['base', 'en_US', 'zh_CN', 'ja_JP']) {
    const catalog = JSON.parse(readFileSync(
      new URL(`../entry/src/main/resources/${locale}/element/string.json`, import.meta.url), 'utf8'));
    const names = new Set(catalog.string.map(item => item.name));
    for (const key of [
      'conversation_layout_header', 'conversation_layout_messages', 'conversation_layout_composer',
      'conversation_layout_prompt_shortcuts', 'meeting_this_device',
    ]) assert.equal(names.has(key), true, `${locale} is missing ${key}`);
  }

  const component = readFileSync(
    new URL('../entry/src/main/ets/components/ConversationLayoutSettings.ets', import.meta.url), 'utf8');
  assert.match(component, /private secondarySections\(\): SecondaryPlacementSection\[\]/);
  assert.match(component, /for \(const section of this\.secondarySections\(\)\) \{\n\s+const first = this\.rows\(section\)\[0\];/);
  assert.match(component, /regionId === savedPromptPlacementRegion\) return tr\(layoutSectionTitleKey\('prompts'\)\)/);
});

test('the overall recommendation sheet owns its inset measurement and refreshes on area or avoid-area changes', () => {
  const source = readFileSync(new URL('../entry/src/main/ets/components/ConversationLayoutSettings.ets', import.meta.url), 'utf8');
  assert.match(source, /@Local private overallInset: number = 0;/);
  assert.match(source, /@Monitor\('environment\.safeBottomPx'\)\s+measureStyleSheet\(\): void \{\s+if \(this\.styleOpen\) \{\s+this\.styleInset = nativeSheetInset\(this\.getUIContext\(\), 'settings\.model\.sheet', this\.environment\.safeBottomPx\);/);
  assert.match(source, /@Monitor\('environment\.safeBottomPx'\)\s+measureOverallSheet\(\): void \{\s+if \(this\.overallOpen\) \{\s+this\.overallInset = nativeSheetInset\(this\.getUIContext\(\), 'settings\.overall-recommendation\.sheet', this\.environment\.safeBottomPx\);/);
  const overallSheet = source.slice(source.indexOf('@Builder overallSheet()'), source.indexOf('build() {'));
  assert.match(overallSheet, /bottom: Tokens\.page \+ this\.overallInset/);
  assert.doesNotMatch(overallSheet, /styleInset/);
  assert.match(overallSheet, /\.id\('settings\.overall-recommendation\.sheet'\)\.onAreaChange\(\(\) => this\.measureOverallSheet\(\)\)/);
  assert.match(source, /bindSheet\(\$\$this\.overallOpen, this\.overallSheet\(\), \{[\s\S]*?onAppear: \(\) => this\.measureOverallSheet\(\)/);
  assert.match(source, /bindSheet\(\$\$this\.styleOpen, this\.styleSheet\(\), \{[\s\S]*?onAppear: \(\) => this\.measureStyleSheet\(\)/);
});

test('the settings source exposes the grouped preview, digest dismissal and existing undo entry points', () => {
  const source = readFileSync(new URL('../entry/src/main/ets/components/ConversationLayoutSettings.ets', import.meta.url), 'utf8');
  assert.match(source, /planOverallLayoutAdoption/);
  assert.match(source, /overallRecommendationDismissKey/);
  assert.match(source, /overallRecommendationPreference\.dismiss/);
  assert.match(source, /bindSheet\(\$\$this\.overallOpen/);
  assert.match(source, /ForEach\(this\.overallRecommendationPlan\.regions/);
  assert.match(source, /this\.model\.applyOverallRecommendation/);
  assert.match(source, /this\.model\.undoPublicProtectedPlacement/);
  assert.match(source, /settings\.conversation-layout\.recommendation\.apply/);
  assert.match(source, /settings\.conversation-layout\.undo-protected/);
});
