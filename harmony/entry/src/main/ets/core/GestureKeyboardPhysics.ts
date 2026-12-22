// Geometry is in vp except for the IME samples, which the window reports in px.
function finite(value: number, fallback: number = 0): number {
  return Number.isFinite(value) ? value : fallback;
}

function clamp(value: number, low: number, high: number): number {
  return Math.max(low, Math.min(high, value));
}

/** Linear inside the track; the excess approaches one resistance-length on either side. */
export function rubberBandOffset(rawOffset: number, limit: number, resistance: number = 0.25): number {
  if (!Number.isFinite(limit) || limit <= 0 || !Number.isFinite(rawOffset)) return 0;
  const edge = clamp(rawOffset, 0, limit);
  if (edge === rawOffset) return rawOffset;
  const span = limit * clamp(finite(resistance, 0.25), 0, 1);
  const excess = rawOffset - edge;
  return finite(edge + excess / (1 + Math.abs(excess) / span), edge);
}

export interface SwipeCommitConfig {
  readonly flickVpPerSec?: number;
  readonly projectionSeconds?: number;
  readonly hysteresis?: number;
}

export interface SwipeCommitDecision {
  readonly open: boolean;
  readonly stiffness: number;
  readonly damping: number;
  readonly velocity: number;
}

/** Absolute position from closed, positive velocity toward open. Match Motion.drawer's unit-mass spring. */
export function projectSwipeCommit(offsetVp: number, velocityVpPerSec: number, widthVp: number,
  currentlyOpen: boolean, config?: SwipeCommitConfig): SwipeCommitDecision {
  const valid = Number.isFinite(widthVp) && widthVp > 0 && Number.isFinite(offsetVp);
  const speed = valid ? finite(velocityVpPerSec) : 0;
  const flick = clamp(finite(config?.flickVpPerSec ?? 300, 300), 1, 3000);
  const time = clamp(finite(config?.projectionSeconds ?? 0.2, 0.2), 0, 0.4);
  const bias = clamp(finite(config?.hysteresis ?? 0.04, 0.04), 0, 0.2);
  let open = currentlyOpen;
  if (valid) {
    const projected = clamp(offsetVp, 0, widthVp) + speed * time;
    if (Math.abs(speed) > flick) open = speed > 0;
    else open = currentlyOpen ? projected >= widthVp * (0.5 - bias) : projected > widthVp * (0.5 + bias);
  }
  const result: SwipeCommitDecision = {
    open: open, stiffness: 385, damping: 39.2, velocity: valid ? clamp(speed / widthVp, -12, 12) : 0
  };
  return result;
}

/** RESIZE and IME zero can arrive in either order. Neither repeated areas nor zeroes extend a hold. */
export class KeyboardDockFilter {
  private readonly graceMs: number;
  private readonly jitterPx: number;
  private height: number = 0;
  private heightVp: number = 0;
  // Conserved window budget (viewport + IME in vp) at constant windowHeightPx.
  private totalVp: number = 0;
  private deadline: number = -1;
  private focused: boolean = false;
  private blurred: boolean = false;
  private steadyViewportVp: number = 0;
  private viewportVp: number = 0;
  private windowHeightPx: number = 0;
  private holdingExpansion: boolean = false;
  private pendingContracted: boolean = false;
  private pendingOriginVp: number = 0;
  private awaitingOpenResize: boolean = false;
  private openOriginVp: number = 0;
  private openMinVp: number = 0;
  private openMinSumVp: number = 0;
  private hiddenBaseVp: number = 0;
  private hiddenBaseWindowPx: number = 0;
  private hiddenMaxSeenVp: number = 0;
  private hiddenClearedVp: number = 0;
  private preOpenShrinkVp: number = 0;

  private expectedViewportVp(): number {
    return this.totalVp > 0 ? Math.max(0, this.totalVp - this.heightVp) : this.steadyViewportVp;
  }

  private closedOriginVp(fallbackVp: number): number {
    if (this.hiddenBaseVp <= 0) return fallbackVp;
    if (this.hiddenBaseWindowPx > 0 && this.windowHeightPx > 0 && this.heightVp > 0) {
      return Math.max(0, this.hiddenBaseVp +
        (this.windowHeightPx - this.hiddenBaseWindowPx) / (this.height / this.heightVp));
    }
    return Math.max(fallbackVp, this.hiddenBaseVp);
  }

  private measuredOpenSumVp(): number {
    return this.openMinVp > 0 && this.openMinSumVp > 0 && this.openMinSumVp !== this.totalVp &&
      this.openMinVp < this.openOriginVp - 2 ? this.openMinSumVp : 0;
  }

  private commitOpenMin(heightVp: number): boolean {
    const sum = this.measuredOpenSumVp();
    if (sum > 0 && heightVp > this.openMinVp + 2) {
      if (heightVp > this.openOriginVp + 2 || sum <= this.openOriginVp + 2) this.awaitingOpenResize = false;
      this.totalVp = sum;
      this.steadyViewportVp = this.openMinVp;
      return true;
    }
    return false;
  }

  private reconcileOpeningResize(heightVp: number): boolean {
    if (!this.awaitingOpenResize) return false;
    if (this.openOriginVp - heightVp >= this.heightVp - 2) {
      const measured = this.hiddenBaseVp <= 0 && heightVp >= this.openMinVp ? this.measuredOpenSumVp() : 0;
      this.awaitingOpenResize = false;
      this.totalVp = Math.max(this.openOriginVp, heightVp + this.heightVp, measured);
      this.steadyViewportVp = heightVp;
      this.holdingExpansion = false;
      this.deadline = -1;
      return true;
    }
    if (heightVp > this.openOriginVp + 2) this.awaitingOpenResize = false;
    return false;
  }

  // Only area events advance the measured viewport. A split resize can arrive
  // before its window notification or after it, even at constant window width.
  noteViewport(heightVp: number, nowMs: number = 0, windowHeightPx: number = 0): void {
    if (!Number.isFinite(heightVp) || heightVp <= 0) return;
    const now = Math.max(0, finite(nowMs));
    const prevViewportVp = this.viewportVp;
    const prevWindowHeightPx = this.windowHeightPx;
    const hasWindowHeight = Number.isFinite(windowHeightPx) && windowHeightPx > 0;
    const windowChanged = hasWindowHeight && windowHeightPx !== prevWindowHeightPx;
    if (hasWindowHeight) this.windowHeightPx = windowHeightPx;
    this.viewportVp = heightVp;
    if (!this.height) {
      if (windowChanged) {
        if (prevWindowHeightPx > 0 && windowHeightPx < prevWindowHeightPx && heightVp >= prevViewportVp - 2) {
          this.hiddenMaxSeenVp = 0;
          this.hiddenClearedVp = heightVp;
        } else {
          this.hiddenMaxSeenVp = heightVp;
          this.hiddenClearedVp = 0;
        }
      } else if (this.hiddenMaxSeenVp > 0 || !this.hiddenClearedVp || Math.abs(heightVp - this.hiddenClearedVp) > 2) {
        this.hiddenClearedVp = 0;
        this.hiddenMaxSeenVp = Math.max(this.hiddenMaxSeenVp, heightVp);
      }
      if (this.hiddenBaseWindowPx <= 0) {
        if (hasWindowHeight && !prevViewportVp) {
          this.hiddenBaseWindowPx = windowHeightPx;
          this.hiddenBaseVp = heightVp;
        } else {
          this.hiddenBaseVp = hasWindowHeight ? heightVp : Math.max(this.hiddenBaseVp, heightVp);
        }
      }
      return;
    }
    if (prevWindowHeightPx > 0 && windowChanged && this.totalVp > 0 && this.heightVp > 0) {
      let deltaVp = (windowHeightPx - prevWindowHeightPx) / (this.height / this.heightVp);
      if (deltaVp < 0 && this.preOpenShrinkVp > 0) {
        const absorbed = Math.min(-deltaVp, this.preOpenShrinkVp);
        this.preOpenShrinkVp -= absorbed;
        deltaVp += absorbed;
      }
      if (deltaVp !== 0) {
        this.totalVp = Math.max(this.heightVp, this.totalVp + deltaVp);
        if (this.pendingOriginVp > 0) this.pendingOriginVp = Math.max(0, this.pendingOriginVp + deltaVp);
        if (this.steadyViewportVp > 0) {
          if (this.pending && !this.holdingExpansion && this.pendingContracted && deltaVp < 0) {
            this.steadyViewportVp = this.pendingOriginVp > 0
              ? Math.min(this.steadyViewportVp, this.pendingOriginVp) : this.steadyViewportVp;
            if (this.pendingOriginVp > 0 && this.steadyViewportVp >= this.pendingOriginVp - 2) {
              this.pendingContracted = false;
            }
          } else {
            this.steadyViewportVp = Math.max(0, this.steadyViewportVp + deltaVp);
          }
        }
        if (this.openOriginVp > 0) this.openOriginVp = Math.max(0, this.openOriginVp + deltaVp);
        if (this.openMinVp > 0) {
          this.openMinVp = Math.max(0, this.openMinVp + deltaVp);
          this.openMinSumVp = Math.max(this.heightVp, this.openMinSumVp + deltaVp);
        }
      }
    }
    if (this.pending && !this.holdingExpansion) {
      if (this.awaitingOpenResize && (this.openMinVp <= 0 || heightVp < this.openMinVp)) {
        this.openMinVp = heightVp;
        this.openMinSumVp = heightVp + this.heightVp;
      }
      if (this.steadyViewportVp <= 0 || (heightVp < prevViewportVp && heightVp < this.steadyViewportVp)) {
        this.steadyViewportVp = heightVp;
        if (this.pendingOriginVp <= 0 || heightVp < this.pendingOriginVp - 2) this.pendingContracted = true;
      }
      return;
    }
    if (this.totalVp <= 0) {
      this.openOriginVp = this.closedOriginVp(heightVp);
      this.totalVp = Math.max(this.openOriginVp, heightVp + this.heightVp);
      this.awaitingOpenResize = this.totalVp > this.openOriginVp;
      this.openMinVp = this.awaitingOpenResize ? heightVp : 0;
      this.openMinSumVp = this.awaitingOpenResize ? heightVp + this.heightVp : 0;
      this.steadyViewportVp = heightVp;
      this.holdingExpansion = false;
      this.deadline = -1;
      return;
    }
    if (this.awaitingOpenResize && !this.commitOpenMin(heightVp)) {
      if (this.reconcileOpeningResize(heightVp)) return;
      if (this.awaitingOpenResize && (this.openMinVp <= 0 || heightVp < this.openMinVp)) {
        this.openMinVp = heightVp;
        this.openMinSumVp = heightVp + this.heightVp;
      }
    }
    const expected = this.expectedViewportVp();
    if (this.graceMs > 0 && heightVp > expected + 2 && (this.holdingExpansion || heightVp > prevViewportVp)) {
      this.steadyViewportVp = expected;
      if (!this.holdingExpansion) this.deadline = now + this.graceMs;
      this.holdingExpansion = true;
      return;
    }
    this.holdingExpansion = false;
    this.deadline = -1;
    this.steadyViewportVp = Math.min(heightVp, expected);
  }
  private expanded(): boolean {
    const expected = this.expectedViewportVp();
    return expected > 0 && this.viewportVp > expected + 2 && this.graceMs > 0;
  }
  get heldViewportVp(): number { return this.pending ? this.steadyViewportVp : 0; }

  constructor(graceMs: number = 120, jitterPx: number = 2) {
    this.graceMs = Math.max(0, finite(graceMs, 120));
    this.jitterPx = Math.max(0, finite(jitterPx, 2));
  }

  get heightPx(): number { return this.height; }
  get pending(): boolean { return this.deadline >= 0; }
  remainingMs(nowMs: number): number {
    return this.pending ? Math.max(0, this.deadline - Math.max(0, finite(nowMs))) : 0;
  }

  reset(windowHeightPx: number = 0): void {
    // If the area arrived first, this notification confirms that expansion.
    // Otherwise let the next area consume the increase in window height.
    const prevTotal = this.awaitingOpenResize ? 0 : this.totalVp;
    const windowChanged = windowHeightPx > 0 && windowHeightPx !== this.windowHeightPx;
    if (this.holdingExpansion && windowHeightPx > 0) this.windowHeightPx = windowHeightPx;
    this.height = 0;
    this.heightVp = 0;
    this.totalVp = 0;
    this.steadyViewportVp = 0;
    this.holdingExpansion = false;
    this.pendingContracted = false;
    this.pendingOriginVp = 0;
    this.awaitingOpenResize = false;
    this.openOriginVp = 0;
    this.openMinVp = 0;
    this.openMinSumVp = 0;
    this.hiddenClearedVp = 0;
    this.preOpenShrinkVp = 0;
    if (windowChanged) {
      this.hiddenBaseWindowPx = 0;
      this.hiddenBaseVp = 0;
      this.hiddenMaxSeenVp = 0;
    } else if (prevTotal > 0 && this.windowHeightPx > 0) {
      this.hiddenBaseWindowPx = this.windowHeightPx;
      this.hiddenBaseVp = prevTotal;
      this.hiddenMaxSeenVp = prevTotal;
    }
    this.deadline = -1;
    this.focused = false;
    this.blurred = false;
  }

  // A focus loss can precede the native zero. Untracked fields still get the full grace period.
  observe(heightPx: number, nowMs: number, focused: boolean, heightVp?: number): number {
    if (focused) this.blurred = false;
    else if (this.focused) this.blurred = true;
    this.focused = focused;
    return this.update(heightPx, nowMs, this.blurred && heightPx === 0, heightVp);
  }

  update(heightPx: number, nowMs: number, dismissed: boolean = false, heightVp?: number): number {
    const sample = Math.max(0, finite(heightPx));
    const sampleVp = heightVp !== undefined ? Math.max(0, finite(heightVp)) : sample;
    const now = Math.max(0, finite(nowMs));
    if (dismissed) this.reset();
    else if (sample > 0) {
      const priorHeight = this.height;
      const changed = !priorHeight || (sample !== priorHeight && Math.abs(sample - priorHeight) >= this.jitterPx);
      if (changed) {
        this.height = sample;
        this.heightVp = sampleVp;
      }
      if (!priorHeight && this.viewportVp > 0) {
        this.openOriginVp = this.closedOriginVp(this.viewportVp);
        this.totalVp = Math.max(this.openOriginVp, this.viewportVp + this.heightVp);
        this.preOpenShrinkVp = this.hiddenBaseWindowPx <= 0 && this.hiddenMaxSeenVp > this.totalVp
          ? this.hiddenMaxSeenVp - this.totalVp : 0;
        this.steadyViewportVp = this.viewportVp;
        this.awaitingOpenResize = this.totalVp > this.openOriginVp;
        this.openMinVp = this.awaitingOpenResize ? this.viewportVp : 0;
        this.openMinSumVp = this.awaitingOpenResize ? this.viewportVp + this.heightVp : 0;
      } else if (this.awaitingOpenResize && this.viewportVp > 0) {
        if (this.openMinVp > 0 && this.viewportVp === this.openMinVp) {
          this.openMinSumVp = Math.max(this.openMinSumVp, this.viewportVp + this.heightVp);
        }
        if (!this.commitOpenMin(this.viewportVp)) {
          this.reconcileOpeningResize(this.viewportVp);
        }
      }
      // Reopening can also report the IME before RESIZE takes the space back.
      if (this.pending && !this.holdingExpansion && !changed && this.pendingContracted &&
        this.steadyViewportVp > 0 && this.steadyViewportVp < this.expectedViewportVp()) {
        this.totalVp = this.steadyViewportVp + this.heightVp;
      }
      this.pendingContracted = false;
      this.pendingOriginVp = 0;
      if (this.pending && !this.holdingExpansion && this.expanded()) {
        this.steadyViewportVp = this.expectedViewportVp();
        this.holdingExpansion = true;
        this.deadline = now + this.graceMs;
      }
      if (this.holdingExpansion) {
        const expected = this.expectedViewportVp();
        if (this.viewportVp <= expected + 2) {
          this.steadyViewportVp = Math.min(this.viewportVp, expected);
          this.holdingExpansion = false;
          this.deadline = -1;
          return this.height;
        }
        if (now < this.deadline) {
          this.steadyViewportVp = expected;
          return this.height;
        }
        this.awaitingOpenResize = false;
        this.totalVp = this.viewportVp + this.heightVp;
        this.steadyViewportVp = this.viewportVp;
        this.holdingExpansion = false;
        this.deadline = -1;
        return this.height;
      }
      this.deadline = -1;
      if (this.totalVp <= 0 && this.viewportVp > 0) {
        this.totalVp = this.viewportVp + this.heightVp;
        this.steadyViewportVp = this.viewportVp;
      } else if (this.viewportVp > 0 && this.viewportVp <= this.expectedViewportVp() + 2) {
        this.steadyViewportVp = Math.min(this.viewportVp, this.expectedViewportVp());
      }
    } else if (this.height > 0) {
      if (!this.pending || this.holdingExpansion) {
        this.deadline = now + this.graceMs;
        this.pendingOriginVp = this.steadyViewportVp;
        this.pendingContracted = false;
      }
      this.holdingExpansion = false;
      if (now >= this.deadline) this.reset();
    }
    return this.height;
  }
}

/** Accumulate direct pull deltas only. Once released, only the request owner can settle the flight. */
export class PullRefreshController {
  private readonly threshold: number;
  private raw: number = 0;
  private inFlight: boolean = false;

  constructor(thresholdVp: number = 56) { this.threshold = Math.max(1, finite(thresholdVp, 56)); }
  get distanceVp(): number { return rubberBandOffset(this.raw, this.threshold, 0.5); }
  get armed(): boolean { return !this.inFlight && this.raw >= this.threshold; }
  get refreshing(): boolean { return this.inFlight; }

  pull(deltaVp: number, atTop: boolean): number {
    if (!this.inFlight) {
      if (!atTop || !Number.isFinite(deltaVp)) this.cancel();
      else this.raw = clamp(this.raw + deltaVp, 0, Number.MAX_VALUE);
    }
    return this.distanceVp;
  }

  release(): boolean {
    const start = this.armed;
    this.raw = 0;
    if (start) this.inFlight = true;
    return start;
  }

  cancel(): void { this.raw = 0; }
  settle(): void { this.raw = 0; this.inFlight = false; }
}

/** Layout and programmatic scrolls are observations, never evidence of reading intent. */
export class BottomAnchorState {
  private readonly threshold: number;
  private detached: boolean = false;
  private returning: boolean = false;

  constructor(thresholdVp: number = 36) { this.threshold = Math.max(0, finite(thresholdVp, 36)); }
  get userDetached(): boolean { return this.detached; }
  get shouldFollow(): boolean { return !this.detached; }

  reset(): void { this.detached = false; this.returning = false; }

  scroll(offsetVp: number, userInput: boolean): void {
    if (!userInput || !Number.isFinite(offsetVp) || !offsetVp) return;
    this.returning = offsetVp > 0;
    if (!this.returning) this.detached = true;
  }

  // Only a movement back toward the tail can reattach. A viewport growing under a reader cannot.
  settle(distanceVp: number): boolean {
    const near = this.returning && Number.isFinite(distanceVp) && distanceVp >= 0 && distanceVp <= this.threshold;
    this.returning = false;
    if (near) this.detached = false;
    return near;
  }
}
