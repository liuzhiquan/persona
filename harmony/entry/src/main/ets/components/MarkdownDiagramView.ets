import { ColorMetrics, LengthMetrics, promptAction } from '@kit.ArkUI';
import { drawing } from '@kit.ArkGraphics2D';
import { image } from '@kit.ImageKit';
import {
  canRenderMarkdownSource,
  extractMermaidSummary,
  formatMathFallback,
  RENDER_MAX_WIDTH_VP
} from '../core/MarkdownRenderCache';
import type { MarkdownRenderKind } from '../core/MarkdownRenderCache';
import { Colors } from '../design/Colors';
import { Motion } from '../design/Motion';
import { PhoneStyle } from '../design/PhoneStyle';
import { tr } from '../design/Strings';
import { Symbols } from '../design/Symbols';
import { Tokens } from '../design/Tokens';
import {
  createMarkdownRenderCancelHandle,
  MarkdownRenderQueue,
  markdownRenderQueue
} from '../platform/MarkdownRenderQueue';
import type { MarkdownRenderRequestHandle } from '../platform/MarkdownRenderQueue';
import { NativeEnvironment, nativeEnvironment } from '../platform/NativeEnvironment';

interface DiagramGeometry {
  readonly widthVp: number;
  readonly heightVp: number;
}

function makeTintFilter(ink: ResourceColor): DrawingColorFilter {
  const color = ColorMetrics.resourceColor(ink);
  return drawing.ColorFilter.createBlendModeColorFilter(
    { alpha: 255, red: color.red, green: color.green, blue: color.blue },
    drawing.BlendMode.SRC_IN
  );
}

@ComponentV2
struct MarkdownDiagramZoomViewer {
  @Require @Param kind: MarkdownRenderKind;
  @Require @Param source: string;
  @Param pixelMap: image.PixelMap | undefined = undefined;
  @Param naturalWidthVp: number = 320;
  @Param naturalHeightVp: number = 180;
  @Param dark: boolean = false;
  @Event onClose: () => void = () => {};

  @Local private env: NativeEnvironment = nativeEnvironment;
  @Local private zoom: number = 1;
  @Local private shiftX: number = 0;
  @Local private shiftY: number = 0;
  @Local private viewportW: number = 360;
  @Local private viewportH: number = 560;
  private startZoom: number = 1;
  private startX: number = 0;
  private startY: number = 0;

  private resetZoom(): void {
    this.zoom = 1;
    this.shiftX = 0;
    this.shiftY = 0;
  }

  private fitScale(): number {
    const inset = 2 * Tokens.spaceL;
    return Math.min(Math.max(1, this.viewportW - inset) / this.naturalWidthVp,
      Math.max(1, this.viewportH - inset) / this.naturalHeightVp);
  }

  private fitWidthVp(): number {
    return Math.max(1, this.naturalWidthVp * this.fitScale());
  }

  private fitHeightVp(): number {
    return Math.max(1, this.naturalHeightVp * this.fitScale());
  }

  private constrain(): void {
    const maxX = Math.max(0, (this.fitWidthVp() * this.zoom - this.viewportW) / 2);
    const maxY = Math.max(0, (this.fitHeightVp() * this.zoom - this.viewportH) / 2);
    this.shiftX = Math.min(maxX, Math.max(-maxX, this.shiftX));
    this.shiftY = Math.min(maxY, Math.max(-maxY, this.shiftY));
  }

  @Computed get titleText(): string {
    return tr(this.kind === 'mermaid' ? 'diagram_chart_title' : 'diagram_formula_title');
  }

  build() {
    Column({ space: 0 }) {
      Row({ space: Tokens.spaceS }) {
        Text(this.titleText)
          .fontSize(Tokens.typeSize('navTitle', this.env.isCompactSlab))
          .minFontScale(Tokens.typeMinScale('navTitle'))
          .maxFontScale(Tokens.typeMaxScale('navTitle'))
          .fontWeight(FontWeight.Medium)
          .fontColor(Color.White)
          .layoutWeight(1)
        if (this.zoom > 1.01) {
          Button(tr('diagram_reset_zoom'), { type: ButtonType.Capsule })
            .constraintSize({ minHeight: Tokens.controlBar })
            .padding({ left: Tokens.spaceM, right: Tokens.spaceM })
            .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
            .minFontScale(Tokens.typeMinScale('caption'))
            .maxFontScale(Tokens.typeMaxScale('caption'))
            .fontColor(Color.White)
            .backgroundColor(Colors.photoViewerControl)
            .onClick((): void => this.resetZoom())
            .id('diagram.zoom.reset')
        }
        Button({ type: ButtonType.Circle }) {
          SymbolGlyph($r('sys.symbol.xmark')).fontSize('18vp').fontColor([Color.White])
        }
        .width(Tokens.controlBar)
        .height(Tokens.controlBar)
        .padding(0)
        .backgroundColor(Colors.photoViewerControl)
        .accessibilityText(tr('close'))
        .onClick((): void => this.onClose())
        .id('diagram.zoom.close')
      }
      .width('100%')
      .padding({ left: Tokens.page, right: Tokens.page, top: Tokens.spaceM, bottom: Tokens.spaceS })
      .alignItems(VerticalAlign.Center)

      Stack() {
        if (this.pixelMap) {
          Column() {
            Image(this.pixelMap)
              .width(this.fitWidthVp())
              .height(this.fitHeightVp())
              .objectFit(ImageFit.Contain)
              .colorFilter(this.kind !== 'mermaid' ? makeTintFilter(this.dark ? Colors.exportCardDarkInk : Colors.exportCardLightInk) : undefined)
          }
          .padding(Tokens.spaceL)
          .backgroundColor(
            this.kind === 'mermaid'
              ? Colors.surface
              : (this.dark ? Colors.exportCardDarkBg : Colors.exportCardLightBg)
          )
          .borderRadius(Tokens.radiusCard)
          .scale({ x: this.zoom, y: this.zoom })
          .translate({ x: this.shiftX, y: this.shiftY })
          .gesture(GestureGroup(GestureMode.Parallel,
            PinchGesture({ fingers: 2 })
              .onActionStart((): void => { this.startZoom = this.zoom; })
              .onActionUpdate((e: GestureEvent): void => {
                if (Number.isFinite(e.scale)) this.zoom = Math.min(5, Math.max(1, this.startZoom * e.scale));
                this.constrain();
              }),
            PanGesture({ fingers: 1 })
              .onActionStart((): void => { this.startX = this.shiftX; this.startY = this.shiftY; })
              .onActionUpdate((e: GestureEvent): void => {
                if (this.zoom > 1) {
                  this.shiftX = this.startX + e.offsetX;
                  this.shiftY = this.startY + e.offsetY;
                  this.constrain();
                }
              }),
            GestureGroup(GestureMode.Exclusive,
              TapGesture({ count: 2 }).onAction((): void => {
                if (this.zoom > 1) this.resetZoom();
                else { this.zoom = 2.5; this.constrain(); }
              }),
              TapGesture().onAction((): void => this.onClose())
            )
          ))
        } else {
          Scroll() {
            Column({ space: Tokens.spaceS }) {
              Text(this.kind === 'displayMath' ? formatMathFallback(this.source) : extractMermaidSummary(this.source))
                .fontSize(Tokens.typeSize('cardTitle', this.env.isCompactSlab))
                .minFontScale(Tokens.typeMinScale('cardTitle'))
                .maxFontScale(Tokens.typeMaxScale('cardTitle'))
                .fontWeight(FontWeight.Medium)
                .fontColor(Colors.ink)
                .wordBreak(WordBreak.BREAK_WORD)
                .maxLines(3)
                .textOverflow({ overflow: TextOverflow.Ellipsis })
              Text(this.source)
                .fontFamily('monospace')
                .fontSize(Tokens.typeSize('codeBlock', this.env.isCompactSlab))
                .minFontScale(Tokens.typeMinScale('codeBlock'))
                .maxFontScale(Tokens.typeMaxScale('codeBlock'))
                .fontColor(Colors.secondary)
                .copyOption(CopyOptions.LocalDevice)
                .wordBreak(WordBreak.BREAK_ALL)
                .width('100%')
            }
            .width('100%')
          }
          .width('90%')
          .constraintSize({ maxHeight: '90%' })
          .clip(true)
          .padding(Tokens.page)
          .backgroundColor(Colors.surface)
          .borderRadius(Tokens.radiusCard)
        }
      }
      .width('100%')
      .layoutWeight(1)
      .clip(true)
      .onSizeChange((_old: SizeOptions, size: SizeOptions): void => {
        const w = Number(size.width);
        const h = Number(size.height);
        if (Number.isFinite(w) && w > 0) this.viewportW = w;
        if (Number.isFinite(h) && h > 0) this.viewportH = h;
        this.constrain();
      })
    }
    .width('100%')
    .height('100%')
    .backgroundColor(Colors.photoViewerBackdrop)
    .id('diagram.zoom.viewer')
  }
}

/**
 * Displays a rendered display math formula (`$$...$$` / ```` ```math ````) or Mermaid diagram
 * (` ```mermaid `) via the sandboxed ArkWeb render queue, with clean dark/light fallback and
 * tap-to-zoom full-screen viewer.
 */
@ComponentV2
export struct MarkdownDiagramView {
  @Require @Param kind: 'displayMath' | 'mermaid';
  @Require @Param source: string;
  @Param points: number = 17;
  @Param forceTheme: 'auto' | 'light' | 'dark' = 'auto';
  @Param inkColor: ResourceColor | undefined = undefined;
  @Param queue: MarkdownRenderQueue = markdownRenderQueue;

  @Local private env: NativeEnvironment = nativeEnvironment;
  // Keep only geometry between appearances, not a reference to the cache's encoded data.
  @Local private entry: DiagramGeometry | undefined = undefined;
  private cardHeight: number = 0;
  private visible: boolean = false;
  @Local private pixelMap: image.PixelMap | undefined = undefined;
  @Local private failedReason: string = '';
  @Local private loading: boolean = true;

  private cancelHandle: MarkdownRenderRequestHandle | undefined = undefined;
  private ticket: number = 0;
  private zoomDialog: promptAction.DialogController | undefined = undefined;

  private isDarkTheme(): boolean {
    return this.forceTheme === 'auto' ? this.env.dark : this.forceTheme === 'dark';
  }

  private effectiveInk(): ResourceColor {
    if (this.inkColor !== undefined) return this.inkColor;
    return this.isDarkTheme() ? Colors.exportCardDarkInk : Colors.exportCardLightInk;
  }

  private effectiveSecondary(): ResourceColor {
    if (this.forceTheme === 'light') return Colors.exportCardLightSecondary;
    if (this.forceTheme === 'dark') return Colors.exportCardDarkSecondary;
    return Colors.secondary;
  }

  private effectiveCanvas(): ResourceColor {
    if (this.forceTheme === 'light') return Colors.exportCardLightSurface;
    if (this.forceTheme === 'dark') return Colors.exportCardDarkSurface;
    return Colors.codeCanvas;
  }

  private effectiveBorder(): ResourceColor {
    if (this.forceTheme === 'light') return Colors.exportCardLightBorder;
    if (this.forceTheme === 'dark') return Colors.exportCardDarkBorder;
    return PhoneStyle.cardBorder(this.isDarkTheme());
  }

  aboutToAppear(): void {
    // Export snapshots use a forced theme and may never cross a viewport boundary.
    if (this.forceTheme !== 'auto') void this.loadDiagram();
  }

  aboutToDisappear(): void {
    this.visible = false;
    this.retireDiagram();
  }

  @Monitor('kind', 'source', 'points', 'forceTheme', 'env.dark')
  sourceChanged(): void {
    this.retireDiagram();
    this.entry = undefined;
    this.cardHeight = 0;
    this.failedReason = '';
    this.loading = true;
    if (this.visible || this.forceTheme !== 'auto') void this.loadDiagram();
  }

  private visibilityChanged(visible: boolean): void {
    if (visible === this.visible) return;
    this.visible = visible;
    if (this.forceTheme !== 'auto') return;
    // A fullscreen viewer can cover its source row; it still owns the displayed pixels.
    if (this.zoomDialog) return;
    if (visible) void this.loadDiagram();
    else this.retireDiagram();
  }

  private retireDiagram(): void {
    this.ticket++;
    this.cancelHandle?.cancel();
    this.cancelHandle = undefined;
    this.closeZoomViewer();
    const pm = this.pixelMap;
    this.pixelMap = undefined;
    try { void pm?.release().catch((): void => {}); } catch (_) {}
  }

  private closeZoomViewer(): void {
    const dialog = this.zoomDialog;
    this.zoomDialog = undefined;
    if (dialog) {
      try { dialog.close(); } catch (_) {}
    }
  }

  private async loadDiagram(): Promise<void> {
    const ticket = ++this.ticket;
    this.cancelHandle?.cancel();
    if (!canRenderMarkdownSource(this.kind, this.source) || !Number.isFinite(this.points) || this.points <= 0) {
      this.loading = false;
      return;
    }
    const handle = createMarkdownRenderCancelHandle();
    this.cancelHandle = handle;
    this.loading = true;
    this.failedReason = '';
    try {
      const result = await this.queue.render(
        this.kind,
        this.source,
        this.isDarkTheme(),
        this.points,
        this.getUIContext().getHostContext(),
        handle
      );
      if (ticket !== this.ticket || handle.cancelled) return;
      // The host clamps before reporting dimensions. An edge at the cap can be cropped;
      // keep the complete selectable source instead of presenting an incomplete diagram.
      if (!(result.widthVp >= 1 && result.widthVp < RENDER_MAX_WIDTH_VP &&
        result.heightVp >= 1 && result.heightVp < 4096)) return;
      const pm = await this.queue.decodePixelMap(result);
      if (ticket !== this.ticket || handle.cancelled) {
        try { await pm?.release(); } catch (_) {}
        return;
      }
      if (!pm) return;
      const geometry: DiagramGeometry = { widthVp: result.widthVp, heightVp: result.heightVp };
      this.entry = geometry;
      this.pixelMap = pm;
    } catch (err) {
      if (ticket !== this.ticket || handle.cancelled) return;
      const msg = err instanceof Error ? err.message : '';
      this.failedReason = msg === 'renderer_unavailable' || msg === 'render_cancelled' ? '' : msg.slice(0, 160);
    } finally {
      if (ticket === this.ticket) {
        this.cancelHandle = undefined;
        this.loading = false;
        if (!this.pixelMap) this.entry = undefined;
      }
    }
  }

  @Builder zoomContent(dialog: promptAction.DialogController) {
    MarkdownDiagramZoomViewer({
      kind: this.kind,
      source: this.source,
      pixelMap: this.pixelMap,
      naturalWidthVp: this.entry?.widthVp ?? 320,
      naturalHeightVp: this.entry?.heightVp ?? 180,
      dark: this.isDarkTheme(),
      onClose: (): void => dialog.close()
    })
  }

  private zoomDismissed(dialog: promptAction.DialogController): void {
    if (this.zoomDialog !== dialog) return;
    this.zoomDialog = undefined;
    if (!this.visible && this.forceTheme === 'auto') this.retireDiagram();
  }

  private openZoomViewer(): void {
    if (this.zoomDialog) return;
    const dialog = new promptAction.DialogController();
    this.zoomDialog = dialog;
    this.getUIContext().getPromptAction().presentCustomDialog(() => this.zoomContent(dialog), dialog, {
      width: '100%',
      height: '100%',
      alignment: DialogAlignment.Center,
      cornerRadius: 0,
      maskColor: Color.Transparent,
      backgroundColor: Color.Transparent,
      backgroundBlurStyle: BlurStyle.NONE,
      transition: this.env.reduceMotion
        ? TransitionEffect.IDENTITY
        : TransitionEffect.OPACITY.combine(TransitionEffect.scale({ x: 0.94, y: 0.94 })).animation(Motion.reveal(this.env.reduceMotion)),
      onDidDisappear: (): void => this.zoomDismissed(dialog)
    }).catch((): void => this.zoomDismissed(dialog));
  }

  @Computed get titleLabel(): string {
    return tr(this.kind === 'mermaid' ? 'diagram_chart_title' : 'diagram_formula_title');
  }

  @Computed get previewText(): string {
    const text = this.kind === 'mermaid' ? this.source : formatMathFallback(this.source) || this.source;
    return text.length > 2048 ? text.slice(0, 2048) + '…' : text;
  }

  build() {
    Column({ space: Tokens.spaceXs }) {
      if (this.pixelMap && this.entry) {
        Column({ space: Tokens.spaceXs }) {
          Scroll() {
            Image(this.pixelMap)
              .width(this.entry!.widthVp)
              .height(this.entry!.heightVp)
              .objectFit(ImageFit.Contain)
              .colorFilter(this.kind !== 'mermaid' ? makeTintFilter(this.effectiveInk()) : undefined)
              .id(this.kind === 'mermaid' ? 'diagram.rendered.mermaid' : 'diagram.rendered.math')
          }
          .scrollable(ScrollDirection.Horizontal)
          .scrollBar(BarState.Auto)
          .align(Alignment.TopStart)
          .width('100%')
          .clip(true)

          Row({ space: Tokens.spaceXs }) {
            Text(this.titleLabel)
              .fontSize(Tokens.typeSize('label', this.env.isCompactSlab))
              .minFontScale(Tokens.typeMinScale('label'))
              .maxFontScale(Tokens.typeMaxScale('label'))
              .fontColor(this.effectiveSecondary())
            Text(tr('diagram_zoom_hint'))
              .fontSize(Tokens.typeSize('label', this.env.isCompactSlab))
              .minFontScale(Tokens.typeMinScale('label'))
              .maxFontScale(Tokens.typeMaxScale('label'))
              .fontColor(this.effectiveSecondary())
              .layoutWeight(1)
            SymbolGlyph($r('sys.symbol.arrow_up_left_and_arrow_down_right'))
              .fontSize('12vp')
              .fontColor([this.effectiveSecondary()])
          }
          .width('100%')
          .alignItems(VerticalAlign.Center)
        }
        .width('100%')
        .padding(Tokens.spaceM)
        .backgroundColor(this.effectiveCanvas())
        .borderRadius(Tokens.radiusCard)
        .border({ width: PhoneStyle.surfaceEdgeWidth(0.5), color: this.effectiveBorder(), radius: Tokens.radiusCard })
        .onClick((): void => this.openZoomViewer())
        .accessibilityText(this.titleLabel + ' · ' + tr('diagram_zoom_hint'))
        .id('markdown.diagram.card')
        .onSizeChange((_old: SizeOptions, size: SizeOptions): void => {
          const height = Number(size.height);
          if (Number.isFinite(height) && height > 0) this.cardHeight = height;
        })
      } else if (this.entry) {
        // Preserve the scroll anchor while the row has no pixels. No zoom action on a placeholder.
        Row().width('100%').height(this.cardHeight || this.entry!.heightVp)
          .hitTestBehavior(HitTestMode.None).accessibilityLevel('no')
      } else {
        Column({ space: Tokens.spaceSm }) {
          Flex({ wrap: FlexWrap.Wrap, alignItems: ItemAlign.Center, alignContent: FlexAlign.Center, space: { main: LengthMetrics.vp(Tokens.spaceS), cross: LengthMetrics.vp(Tokens.spaceXs) } }) {
            Row({ space: Tokens.spaceXs }) {
              SymbolGlyph(this.kind === 'mermaid' ? $r('sys.symbol.arrow_triangle_divide') : $r('sys.symbol.code'))
                .fontSize('13vp')
                .fontColor([Colors.link])
              Text(this.titleLabel)
                .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
                .minFontScale(Tokens.typeMinScale('caption'))
                .maxFontScale(Tokens.typeMaxScale('caption'))
                .fontWeight(FontWeight.Medium)
                .fontColor(this.effectiveInk())
            }
            if (this.loading) {
              LoadingProgress().width(13).height(13).color(this.effectiveSecondary())
            } else {
              Text(this.failedReason
                ? tr('diagram_render_failed').replace('{reason}', this.failedReason)
                : tr('diagram_render_fallback'))
                .fontSize(Tokens.typeSize('label', this.env.isCompactSlab))
                .minFontScale(Tokens.typeMinScale('label'))
                .maxFontScale(Tokens.typeMaxScale('label'))
                .fontColor(this.failedReason ? Colors.danger : this.effectiveSecondary())
            }
            Blank()
            SymbolGlyph(Symbols.expand).fontSize('12vp').fontColor([this.effectiveSecondary()])
          }
          .width('100%')

          if (this.kind === 'displayMath') {
            Scroll() {
              Text(this.previewText)
                .fontSize(Tokens.typeSize('bodyReading', this.env.isCompactSlab))
                .minFontScale(Tokens.typeMinScale('bodyReading'))
                .maxFontScale(Tokens.typeMaxScale('bodyReading'))
                .fontFamily('monospace')
                .fontColor(this.effectiveInk())
                .maxLines(8)
                .textOverflow({ overflow: TextOverflow.Ellipsis })
                .copyOption(CopyOptions.LocalDevice)
            }
            .scrollable(ScrollDirection.Horizontal)
            .align(Alignment.TopStart)
            .scrollBar(BarState.Auto)
            .width('100%')
            .clip(true)
          } else {
            Text(extractMermaidSummary(this.source))
              .fontSize(Tokens.typeSize('secondary', this.env.isCompactSlab))
              .minFontScale(Tokens.typeMinScale('secondary'))
              .maxFontScale(Tokens.typeMaxScale('secondary'))
              .fontWeight(FontWeight.Medium)
              .fontColor(this.effectiveInk())
              .wordBreak(WordBreak.BREAK_WORD)
              .width('100%')
            Text(this.previewText)
              .fontFamily('monospace')
              .fontSize(Tokens.typeSize('codeBlock', this.env.isCompactSlab))
              .minFontScale(Tokens.typeMinScale('codeBlock'))
              .maxFontScale(Tokens.typeMaxScale('codeBlock'))
              .fontColor(this.effectiveSecondary())
              .wordBreak(WordBreak.BREAK_WORD)
              .copyOption(CopyOptions.LocalDevice)
              .maxLines(8)
              .textOverflow({ overflow: TextOverflow.Ellipsis })
              .width('100%')
          }
        }
        .width('100%')
        .padding(Tokens.spaceM)
        .backgroundColor(this.effectiveCanvas())
        .borderRadius(Tokens.radiusCard)
        .border({ width: PhoneStyle.surfaceEdgeWidth(0.5), color: this.effectiveBorder(), radius: Tokens.radiusCard })
        .onClick((): void => this.openZoomViewer())
        .accessibilityText(this.titleLabel + ' · ' + tr('diagram_zoom_hint'))
        .id('markdown.diagram.fallback')
      }
    }
    .width('100%')
    .alignItems(HorizontalAlign.Start)
    .onVisibleAreaChange([0], (_increasing: boolean, ratio: number): void => this.visibilityChanged(ratio > 0))
  }
}
