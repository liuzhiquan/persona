import { parseUIPlacementVisibility, UIPLACEMENT_VISIBILITIES } from '../models/UIPlacementsWire';
import type { UIPlacementAdoptRecommendation, UIPlacementBucket, UIPlacementConfirmation, UIPlacementEntry, UIPlacementEntryChoices,
  UIPlacementID, UIPlacementIndent, UIPlacementIndentChoices, UIPlacementLayout, UIPlacementLeaf, UIPlacementOp,
  UIPlacementOwnerRef, UIPlacementPatch, UIPlacementPreset, UIPlacementPresetID, UIPlacementRecommendation, UIPlacementRegionID,
  UIPlacementRevision, UIPlacementScope, UIPlacementTarget, UIPlacementUndoGroupedAdoption, UIPlacementVariantChoices,
  UIPlacementVariantID, UIPlacementVisibility } from '../models/UIPlacementsWire';
import type { UIPlacementEditorStatus } from './UIPlacementReads';
import type { UIPlacementRead } from './UIPlacementsLegacyCompat';

export type UIPlacementFormFactor = 'compact' | 'regular';

export function harmonyPlacementScope(formFactor: UIPlacementFormFactor): string {
  return 'harmony:' + formFactor;
}

export interface UIPlacementRegion {
  id: UIPlacementRegionID;
  entries: readonly UIPlacementID[];
  variants: readonly UIPlacementVariantID[];
}

export interface ProjectedPlacementBucket extends UIPlacementBucket {
  entry_choices?: UIPlacementEntryChoices[];
}

function layers(sheet: readonly UIPlacementBucket[], region: UIPlacementRegionID, scopes: readonly string[]): UIPlacementBucket[] {
  const result: UIPlacementBucket[] = [];
  for (const scope of scopes) {
    const layer = sheet.find((bucket: UIPlacementBucket) => bucket?.scope === scope && bucket.region_id === region);
    if (layer) result.push(layer);
  }
  return result;
}

// A partial order moves only the named entries, leaving the other slots in place.
function applyOrder(ids: string[], order: readonly string[]): string[] {
  const available = new Set(ids);
  const ranked = new Set(order.filter((id: string) => available.has(id)));
  const ordered = Array.from(ranked);
  let index = 0;
  return ids.map((id: string) => ranked.has(id) ? ordered[index++] : id);
}

function combine(region: UIPlacementRegion, scope: string, buckets: UIPlacementBucket[]): UIPlacementBucket {
  const byId = new Map<UIPlacementID, UIPlacementEntry>();
  const result: UIPlacementBucket = { region_id: region.id, scope, entries: [] };
  for (const bucket of buckets) {
    for (const entry of Array.isArray(bucket.entries) ? bucket.entries : []) {
      if (!entry || !region.entries.includes(entry.id)) continue;
      let accepted = byId.get(entry.id);
      if (!accepted) {
        accepted = { id: entry.id };
        byId.set(entry.id, accepted);
      }
      if (Array.isArray(entry.binding?.hosts)) accepted.binding = entry.binding;
      if (entry.slot !== undefined) accepted.slot = entry.slot;
      if (entry.variant !== undefined) accepted.variant = entry.variant;
      if (entry.visibility !== undefined) {
        const visibility = parseUIPlacementVisibility(entry.visibility);
        if (typeof visibility === 'string') accepted.visibility = visibility;
      }
    }
    if (bucket.limit !== undefined && Number.isInteger(bucket.limit) && bucket.limit >= 0) result.limit = bucket.limit;
    if (bucket.variant !== undefined && region.variants.includes(bucket.variant)) result.variant = bucket.variant;
  }

  let ids = Array.from(byId.keys());
  for (const bucket of buckets) {
    if (Array.isArray(bucket.order)) ids = applyOrder(ids, bucket.order);
  }
  result.entries = ids.map((id: UIPlacementID) => byId.get(id)!);
  return result;
}

export function resolveUIPlacementBuckets(region: UIPlacementRegion, formFactor: UIPlacementFormFactor,
  baseline: readonly UIPlacementBucket[], overrides: readonly UIPlacementBucket[] = []): UIPlacementBucket {
  const clientScope = harmonyPlacementScope(formFactor);
  const scopes = ['global', formFactor, clientScope];
  return combine(region, clientScope, [
    ...layers(baseline, region.id, scopes),
    ...layers(overrides, region.id, scopes),
  ]);
}

/** The recommendation supplies current availability. Presentation leaves come from the accepted layout. */
export function projectUIPlacements(layout: UIPlacementLayout, recommendation: UIPlacementRecommendation,
  region: UIPlacementRegion, formFactor: UIPlacementFormFactor): ProjectedPlacementBucket {
  const accepted: ProjectedPlacementBucket = resolveUIPlacementBuckets(region, formFactor, layout.baseline, layout.overrides);
  const active = resolveUIPlacementBuckets(region, formFactor, recommendation.baseline);
  const entries: UIPlacementEntry[] = [];
  for (const entry of accepted.entries ?? []) {
    const binding = entry.binding;
    if (!entry.visibility || !binding?.hosts.includes('harmony')) continue;
    const available = active.entries?.find((candidate: UIPlacementEntry) => candidate.id === entry.id);
    if (!available?.binding?.hosts.includes('harmony')) continue;
    entry.binding = { group: binding.group, hosts: ['harmony'] };
    entries.push(entry);
  }
  accepted.entries = entries;
  if (Array.isArray(recommendation.entry_choices)) {
    const byId = new Map<UIPlacementID, UIPlacementEntryChoices>();
    for (const scope of ['global', formFactor, accepted.scope]) {
      for (const choice of recommendation.entry_choices) {
        if (choice.scope !== scope || choice.region_id !== region.id || !hasHarmonyBinding(entryIn(active, choice.id))) continue;
        let merged = byId.get(choice.id);
        if (!merged) {
          merged = { scope: accepted.scope, region_id: region.id, id: choice.id };
          byId.set(choice.id, merged);
        }
        if (choice.slots !== undefined) merged.slots = choice.slots;
        if (choice.variants !== undefined) merged.variants = choice.variants;
        if (choice.visibilities !== undefined) merged.visibilities = choice.visibilities;
      }
    }
    accepted.entry_choices = Array.from(byId.values());
  }
  return accepted;
}

export type UIPlacementChoice = UIPlacementVisibility | 'restore';

export interface UIPlacementOption {
  id: UIPlacementID;
  label: string;
  defaultVisibility: UIPlacementVisibility;
  // An existing native menu can predate its first accepted Hub binding.
  unboundVisibility?: UIPlacementVisibility;
  fixedOrder?: boolean;
  menuOnly?: boolean;
}

export interface UIPlacementRow {
  region: UIPlacementRegion;
  id: UIPlacementID;
  label: string;
  visibility: UIPlacementVisibility;
  canEdit: boolean;
  canRestore: boolean;
  menuOnly?: boolean;
  moveUp?: UIPlacementID;
  moveDown?: UIPlacementID;
}

export interface NativePlacementActions {
  visibility: Map<UIPlacementID, UIPlacementVisibility>;
  edited: Set<UIPlacementID>;
  orders: UIPlacementID[][];
  presentation?: ProjectedPlacementBucket;
}

/** Use the bundled positions until the Hub accepts a binding. Native order stays until an order leaf is accepted. */
export function nativePlacementActions(read: UIPlacementRead | undefined, region: UIPlacementRegion,
  formFactor: UIPlacementFormFactor, options: readonly UIPlacementOption[], pinOnlyOnEdit: boolean): NativePlacementActions {
  const visibility = new Map<UIPlacementID, UIPlacementVisibility>();
  for (const option of options) visibility.set(option.id, option.unboundVisibility ?? option.defaultVisibility);
  const edited = new Set<UIPlacementID>();
  const orders: UIPlacementID[][] = [];
  if (!read) return { visibility, edited, orders };
  const projected = projectUIPlacements(read.layout, read.recommendation, region, formFactor);
  const overrides = resolveUIPlacementBuckets(region, formFactor, [], read.layout.overrides);
  for (const entry of projected.entries ?? []) {
    if (hasVisibilityOverride(overrides, entry.id)) edited.add(entry.id);
    // A Web baseline can already pin a message action when HarmonyOS adopts only its binding.
    if (pinOnlyOnEdit && entry.visibility === 'pinned' && visibility.get(entry.id) === 'more' && !edited.has(entry.id)) continue;
    if (entry.visibility) visibility.set(entry.id, entry.visibility);
  }
  const scopes = ['global', formFactor, harmonyPlacementScope(formFactor)];
  for (const bucket of [...layers(read.layout.baseline, region.id, scopes), ...layers(read.layout.overrides, region.id, scopes)]) {
    if (Array.isArray(bucket.order)) {
      const available = bucket.order.filter((id: UIPlacementID) => entryIn(projected, id) !== undefined);
      if (available.length > 1) orders.push(available);
    }
  }
  return { visibility, edited, orders, presentation: read.entryPresentation ? projected : undefined };
}

export function nativeActionOrder(ids: string[], layout: NativePlacementActions): string[] {
  for (const order of layout.orders) ids = applyOrder(ids, order);
  return ids;
}

function hasHarmonyBinding(entry: UIPlacementEntry | undefined): boolean {
  return entry?.binding?.hosts.includes('harmony') === true;
}

export function entryIn(bucket: UIPlacementBucket | undefined, id: UIPlacementID): UIPlacementEntry | undefined {
  return Array.isArray(bucket?.entries) ? bucket.entries.find((entry: UIPlacementEntry) => entry?.id === id) : undefined;
}

export function scopedOverride(read: UIPlacementRead, region: UIPlacementRegion, formFactor: UIPlacementFormFactor): UIPlacementBucket | undefined {
  return read.layout.overrides.find((bucket: UIPlacementBucket) =>
    bucket?.scope === harmonyPlacementScope(formFactor) && bucket.region_id === region.id);
}

function hasVisibilityOverride(bucket: UIPlacementBucket | undefined, id: UIPlacementID): boolean {
  const visibility = entryIn(bucket, id)?.visibility;
  return visibility !== undefined && typeof parseUIPlacementVisibility(visibility) === 'string';
}

export function placementEditorWritable(status: UIPlacementEditorStatus): boolean {
  return status === 'ready' || status === 'conflict' || status === 'failed';
}

export function harmonyPlacementRows(read: UIPlacementRead | undefined, region: UIPlacementRegion, formFactor: UIPlacementFormFactor,
  status: UIPlacementEditorStatus, options: readonly UIPlacementOption[], native?: NativePlacementActions): UIPlacementRow[] {
  const projected = read && !native ? projectUIPlacements(read.layout, read.recommendation, region, formFactor) : undefined;
  const recommended = read ? resolveUIPlacementBuckets(region, formFactor, read.recommendation.baseline) : undefined;
  const override = read ? scopedOverride(read, region, formFactor) : undefined;
  const writable = !!read?.recommendation.digest && placementEditorWritable(status);
  const ids = options.map((option: UIPlacementOption) => option.id);
  const ordered = native ? nativeActionOrder(ids, native) : applyOrder(ids, (projected?.entries ?? []).map((entry: UIPlacementEntry) => entry.id));
  const byID = new Map(options.map((option: UIPlacementOption): [UIPlacementID, UIPlacementOption] => [option.id, option]));
  const last = new Map<UIPlacementVisibility, UIPlacementRow>();
  return ordered.map((id: UIPlacementID): UIPlacementRow => {
    const option = byID.get(id)!;
    const canEdit = writable && hasHarmonyBinding(entryIn(recommended, option.id));
    const visibility = native?.visibility.get(id) ?? entryIn(projected, id)?.visibility ?? option.defaultVisibility;
    const row: UIPlacementRow = {
      region, id, label: option.label, visibility, canEdit, canRestore: canEdit && hasVisibilityOverride(override, id),
    };
    if (option.menuOnly) row.menuOnly = true;
    if (!option.fixedOrder && (visibility === 'pinned' || (native && visibility === 'more')) &&
      hasHarmonyBinding(entryIn(recommended, id))) {
      const previous = last.get(visibility);
      if (previous) {
        row.moveUp = previous.id;
        previous.moveDown = id;
      }
      last.set(visibility, row);
    }
    return row;
  });
}

export function placementMovePatch(read: UIPlacementRead, formFactor: UIPlacementFormFactor,
  row: UIPlacementRow, delta: -1 | 1): UIPlacementPatch | undefined {
  const neighbor = delta < 0 ? row.moveUp : row.moveDown;
  if (!row.canEdit || !neighbor) return undefined;
  const target: UIPlacementTarget = {
    scope: harmonyPlacementScope(formFactor), region_id: row.region.id, id: delta < 0 ? row.id : neighbor,
  };
  const anchor: UIPlacementTarget = { ...target, id: delta < 0 ? neighbor : row.id };
  const operations = placementBindingOperations(read, row.region, formFactor, target, row.visibility);
  operations.push(...placementBindingOperations(read, row.region, formFactor, anchor, row.visibility));
  operations.push({ op: 'move_before', target, before_id: anchor.id! });
  return { owner: read.layout.owner, revision: read.layout.revision, operations };
}

export function placementResetPatch(read: UIPlacementRead, region: UIPlacementRegion,
  formFactor: UIPlacementFormFactor): UIPlacementPatch | undefined {
  const overrides = scopedOverride(read, region, formFactor);
  if (!overrides || !read.recommendation.digest) return undefined;
  const recommended = resolveUIPlacementBuckets(region, formFactor, read.recommendation.baseline);
  const scope = harmonyPlacementScope(formFactor);
  const operations: UIPlacementOp[] = [];
  for (const id of region.entries) {
    if (!hasHarmonyBinding(entryIn(recommended, id))) continue;
    const target: UIPlacementTarget = { scope, region_id: region.id, id };
    if (hasVisibilityOverride(overrides, id)) operations.push({ op: 'clear_override', target, leaf: 'visibility' });
    if (overrides.order?.includes(id)) operations.push({ op: 'clear_override', target, leaf: 'order' });
  }
  if (overrides.limit !== undefined && recommended.entries?.some(hasHarmonyBinding)) {
    operations.push({ op: 'clear_override', target: { scope, region_id: region.id }, leaf: 'limit' });
  }
  // The placement protocol caps a transaction at 64 operations. Large prompt libraries can need another transaction.
  return operations.length ? { owner: read.layout.owner, revision: read.layout.revision, operations: operations.slice(0, 64) } : undefined;
}

export function placementBindingOperations(read: UIPlacementRead, region: UIPlacementRegion, formFactor: UIPlacementFormFactor,
  target: UIPlacementTarget, adoptVisibility?: UIPlacementVisibility): UIPlacementOp[] {
  const accepted = resolveUIPlacementBuckets(region, formFactor, read.layout.baseline, read.layout.overrides);
  const entry = entryIn(accepted, target.id!);
  if (hasHarmonyBinding(entry)) return [];
  const confirmed: UIPlacementConfirmation[] = [{ target, leaf: 'binding' }];
  if (adoptVisibility && entry?.visibility !== undefined && entry.visibility !== adoptVisibility) {
    confirmed.push({ target, leaf: 'visibility' });
  }
  return [{ op: 'adopt_recommendation', revision: read.layout.revision, recommendation_digest: read.recommendation.digest, confirmed }];
}

export function placementVisibilityPatch(read: UIPlacementRead, region: UIPlacementRegion, formFactor: UIPlacementFormFactor,
  id: UIPlacementID, choice: UIPlacementChoice, adoptNativeDefault: boolean = false): UIPlacementPatch | undefined {
  const recommended = resolveUIPlacementBuckets(region, formFactor, read.recommendation.baseline);
  const recommendation = entryIn(recommended, id);
  if (!read.recommendation.digest || !hasHarmonyBinding(recommendation)) return undefined;
  const target: UIPlacementTarget = { scope: harmonyPlacementScope(formFactor), region_id: region.id, id };
  const revision = read.layout.revision;
  const operations: UIPlacementOp[] = [];
  if (choice === 'restore') {
    if (!hasVisibilityOverride(scopedOverride(read, region, formFactor), id)) return undefined;
    operations.push({ op: 'clear_override', target, leaf: 'visibility' });
  } else {
    operations.push(...placementBindingOperations(read, region, formFactor, target, adoptNativeDefault ? recommendation?.visibility : undefined));
    operations.push({ op: 'set_visibility', target, visibility: choice });
  }
  return { owner: read.layout.owner, revision, operations };
}

export const COMPACT_FOCUS_PRESET_ID: UIPlacementPresetID = 'compact_focus';

// Product-wide switches that always write to `global` when applied by a preset (matches server presets.go).
const PRESET_GLOBAL_ENTRY_IDS: ReadonlySet<string> = new Set<string>([
  'core/message.background-activity',
]);

export interface HarmonyPresetChange {
  /** Stable key, e.g. `${regionId}:${entryId ?? ''}:${leaf}`. */
  key: string;
  regionId: UIPlacementRegionID;
  entryId?: UIPlacementID;
  leaf: 'visibility' | 'limit';
  /** Scope where this leaf is written (`global` for the product switch; the Harmony client scope otherwise). */
  targetScope: UIPlacementScope;
  isGlobalProductSwitch: boolean;
  currentValue: string | undefined;
  targetValue: string;
  /** True when an exact-scope or ancestor-scope user override already customizes this leaf. */
  overwritesUserOverride: boolean;
  /** True when the entry is not yet accepted with a Harmony binding and needs a same-batch adoption. */
  requiresBindingAdoption: boolean;
}

export interface HarmonyPresetApplyPlan {
  available: boolean;
  // True when the catalog is known but every supported leaf already matches, so no empty PATCH is sent.
  noop: boolean;
  presetId: UIPlacementPresetID;
  scope: UIPlacementScope;
  revision: UIPlacementRevision;
  changes: HarmonyPresetChange[];
  operations: UIPlacementOp[];
  overrideCount: number;
  globalChangeCount: number;
}

// Scope precedence for a leaf: global, then the form-factor sheet, then the Harmony client sheet.
function presetScopeLayers(scope: UIPlacementScope, formFactor: UIPlacementFormFactor): string[] {
  if (scope === 'global') return ['global'];
  return ['global', formFactor, scope];
}

// Baseline first then overrides, each through global -> form factor -> client scope, matching the
// precedence of resolveUIPlacementBuckets.
function presetOrderedBuckets(read: UIPlacementRead, regionId: UIPlacementRegionID,
  layers: readonly string[]): UIPlacementBucket[] {
  const result: UIPlacementBucket[] = [];
  const sheets: readonly UIPlacementBucket[][] = [read.layout.baseline, read.layout.overrides];
  for (const sheet of sheets) {
    for (const scope of layers) {
      const bucket = sheet.find((candidate: UIPlacementBucket) =>
        candidate?.scope === scope && candidate.region_id === regionId);
      if (bucket) result.push(bucket);
    }
  }
  return result;
}

interface PresetMergedEntry {
  seen: boolean;
  visibility?: UIPlacementVisibility;
  hosts: string[];
}

// Merge one entry across the ordered sheets. A later explicit visibility wins; a later binding replaces
// the host list, mirroring combine().
function presetMergedEntry(buckets: readonly UIPlacementBucket[], entryId: UIPlacementID): PresetMergedEntry {
  let visibility: UIPlacementVisibility | undefined;
  let hosts: string[] = [];
  let seen = false;
  for (const bucket of buckets) {
    const entry = entryIn(bucket, entryId);
    if (!entry) continue;
    seen = true;
    if (entry.binding !== undefined && Array.isArray(entry.binding.hosts)) hosts = entry.binding.hosts;
    if (entry.visibility !== undefined) {
      const parsed = parseUIPlacementVisibility(entry.visibility);
      if (typeof parsed === 'string') visibility = parsed;
    }
  }
  return { seen, visibility, hosts };
}

function presetEffectiveLimit(buckets: readonly UIPlacementBucket[]): number | undefined {
  let limit: number | undefined;
  for (const bucket of buckets) {
    if (bucket.limit !== undefined && Number.isInteger(bucket.limit) && bucket.limit >= 0) limit = bucket.limit;
  }
  return limit;
}

function presetRecommendationRegionDefined(read: UIPlacementRead, regionId: UIPlacementRegionID,
  layers: readonly string[]): boolean {
  return read.recommendation.baseline.some((bucket: UIPlacementBucket) =>
    layers.includes(bucket.scope) && bucket.region_id === regionId);
}

// Merge the recommendation entry across the relevant scope layers so the host gate sees the catalog.
function presetRecommendationHosts(read: UIPlacementRead, regionId: UIPlacementRegionID,
  entryId: UIPlacementID, layers: readonly string[]): string[] | undefined {
  let hosts: string[] | undefined;
  for (const scope of layers) {
    for (const bucket of read.recommendation.baseline) {
      if (bucket.scope !== scope || bucket.region_id !== regionId) continue;
      const entry = entryIn(bucket, entryId);
      if (entry?.binding !== undefined && Array.isArray(entry.binding.hosts)) hosts = entry.binding.hosts;
    }
  }
  return hosts;
}

// Entry choices are merged in scope precedence order; a present visibilities list constrains the target.
function presetVisibilityAllowed(read: UIPlacementRead, regionId: UIPlacementRegionID, entryId: UIPlacementID,
  visibility: UIPlacementVisibility, layers: readonly string[]): boolean {
  const choices = read.recommendation.entry_choices;
  if (!Array.isArray(choices)) return true;
  let allowed: UIPlacementVisibility[] | undefined;
  for (const scope of layers) {
    for (const choice of choices as UIPlacementEntryChoices[]) {
      if (choice.scope !== scope || choice.region_id !== regionId || choice.id !== entryId) continue;
      if (Array.isArray(choice.visibilities)) allowed = choice.visibilities;
    }
  }
  return allowed === undefined || allowed.includes(visibility);
}

function presetHasLimitOverride(read: UIPlacementRead, regionId: UIPlacementRegionID,
  layers: readonly string[]): boolean {
  return read.layout.overrides.some((bucket: UIPlacementBucket) =>
    bucket.region_id === regionId && layers.includes(bucket.scope) && bucket.limit !== undefined);
}

function presetHasVisibilityOverride(read: UIPlacementRead, regionId: UIPlacementRegionID,
  entryId: UIPlacementID, layers: readonly string[]): boolean {
  return read.layout.overrides.some((bucket: UIPlacementBucket) => {
    if (bucket.region_id !== regionId || !layers.includes(bucket.scope) || !Array.isArray(bucket.entries)) return false;
    return bucket.entries.some((entry: UIPlacementEntry) => {
      if (entry.id !== entryId || entry.visibility === undefined) return false;
      return typeof parseUIPlacementVisibility(entry.visibility) === 'string';
    });
  });
}

// Non-global layers (the form-factor sheet and the Harmony client sheet) that carry an explicit user
// visibility override for one entry. A global product switch written at `global` can be shadowed on a
// device by exactly these narrower overrides, so the preset batch must clear them.
function presetNarrowVisibilityOverrideScopes(read: UIPlacementRead, regionId: UIPlacementRegionID,
  entryId: UIPlacementID, clientLayers: readonly string[]): string[] {
  const scopes: string[] = [];
  for (const scope of clientLayers) {
    if (scope === 'global') continue;
    if (presetHasVisibilityOverride(read, regionId, entryId, [scope])) scopes.push(scope);
  }
  return scopes;
}

/**
 * Plan the real leaf diff and a single atomic PATCH for a server-advertised preset (default compact_focus)
 * at the current HarmonyOS client scope.
 * - Older Hubs without `presets`, or a request for an unknown preset id, return `available: false` with no ops.
 * - `core/message.background-activity` always writes `global`; every other leaf writes `harmony:<formFactor>`.
 * - Leaves the Harmony host does not register, or that entry choices forbid, are filtered out.
 * - An entry not yet accepted with a Harmony binding gets one `adopt_recommendation` confirmation prepended.
 * - When every supported leaf already matches, operations are empty so no empty PATCH is sent.
 */
export function planPresetApply(read: UIPlacementRead | undefined, formFactor: UIPlacementFormFactor,
  presetId: UIPlacementPresetID = COMPACT_FOCUS_PRESET_ID): HarmonyPresetApplyPlan {
  const targetScope = harmonyPlacementScope(formFactor);
  const unavailable: HarmonyPresetApplyPlan = {
    available: false, noop: false, presetId, scope: targetScope,
    revision: read ? read.layout.revision : '', changes: [], operations: [],
    overrideCount: 0, globalChangeCount: 0,
  };
  if (!read) return unavailable;
  const preset: UIPlacementPreset | undefined = read.recommendation.presets?.find(
    (item: UIPlacementPreset) => item.id === presetId);
  if (!preset || !Array.isArray(preset.overrides)) return unavailable;

  const clientLayers = presetScopeLayers(targetScope, formFactor);
  const changes: HarmonyPresetChange[] = [];
  const leafOperations: UIPlacementOp[] = [];
  const confirmations: UIPlacementConfirmation[] = [];

  for (const presetBucket of preset.overrides) {
    if (!presetBucket || typeof presetBucket.region_id !== 'string') continue;
    const regionId: UIPlacementRegionID = presetBucket.region_id;

    if (presetBucket.limit !== undefined && Number.isInteger(presetBucket.limit) && presetBucket.limit >= 0 &&
      presetRecommendationRegionDefined(read, regionId, clientLayers)) {
      const currentLimit = presetEffectiveLimit(presetOrderedBuckets(read, regionId, clientLayers));
      if (currentLimit !== presetBucket.limit) {
        changes.push({
          key: regionId + '::limit',
          regionId, leaf: 'limit', targetScope, isGlobalProductSwitch: false,
          currentValue: currentLimit !== undefined ? String(currentLimit) : undefined,
          targetValue: String(presetBucket.limit),
          overwritesUserOverride: presetHasLimitOverride(read, regionId, clientLayers),
          requiresBindingAdoption: false,
        });
        leafOperations.push({ op: 'set_limit', target: { scope: targetScope, region_id: regionId },
          limit: presetBucket.limit });
      }
    }

    const presetEntries: UIPlacementEntry[] = Array.isArray(presetBucket.entries) ? presetBucket.entries : [];
    for (const presetEntry of presetEntries) {
      const targetVisibility = presetEntry.visibility;
      if (targetVisibility === undefined || !UIPLACEMENT_VISIBILITIES.includes(targetVisibility)) continue;
      const visibility: UIPlacementVisibility = targetVisibility;
      const entryId: UIPlacementID = presetEntry.id;
      const isGlobalSwitch = PRESET_GLOBAL_ENTRY_IDS.has(entryId);

      // Host registration and visibility choices are merged across every layer the client can resolve;
      // the recommendation may be catalogued at global or at a narrower sheet.
      const recHosts = presetRecommendationHosts(read, regionId, entryId, clientLayers);
      if (!recHosts || !recHosts.includes('harmony')) continue;
      if (!presetVisibilityAllowed(read, regionId, entryId, visibility, clientLayers)) continue;

      if (!isGlobalSwitch) {
        const current = presetMergedEntry(presetOrderedBuckets(read, regionId, clientLayers), entryId);
        const adopted = current.seen && current.hosts.includes('harmony');
        if (adopted && current.visibility === visibility) continue;

        if (!adopted) {
          confirmations.push({ target: { scope: targetScope, region_id: regionId, id: entryId }, leaf: 'binding' });
        }
        changes.push({
          key: regionId + ':' + entryId + ':visibility',
          regionId, entryId, leaf: 'visibility', targetScope,
          isGlobalProductSwitch: false,
          currentValue: current.visibility, targetValue: visibility,
          overwritesUserOverride: presetHasVisibilityOverride(read, regionId, entryId, clientLayers),
          requiresBindingAdoption: !adopted,
        });
        leafOperations.push({
          op: 'set_visibility',
          target: { scope: targetScope, region_id: regionId, id: entryId },
          visibility,
        });
        continue;
      }

      // Product-wide switch: the value is written at `global`, but the device sees the effective merge
      // of global -> form factor -> Harmony scope. A narrower explicit visibility override shadows the
      // global write, so the batch must both set global and clear every shadowing narrow override.
      const targetCurrent = presetMergedEntry(presetOrderedBuckets(read, regionId, clientLayers), entryId);
      const globalCurrent = presetMergedEntry(presetOrderedBuckets(read, regionId, ['global']), entryId);
      // The server accepts a global set_visibility only when the global layer itself carries the binding;
      // a binding that exists solely at a narrow scope does not satisfy that gate.
      const globalBound = globalCurrent.seen && globalCurrent.hosts.includes('harmony');
      const targetAdopted = targetCurrent.seen && targetCurrent.hosts.includes('harmony');
      const narrowOverrideScopes = presetNarrowVisibilityOverrideScopes(read, regionId, entryId, clientLayers);
      const narrowShadowsGlobal = globalCurrent.visibility !== visibility && narrowOverrideScopes.length > 0;
      const needsApply = !targetAdopted || targetCurrent.visibility !== visibility || narrowShadowsGlobal;
      if (!needsApply) continue;

      if (!globalBound) {
        confirmations.push({ target: { scope: 'global', region_id: regionId, id: entryId }, leaf: 'binding' });
      }
      changes.push({
        key: regionId + ':' + entryId + ':visibility',
        regionId, entryId, leaf: 'visibility', targetScope: 'global',
        isGlobalProductSwitch: true,
        currentValue: targetCurrent.visibility, targetValue: visibility,
        overwritesUserOverride: presetHasVisibilityOverride(read, regionId, entryId, clientLayers),
        requiresBindingAdoption: !globalBound,
      });
      leafOperations.push({
        op: 'set_visibility',
        target: { scope: 'global', region_id: regionId, id: entryId },
        visibility,
      });
      // Only narrower *overrides* need clearing. Both resolveUIPlacementBuckets and the server
      // (uiplacements view.go Layout.effective) concatenate every baseline layer first and every
      // override layer afterwards, so the global set_visibility below lands in the override sheet and
      // is applied after - and therefore outranks - even a narrower form-factor/client baseline. A
      // narrow baseline alone is already shadowed by this global override; clear_override cannot
      // remove baseline entries anyway.
      for (const narrowScope of narrowOverrideScopes) {
        leafOperations.push({
          op: 'clear_override',
          target: { scope: narrowScope, region_id: regionId, id: entryId },
          leaf: 'visibility',
        });
      }
    }
  }

  const operations: UIPlacementOp[] = [];
  if (confirmations.length > 0) {
    const adopt: UIPlacementAdoptRecommendation = {
      op: 'adopt_recommendation',
      revision: read.layout.revision,
      recommendation_digest: read.recommendation.digest,
      confirmed: confirmations,
    };
    operations.push(adopt);
  }
  for (const operation of leafOperations) operations.push(operation);

  return {
    available: true,
    noop: changes.length === 0,
    presetId,
    scope: targetScope,
    revision: read.layout.revision,
    changes,
    operations,
    overrideCount: changes.filter((change: HarmonyPresetChange) => change.overwritesUserOverride).length,
    globalChangeCount: changes.filter((change: HarmonyPresetChange) => change.isGlobalProductSwitch).length,
  };
}

// Apply only the reviewed snapshot. Scope-specific clears and the global write share one undo marker.
export function presetApplyPatch(read: UIPlacementRead, plan: HarmonyPresetApplyPlan): UIPlacementPatch | undefined {
  if (!plan.available || !plan.operations.length || plan.revision !== read.layout.revision) return undefined;
  return { owner: read.layout.owner, revision: plan.revision, operations: plan.operations, preset_id: plan.presetId };
}

// Build the single-step protected undo. It carries only the revision and never a preset_id: the server
// restores the exact pre-preset image from its side and rejects any concurrent revision mismatch.
export function protectedUndoPatch(read: UIPlacementRead | undefined): UIPlacementPatch | undefined {
  const marker = read?.protectedUndo;
  if (!read || !marker || marker.revision !== read.layout.revision) return undefined;
  const operation: UIPlacementUndoGroupedAdoption = { op: 'undo_grouped_adoption', revision: marker.revision };
  return { owner: read.layout.owner, revision: marker.revision, operations: [operation] };
}

// Overall recommendation adoption spans every managed region in one owner. The HTTP batch caps are
// maxConfirmedLeaves=256 and maxOperations=64 (server/internal/assistant/uiplacements/uiplacementshttp/routes.go).
export const OVERALL_ADOPTION_MAX_CONFIRMATIONS: number = 256;
export const OVERALL_ADOPTION_MAX_OPERATIONS: number = 64;

interface OverallChangeDraft {
  key: string;
  regionId: UIPlacementRegionID;
  entryId?: UIPlacementID;
  leaf: UIPlacementLeaf;
  confirmations: UIPlacementConfirmation[];
  currentValue?: string;
  recommendedValue: string;
  overwritesUserOverride: boolean;
}

export interface HarmonyOverallAdoptionChange {
  /** Stable selection key: `${regionId}:${entryId ?? ''}:${leaf}`. */
  key: string;
  regionId: UIPlacementRegionID;
  entryId?: UIPlacementID;
  leaf: UIPlacementLeaf;
  /** Confirmations belonging to this row. An unadopted entry can also seed presentation leaves. */
  confirmations: UIPlacementConfirmation[];
  currentValue?: string;
  recommendedValue: string;
  /** True when an exact Harmony-scope user override is replaced by this change. */
  overwritesUserOverride: boolean;
  defaultSelected: boolean;
}

export interface HarmonyOverallAdoptionRegion {
  regionId: UIPlacementRegionID;
  changes: HarmonyOverallAdoptionChange[];
  safeCount: number;
  overrideCount: number;
}

export interface HarmonyOverallAdoptionPlan {
  available: boolean;
  noop: boolean;
  scope: UIPlacementScope;
  revision: UIPlacementRevision;
  recommendationDigest: string;
  owner?: UIPlacementOwnerRef;
  changes: HarmonyOverallAdoptionChange[];
  regions: HarmonyOverallAdoptionRegion[];
  safeCount: number;
  overrideCount: number;
}

/** Revision and recommendation version shown in the preview that the user confirmed. */
export interface OverallAdoptionIdentity {
  revision: UIPlacementRevision;
  recommendationDigest: string;
}

interface OverallMergedBucket {
  entries: Map<UIPlacementID, UIPlacementEntry>;
  order: UIPlacementID[];
  limit?: number;
  variant?: UIPlacementVariantID;
  indent?: UIPlacementIndent;
}

interface OverallOrderPlanInput {
  currentCommon: UIPlacementID[];
  recApplicableOrder: UIPlacementID[];
  recOrder: UIPlacementID[];
  initialBaselineOrder: UIPlacementID[];
  ancestorOverrides: UIPlacementBucket[];
  initialExactOrder: UIPlacementID[];
  isAncestorLocked: (id: UIPlacementID) => boolean;
}

function overallScopeLayers(scope: UIPlacementScope): UIPlacementScope[] {
  return ['global', scope === 'harmony:compact' ? 'compact' : 'regular', scope];
}

function overallSheetLayers(sheet: readonly UIPlacementBucket[], regionId: UIPlacementRegionID,
  scopes: readonly UIPlacementScope[]): UIPlacementBucket[] {
  const result: UIPlacementBucket[] = [];
  for (const scope of scopes) {
    const bucket = sheet.find((candidate: UIPlacementBucket) =>
      candidate?.scope === scope && candidate.region_id === regionId);
    if (bucket) result.push(bucket);
  }
  return result;
}

function overallMergeEntries(buckets: readonly UIPlacementBucket[]): Map<UIPlacementID, UIPlacementEntry> {
  const result = new Map<UIPlacementID, UIPlacementEntry>();
  for (const bucket of buckets) {
    for (const entry of Array.isArray(bucket.entries) ? bucket.entries : []) {
      if (!entry || typeof entry.id !== 'string' || entry.id.length === 0) continue;
      let merged = result.get(entry.id);
      if (!merged) {
        merged = { id: entry.id };
        result.set(entry.id, merged);
      }
      if (Array.isArray(entry.binding?.hosts)) {
        merged.binding = { group: entry.binding?.group, hosts: entry.binding!.hosts.slice() };
      }
      if (entry.visibility !== undefined && typeof parseUIPlacementVisibility(entry.visibility) === 'string') {
        merged.visibility = entry.visibility;
      }
      if (entry.slot !== undefined) merged.slot = entry.slot;
      if (entry.variant !== undefined) merged.variant = entry.variant;
    }
  }
  return result;
}

// Exact mirror of server combine(): membership first, dormant order IDs appended, then each order permutes only
// the positions it names. Unknown order IDs do not consume a position.
function overallAcceptedOrder(entryIds: readonly UIPlacementID[], buckets: readonly UIPlacementBucket[]): UIPlacementID[] {
  const ids: UIPlacementID[] = [];
  const seen = new Set<UIPlacementID>();
  for (const id of entryIds) {
    if (!seen.has(id)) { seen.add(id); ids.push(id); }
  }
  for (const bucket of buckets) {
    for (const id of Array.isArray(bucket.order) ? bucket.order : []) {
      if (!seen.has(id)) { seen.add(id); ids.push(id); }
    }
  }
  for (const bucket of buckets) {
    const order = Array.isArray(bucket.order) ? bucket.order : [];
    if (order.length === 0) continue;
    const available = new Set(ids);
    const ranked = new Set<UIPlacementID>();
    const ordered: UIPlacementID[] = [];
    for (const id of order) {
      if (available.has(id) && !ranked.has(id)) {
        ranked.add(id);
        ordered.push(id);
      }
    }
    let index = 0;
    for (let i = 0; i < ids.length; i++) {
      if (ranked.has(ids[i])) ids[i] = ordered[index++];
    }
  }
  return ids;
}

function overallMergeBucket(buckets: readonly UIPlacementBucket[]): OverallMergedBucket {
  const entries = overallMergeEntries(buckets);
  const result: OverallMergedBucket = { entries, order: overallAcceptedOrder(Array.from(entries.keys()), buckets) };
  for (const bucket of buckets) {
    if (bucket.limit !== undefined && Number.isInteger(bucket.limit) && bucket.limit >= 0) result.limit = bucket.limit;
    if (bucket.variant !== undefined) result.variant = bucket.variant;
    if (bucket.indent) {
      const indent: UIPlacementIndent = result.indent ?? {};
      if (bucket.indent.heading_units !== undefined) indent.heading_units = bucket.indent.heading_units;
      if (bucket.indent.row_units !== undefined) indent.row_units = bucket.indent.row_units;
      if (bucket.indent.anchor !== undefined) indent.anchor = bucket.indent.anchor;
      result.indent = indent;
    }
  }
  return result;
}

function overallHasIndentOverride(indent: UIPlacementIndent | undefined): boolean {
  return !!indent && (indent.heading_units !== undefined || indent.row_units !== undefined || indent.anchor !== undefined);
}

function overallHasEntryOverride(buckets: readonly UIPlacementBucket[], id: UIPlacementID,
  leaf: 'visibility' | 'slot' | 'entry_variant'): boolean {
  return buckets.some((bucket: UIPlacementBucket) => {
    const entry = entryIn(bucket, id);
    if (!entry) return false;
    if (leaf === 'visibility') {
      return entry.visibility !== undefined && typeof parseUIPlacementVisibility(entry.visibility) === 'string';
    }
    return leaf === 'slot' ? entry.slot !== undefined : entry.variant !== undefined;
  });
}

function overallHasOrderOverride(buckets: readonly UIPlacementBucket[], id: UIPlacementID): boolean {
  return buckets.some((bucket: UIPlacementBucket) => Array.isArray(bucket.order) && bucket.order!.includes(id));
}

function overallEntryChoices(read: UIPlacementRead, regionId: UIPlacementRegionID,
  scopes: readonly UIPlacementScope[]): Map<UIPlacementID, UIPlacementEntryChoices> {
  const result = new Map<UIPlacementID, UIPlacementEntryChoices>();
  for (const scope of scopes) {
    for (const choice of Array.isArray(read.recommendation.entry_choices) ? read.recommendation.entry_choices! : []) {
      if (choice.scope !== scope || choice.region_id !== regionId) continue;
      const previous = result.get(choice.id);
      const merged: UIPlacementEntryChoices = { scope, region_id: regionId, id: choice.id };
      if (previous) {
        if (previous.slots !== undefined) merged.slots = previous.slots;
        if (previous.variants !== undefined) merged.variants = previous.variants;
        if (previous.visibilities !== undefined) merged.visibilities = previous.visibilities;
      }
      if (choice.slots !== undefined) merged.slots = choice.slots;
      if (choice.variants !== undefined) merged.variants = choice.variants;
      if (choice.visibilities !== undefined) merged.visibilities = choice.visibilities;
      result.set(choice.id, merged);
    }
  }
  return result;
}

function overallVisibilityAllowed(choices: UIPlacementEntryChoices | undefined,
  visibility: UIPlacementVisibility): boolean {
  return !choices?.visibilities || choices.visibilities.includes(visibility);
}

function overallRecommendedOrder(before: readonly UIPlacementID[], recommended: readonly UIPlacementID[],
  id: UIPlacementID): UIPlacementID[] {
  const ids = before.slice();
  const from = ids.indexOf(id);
  const at = recommended.indexOf(id);
  if (from < 0 || at < 0) return ids;
  const moveOne = (anchor: UIPlacementID, after: boolean): UIPlacementID[] => {
    const current = ids.slice();
    current.splice(current.indexOf(id), 1);
    let to = current.indexOf(anchor);
    if (after) to++;
    if (to < 0) return current;
    current.splice(to, 0, id);
    return current;
  };
  for (let i = at + 1; i < recommended.length; i++) {
    if (ids.includes(recommended[i])) return moveOne(recommended[i], false);
  }
  for (let i = at - 1; i >= 0; i--) {
    if (ids.includes(recommended[i])) return moveOne(recommended[i], true);
  }
  return ids;
}

function overallOrderInversions(actual: readonly UIPlacementID[], target: readonly UIPlacementID[]): number {
  const rank = new Map<UIPlacementID, number>();
  for (let i = 0; i < target.length; i++) rank.set(target[i], i);
  let inversions = 0;
  for (let i = 0; i < actual.length; i++) {
    for (let j = i + 1; j < actual.length; j++) {
      if ((rank.get(actual[i]) ?? 0) > (rank.get(actual[j]) ?? 0)) inversions++;
    }
  }
  return inversions;
}

function overallLcs(current: readonly UIPlacementID[], desired: readonly UIPlacementID[]): Set<UIPlacementID> {
  const m = current.length, n = desired.length;
  const dp: number[][] = [];
  for (let i = 0; i <= m; i++) dp.push(new Array<number>(n + 1).fill(0));
  for (let i = m - 1; i >= 0; i--) {
    for (let j = n - 1; j >= 0; j--) {
      dp[i][j] = current[i] === desired[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1]);
    }
  }
  const kept = new Set<UIPlacementID>();
  let i = 0, j = 0;
  while (i < m && j < n) {
    if (current[i] === desired[j]) { kept.add(current[i]); i++; j++; }
    else if (dp[i + 1][j] >= dp[i][j + 1]) i++;
    else j++;
  }
  return kept;
}

// Sequence of `order` confirmations whose server-side recommendedOrder calls converge on the recommended
// applicable order. Port of the Web planner (#36099); exact-scope order entries are cleared as each id is adopted.
function planOverallOrderConfirmations(input: OverallOrderPlanInput): UIPlacementID[] {
  const current = input.currentCommon;
  const desired = input.recApplicableOrder;
  if (current.length <= 1) return [];
  let equal = current.length === desired.length;
  for (let i = 0; equal && i < current.length; i++) equal = current[i] === desired[i];
  if (equal) return [];

  const desiredSet = new Set(desired);
  const useBaseline = current.every((id: UIPlacementID) => input.initialBaselineOrder.includes(id));
  const startBase = useBaseline ? input.initialBaselineOrder.slice() : current.slice();
  const startExact = useBaseline ? input.initialExactOrder.slice() : [];

  const effectiveCommon = (baseOrder: UIPlacementID[], exactOrder: UIPlacementID[]): UIPlacementID[] => {
    let effective = baseOrder.slice();
    for (const bucket of input.ancestorOverrides) {
      effective = overallAcceptedOrder(effective, [bucket]);
    }
    effective = overallAcceptedOrder(effective, [{ scope: '', region_id: '', order: exactOrder }]);
    return effective.filter((id: UIPlacementID) => desiredSet.has(id));
  };

  const evaluate = (confirmed: UIPlacementID[]): { confirmed: UIPlacementID[]; inversions: number; sameIndexCount: number } => {
    let baseOrder = startBase.slice();
    let exactOrder = startExact.slice();
    for (const id of confirmed) {
      baseOrder = overallRecommendedOrder(baseOrder, input.recOrder, id);
      exactOrder = exactOrder.filter((item: UIPlacementID) => item !== id);
    }
    const result = effectiveCommon(baseOrder, exactOrder);
    let sameIndexCount = 0;
    for (const id of confirmed) {
      if (current.indexOf(id) === desired.indexOf(id)) sameIndexCount++;
    }
    return { confirmed, inversions: overallOrderInversions(result, desired), sameIndexCount };
  };

  const kept = overallLcs(current, desired);
  const lcsConfirmed: UIPlacementID[] = [];
  for (let i = desired.length - 1; i >= 0; i--) {
    const id = desired[i];
    if (kept.has(id) || input.isAncestorLocked(id)) continue;
    lcsConfirmed.push(id);
  }

  const suffixPass = (adjacent: boolean): UIPlacementID[] => {
    const confirmed: UIPlacementID[] = [];
    const seen = new Set<UIPlacementID>();
    let baseOrder = startBase.slice();
    let exactOrder = startExact.slice();
    const confirmOne = (id: UIPlacementID): void => {
      if (seen.has(id) || input.isAncestorLocked(id)) return;
      seen.add(id);
      confirmed.push(id);
      baseOrder = overallRecommendedOrder(baseOrder, input.recOrder, id);
      exactOrder = exactOrder.filter((item: UIPlacementID) => item !== id);
    };
    const sweep = (): void => {
      for (let i = desired.length - 2; i >= 0; i--) {
        const id = desired[i], next = desired[i + 1];
        if (input.isAncestorLocked(id)) continue;
        const effective = effectiveCommon(baseOrder, exactOrder);
        const position = effective.indexOf(id), nextPosition = effective.indexOf(next);
        const needsMove = adjacent ? position !== nextPosition - 1 : position > nextPosition;
        if (needsMove) confirmOne(id);
      }
    };
    sweep();
    if (overallOrderInversions(effectiveCommon(baseOrder, exactOrder), desired) > 0) {
      for (let i = desired.length - 1; i >= 0; i--) {
        const id = desired[i];
        if (!input.isAncestorLocked(id) && exactOrder.includes(id)) confirmOne(id);
      }
      sweep();
    }
    return confirmed;
  };

  const candidates = [evaluate(lcsConfirmed), evaluate(suffixPass(false)), evaluate(suffixPass(true))];
  candidates.sort((left, right): number => left.inversions - right.inversions ||
    left.confirmed.length - right.confirmed.length || left.sameIndexCount - right.sameIndexCount);
  return candidates[0].confirmed;
}

function overallDefaultRegions(read: UIPlacementRead): UIPlacementRegion[] {
  const ids: UIPlacementRegionID[] = [];
  for (const bucket of read.recommendation.baseline) {
    if (bucket?.region_id && !ids.includes(bucket.region_id)) ids.push(bucket.region_id);
  }
  ids.sort();
  return ids.map((regionId: UIPlacementRegionID): UIPlacementRegion => {
    const entries: UIPlacementID[] = [];
    const variants: UIPlacementVariantID[] = [];
    for (const bucket of read.recommendation.baseline) {
      if (bucket?.region_id !== regionId) continue;
      for (const entry of Array.isArray(bucket.entries) ? bucket.entries : []) {
        if (entry?.id && !entries.includes(entry.id)) entries.push(entry.id);
      }
      if (bucket.variant !== undefined && !variants.includes(bucket.variant)) variants.push(bucket.variant);
    }
    for (const choice of Array.isArray(read.recommendation.variant_choices) ? read.recommendation.variant_choices! : []) {
      if (choice.region_id !== regionId) continue;
      for (const variant of choice.variants) if (!variants.includes(variant)) variants.push(variant);
    }
    return { id: regionId, entries, variants };
  });
}

function overallEmptyPlan(read: UIPlacementRead | undefined, formFactor: UIPlacementFormFactor,
  available: boolean): HarmonyOverallAdoptionPlan {
  return {
    available, noop: true, scope: harmonyPlacementScope(formFactor),
    revision: read?.layout.revision ?? '', recommendationDigest: read?.recommendation.digest ?? '',
    owner: read?.layout.owner, changes: [], regions: [], safeCount: 0, overrideCount: 0,
  };
}

/**
 * Plan every real recommendation diff in the Harmony scope across the supplied managed regions (or every region
 * advertised by the recommendation when omitted). The merge mirrors server `combine`: all baseline layers before all
 * override layers, each sheet ordered global -> form factor -> Harmony scope.
 *
 * Exact Harmony-scope overrides are reported as overwrites and are not selected by default. A leaf masked by a
 * global/form-factor override is omitted because an adoption written only to the Harmony baseline could not change
 * the effective value. Slot and entry-variant leaves require the negotiated presentation view and offered choices;
 * indent requires the exact-scope indent choices.
 */
export function planOverallLayoutAdoption(read: UIPlacementRead | undefined, formFactor: UIPlacementFormFactor,
  managedRegions?: readonly UIPlacementRegion[]): HarmonyOverallAdoptionPlan {
  if (!read || !read.recommendation.digest) return overallEmptyPlan(read, formFactor, false);
  const scope = harmonyPlacementScope(formFactor);
  const scopes = overallScopeLayers(scope);
  const regions = managedRegions ?? overallDefaultRegions(read);
  const changes: HarmonyOverallAdoptionChange[] = [];

  const push = (change: OverallChangeDraft): void => {
    changes.push({
      key: change.key, regionId: change.regionId, entryId: change.entryId, leaf: change.leaf,
      confirmations: change.confirmations, currentValue: change.currentValue,
      recommendedValue: change.recommendedValue, overwritesUserOverride: change.overwritesUserOverride,
      defaultSelected: !change.overwritesUserOverride,
    });
  };

  for (const region of regions) {
    const regionId = region.id;
    const recLayers = overallSheetLayers(read.recommendation.baseline, regionId, scopes);
    if (recLayers.length === 0) continue;
    const baseLayers = overallSheetLayers(read.layout.baseline, regionId, scopes);
    const exactOverrides = read.layout.overrides.filter((bucket: UIPlacementBucket) =>
      bucket?.region_id === regionId && bucket.scope === scope);
    const ancestorOverrides = read.layout.overrides.filter((bucket: UIPlacementBucket) =>
      bucket?.region_id === regionId && (bucket.scope === 'global' || bucket.scope === formFactor));
    const overrideLayers = overallSheetLayers(read.layout.overrides, regionId, scopes);
    const recommended = overallMergeBucket(recLayers);
    const effective = overallMergeBucket([...baseLayers, ...overrideLayers]);
    const choices = overallEntryChoices(read, regionId, scopes);
    const managesEntry = (id: UIPlacementID): boolean => region.entries.includes(id);

    const currentEntries = new Map<UIPlacementID, UIPlacementEntry>();
    for (const [id, entry] of effective.entries) {
      if (entry.binding?.hosts.includes('harmony') === true) currentEntries.set(id, entry);
    }

    const recOrder = recommended.order;
    const recApplicableOrder: UIPlacementID[] = [];
    const presentation = read.entryPresentation === true;

    for (const id of recOrder) {
      if (!managesEntry(id)) continue;
      const recEntry = recommended.entries.get(id);
      if (recEntry?.binding?.hosts.includes('harmony') !== true) continue;
      const choice = choices.get(id);
      const current = currentEntries.get(id);
      const recVisibility = recEntry.visibility;
      const visibilityAllowed = recVisibility !== undefined && overallVisibilityAllowed(choice, recVisibility);

      if (!current) {
        let baseVisibility: UIPlacementVisibility | undefined;
        for (const bucket of baseLayers) {
          const value = entryIn(bucket, id)?.visibility;
          if (value !== undefined && typeof parseUIPlacementVisibility(value) === 'string') baseVisibility = value;
        }
        if (baseVisibility === undefined && !visibilityAllowed) continue;
        const confirmations: UIPlacementConfirmation[] = [{ target: { scope, region_id: regionId, id }, leaf: 'binding' }];
        if (presentation && recEntry.slot !== undefined && choice?.slots?.includes(recEntry.slot) === true) {
          confirmations.push({ target: { scope, region_id: regionId, id }, leaf: 'slot' });
        }
        if (presentation && recEntry.variant !== undefined && choice?.variants?.includes(recEntry.variant) === true) {
          confirmations.push({ target: { scope, region_id: regionId, id }, leaf: 'entry_variant' });
        }
        push({
          key: regionId + ':' + id + ':binding', regionId, entryId: id, leaf: 'binding', confirmations,
          currentValue: undefined, recommendedValue: baseVisibility ?? recVisibility ?? '',
          overwritesUserOverride: false,
        });
        continue;
      }

      recApplicableOrder.push(id);
      if (visibilityAllowed && recVisibility !== current.visibility &&
        !overallHasEntryOverride(ancestorOverrides, id, 'visibility')) {
        push({
          key: regionId + ':' + id + ':visibility', regionId, entryId: id, leaf: 'visibility',
          confirmations: [{ target: { scope, region_id: regionId, id }, leaf: 'visibility' }],
          currentValue: current.visibility, recommendedValue: recVisibility!,
          overwritesUserOverride: overallHasEntryOverride(exactOverrides, id, 'visibility'),
        });
      }
      if (presentation && recEntry.slot !== undefined && choice?.slots?.includes(recEntry.slot) === true &&
        recEntry.slot !== current.slot && !overallHasEntryOverride(ancestorOverrides, id, 'slot')) {
        push({
          key: regionId + ':' + id + ':slot', regionId, entryId: id, leaf: 'slot',
          confirmations: [{ target: { scope, region_id: regionId, id }, leaf: 'slot' }],
          currentValue: current.slot, recommendedValue: recEntry.slot,
          overwritesUserOverride: overallHasEntryOverride(exactOverrides, id, 'slot'),
        });
      }
      if (presentation && recEntry.variant !== undefined && choice?.variants?.includes(recEntry.variant) === true &&
        recEntry.variant !== current.variant && !overallHasEntryOverride(ancestorOverrides, id, 'entry_variant')) {
        push({
          key: regionId + ':' + id + ':entry_variant', regionId, entryId: id, leaf: 'entry_variant',
          confirmations: [{ target: { scope, region_id: regionId, id }, leaf: 'entry_variant' }],
          currentValue: current.variant, recommendedValue: recEntry.variant,
          overwritesUserOverride: overallHasEntryOverride(exactOverrides, id, 'entry_variant'),
        });
      }
    }

    const applicable = new Set(recApplicableOrder);
    const currentCommon = effective.order.filter((id: UIPlacementID) => applicable.has(id) && currentEntries.has(id));
    if (currentCommon.length > 1) {
      const baseEntryIds: UIPlacementID[] = [];
      for (const bucket of baseLayers) {
        for (const entry of Array.isArray(bucket.entries) ? bucket.entries : []) {
          if (entry?.id && !baseEntryIds.includes(entry.id)) baseEntryIds.push(entry.id);
        }
      }
      const initialBaselineOrder = overallAcceptedOrder(baseEntryIds, baseLayers);
      const exactOrder = exactOverrides.length > 0 ? exactOverrides[exactOverrides.length - 1].order ?? [] : [];
      const orderIds = planOverallOrderConfirmations({
        currentCommon, recApplicableOrder, recOrder, initialBaselineOrder,
        ancestorOverrides, initialExactOrder: exactOrder,
        isAncestorLocked: (id: UIPlacementID): boolean => overallHasOrderOverride(ancestorOverrides, id),
      });
      for (const id of orderIds) {
        const currentPosition = currentCommon.indexOf(id), recPosition = recApplicableOrder.indexOf(id);
        if (currentPosition < 0 || recPosition < 0) continue;
        push({
          key: regionId + ':' + id + ':order', regionId, entryId: id, leaf: 'order',
          confirmations: [{ target: { scope, region_id: regionId, id }, leaf: 'order' }],
          currentValue: String(currentPosition + 1), recommendedValue: String(recPosition + 1),
          overwritesUserOverride: overallHasOrderOverride(exactOverrides, id),
        });
      }
    }

    if (recommended.limit !== undefined && effective.limit !== recommended.limit &&
      !ancestorOverrides.some((bucket: UIPlacementBucket) => bucket.limit !== undefined)) {
      push({
        key: regionId + '::limit', regionId, leaf: 'limit',
        confirmations: [{ target: { scope, region_id: regionId }, leaf: 'limit' }],
        currentValue: effective.limit !== undefined ? String(effective.limit) : undefined,
        recommendedValue: String(recommended.limit),
        overwritesUserOverride: exactOverrides.some((bucket: UIPlacementBucket) => bucket.limit !== undefined),
      });
    }

    if (recommended.variant !== undefined && effective.variant !== recommended.variant &&
      (region.variants.includes(recommended.variant) ||
        (read.recommendation.variant_choices ?? []).some((choice: UIPlacementVariantChoices) =>
          choice.region_id === regionId && scopes.includes(choice.scope) && choice.variants.includes(recommended.variant!))) &&
      !ancestorOverrides.some((bucket: UIPlacementBucket) => bucket.variant !== undefined)) {
      push({
        key: regionId + '::variant', regionId, leaf: 'variant',
        confirmations: [{ target: { scope, region_id: regionId }, leaf: 'variant' }],
        currentValue: effective.variant, recommendedValue: recommended.variant,
        overwritesUserOverride: exactOverrides.some((bucket: UIPlacementBucket) => bucket.variant !== undefined),
      });
    }

    const indentChoice = (read.recommendation.indent_choices ?? []).find((choice: UIPlacementIndentChoices) =>
      choice.scope === scope && choice.region_id === regionId);
    if (indentChoice) {
      const recHeading = recommended.indent?.heading_units ?? indentChoice.default_heading_units;
      const recRow = recommended.indent?.row_units ?? indentChoice.default_row_units;
      const recAnchor = recommended.indent?.anchor ?? indentChoice.default_anchor;
      const currentHeading = effective.indent?.heading_units ?? indentChoice.default_heading_units;
      const currentRow = effective.indent?.row_units ?? indentChoice.default_row_units;
      const currentAnchor = effective.indent?.anchor ?? indentChoice.default_anchor;
      const allowed = recHeading >= indentChoice.min_heading_units && recHeading <= indentChoice.max_heading_units &&
        recRow >= indentChoice.min_row_units && recRow <= indentChoice.max_row_units &&
        indentChoice.anchors.includes(recAnchor);
      const currentValue = currentHeading + ':' + currentRow + ':' + currentAnchor;
      const recommendedValue = recHeading + ':' + recRow + ':' + recAnchor;
      if (allowed && currentValue !== recommendedValue &&
        !ancestorOverrides.some((bucket: UIPlacementBucket) => overallHasIndentOverride(bucket.indent))) {
        push({
          key: regionId + '::indent', regionId, leaf: 'indent',
          confirmations: [{ target: { scope, region_id: regionId }, leaf: 'indent' }],
          currentValue, recommendedValue,
          overwritesUserOverride: exactOverrides.some((bucket: UIPlacementBucket) => overallHasIndentOverride(bucket.indent)),
        });
      }
    }
  }

  const groups: HarmonyOverallAdoptionRegion[] = [];
  for (const region of regions) {
    const regionChanges = changes.filter((change: HarmonyOverallAdoptionChange) => change.regionId === region.id);
    if (regionChanges.length === 0) continue;
    groups.push({
      regionId: region.id, changes: regionChanges,
      safeCount: regionChanges.filter((change: HarmonyOverallAdoptionChange) => !change.overwritesUserOverride).length,
      overrideCount: regionChanges.filter((change: HarmonyOverallAdoptionChange) => change.overwritesUserOverride).length,
    });
  }
  const safeCount = changes.filter((change: HarmonyOverallAdoptionChange) => !change.overwritesUserOverride).length;
  return {
    available: true, noop: changes.length === 0, scope, revision: read.layout.revision,
    recommendationDigest: read.recommendation.digest, owner: read.layout.owner,
    changes, regions: groups, safeCount, overrideCount: changes.length - safeCount,
  };
}

export function overallDefaultSelectedKeys(plan: HarmonyOverallAdoptionPlan): Set<string> {
  const keys = new Set<string>();
  for (const change of plan.changes) if (change.defaultSelected) keys.add(change.key);
  return keys;
}

/**
 * Build the one atomic adoption patch. All selected confirmations share the previewed revision and digest. For an
 * explicitly selected exact-scope override, a same-target clear_override follows the adoption so the recommended
 * baseline is not shadowed on Hubs whose adoption does not already consume the override. The whole batch therefore
 * remains under one server protected-undo checkpoint. Returns undefined for an empty selection or a batch over the
 * server caps; callers must ask the user to narrow the selection rather than silently dropping leaves.
 */
export function buildOverallAdoptionPatch(plan: HarmonyOverallAdoptionPlan,
  selectedKeys: Set<string>): UIPlacementPatch | undefined {
  if (!plan.available || !plan.owner || selectedKeys.size === 0) return undefined;
  const confirmed: UIPlacementConfirmation[] = [];
  const clears: UIPlacementOp[] = [];
  for (const change of plan.changes) {
    if (!selectedKeys.has(change.key)) continue;
    for (const confirmation of change.confirmations) confirmed.push(confirmation);
    if (change.overwritesUserOverride && change.leaf !== 'binding' && change.confirmations.length > 0) {
      clears.push({ op: 'clear_override', target: change.confirmations[0].target, leaf: change.leaf });
    }
  }
  if (confirmed.length === 0 || confirmed.length > OVERALL_ADOPTION_MAX_CONFIRMATIONS ||
    clears.length + 1 > OVERALL_ADOPTION_MAX_OPERATIONS) return undefined;
  const adopt: UIPlacementAdoptRecommendation = {
    op: 'adopt_recommendation', revision: plan.revision,
    recommendation_digest: plan.recommendationDigest, confirmed,
  };
  return { owner: plan.owner, revision: plan.revision, operations: [adopt, ...clears] };
}

/** Dismissal is scoped to the Hub owner, window class and exact recommendation digest. */
export function overallRecommendationDismissKey(scopeKey: string, formFactor: UIPlacementFormFactor,
  digest: string): string {
  return JSON.stringify([scopeKey, formFactor, digest]);
}

export function isOverallRecommendationDismissed(dismissedKeys: readonly string[], key: string): boolean {
  return dismissedKeys.includes(key);
}
