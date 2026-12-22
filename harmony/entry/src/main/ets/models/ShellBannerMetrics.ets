import { computeFoldOverlayClearance, FoldOverlayFrame } from '../core/FoldPostureStress';
import type { FoldOverlayClearance, FoldOverlayInput } from '../core/FoldPostureStress';

@ObservedV2
export class ShellBannerMetrics {
  @Trace demoStripHeightVp: number = 0;
  @Trace callPillVisible: boolean = false;
  @Trace callPillHeightVp: number = 0;
  @Trace isWide: boolean = false;
  @Trace isDemo: boolean = false;
  @Trace compactNavInset: number = 0;
  @Trace private frame: FoldOverlayFrame = new FoldOverlayFrame();
  @Trace private inspectorWidthVp: number = 0;
  private inspectorOwner: Object | undefined = undefined;

  setDemoStripHeight(heightVp: number): void {
    const height = Number.isFinite(heightVp) && heightVp > 0 ? heightVp : 0;
    if (!height || !this.demoStripHeightVp || Math.abs(height - this.demoStripHeightVp) >= 0.5) {
      this.demoStripHeightVp = height;
    }
  }

  setCallPillHeight(heightVp: number): void {
    const height = this.callPillVisible && Number.isFinite(heightVp) && heightVp > 0 ? heightVp : 0;
    if (!height || !this.callPillHeightVp || Math.abs(height - this.callPillHeightVp) >= 0.5) {
      this.callPillHeightVp = height;
    }
  }

  // An exiting panel may finish its transition after its replacement mounted.
  attachInspector(owner: Object): void {
    this.inspectorOwner = owner;
  }

  ownsInspector(owner: Object): boolean {
    return owner === this.inspectorOwner;
  }

  reserveInspector(owner: Object, widthVp: number): void {
    const width = Number.isFinite(widthVp) && widthVp > 0 ? widthVp : 0;
    if (!width && !this.ownsInspector(owner)) return;
    this.inspectorOwner = owner;
    this.inspectorWidthVp = width;
  }

  releaseInspector(owner: Object): void {
    if (!this.ownsInspector(owner)) return;
    this.reserveInspector(owner, 0);
    this.inspectorOwner = undefined;
  }

  syncFoldFrame(next: FoldOverlayFrame): void {
    // A posture, width or scale change need not change the rendered Area.
    // Keep measurements until the next Area callback or actual dismissal.
    this.frame = next;
  }

  syncCallOverlay(visible: boolean, isWide: boolean, isDemo: boolean, compactNavInset: number): void {
    if (!isDemo) this.demoStripHeightVp = 0;
    if (!visible) this.callPillHeightVp = 0;
    this.callPillVisible = visible;
    this.isWide = isWide;
    this.isDemo = isDemo;
    this.compactNavInset = Number.isFinite(compactNavInset) && compactNavInset > 0 ? compactNavInset : 0;
  }

  resetOverlay(): void {
    this.syncCallOverlay(false, false, false, 0);
    this.frame = new FoldOverlayFrame();
  }

  reset(): void {
    this.resetOverlay();
    this.inspectorWidthVp = 0;
    this.inspectorOwner = undefined;
  }

  clearance(defaultTopVp: number = 4): FoldOverlayClearance {
    const input: FoldOverlayInput = {
      frame: this.frame, isWide: this.isWide, isDemo: this.isDemo, compactNavInset: this.compactNavInset,
      demoStripHeightVp: this.demoStripHeightVp, callPillVisible: this.callPillVisible,
      callPillHeightVp: this.callPillHeightVp, inspectorWidthVp: this.inspectorWidthVp, defaultTopVp: defaultTopVp
    };
    return computeFoldOverlayClearance(input);
  }

  callReturnPillTopPadding(): number {
    return this.clearance().callTopVp;
  }

  activeRecordingBannerTopPadding(defaultTopVp: number = 4): number {
    return this.clearance(defaultTopVp).recordingPaddingVp;
  }
}

export const shellBannerMetrics: ShellBannerMetrics = new ShellBannerMetrics();
