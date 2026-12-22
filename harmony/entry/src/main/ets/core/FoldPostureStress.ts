import { clampHoverCrease, FOLD_DISPLAY_MODE_COORDINATION, FOLD_STATUS_FOLDED, isHalfFoldedStatus, NARROW_STACK_MAX_WIDTH_VP, resolveHoverSplitGeometry } from './FoldPosture.ts';
import { clampInspectorWidth, INSPECTOR_MIN_WIDTH_VP } from './WorkstationLayout.ts';
import {
  BANNER_STACK_GAP_VP, FALLBACK_CALL_PILL_HEIGHT_VP, FALLBACK_COMPACT_DEMO_HEIGHT_VP,
  FALLBACK_WIDE_DEMO_HEIGHT_VP, computeActiveRecordingBannerTopPadding, computeCallReturnPillTopPadding
} from './ShellBannerLayout.ts';
import type { RecordingBannerOffsetInput } from './ShellBannerLayout.ts';

function positive(value: number): number {
  return Number.isFinite(value) && value > 0 ? value : 0;
}

function coverSignal(status: number, mode: number): boolean {
  return status === FOLD_STATUS_FOLDED && mode !== FOLD_DISPLAY_MODE_COORDINATION;
}

export function inspectorTabIndex(tab: number): number {
  return Math.min(2, Math.floor(positive(tab)));
}

/** One live selection, not a history. Presentation changes never write user intent.
 * The workstation still owns explicit open/close and persisted posture preferences. */
export class FoldPostureSessionSnapshot {
  readonly scope: string;
  inspectorOpen: boolean = false;
  activeTab: number = 0;
  swarmSelection: string = '';
  private offsets: number[] = [0, 0, 0];
  private wide: boolean = false;

  constructor(scope: string) {
    this.scope = scope;
  }

  // Re-enter at the minimum three-pane budget. Allow a 4vp dead band for
  // posture intent only: the physical pane is always clamped independently.
  reconcile(widthVp: number, status: number, mode: number = 0): boolean {
    const minimum = 64 + 320 + INSPECTOR_MIN_WIDTH_VP;
    this.wide = !coverSignal(status, mode) && positive(widthVp) >= (this.wide ? minimum - 4 : minimum);
    return this.wide && this.inspectorOpen;
  }

  select(tab: number, selection: string): void {
    this.activeTab = inspectorTabIndex(tab);
    if (selection !== this.swarmSelection) {
      this.swarmSelection = selection;
      this.offsets[0] = 0;
    }
  }

  rememberScroll(tab: number, offsetVp: number): void {
    if (this.wide && this.inspectorOpen && tab === this.activeTab && Number.isFinite(offsetVp) && offsetVp >= 0) {
      this.offsets[this.activeTab] = offsetVp;
    }
  }

  scrollOffset(tab: number): number {
    return this.offsets[inspectorTabIndex(tab)];
  }
}

/** A committed pane can outlive its window for one debounce interval. Never
 * borrow the old pane's minimum from the chat or commit a sub-minimum drag. */
export function foldInspectorWidth(requested: number, windowVp: number, masterVp: number, detailVp: number): number {
  if (!positive(windowVp) || !positive(requested) || !Number.isFinite(masterVp) || masterVp < 0 || !positive(detailVp)) return 0;
  const width = clampInspectorWidth(requested, Math.floor(windowVp), Math.ceil(masterVp), Math.ceil(detailVp));
  return width >= INSPECTOR_MIN_WIDTH_VP ? width : 0;
}

export class FoldOverlayFrame {
  widthVp: number = 0;
  heightVp: number = 0;
  foldStatus: number = 0;
  foldDisplayMode: number = 0;
  creaseTopVp: number = 0;
  creaseHeightVp: number = 0;
  fontScale: number = 1;
  callRows: number = 1;
  recordingVisible: boolean = true;
  windowTopVp: number = 0;
  keyboardHeightVp: number = 0;
}

export interface FoldOverlayInput {
  readonly frame: FoldOverlayFrame;
  readonly isWide: boolean;
  readonly isDemo: boolean;
  readonly compactNavInset: number;
  readonly demoStripHeightVp: number;
  readonly callPillVisible: boolean;
  readonly callPillHeightVp: number;
  readonly inspectorWidthVp: number;
  readonly recordingHeightVp?: number;
  readonly defaultTopVp?: number;
}

export interface FoldOverlayClearance {
  readonly inspectorWidthVp: number;
  readonly inspectorHeightVp: number;
  readonly demoHeightVp: number;
  readonly callTopVp: number;
  readonly callHeightVp: number;
  readonly recordingPaddingVp: number;
  readonly recordingTopVp: number;
  readonly recordingHeightVp: number;
  readonly creaseTopVp: number;
  readonly creaseBottomVp: number;
}

/** Demo and recording are in flow in the leading pane; the call floats in
 * window coordinates. Keep recording padding relative to the demo, never the
 * window. Place the in-flow card first, then fit the scrollable call viewport. */
export function computeFoldOverlayClearance(input: FoldOverlayInput): FoldOverlayClearance {
  const frame = input.frame;
  const width = Math.floor(positive(frame.widthVp));
  const height = Math.floor(positive(frame.heightVp));
  const wide = input.isWide && !coverSignal(frame.foldStatus, frame.foldDisplayMode) &&
    (width === 0 || width >= NARROW_STACK_MAX_WIDTH_VP);
  const scale = Math.max(1, Math.min(1.4, positive(frame.fontScale)));
  const localTop = frame.creaseTopVp - positive(frame.windowTopVp);
  const hinge = isHalfFoldedStatus(frame.foldStatus) && frame.creaseTopVp >= 0
    ? frame.creaseHeightVp + Math.min(0, localTop) : 0;
  const band = clampHoverCrease(height, Math.max(0, localTop), hinge);
  const hoverSplit = resolveHoverSplitGeometry(height, Math.max(0, localTop), hinge);
  const topEnd = band.topPaneHeightVp;
  const bottomStart = topEnd + band.creaseBandVp;
  const gap = BANNER_STACK_GAP_VP;
  const measuredDemo = input.isDemo ? positive(input.demoStripHeightVp) : 0;
  const demoFallback = wide ? FALLBACK_WIDE_DEMO_HEIGHT_VP : FALLBACK_COMPACT_DEMO_HEIGHT_VP;
  const demo = input.isDemo ? measuredDemo || Math.ceil(scale * demoFallback) : 0;
  // Until measured, subtract only the guaranteed 30vp button + 8vp padding.
  const demoOrigin = input.isDemo ? measuredDemo || 38 : 0;
  const rows = Math.min(2, Math.max(1, Math.floor(positive(frame.callRows))));
  const call = input.callPillVisible ? positive(input.callPillHeightVp) ||
    (rows * Math.ceil(FALLBACK_CALL_PILL_HEIGHT_VP * scale) + (rows - 1) * 4) : 0;
  // The recording host renders one two-line card. Reserve its scaled footprint
  // even on the first frame, before a call measurement or a recording update.
  const recording = !frame.recordingVisible ? 0 :
    (input.recordingHeightVp === undefined ? Math.ceil(64 * scale) : positive(input.recordingHeightVp));
  const base = input.defaultTopVp === undefined ? 4 : positive(input.defaultTopVp);
  let callTop = computeCallReturnPillTopPadding(wide, input.isDemo, input.compactNavInset, demo);
  const visibleEnd = Math.max(0, height - positive(frame.keyboardHeightVp));
  const topLimit = Math.min(visibleEnd, topEnd);
  const lowerTop = Math.max(callTop, bottomStart + gap);
  // Allow for bottom padding, the optional focus ring and fractional rounding.
  const card = recording > 0 ? Math.ceil(recording) + gap : 0;
  const lowerPadding = Math.max(base, Math.ceil(bottomStart + gap - demoOrigin));
  // Only a physical hinge crossing warrants moving the card down. A trailing
  // spacer clipped by the IME does not: the lower pane would be occluded too.
  const upperCardEnd = demo + base + recording;
  const lowerCardEnd = demo + lowerPadding + recording;
  const cardBelow = card > 0 && band.active && upperCardEnd > topEnd && lowerCardEnd <= height;
  let padding = cardBelow ? lowerPadding : base;
  const reserve = card > 0 && !cardBelow ? card + gap + demo - demoOrigin : 0;
  let available = height > 0 ? Math.max(0, topLimit - callTop - reserve) : call;
  const lowerCallTop = cardBelow ? Math.max(lowerTop, demo + padding + card) : lowerTop;
  const lowerAvailable = band.active ? Math.max(0, visibleEnd - lowerCallTop) : 0;
  const lowerDirectAvailable = band.active ? Math.max(0, visibleEnd - lowerTop) : 0;
  const minimum = Math.min(call, 48);
  if (call > available && lowerAvailable > available && lowerAvailable >= minimum) {
    callTop = lowerCallTop;
    available = lowerAvailable;
  } else if (call > available && cardBelow && lowerDirectAvailable >= minimum) {
    // When recording was pushed below a high hinge and would starve the call pill under an open IME,
    // give the call control the lower pane first and stack recording beneath it.
    callTop = lowerTop;
    available = lowerDirectAvailable;
    if (card > 0) {
      const offset: RecordingBannerOffsetInput = {
        callPillVisible: true, callPillTopVp: callTop, callPillHeightVp: Math.min(call, available),
        demoStripHeightVp: demo, isDemo: input.isDemo, isWide: wide, defaultTopVp: base
      };
      padding = Math.max(lowerPadding, computeActiveRecordingBannerTopPadding(offset) + demo - demoOrigin);
    }
  } else if (call > 0 && !cardBelow) {
    // A cramped IME viewport (hinged or unhinged) must not reserve a whole recording at the
    // expense of the only reachable call control. Reserve only visible rows.
    if (available < minimum) {
      callTop = Math.max(demo, Math.min(callTop, topLimit - minimum));
      available = Math.min(minimum, Math.max(0, topLimit - callTop));
    }
    if (card > 0 && available > 0) {
      const offset: RecordingBannerOffsetInput = {
        callPillVisible: true, callPillTopVp: callTop, callPillHeightVp: Math.min(call, available),
        demoStripHeightVp: demo, isDemo: input.isDemo, isWide: wide, defaultTopVp: base
      };
      padding = computeActiveRecordingBannerTopPadding(offset) + demo - demoOrigin;
    }
  }
  const viewport = Math.min(call, available);
  return {
    inspectorWidthVp: wide ? Math.min(Math.max(0, width - 320), positive(input.inspectorWidthVp)) : 0,
    inspectorHeightVp: hoverSplit.active ? topEnd : height, demoHeightVp: demo,
    callTopVp: callTop, callHeightVp: viewport,
    recordingPaddingVp: padding, recordingTopVp: demo + padding, recordingHeightVp: recording,
    creaseTopVp: topEnd, creaseBottomVp: bottomStart
  };
}
