import { BarrelToolSwitchState } from './PenkitStroke.ts';
import type { BarrelToolMode } from './PenkitStroke.ts';
import type { WorkstationPaneId } from './KeyboardShortcuts.ts';
import type { ThreePaneBudget } from './WorkstationLayout.ts';

export function cycleVisiblePane(
  current: WorkstationPaneId, direction: 1 | -1, panes: readonly WorkstationPaneId[]
): WorkstationPaneId {
  if (!panes || !panes.length) return 'chat';
  const index = panes.indexOf(current);
  if (index < 0) return direction === 1 ? panes[0] : panes[panes.length - 1];
  return panes[(index + direction + panes.length) % panes.length];
}

// AltGr can report Ctrl+Alt while composing a printable character.
export function acceptsPaneKeys(editing: boolean, command: boolean, alt: boolean): boolean {
  return !alt && (!editing || command);
}

export interface PanePointerTarget {
  readonly pane: WorkstationPaneId;
  readonly action: 'preview' | 'context';
  readonly localX: number;
  readonly y: number;
}

/** Half-open pane bounds: a divider belongs to the pane on its right. Clamp
 * preview positions, but never turn an off-window click into a context action. */
export function resolvePanePointer(
  budget: ThreePaneBudget, height: number, x: number, y: number, secondary: boolean
): PanePointerTarget | null {
  const master = budget.masterWidth;
  const detail = budget.detailWidth;
  const inspector = budget.showInspector ? budget.inspectorWidth : 0;
  const width = master + detail + inspector;
  if (!Number.isFinite(x) || !Number.isFinite(y) || !Number.isFinite(height) || !Number.isFinite(width) ||
    height <= 0 || width <= 0 || master < 0 || detail < 0 || inspector < 0) return null;
  if (secondary && (x < 0 || y < 0 || x >= width || y >= height)) return null;
  const px = x >= width ? Math.max(0, width - 1) : Math.max(0, x);
  const py = y >= height ? Math.max(0, height - 1) : Math.max(0, y);
  const pane: WorkstationPaneId = px < master ? 'master' : px < master + detail ? 'chat' : 'workbench';
  const left = pane === 'master' ? 0 : pane === 'chat' ? master : master + detail;
  return { pane, action: secondary ? 'context' : 'preview', localX: px - left, y: py };
}

export function pinchZoom(startScale: number, factor: number, media: boolean = false): number {
  const min = media ? 1 : 0.85;
  const max = media ? 8 : 2;
  const base = Number.isFinite(startScale) ? Math.max(min, Math.min(max, startScale)) : 1;
  if (!Number.isFinite(factor) || factor <= 0) return base;
  return Math.max(min, Math.min(max, base * factor));
}

export interface TrackpadSample {
  readonly fingers: number;
  readonly dxVp: number;
  readonly dyVp: number;
  readonly velocityXVpPerSec: number;
  readonly pinchFactor: number;
}

export type TrackpadIntent = 'none' | 'pinch' | 'scroll' | 'pane_next' | 'pane_prev';

/** Consume one cumulative sample at gesture end, not each wheel tick. */
export function trackpadIntent(sample: TrackpadSample): TrackpadIntent {
  const dx = sample.dxVp;
  const dy = sample.dyVp;
  const velocity = sample.velocityXVpPerSec;
  if (sample.fingers !== 2 || !Number.isFinite(dx) || !Number.isFinite(dy) || !Number.isFinite(velocity) ||
    !Number.isFinite(sample.pinchFactor) || sample.pinchFactor <= 0) return 'none';
  if (Math.abs(sample.pinchFactor - 1) >= 0.04) return 'pinch';
  if (Math.abs(dx) < 18 && Math.abs(dy) < 18) return 'none';
  if (Math.abs(dx) <= Math.abs(dy) * 1.25) return 'scroll';
  if (Math.abs(velocity) < 160 || (velocity > 0) !== (dx > 0)) return 'none';
  return dx > 0 ? 'pane_next' : 'pane_prev';
}

export function pencilPressure(raw: number): number {
  if (!Number.isFinite(raw)) return 0;
  // Ease in at light contact without a discontinuity at either endpoint.
  const p = Math.max(0, Math.min(1, raw));
  return p * p * (3 - 2 * p);
}

/** One instance per drawing surface. A stroke owns the tool until up/cancel;
 * trailing palm contacts remain suppressed briefly after the pen lifts. */
export class PencilInteraction {
  private tools: BarrelToolSwitchState = new BarrelToolSwitchState();
  private lastTapMs: number = -1;
  private palmUntilMs: number = -1;
  private drawing: boolean = false;
  private preview: PanePointerTarget | null = null;

  get tool(): BarrelToolMode { return this.tools.currentMode; }
  get hoverPreview(): PanePointerTarget | null { return this.preview; }

  hover(target: PanePointerTarget | null): void {
    this.preview = !this.drawing && target?.action === 'preview' ? target : null;
  }

  beginStroke(): void {
    this.preview = null;
    this.drawing = true;
  }

  endStroke(nowMs: number): void {
    if (!this.drawing) return;
    this.drawing = false;
    this.palmUntilMs = Number.isFinite(nowMs) && nowMs >= 0 ? nowMs + 100 : -1;
  }

  rejectPalm(nowMs: number): boolean {
    return this.drawing || (this.palmUntilMs >= 0 && Number.isFinite(nowMs) && nowMs < this.palmUntilMs);
  }

  doubleTap(nowMs: number): boolean {
    if (this.drawing || !Number.isFinite(nowMs) || nowMs < 0 || nowMs <= this.lastTapMs) return false;
    this.lastTapMs = nowMs;
    return this.tools.handleDoubleTap(nowMs).switched;
  }
}

/** A surface belongs to one measured viewport. Replacing the viewport cancels
 * hover and pen capture instead of applying old coordinates to a new pane. */
export class PaneSurface {
  private readonly bounds: ThreePaneBudget;
  private readonly height: number;
  readonly pencil: PencilInteraction = new PencilInteraction();

  constructor(bounds: ThreePaneBudget, heightVp: number) {
    this.bounds = bounds;
    this.height = heightVp;
  }

  pointer(x: number, y: number, secondary: boolean): PanePointerTarget | null {
    return resolvePanePointer(this.bounds, this.height, x, y, secondary);
  }

  pencilHover(x: number, y: number): void {
    this.pencil.hover(this.pointer(x, y, false));
  }

  pressure(raw: number): number { return pencilPressure(raw); }
  zoom(start: number, factor: number, media: boolean): number { return pinchZoom(start, factor, media); }
  gesture(sample: TrackpadSample): TrackpadIntent { return trackpadIntent(sample); }
}
