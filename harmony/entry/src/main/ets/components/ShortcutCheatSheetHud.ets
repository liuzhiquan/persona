import { LengthMetrics } from '@kit.ArkUI';
import { KeyCode } from '@kit.InputKit';
import { Colors } from '../design/Colors';
import { Motion } from '../design/Motion';
import { PersonaSectionLabel, PersonaSheetHeader } from '../design/NormalizedPrimitives';
import { PhoneStyle } from '../design/PhoneStyle';
import { Tokens } from '../design/Tokens';
import { tr } from '../design/Strings';
import { filterShortcutCatalog, groupedShortcutCatalog, shortcutHint, shortcutTitle } from '../core/KeyboardShortcuts';
import type { ShortcutCatalogGroup, ShortcutCatalogItem } from '../core/KeyboardShortcuts';
import { NativeFloatWindow, nativeFloatWindow } from '../platform/NativeFloatWindow';
import { Haptics } from '../platform/Haptics';
import { NativeEnvironment, nativeEnvironment } from '../platform/NativeEnvironment';

/**
 * Hardware keyboard shortcut cheat-sheet modal HUD (`Ctrl/⌘ + /`) grouping all
 * navigation, pane cycling, command palette, list triage, composer, and workbench
 * bindings with tactile keycap badges and instant multi-token filtering.
 */
@ComponentV2
export struct ShortcutCheatSheetHud {
  @Param supportsInspector: boolean = false;
  @Param isWide: boolean = true;
  @Event onClose: () => void = () => {};
  @Local private env: NativeEnvironment = nativeEnvironment;
  @Local private query: string = '';
  @Local private windows: NativeFloatWindow = nativeFloatWindow;
  private readonly results: Scroller = new Scroller();
  private filterFocused: boolean = false;
  private composing: boolean = false;

  private focusHudControl(id: string): void {
    try { this.getUIContext().getFocusController().requestFocus(id); } catch (_) {}
  }

  private handleHudKey(event: KeyEvent): boolean {
    if (event.type !== KeyType.Down) return false;
    const escape = event.keyCode === KeyCode.KEYCODE_ESCAPE;
    const next = event.keyCode === KeyCode.KEYCODE_PAGE_DOWN;
    const tab = event.keyCode === KeyCode.KEYCODE_TAB;
    const cycle = tab || event.keyCode === KeyCode.KEYCODE_F6;
    if (!escape && !cycle && !next && event.keyCode !== KeyCode.KEYCODE_PAGE_UP) return false;
    const command = event.metaKey > 0 || event.getModifierKeyState?.(['Ctrl']) === true;
    if (command !== tab || event.getModifierKeyState?.(['Alt']) ||
      (!cycle && event.getModifierKeyState?.(['Shift']))) return false;
    if (cycle) {
      event.stopPropagation();
      this.focusHudControl(this.filterFocused ? 'shortcut.hud.close' : 'shortcut.hud.filter');
      return true;
    }
    if (escape) {
      event.stopPropagation();
      this.onClose();
      return true;
    }
    if (this.composing || !this.filteredGroups.length) return false;
    this.results.scrollPage({ next: next });
    event.stopPropagation();
    return true;
  }

  private setFilterFocus(focused: boolean): void {
    if (this.filterFocused === focused) return;
    this.filterFocused = focused;
    if (focused) this.env.enterTextInput();
    else this.env.leaveTextInput();
  }

  aboutToDisappear(): void { this.setFilterFocus(false); }

  @Computed get catalogGroups(): ShortcutCatalogGroup[] {
    const canOpen = this.supportsInspector && !this.env.isCompactSlab;
    const canDetach = canOpen && this.windows.hasWindowStage();
    return groupedShortcutCatalog(this.supportsInspector, this.isWide, {
      code: canDetach || this.windows.codeSubWindowOpen,
      screen: canDetach || this.windows.screenSubWindowOpen,
      pulse: (canOpen && this.windows.floatViewSupported) || this.windows.floatPulseActive
    });
  }

  @Computed get filteredGroups(): ShortcutCatalogGroup[] {
    return filterShortcutCatalog(this.catalogGroups, this.query, (key: string): string => tr(key));
  }

  @Builder keycapBadge(label: string) {
    Text(label)
      .fontSize(Tokens.typeSize('label', this.env.isCompactSlab))
      .minFontScale(Tokens.typeMinScale('label'))
      .maxFontScale(Tokens.typeMaxScale('label'))
      .fontFamily('monospace')
      .fontFeature(Tokens.tabularNumerals)
      .fontWeight(FontWeight.Medium)
      .fontColor(Colors.ink)
      .padding({ left: Tokens.spaceS, right: Tokens.spaceS, top: Tokens.spaceXxs + 1, bottom: Tokens.spaceXxs + 1 })
      .backgroundColor(Colors.sheetControl)
      .borderRadius(Tokens.radiusBadge)
      .border({
        width: PhoneStyle.surfaceEdgeWidth(0.5),
        color: Colors.hairlineGlass,
        radius: Tokens.radiusBadge
      })
      .maxLines(1)
  }

  @Builder shortcutRow(item: ShortcutCatalogItem) {
    Flex({
      wrap: FlexWrap.Wrap, alignItems: ItemAlign.Center, alignContent: FlexAlign.Center, justifyContent: FlexAlign.SpaceBetween,
      space: { main: LengthMetrics.vp(Tokens.spaceS), cross: LengthMetrics.vp(Tokens.spaceXs) }
    }) {
      Text(shortcutTitle(item, tr))
        .fontSize(Tokens.typeSize('secondary', this.env.isCompactSlab))
        .minFontScale(Tokens.typeMinScale('secondary'))
        .maxFontScale(Tokens.typeMaxScale('secondary'))
        .fontColor(Colors.ink)
      Row({ space: Tokens.spaceXs }) {
        ForEach(item.keys.slice(), (keyLabel: string, index: number) => {
          this.keycapBadge(keyLabel)
        }, (keyLabel: string, index: number) => item.id + ':k:' + String(index) + ':' + keyLabel)
      }
    }
    .width('100%')
    .constraintSize({ minHeight: Tokens.controlTouch })
    .padding({ left: Tokens.spaceM, right: Tokens.spaceM, top: Tokens.spaceSm, bottom: Tokens.spaceSm })
    .accessibilityGroup(true)
    .accessibilityText(shortcutTitle(item, tr) + ' · ' + shortcutHint(item))
    .id('shortcut.hud.item.' + item.id)
  }

  @Builder groupCard(group: ShortcutCatalogGroup) {
    Column({ space: Tokens.spaceXs }) {
      PersonaSectionLabel({ text: tr(group.titleKey), trailing: String(group.items.length) })
      Column() {
        ForEach(group.items.slice(), (item: ShortcutCatalogItem, index: number) => {
          if (index > 0) {
            Divider().strokeWidth(Tokens.divider).color(Colors.divider).margin({ left: Tokens.spaceM })
          }
          this.shortcutRow(item)
        }, (item: ShortcutCatalogItem) => item.id + ':' + item.titleKey)
      }
      .width('100%')
      .backgroundColor(Colors.sheetCard)
      .borderRadius(PhoneStyle.cardRadius)
      .border({
        width: PhoneStyle.surfaceEdgeWidth(0.5),
        color: this.env.dark ? Colors.hairlineGlass : PhoneStyle.cardBorder(this.env.dark),
        radius: PhoneStyle.cardRadius
      })
      .shadow(PhoneStyle.cardElevation(this.env.dark))
      .clip(true)
    }
    .width(this.isWide && this.env.fontScale <= 1.3 && this.env.morphMetrics.allowMultiColumnCards ? '48.5%' : '100%')
    .alignItems(HorizontalAlign.Start)
    .id('shortcut.hud.group.' + group.category)
  }

  build() {
    Stack({ alignContent: Alignment.Center }) {
      Column()
        .width('100%')
        .height('100%')
        .backgroundColor(Colors.subtleScrim)
        .onClick(() => {
          Haptics.tap();
          this.onClose();
        })
        .accessibilityText(tr('close'))
        .id('shortcut.hud.backdrop')

      Column({ space: Tokens.spaceM }) {
        PersonaSheetHeader({
          title: tr('workstation_shortcuts_title'),
          subtitle: tr('workstation_shortcuts_subtitle'),
          trailingShortcut: '⌘/',
          closeIdentity: 'shortcut.hud.close',
          showDivider: true,
          onClose: () => {
            Haptics.semantic('command_execute');
            this.onClose();
          }
        })

        Row() {
          Search({
            value: this.query,
            placeholder: tr('workstation_shortcuts_filter_placeholder')
          })
            .width('100%')
            .constraintSize({ minHeight: 44 })
            .margin(0)
            .textFont({ size: Tokens.cappedFontVp('secondary', this.env.fontScale, this.env.isCompactSlab) })
            .placeholderFont({ size: Tokens.cappedFontVp('secondary', this.env.fontScale, this.env.isCompactSlab) })
            .minFontScale(Tokens.typeMinScale('secondary'))
            .maxFontScale(Tokens.typeMaxScale('secondary'))
            .fontColor(Colors.ink)
            .placeholderColor(Colors.secondary)
            .backgroundColor(Colors.sheetControl)
            .caretStyle({ color: Colors.action })
            .cancelButton({ style: this.query.length > 0 ? CancelButtonStyle.INPUT : CancelButtonStyle.INVISIBLE })
            .accessibilityText(tr('workstation_shortcuts_filter_placeholder'))
            .defaultFocus(true)
            .onAppear((): void => this.focusHudControl('shortcut.hud.filter'))
            .onKeyPreIme((event: KeyEvent): boolean => !this.composing && this.handleHudKey(event))
            .onFocus((): void => this.setFilterFocus(true))
            .onBlur((): void => {
              this.composing = false;
              this.setFilterFocus(false);
            })
            .onChange((value: string, preview?: PreviewText): void => {
              this.composing = !!preview?.value;
              this.query = value;
            })
            .id('shortcut.hud.filter')
        }
        .width('100%')
        .padding({ left: Tokens.spaceL, right: Tokens.spaceL })

        if (this.filteredGroups.length === 0) {
          Column() {
            Text(tr('workstation_shortcuts_filter_empty'))
              .fontSize(Tokens.typeSize('secondary', this.env.isCompactSlab))
              .minFontScale(Tokens.typeMinScale('secondary'))
              .maxFontScale(Tokens.typeMaxScale('secondary'))
              .fontColor(Colors.secondary)
              .textAlign(TextAlign.Center)
              .id('shortcut.hud.empty')
          }
          .width('100%')
          .layoutWeight(1)
          .justifyContent(FlexAlign.Center)
          .alignItems(HorizontalAlign.Center)
          .padding({ left: Tokens.spaceL, right: Tokens.spaceL, bottom: Tokens.spaceXl })
        } else {
          Scroll(this.results) {
            Flex({
              wrap: FlexWrap.Wrap,
              alignItems: ItemAlign.Start,
              alignContent: FlexAlign.Start,
              justifyContent: FlexAlign.SpaceBetween,
              space: { main: LengthMetrics.vp(Tokens.spaceM), cross: LengthMetrics.vp(Tokens.spaceM) }
            }) {
              ForEach(this.filteredGroups, (group: ShortcutCatalogGroup) => {
                this.groupCard(group)
              }, (group: ShortcutCatalogGroup) => group.category + ':' + String(group.items.length) + ':' + group.items.map((it: ShortcutCatalogItem) => it.id).join(','))
            }
            .width('100%')
            .padding({ left: Tokens.spaceL, right: Tokens.spaceL, bottom: Tokens.spaceXl })
          }
          .width('100%')
          .layoutWeight(1)
          .align(Alignment.TopStart)
          .scrollBar(BarState.Auto)
        }
      }
      .width(this.isWide ? this.env.morphMetrics.modalWidthPercent : '94%')
      .height(this.isWide ? '78%' : '82%')
      .constraintSize({ maxWidth: this.env.morphMetrics.modalMaxWidthVp, maxHeight: '84%' })
      .backgroundColor(Colors.elevatedGlass)
      .backgroundBlurStyle(BlurStyle.COMPONENT_THICK)
      .borderRadius(Tokens.radiusPanel)
      .border({
        width: PhoneStyle.surfaceEdgeWidth(0.5),
        color: PhoneStyle.floatingBorder(this.env.dark),
        radius: Tokens.radiusPanel
      })
      .shadow(PhoneStyle.floatingElevation(this.env.dark))
      .clip(true)
      .transition(Motion.fadeScale(this.env.reduceMotion, 0.94))
      .id('shortcut.hud.card')
    }
    .width('100%')
    .height('100%')
    .onKeyEvent((event: KeyEvent): boolean => this.handleHudKey(event))
    .id('shortcut.hud.sheet')
  }
}
