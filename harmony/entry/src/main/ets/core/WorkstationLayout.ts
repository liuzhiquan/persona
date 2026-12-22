/**
 * Pure-TS workstation layout engine for interactive 3-pane split resizing,
 * per-posture width persistence, snap detents, double-tap maximize/restore,
 * and wide-pane Code detach/swap on tri-fold & tablet postures.
 *
 * Zero ArkUI dependencies so host `node --test` suites can verify every bound,
 * detent crossing, and serialization case deterministically.
 */

import { NARROW_STACK_MAX_WIDTH_VP } from './FoldPosture.ts';
import type { FoldPostureKind, FoldWidthClass } from './FoldPosture.ts';

export const WORKSTATION_LAYOUT_STORAGE_KEY: string = 'workstation.layout';

export const INSPECTOR_DETENT_COMPACT: number = 260;
export const INSPECTOR_DETENT_BALANCED: number = 320;
export const INSPECTOR_DETENT_CODE: number = 440;
export const INSPECTOR_DETENTS: readonly number[] = [
  INSPECTOR_DETENT_COMPACT,
  INSPECTOR_DETENT_BALANCED,
  INSPECTOR_DETENT_CODE
];

export const INSPECTOR_MIN_WIDTH_VP: number = 240;
export const INSPECTOR_MAX_WIDTH_VP: number = 640;
export const INSPECTOR_DEFAULT_CHAT_MIN_VP: number = 320;
export const INSPECTOR_SNAP_THRESHOLD_VP: number = 18;
export const INSPECTOR_SPLITTER_HIT_VP: number = 16;

export const MASTER_DETENT_COMPACT: number = 244;
export const MASTER_DETENT_BALANCED: number = 288;
export const MASTER_DETENT_WIDE: number = 340;
export const MASTER_DETENTS: readonly number[] = [
  MASTER_DETENT_COMPACT,
  MASTER_DETENT_BALANCED,
  MASTER_DETENT_WIDE
];
export const MASTER_MIN_WIDTH_VP: number = 220;
export const MASTER_MAX_WIDTH_VP: number = 420;
export const MASTER_SNAP_THRESHOLD_VP: number = 18;
export const INSPECTOR_TAB_COUNT: number = 3;
export const INSPECTOR_TAB_MAX: number = INSPECTOR_TAB_COUNT - 1;

export type InspectorDetentKind = 'compact' | 'balanced' | 'code_focus' | 'custom';

export interface WorkstationLayoutBounds {
  readonly minWidth: number;
  readonly maxWidth: number;
}

// Ratios are integer millionths of the measured window. Keep the v2 vp values
// as fallbacks for old clients and for preferences saved before measurement.
const RATIO_UNIT: number = 1000000;

export interface WorkstationLayoutState {
  readonly inspectorRatios: Record<string, number>;
  readonly masterRatios: Record<string, number>;
  readonly widthsByPosture: Record<string, number>;
  readonly maximizedByPosture: Record<string, boolean>;
  readonly restoreWidthsByPosture: Record<string, number>;
  readonly codeDetached: boolean;
  readonly masterWidthsByPosture: Record<string, number>;
  readonly inspectorTabByPosture: Record<string, number>;
  readonly inspectorOpenByPosture: Record<string, boolean>;
}

interface WorkstationLayoutOverrides {
  inspectorRatios?: Record<string, number>;
  masterRatios?: Record<string, number>;
  widthsByPosture?: Record<string, number>;
  maximizedByPosture?: Record<string, boolean>;
  restoreWidthsByPosture?: Record<string, number>;
  codeDetached?: boolean;
  masterWidthsByPosture?: Record<string, number>;
  inspectorTabByPosture?: Record<string, number>;
  inspectorOpenByPosture?: Record<string, boolean>;
}

export type TriFoldPanelMode = 'trifold_single' | 'trifold_dual' | 'trifold_triple';

export function triFoldPanelMode(posture: FoldPostureKind, widthVp: number): TriFoldPanelMode {
  if (!Number.isFinite(widthVp) || widthVp < NARROW_STACK_MAX_WIDTH_VP || posture === 'cover' || posture === 'straight') {
    return 'trifold_single';
  }
  const triple = posture === 'trifold_angled' || posture === 'trifold_unfolded';
  return triple && widthVp >= 820 ? 'trifold_triple' : 'trifold_dual';
}

export interface ThreePaneBudgetInput {
  readonly posture?: FoldPostureKind;
  readonly fontScale?: number;
  readonly windowWidthVp: number;
  readonly railWidthVp: number;
  readonly preferredMasterWidthVp: number;
  readonly masterMinVp: number;
  readonly masterMaxVp: number;
  readonly detailMinVp: number;
  readonly preferredInspectorWidthVp: number;
  readonly inspectorMinVp?: number;
  readonly inspectorMaxVp?: number;
  readonly wantsInspector: boolean;
  readonly supportsInspector: boolean;
  /** True ONLY when the user explicitly collapsed the sidebar (never feed auto-collapsed output back here). */
  readonly userCollapsed: boolean;
}

export interface ThreePaneBudget {
  readonly masterWidth: number;
  readonly detailWidth: number;
  readonly inspectorWidth: number;
  readonly collapsedRail: boolean;
  readonly showInspector: boolean;
}

export interface InspectorMaximizeResult {
  readonly state: WorkstationLayoutState;
  readonly width: number;
  readonly maximized: boolean;
}

const VALID_POSTURES: readonly FoldPostureKind[] = [
  'straight',
  'cover',
  'dual_unfolded',
  'book_half_open',
  'trifold_angled',
  'trifold_unfolded',
  'hover_tabletop'
];

export function createDefaultWorkstationLayout(): WorkstationLayoutState {
  return {
    inspectorRatios: {},
    masterRatios: {},
    widthsByPosture: {},
    maximizedByPosture: {},
    restoreWidthsByPosture: {},
    codeDetached: false,
    masterWidthsByPosture: {},
    inspectorTabByPosture: {},
    inspectorOpenByPosture: {}
  };
}

// Stores caller-supplied freshly cloned override maps without mutating prior state.
function withUpdatedState(
  state: WorkstationLayoutState,
  overrides: WorkstationLayoutOverrides
): WorkstationLayoutState {
  return {
    inspectorRatios: overrides.inspectorRatios || state.inspectorRatios,
    masterRatios: overrides.masterRatios || state.masterRatios,
    widthsByPosture: overrides.widthsByPosture || cloneNumberRecord(state.widthsByPosture || {}),
    maximizedByPosture: overrides.maximizedByPosture || cloneBooleanRecord(state.maximizedByPosture || {}),
    restoreWidthsByPosture: overrides.restoreWidthsByPosture || cloneNumberRecord(state.restoreWidthsByPosture || {}),
    codeDetached: overrides.codeDetached !== undefined ? overrides.codeDetached : state.codeDetached,
    masterWidthsByPosture: overrides.masterWidthsByPosture || cloneNumberRecord(state.masterWidthsByPosture || {}),
    inspectorTabByPosture: overrides.inspectorTabByPosture || cloneNumberRecord(state.inspectorTabByPosture || {}),
    inspectorOpenByPosture: overrides.inspectorOpenByPosture || cloneBooleanRecord(state.inspectorOpenByPosture || {})
  };
}

function hasOwn(obj: Object, key: string): boolean {
  return Object.keys(obj).includes(key);
}

interface MasterBounds {
  readonly min: number;
  readonly max: number;
}

function normalizeMasterBounds(minVp: number, maxVp: number): MasterBounds {
  const min = Number.isFinite(minVp) && minVp > 0 ? Math.ceil(minVp) : MASTER_MIN_WIDTH_VP;
  const max = Number.isFinite(maxVp) && maxVp >= min ? Math.round(maxVp) : Math.max(min, MASTER_MAX_WIDTH_VP);
  return { min, max };
}

function cloneNumberRecord(source: Record<string, number>): Record<string, number> {
  const out: Record<string, number> = {};
  for (const key of Object.keys(source)) {
    if (key !== '__proto__') out[key] = source[key];
  }
  return out;
}

function cloneBooleanRecord(source: Record<string, boolean>): Record<string, boolean> {
  const out: Record<string, boolean> = {};
  for (const key of Object.keys(source)) {
    if (key !== '__proto__') out[key] = source[key];
  }
  return out;
}

/**
 * Computes safe minimum and maximum inspector widths for the current window and master column
 * so the primary chat pane never starves below `detailMinVp`.
 */
export function computeInspectorWidthBounds(
  windowWidthVp: number,
  masterWidthVp: number,
  detailMinVp: number = INSPECTOR_DEFAULT_CHAT_MIN_VP
): WorkstationLayoutBounds {
  const safeDetailMin = Number.isFinite(detailMinVp) && detailMinVp > 0
    ? Math.round(detailMinVp)
    : INSPECTOR_DEFAULT_CHAT_MIN_VP;
  const safeMaster = Number.isFinite(masterWidthVp) && masterWidthVp >= 0
    ? Math.round(masterWidthVp)
    : 0;
  if (!Number.isFinite(windowWidthVp) || windowWidthVp <= 0) {
    return {
      minWidth: INSPECTOR_MIN_WIDTH_VP,
      maxWidth: INSPECTOR_DETENT_CODE
    };
  }
  const availableForInspector = Math.floor(windowWidthVp - safeMaster - safeDetailMin);
  const clampedAvailable = Math.max(0, availableForInspector);
  const hardMax = Math.min(INSPECTOR_MAX_WIDTH_VP, clampedAvailable);
  const minWidth = Math.min(INSPECTOR_MIN_WIDTH_VP, hardMax);
  return {
    minWidth: minWidth,
    maxWidth: hardMax
  };
}

/**
 * Clamps a candidate inspector width into safe window-aware bounds.
 */
export function clampInspectorWidth(
  candidateVp: number,
  windowWidthVp: number,
  masterWidthVp: number,
  detailMinVp: number = INSPECTOR_DEFAULT_CHAT_MIN_VP
): number {
  const bounds = computeInspectorWidthBounds(windowWidthVp, masterWidthVp, detailMinVp);
  const safeCandidate = Number.isFinite(candidateVp) ? Math.round(candidateVp) : bounds.minWidth;
  return Math.max(bounds.minWidth, Math.min(bounds.maxWidth, safeCandidate));
}

/**
 * Returns the nearest snap detent (`260`, `320`, `440`) within `thresholdVp`, or `null`.
 */
export function findNearestInspectorDetent(
  widthVp: number,
  thresholdVp: number = INSPECTOR_SNAP_THRESHOLD_VP
): number | null {
  if (!Number.isFinite(widthVp)) return null;
  const threshold = Number.isFinite(thresholdVp) && thresholdVp >= 0 ? thresholdVp : INSPECTOR_SNAP_THRESHOLD_VP;
  let nearest: number | null = null;
  let bestDist = threshold + 1;
  for (const detent of INSPECTOR_DETENTS) {
    const dist = Math.abs(widthVp - detent);
    if (dist <= threshold && dist < bestDist) {
      bestDist = dist;
      nearest = detent;
    }
  }
  return nearest;
}

/**
 * Detects whether a continuous drag crossed a snap detent boundary (`260`, `320`, `440`)
 * inside the active bounds so the splitter can trigger `Haptics.tick()`.
 */
export function detectCrossedInspectorDetent(
  previousVp: number,
  nextVp: number,
  bounds?: WorkstationLayoutBounds
): number | null {
  if (!Number.isFinite(previousVp) || !Number.isFinite(nextVp) || previousVp === nextVp) {
    return null;
  }
  const low = Math.min(previousVp, nextVp);
  const high = Math.max(previousVp, nextVp);
  for (const detent of INSPECTOR_DETENTS) {
    if (bounds && (detent < bounds.minWidth || detent > bounds.maxWidth)) {
      continue;
    }
    const crossedUp = previousVp < detent && nextVp >= detent;
    const crossedDown = previousVp > detent && nextVp <= detent;
    if (crossedUp || crossedDown || (low < detent && high > detent)) {
      return detent;
    }
  }
  return null;
}

/**
 * Clamps and snaps the inspector width when the user releases the drag splitter.
 */
export function snapInspectorWidthOnRelease(
  widthVp: number,
  windowWidthVp: number,
  masterWidthVp: number,
  detailMinVp: number = INSPECTOR_DEFAULT_CHAT_MIN_VP,
  thresholdVp: number = INSPECTOR_SNAP_THRESHOLD_VP
): number {
  const bounds = computeInspectorWidthBounds(windowWidthVp, masterWidthVp, detailMinVp);
  const clamped = clampInspectorWidth(widthVp, windowWidthVp, masterWidthVp, detailMinVp);
  const detent = findNearestInspectorDetent(clamped, thresholdVp);
  if (detent !== null && detent >= bounds.minWidth && detent <= bounds.maxWidth) {
    return detent;
  }
  return clamped;
}

export function classifyInspectorDetent(widthVp: number): InspectorDetentKind {
  if (Math.abs(widthVp - INSPECTOR_DETENT_COMPACT) <= 6) return 'compact';
  if (Math.abs(widthVp - INSPECTOR_DETENT_BALANCED) <= 6) return 'balanced';
  if (Math.abs(widthVp - INSPECTOR_DETENT_CODE) <= 6) return 'code_focus';
  return 'custom';
}

export function isInspectorMaximizedForPosture(
  state: WorkstationLayoutState,
  posture: FoldPostureKind
): boolean {
  return state.maximizedByPosture[posture] === true;
}

function scaledPreference(ratios: Record<string, number>, posture: FoldPostureKind, windowVp: number, fallback: number): number {
  const ratio = ratios[posture];
  if (!Number.isFinite(windowVp) || windowVp <= 0 || !Number.isInteger(ratio) || ratio <= 0 || ratio >= RATIO_UNIT) return fallback;
  return Math.round(Math.floor(windowVp) * (ratio / RATIO_UNIT));
}

function updatedRatios(previous: Record<string, number>, posture: FoldPostureKind, width: number, windowVp: number): Record<string, number> {
  const next: Record<string, number> = {};
  for (const key of Object.keys(previous)) {
    if (key !== '__proto__' && key !== posture) next[key] = previous[key];
  }
  if (Number.isFinite(windowVp) && Math.floor(windowVp) > width && isValidPostureKey(posture)) {
    next[posture] = Math.round(width / Math.floor(windowVp) * RATIO_UNIT);
  }
  return next;
}

/**
 * Resolves the effective inspector width for the current posture, clamped dynamically
 * to the live window and master column widths.
 */
export function resolvePreferredInspectorWidth(
  state: WorkstationLayoutState,
  posture: FoldPostureKind,
  fallbackWidthVp: number,
  windowWidthVp: number = 0
): number {
  if (isInspectorMaximizedForPosture(state, posture)) {
    return INSPECTOR_MAX_WIDTH_VP;
  }
  const map = state.widthsByPosture;
  const saved = hasOwn(map, posture) ? map[posture] : undefined;
  const vp = saved !== undefined && Number.isFinite(saved) && saved > 0 ? saved : fallbackWidthVp;
  return scaledPreference(state.inspectorRatios, posture, windowWidthVp, vp);
}

export function resolveInspectorWidth(
  state: WorkstationLayoutState,
  posture: FoldPostureKind,
  fallbackWidthVp: number,
  windowWidthVp: number,
  masterWidthVp: number,
  detailMinVp: number = INSPECTOR_DEFAULT_CHAT_MIN_VP
): number {
  const bounds = computeInspectorWidthBounds(windowWidthVp, masterWidthVp, detailMinVp);
  if (state.maximizedByPosture[posture] === true) {
    return bounds.maxWidth;
  }
  const preferred = resolvePreferredInspectorWidth(state, posture, fallbackWidthVp, windowWidthVp);
  return clampInspectorWidth(preferred, windowWidthVp, masterWidthVp, detailMinVp);
}

/**
 * A splitter release commits an explicit width, not a maximize command.
 */
export function applyInspectorDragWidth(
  state: WorkstationLayoutState,
  posture: FoldPostureKind,
  widthVp: number,
  windowWidthVp: number,
  masterWidthVp: number,
  detailMinVp: number = INSPECTOR_DEFAULT_CHAT_MIN_VP,
  rememberMaster: boolean = false
): WorkstationLayoutState {
  if (!isValidPostureKey(posture) || !Number.isFinite(widthVp) || !Number.isFinite(windowWidthVp) || windowWidthVp <= 0) return state;
  const clamped = clampInspectorWidth(widthVp, windowWidthVp, masterWidthVp, detailMinVp);
  if (clamped < INSPECTOR_MIN_WIDTH_VP) return state;
  const widths = cloneNumberRecord(state.widthsByPosture);
  const maximized = cloneBooleanRecord(state.maximizedByPosture);
  const ratios = updatedRatios(state.inspectorRatios, posture, clamped, windowWidthVp);
  widths[posture] = clamped;
  maximized[posture] = false;
  const resized = withUpdatedState(state, { widthsByPosture: widths, maximizedByPosture: maximized, inspectorRatios: ratios });
  // The inspector splitter is also a commit point for the expanded master.
  // Never learn a rail, an auto-shrunk pane or a new ratio on every fold.
  if (!rememberMaster || masterWidthVp < MASTER_MIN_WIDTH_VP || masterWidthVp > MASTER_MAX_WIDTH_VP ||
    state.masterRatios[posture]) return resized;
  return applyMasterDragWidth(resized, posture, masterWidthVp, MASTER_MIN_WIDTH_VP, MASTER_MAX_WIDTH_VP, windowWidthVp);
}

/**
 * Double-tap handler on the splitter handle: toggles between maximized Code/Diff Focus width
 * and the previous restored width for the active `FoldPostureKind`.
 */
export function toggleInspectorMaximize(
  state: WorkstationLayoutState,
  posture: FoldPostureKind,
  currentWidthVp: number,
  windowWidthVp: number,
  masterWidthVp: number,
  detailMinVp: number = INSPECTOR_DEFAULT_CHAT_MIN_VP
): InspectorMaximizeResult {
  const bounds = computeInspectorWidthBounds(windowWidthVp, masterWidthVp, detailMinVp);
  const widths = cloneNumberRecord(state.widthsByPosture);
  const maximized = cloneBooleanRecord(state.maximizedByPosture);
  const restores = cloneNumberRecord(state.restoreWidthsByPosture);

  const currentlyMax = state.maximizedByPosture[posture] === true;

  if (currentlyMax) {
    const savedRestore = restores[posture];
    const targetRestore = typeof savedRestore === 'number' && Number.isFinite(savedRestore) && savedRestore > 0
      ? savedRestore
      : INSPECTOR_DETENT_BALANCED;
    const preferred = scaledPreference(state.inspectorRatios, posture, windowWidthVp, targetRestore);
    const restoredWidth = clampInspectorWidth(preferred, windowWidthVp, masterWidthVp, detailMinVp);
    widths[posture] = restoredWidth;
    maximized[posture] = false;
    return {
      state: withUpdatedState(state, { widthsByPosture: widths, maximizedByPosture: maximized, restoreWidthsByPosture: restores }),
      width: restoredWidth,
      maximized: false
    };
  }

  const remembered = clampInspectorWidth(currentWidthVp, windowWidthVp, masterWidthVp, detailMinVp);
  restores[posture] = remembered >= bounds.maxWidth - 4 ? INSPECTOR_DETENT_BALANCED : remembered;
  const maxTarget = bounds.maxWidth;
  widths[posture] = maxTarget;
  maximized[posture] = true;
  return {
    state: withUpdatedState(state, { widthsByPosture: widths, maximizedByPosture: maximized, restoreWidthsByPosture: restores }),
    width: maxTarget,
    maximized: true
  };
}

/**
 * Code pane detach/swap is offered on tri-fold unfolded and XL tablet workstations
 * where a wide bottom/primary split can comfortably display diffs, files, and terminal.
 */
export function canDetachCodePane(
  posture: FoldPostureKind,
  widthClass: FoldWidthClass,
  windowWidthVp: number
): boolean {
  if (posture === 'trifold_unfolded') return true;
  if (widthClass === 'xl') return true;
  return Number.isFinite(windowWidthVp) && windowWidthVp >= 960 && posture !== 'cover' && posture !== 'straight';
}

export function toggleCodeDetached(
  state: WorkstationLayoutState,
  allowed: boolean
): WorkstationLayoutState {
  const nextDetached = allowed ? !state.codeDetached : false;
  return withUpdatedState(state, { codeDetached: nextDetached });
}

export function setCodeDetached(
  state: WorkstationLayoutState,
  detached: boolean
): WorkstationLayoutState {
  return withUpdatedState(state, { codeDetached: detached });
}

/**
 * Pure master-width clamping helper prepared for a future custom master splitter
 * (HarmonyOS API 26 `Navigation` drag bar does not expose a width-change callback).
 */
export function clampMasterWidth(candidateVp: number, minVp: number = MASTER_MIN_WIDTH_VP, maxVp: number = MASTER_MAX_WIDTH_VP): number {
  const bounds = normalizeMasterBounds(minVp, maxVp);
  const safeCandidate = Number.isFinite(candidateVp) ? Math.round(candidateVp) : bounds.min;
  return Math.max(bounds.min, Math.min(bounds.max, safeCandidate));
}

export function snapMasterWidthOnRelease(
  widthVp: number,
  minVp: number = MASTER_MIN_WIDTH_VP,
  maxVp: number = MASTER_MAX_WIDTH_VP,
  thresholdVp: number = MASTER_SNAP_THRESHOLD_VP
): number {
  const bounds = normalizeMasterBounds(minVp, maxVp);
  const clamped = clampMasterWidth(widthVp, bounds.min, bounds.max);
  const threshold = Number.isFinite(thresholdVp) && thresholdVp >= 0 ? thresholdVp : MASTER_SNAP_THRESHOLD_VP;
  let best = clamped;
  let bestDist = threshold + 1;
  for (const detent of MASTER_DETENTS) {
    if (detent < bounds.min || detent > bounds.max) continue;
    const dist = Math.abs(clamped - detent);
    if (dist <= threshold && dist < bestDist) {
      bestDist = dist;
      best = detent;
    }
  }
  return best;
}

export function resolvePreferredMasterWidth(
  state: WorkstationLayoutState,
  posture: FoldPostureKind,
  fallbackWidthVp: number,
  windowWidthVp: number = 0
): number {
  const map = state.masterWidthsByPosture;
  const saved = hasOwn(map, posture) ? map[posture] : undefined;
  const vp = saved !== undefined && Number.isFinite(saved) && saved > 0 ? saved : fallbackWidthVp;
  return scaledPreference(state.masterRatios, posture, windowWidthVp, vp);
}

export function resolveMasterWidth(
  state: WorkstationLayoutState,
  posture: FoldPostureKind,
  fallbackWidthVp: number,
  minVp: number = MASTER_MIN_WIDTH_VP,
  maxVp: number = MASTER_MAX_WIDTH_VP
): number {
  return clampMasterWidth(resolvePreferredMasterWidth(state, posture, fallbackWidthVp), minVp, maxVp);
}

export function applyMasterDragWidth(
  state: WorkstationLayoutState,
  posture: FoldPostureKind,
  widthVp: number,
  minVp: number = MASTER_MIN_WIDTH_VP,
  maxVp: number = MASTER_MAX_WIDTH_VP,
  windowWidthVp: number = 0
): WorkstationLayoutState {
  if (!Number.isFinite(widthVp) || !isValidPostureKey(posture)) return state;
  const next = cloneNumberRecord(state.masterWidthsByPosture || {});
  next[posture] = clampMasterWidth(widthVp, minVp, maxVp);
  const ratios = updatedRatios(state.masterRatios, posture, next[posture], windowWidthVp);
  return withUpdatedState(state, { masterWidthsByPosture: next, masterRatios: ratios });
}

export function resolveInspectorTabForPosture(
  state: WorkstationLayoutState,
  posture: FoldPostureKind,
  fallbackTab: number = 0
): number {
  const map = state.inspectorTabByPosture || {};
  const raw = hasOwn(map, posture) ? map[posture] : undefined;
  if (typeof raw === 'number' && Number.isInteger(raw) && raw >= 0 && raw <= INSPECTOR_TAB_MAX) {
    return raw;
  }
  return Number.isFinite(fallbackTab) ? Math.max(0, Math.min(INSPECTOR_TAB_MAX, Math.floor(fallbackTab))) : 0;
}

export function applyInspectorTabForPosture(
  state: WorkstationLayoutState,
  posture: FoldPostureKind,
  tab: number
): WorkstationLayoutState {
  const clamped = Number.isFinite(tab) ? Math.max(0, Math.min(INSPECTOR_TAB_MAX, Math.floor(tab))) : 0;
  const next = cloneNumberRecord(state.inspectorTabByPosture || {});
  next[posture] = clamped;
  return withUpdatedState(state, { inspectorTabByPosture: next });
}

export function hasSavedInspectorOpenForPosture(
  state: WorkstationLayoutState,
  posture: FoldPostureKind
): boolean {
  const map = state.inspectorOpenByPosture || {};
  return hasOwn(map, posture) && typeof map[posture] === 'boolean';
}

export function resolveInspectorOpenForPosture(
  state: WorkstationLayoutState,
  posture: FoldPostureKind,
  defaultOpen: boolean
): boolean {
  const map = state.inspectorOpenByPosture || {};
  if (hasOwn(map, posture) && typeof map[posture] === 'boolean') {
    return map[posture];
  }
  return defaultOpen;
}

export function applyInspectorOpenForPosture(
  state: WorkstationLayoutState,
  posture: FoldPostureKind,
  open: boolean
): WorkstationLayoutState {
  const next = cloneBooleanRecord(state.inspectorOpenByPosture || {});
  next[posture] = open === true;
  return withUpdatedState(state, { inspectorOpenByPosture: next });
}

/**
 * Solves the 3-pane width budget (`master + detail + inspector <= windowWidthVp`) while strictly
 * protecting `detailWidth >= detailMinVp` whenever `windowWidthVp >= rail + detailMinVp`.
 *
 * Adaptive budgets shrink side panes to readable floors before using a rail.
 * Legacy priority when no scale or posture is supplied:
 * 1. Expanded master (unless `userCollapsed`) + preferred inspector
 * 2. Collapsed rail + preferred inspector
 * 3. Collapsed rail + reduced inspector within `[inspectorMinVp, preferredInspectorWidthVp]`
 * 4. Hidden inspector (`inspectorWidth: 0, showInspector: false`)
 *
 * An unmeasured foldable has zero content width. Legacy callers retain placeholder widths.
 */
export function solveThreePaneBudget(input: ThreePaneBudgetInput): ThreePaneBudget {
  const winW = Number.isFinite(input.windowWidthVp) ? Math.max(0, Math.floor(input.windowWidthVp)) : 0;
  const mode = input.posture ? triFoldPanelMode(input.posture, winW) : undefined;
  if (mode === 'trifold_single') {
    return { masterWidth: 0, detailWidth: winW, inspectorWidth: 0, collapsedRail: false, showInspector: false };
  }
  // Only the text-bearing part of each pane grows. Never shrink below the
  // platform floor at small scales, or feed a temporary rail back as a preference.
  const scale = input.fontScale !== undefined && Number.isFinite(input.fontScale) ? Math.min(2, Math.max(1, input.fontScale)) : 1;
  const growth = scale - 1;
  const railW = Number.isFinite(input.railWidthVp) && input.railWidthVp > 0 ? Math.round(input.railWidthVp) : 64;
  const detailBase = Number.isFinite(input.detailMinVp) && input.detailMinVp > 0
    ? Math.round(input.detailMinVp)
    : INSPECTOR_DEFAULT_CHAT_MIN_VP;
  const detailMin = Math.max(detailBase, INSPECTOR_DEFAULT_CHAT_MIN_VP) + Math.ceil(120 * growth);
  const inspBase = Number.isFinite(input.inspectorMinVp) && (input.inspectorMinVp as number) > 0
    ? Math.round(input.inspectorMinVp as number)
    : INSPECTOR_MIN_WIDTH_VP;
  const inspMin = Math.max(inspBase, INSPECTOR_MIN_WIDTH_VP) + Math.ceil(80 * growth);
  const inspMax = input.inspectorMaxVp !== undefined && Number.isFinite(input.inspectorMaxVp)
    ? Math.floor(input.inspectorMaxVp)
    : INSPECTOR_MAX_WIDTH_VP;
  const bounds = normalizeMasterBounds(input.masterMinVp, input.masterMaxVp);
  const masterMin = Math.max(bounds.min, MASTER_MIN_WIDTH_VP) + Math.ceil(64 * growth);
  const desiredMaster = clampMasterWidth(input.preferredMasterWidthVp, masterMin, Math.max(masterMin, bounds.max));
  const desiredInsp = Math.max(inspMin, Math.min(inspMax,
    Number.isFinite(input.preferredInspectorWidthVp) ? Math.round(input.preferredInspectorWidthVp) : INSPECTOR_DETENT_BALANCED));

  if (winW <= 0) {
    return {
      masterWidth: input.userCollapsed ? railW : desiredMaster,
      detailWidth: detailMin,
      inspectorWidth: 0,
      collapsedRail: input.userCollapsed,
      showInspector: false
    };
  }

  const canExpand = !input.userCollapsed && masterMin <= bounds.max;
  const canFitExpandedMaster = canExpand && (winW - desiredMaster >= detailMin);
  // A real tri-fold can yield space from both side panes before folding the
  // master into a rail. A dual posture keeps its opt-in inspector on the rail.
  const adjustable = mode !== undefined || growth > 0;

  const foldingToDual = mode === 'trifold_dual' && (input.posture === 'trifold_unfolded' || input.posture === 'trifold_angled');
  if (!foldingToDual && input.supportsInspector && input.wantsInspector && inspMax >= inspMin) {
    const masterFloor = adjustable ? masterMin : desiredMaster;
    const inspectorFloor = adjustable ? inspMin : desiredInsp;
    if (mode !== 'trifold_dual' && canExpand && winW - detailMin - masterFloor >= inspectorFloor) {
      const inspectorWidth = Math.min(desiredInsp, winW - detailMin - masterFloor);
      const masterWidth = Math.min(desiredMaster, winW - detailMin - inspectorWidth);
      return { masterWidth, detailWidth: winW - masterWidth - inspectorWidth, inspectorWidth, collapsedRail: false, showInspector: true };
    }
    const roomWithRail = winW - railW - detailMin;
    if (roomWithRail >= inspMin) {
      const inspectorWidth = Math.min(desiredInsp, roomWithRail);
      return {
        masterWidth: railW, detailWidth: winW - railW - inspectorWidth, inspectorWidth,
        collapsedRail: true, showInspector: true
      };
    }
  }

  // Hidden inspector (or not requested/supported): never squash expanded master below masterMinVp.
  if (canFitExpandedMaster || (adjustable && canExpand && winW - detailMin >= masterMin)) {
    const masterWidth = Math.min(desiredMaster, winW - detailMin);
    return {
      masterWidth,
      detailWidth: winW - masterWidth,
      inspectorWidth: 0,
      collapsedRail: false,
      showInspector: false
    };
  }
  const safeMaster = Math.min(railW, Math.max(0, winW - detailMin));
  return {
    masterWidth: safeMaster,
    detailWidth: Math.max(0, winW - safeMaster),
    inspectorWidth: 0,
    collapsedRail: true,
    showInspector: false
  };
}

interface StoredWorkstationLayout {
  v: number;
  inspectorRatios: Record<string, number>;
  masterRatios: Record<string, number>;
  widths: Record<string, number>;
  maximized: Record<string, boolean>;
  restores: Record<string, number>;
  codeDetached: boolean;
  masterWidths: Record<string, number>;
  inspectorTabs: Record<string, number>;
  inspectorOpen: Record<string, boolean>;
}

export function serializeWorkstationLayout(state: WorkstationLayoutState): string {
  const stored: StoredWorkstationLayout = {
    v: 2,
    inspectorRatios: state.inspectorRatios,
    masterRatios: state.masterRatios,
    widths: state.widthsByPosture,
    maximized: state.maximizedByPosture,
    restores: state.restoreWidthsByPosture,
    codeDetached: state.codeDetached === true,
    masterWidths: state.masterWidthsByPosture,
    inspectorTabs: state.inspectorTabByPosture,
    inspectorOpen: state.inspectorOpenByPosture
  };
  return JSON.stringify(stored);
}

function isValidPostureKey(key: string): boolean {
  return VALID_POSTURES.includes(key as FoldPostureKind);
}

function parseSanitizedNumberMap(
  raw: Object | undefined,
  minVal: number,
  maxVal: number,
  requireInt: boolean = false
): Record<string, number> {
  const out: Record<string, number> = {};
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return out;
  const rec = raw as Record<string, Object>;
  for (const key of Object.keys(rec)) {
    if (!hasOwn(rec, key) || !isValidPostureKey(key)) continue;
    const rawVal = rec[key];
    if (typeof rawVal !== 'number' || !Number.isFinite(rawVal) || rawVal < minVal || rawVal > maxVal) continue;
    if (requireInt && !Number.isInteger(rawVal)) continue;
    out[key] = Math.round(rawVal);
  }
  return out;
}

function parseSanitizedBoolMap(raw: Object | undefined): Record<string, boolean> {
  const out: Record<string, boolean> = {};
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return out;
  const rec = raw as Record<string, Object>;
  for (const key of Object.keys(rec)) {
    if (!hasOwn(rec, key) || !isValidPostureKey(key)) continue;
    if (typeof rec[key] === 'boolean') {
      out[key] = rec[key] as boolean;
    }
  }
  return out;
}

export interface WorkstationHydrationDirty {
  widths: Record<string, boolean>;
  maximized: Record<string, boolean>;
  restores: Record<string, boolean>;
  masterWidths: Record<string, boolean>;
  inspectorTabs: Record<string, boolean>;
  inspectorOpen: Record<string, boolean>;
  codeDetached: boolean;
}

export function createWorkstationHydrationDirty(): WorkstationHydrationDirty {
  return {
    widths: {},
    maximized: {},
    restores: {},
    masterWidths: {},
    inspectorTabs: {},
    inspectorOpen: {},
    codeDetached: false
  };
}

function hasTrueKey(map: Record<string, boolean>): boolean {
  return Object.keys(map).some((key: string) => map[key] === true);
}

export function hasAnyWorkstationDirty(dirty: WorkstationHydrationDirty): boolean {
  return dirty.codeDetached ||
    hasTrueKey(dirty.widths) ||
    hasTrueKey(dirty.maximized) ||
    hasTrueKey(dirty.restores) ||
    hasTrueKey(dirty.masterWidths) ||
    hasTrueKey(dirty.inspectorTabs) ||
    hasTrueKey(dirty.inspectorOpen);
}

function mergeDirtyNumberMap(
  loaded: Record<string, number>,
  local: Record<string, number>,
  dirty: Record<string, boolean>
): Record<string, number> {
  const out: Record<string, number> = {};
  for (const key of VALID_POSTURES) {
    const source = dirty[key] === true ? local : loaded;
    if (hasOwn(source, key)) out[key] = source[key];
  }
  return out;
}

function mergeDirtyBoolMap(
  loaded: Record<string, boolean>,
  local: Record<string, boolean>,
  dirty: Record<string, boolean>
): Record<string, boolean> {
  const out: Record<string, boolean> = {};
  for (const key of VALID_POSTURES) {
    const source = dirty[key] === true ? local : loaded;
    if (hasOwn(source, key)) out[key] = source[key];
  }
  return out;
}

/**
 * Merges user mutations made prior to async storage hydration on top of the loaded snapshot
 * so newer tab, open, width, maximize, or detach choices are never reverted while unrelated
 * saved posture preferences remain intact.
 */
export function mergeWorkstationLayoutHydration(
  loaded: WorkstationLayoutState,
  local: WorkstationLayoutState,
  dirty: WorkstationHydrationDirty
): WorkstationLayoutState {
  return {
    inspectorRatios: mergeDirtyNumberMap(loaded.inspectorRatios, local.inspectorRatios, dirty.widths),
    masterRatios: mergeDirtyNumberMap(loaded.masterRatios, local.masterRatios, dirty.masterWidths),
    widthsByPosture: mergeDirtyNumberMap(loaded.widthsByPosture, local.widthsByPosture, dirty.widths),
    maximizedByPosture: mergeDirtyBoolMap(loaded.maximizedByPosture, local.maximizedByPosture, dirty.maximized),
    restoreWidthsByPosture: mergeDirtyNumberMap(loaded.restoreWidthsByPosture, local.restoreWidthsByPosture, dirty.restores),
    codeDetached: dirty.codeDetached ? local.codeDetached : loaded.codeDetached,
    masterWidthsByPosture: mergeDirtyNumberMap(loaded.masterWidthsByPosture, local.masterWidthsByPosture, dirty.masterWidths),
    inspectorTabByPosture: mergeDirtyNumberMap(loaded.inspectorTabByPosture, local.inspectorTabByPosture, dirty.inspectorTabs),
    inspectorOpenByPosture: mergeDirtyBoolMap(loaded.inspectorOpenByPosture, local.inspectorOpenByPosture, dirty.inspectorOpen)
  };
}

/**
 * Parses persisted workstation layout JSON (`v: 1`, `v: 2`, or legacy unversioned objects
 * without an own `v` key). Explicit unsupported `v` values fall back to defaults.
 */
export function deserializeWorkstationLayout(raw: string | undefined | null): WorkstationLayoutState {
  if (typeof raw !== 'string' || !raw.trim()) {
    return createDefaultWorkstationLayout();
  }
  try {
    const parsed = JSON.parse(raw) as Record<string, Object>;
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return createDefaultWorkstationLayout();
    }
    if (hasOwn(parsed, 'v') && parsed['v'] !== 1 && parsed['v'] !== 2) {
      return createDefaultWorkstationLayout();
    }
    const widthsRaw = hasOwn(parsed, 'widths') ? parsed['widths'] : undefined;
    const maxRaw = hasOwn(parsed, 'maximized') ? parsed['maximized'] : undefined;
    const restoresRaw = hasOwn(parsed, 'restores') ? parsed['restores'] : undefined;
    const masterRaw = hasOwn(parsed, 'masterWidths') ? parsed['masterWidths'] : undefined;
    const tabsRaw = hasOwn(parsed, 'inspectorTabs') ? parsed['inspectorTabs'] : undefined;
    const openRaw = hasOwn(parsed, 'inspectorOpen') ? parsed['inspectorOpen'] : undefined;
    return {
      inspectorRatios: parseSanitizedNumberMap(parsed['inspectorRatios'], 1, RATIO_UNIT - 1, true),
      masterRatios: parseSanitizedNumberMap(parsed['masterRatios'], 1, RATIO_UNIT - 1, true),
      widthsByPosture: parseSanitizedNumberMap(widthsRaw, INSPECTOR_MIN_WIDTH_VP, INSPECTOR_MAX_WIDTH_VP),
      maximizedByPosture: parseSanitizedBoolMap(maxRaw),
      restoreWidthsByPosture: parseSanitizedNumberMap(restoresRaw, INSPECTOR_MIN_WIDTH_VP, INSPECTOR_MAX_WIDTH_VP),
      codeDetached: hasOwn(parsed, 'codeDetached') && parsed['codeDetached'] === true,
      masterWidthsByPosture: parseSanitizedNumberMap(masterRaw, MASTER_MIN_WIDTH_VP, MASTER_MAX_WIDTH_VP),
      inspectorTabByPosture: parseSanitizedNumberMap(tabsRaw, 0, INSPECTOR_TAB_MAX, true),
      inspectorOpenByPosture: parseSanitizedBoolMap(openRaw)
    };
  } catch (_) {
    return createDefaultWorkstationLayout();
  }
}
