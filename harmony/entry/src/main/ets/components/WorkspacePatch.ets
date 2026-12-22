import { Colors } from '../design/Colors';
import { Tokens } from '../design/Tokens';
import { nativeEnvironment } from '../platform/NativeEnvironment';
import { PatchLine, patchLines } from '../models/WorkspaceBrowser';

@Builder
export function patchScrollCue() {
  Stack({ alignContent: Alignment.Center }) {
    SymbolGlyph($r('sys.symbol.arrow_left_arrow_right')).fontSize('14vp').fontColor([Colors.secondary])
  }
  .width(Tokens.spaceXl).height(Tokens.spaceXl)
  .borderRadius({ topLeft: Tokens.radiusCapsule, bottomLeft: Tokens.radiusCapsule })
  .linearGradient({ direction: GradientDirection.Right,
    colors: [[Colors.codeCanvasTransparent, 0], [Colors.codeCanvas, 1]] })
  .hitTestBehavior(HitTestMode.None).accessibilityLevel('no')
}

@ComponentV2
export struct WorkspacePatch {
  @Require @Param patch:string;
  @Param fileOnly:boolean = false;
  @Param compact:boolean = false;
  @Param showOverflowCue:boolean = true;
  // A host that draws the cue itself sets showOverflowCue=false and observes the scroll extent.
  @Event onPatchWidth?: (width: number) => void;
  @Local available:number = 320;
  @Computed get lines():PatchLine[] { return patchLines(this.patch, this.fileOnly); }
  @Computed get isCompact(): boolean { return this.compact || nativeEnvironment.isCompactSlab || Tokens.isCompactWidth(this.available); }
  private codeScale(): number {
    return Math.max(Tokens.typeMinScale('codeBlock'), Math.min(Tokens.typeMaxScale('inlineCode'), nativeEnvironment.fontScale || 1));
  }
  @Computed get lineWidth(): number {
    const columns = this.lines.reduce((n: number, line: PatchLine) => Math.max(n, line.text.length), 0);
    const scale = this.codeScale();
    const width = this.compact ? (columns + 15) * 7.4 * scale + Tokens.spaceM : (columns * 7.8 + 80) * scale;
    return Math.min(36000, Math.ceil(width));
  }
  @Computed get cueClearance(): number {
    return this.available > 0 && this.lineWidth > this.available ? Tokens.spaceXl : 0;
  }
  @Computed get contentWidth(): number {
    return Math.max(this.available, this.lineWidth + this.cueClearance);
  }
  private gutter(line:PatchLine):string {
    const sign=line.kind==='added' ? '+' : line.kind==='removed' ? '−' : ' ';
    return line.oldLine.padStart(5,' ') + line.newLine.padStart(5,' ') + ' ' + sign + ' ';
  }
  private body(line:PatchLine):string {
    return line.kind==='added' || line.kind==='removed' || line.kind==='context' ? line.text.slice(1) : line.text;
  }
  private fill(kind:string):ResourceColor {
    if (kind==='added') return this.compact ? Colors.codeAddedFill : Colors.patchAddedFill;
    if (kind==='removed') return this.compact ? Colors.codeRemovedFill : Colors.patchRemovedFill;
    if (kind==='hunk') return this.compact ? Colors.codeHunk : Colors.control;
    return Color.Transparent;
  }
  @Builder patchScroller() {
    Scroll() {
      List() {
        Repeat<PatchLine>(this.lines).each((entry:RepeatItem<PatchLine>) => {
          ListItem() {
            Row({space:this.compact ? 0 : 3}) {
              if (this.compact) {
                Text(this.gutter(entry.item)).constraintSize({minWidth:96*this.codeScale()}).fontSize(Tokens.typeSize('codeBlock', this.isCompact))
                  .minFontScale(Tokens.typeMinScale('codeBlock')).maxFontScale(Tokens.typeMaxScale('inlineCode'))
                  .lineHeight(Tokens.typeLineHeightVp('codeBlock', nativeEnvironment.fontScale, this.isCompact))
                  .fontFeature(Tokens.tabularNumerals).fontFamily('monospace').fontColor(Colors.tertiary)
              } else {
                Text(entry.item.oldLine).constraintSize({minWidth:34*this.codeScale()}).fontSize(Tokens.typeSize('codeBlock', this.isCompact))
                  .minFontScale(Tokens.typeMinScale('codeBlock')).maxFontScale(Tokens.typeMaxScale('inlineCode'))
                  .fontFeature(Tokens.tabularNumerals).fontFamily('monospace').fontColor(Colors.secondary).textAlign(TextAlign.End)
                Text(entry.item.newLine).constraintSize({minWidth:34*this.codeScale()}).fontSize(Tokens.typeSize('codeBlock', this.isCompact))
                  .minFontScale(Tokens.typeMinScale('codeBlock')).maxFontScale(Tokens.typeMaxScale('inlineCode'))
                  .fontFeature(Tokens.tabularNumerals).fontFamily('monospace').fontColor(Colors.secondary).textAlign(TextAlign.End)
              }
              Text((this.compact ? this.body(entry.item) : entry.item.text) || ' ').layoutWeight(1)
                .fontSize(Tokens.typeSize('codeBlock', this.isCompact))
                .minFontScale(Tokens.typeMinScale('codeBlock')).maxFontScale(Tokens.typeMaxScale('inlineCode'))
                .lineHeight(Tokens.typeLineHeightVp('codeBlock', nativeEnvironment.fontScale, this.isCompact)).fontFamily('monospace')
                .fontColor(entry.item.kind==='hunk' || entry.item.kind==='meta' ? Colors.secondary : Colors.ink)
                .copyOption(CopyOptions.LocalDevice)
            }.width(this.contentWidth).constraintSize({minHeight:16*this.codeScale()}).alignItems(VerticalAlign.Top)
              .padding({ right: this.cueClearance })
              .backgroundColor(this.fill(entry.item.kind))
          }.width(this.contentWidth)
        }).key((line:PatchLine,index:number) => String(index)+':'+line.kind+':'+line.oldLine+':'+line.newLine+':'+line.text).virtualScroll({totalCount:this.lines.length,reusable:false})
      }.width(this.contentWidth).height('100%').padding({top:this.compact ? 6 : 0,bottom:this.compact ? 6 : 0})
        .onSizeChange((_: SizeOptions, size: SizeOptions): void => { this.onPatchWidth?.(Number(size.width)); })
    }.scrollable(ScrollDirection.Horizontal).width('100%').height('100%').align(Alignment.TopStart)
      .onAreaChange((_:Area,a:Area) => this.available=Number(a.width)).id('session.git.patch')
  }
  build() {
    Stack({ alignContent: Alignment.End }) {
      this.patchScroller()
      if (this.showOverflowCue && this.cueClearance > 0) {
        patchScrollCue()
      }
    }.width('100%').height('100%')
  }
}
