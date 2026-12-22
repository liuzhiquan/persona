import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import test from 'node:test';
import {
  clampFontScale, contrastRatio, darkElevationSpec, meetsWcagAA, meetsWcagAAA,
  parseHexColor, relativeLuminance, scaledControlMinHeight, scaledLineHeight
} from '../entry/src/main/ets/core/VisualAccessibilityAudit.ts';
import { gitReviewFilePatch } from '../entry/src/main/ets/core/TurnChanges.ts';

const root = new URL('../entry/src/main/', import.meta.url);
const read = path => readFileSync(new URL(path, root), 'utf8');
const component = name => read(`ets/components/${name}.ets`);
const ets = path => import('data:text/javascript;base64,' + Buffer.from(stripTypeScriptTypes(read(path))).toString('base64'));
const { Tokens } = await ets('ets/design/Tokens.ets');
const { patchLines } = await ets('ets/models/WorkspaceBrowser.ets');
const scales = [0.85, 1, 1.15, 1.28, 1.35, 1.5, 1.75, 2];

// Exercise the actual ArkUI layout expressions without mounting a native component.
function computed(source, ...names) {
  const getters = names.map(name => {
    const match = source.match(new RegExp(`@Computed (get ${name}\\([^]*?\\n  })`));
    assert.ok(match, name);
    return match[1];
  });
  return new Function('Tokens', 'return ' + stripTypeScriptTypes(`new class {\n${getters.join('\n')}\n}()`))(Tokens);
}

test('WCAG: exact sRGB luminance, ordered ARGB compositing and unrounded thresholds', () => {
  assert.equal(relativeLuminance('#000000'), 0);
  assert.equal(relativeLuminance('#FF0000'), 0.2126);
  assert.equal(contrastRatio('#ffffff', '#000000'), 21);
  assert.equal(contrastRatio('#00123456', '#ABCDEF'), 1);
  assert.equal(relativeLuminance('#80FFFFFF', '#000000'), relativeLuminance('#808080'));
  assert.equal(contrastRatio('#FF000000', '#80FFFFFF', '#000000'), contrastRatio('#000000', '#808080'));
  assert.ok(Math.abs(contrastRatio('#80000000', '#FFFFFF') - 4.0041) < 0.0001);
  for (const invalid of ['', 'FFFFFF', '#00', '#FF00FF0', '#GH0000']) assert.throws(() => parseHexColor(invalid));
  assert.throws(() => contrastRatio('#FFFFFF', '#000000', '#80000000'));
  assert.equal(meetsWcagAA('#767676', '#FFFFFF'), true);
  assert.equal(meetsWcagAA('#777777', '#FFFFFF'), false);
  assert.equal(meetsWcagAA('#777777', '#FFFFFF', true), true);
  assert.equal(meetsWcagAA('#999999', '#FFFFFF', true), false);
  assert.equal(meetsWcagAAA('#595959', '#FFFFFF'), true);
  assert.equal(meetsWcagAAA('#606060', '#FFFFFF'), false);
  assert.equal(meetsWcagAAA('#767676', '#FFFFFF', true), true);
});

function palette(mode) {
  const dir = `resources/${mode}/element/`;
  const colors = new Map();
  for (const file of readdirSync(new URL(dir, root)).filter(name => /color.*\.json$/.test(name))) {
    for (const { name, value } of JSON.parse(read(dir + file)).color) {
      assert.ok(!colors.has(name), `duplicate ${mode}/${name}`);
      parseHexColor(value);
      colors.set(name, value);
    }
  }
  return name => {
    assert.ok(colors.has(name), `missing ${mode}/${name}`);
    return colors.get(name);
  };
}

for (const mode of ['base', 'dark']) {
  test(`${mode}: normal text meets AA on canvas, card, elevated and control surfaces`, () => {
    const color = palette(mode);
    const check = (ink, fill, canvas = 'persona_canvas') => {
      const ratio = contrastRatio(color(ink), color(fill), color(canvas));
      assert.ok(ratio >= 4.5, `${mode}: ${ink} on ${fill} over ${canvas} = ${ratio.toFixed(4)}`);
    };
    // Resource roles, not runtime overrides: needs is the link blue, working
    // the warning ink and positive the success ink. Marks and washes aren't text.
    const inks = ['ink', 'secondary', 'needs', 'brand', 'danger', 'working', 'dock_warning', 'unread', 'positive',
      'diff_added', 'diff_removed'];
    const surfaces = ['canvas', 'surface', 'grouped', 'sheet_background', 'sheet_card', 'sheet_control', 'control',
      'elevated_glass', 'glass_surface', 'list_background', 'selection', 'subtle', 'beautiful_surface', 'beautiful_control',
      'plan_surface', 'code_canvas', 'code_surface', 'v35_page', 'v35_card', 'v35_inset'].map(name => `persona_${name}`);
    surfaces.push('activity_sheet_fill', 'activity_task_card', 'todo_notice_fill');
    for (const ink of inks) for (const fill of surfaces) check(`persona_${ink}`, fill);
    for (const role of ['needs', 'working', 'unread', 'danger', 'ai', 'teal']) check(`persona_${role}`, `persona_${role}_wash`);
    for (const kind of ['added', 'removed']) {
      check(`persona_diff_${kind}`, `persona_code_${kind}_fill`, 'persona_code_canvas');
      check(`persona_diff_${kind}`, `persona_diff_${kind}_background`);
    }
    check('persona_secondary', 'persona_code_hunk');
    // Selected filter fills have their own dedicated on-fill text, never canvas ink.
    for (const role of ['phone_agent_count', 'phone_agent_quick', 'phone_agent_recommended', 'phone_filter',
      'phone_filter_count', 'phone_filter_mark', 'phone_filter_segment']) check(`${role}_ink`, `${role}_fill`);
  });
}

test('floating surfaces use a visible rim in dark mode as well as a shadow', () => {
  const dark = darkElevationSpec(), light = darkElevationSpec(false), color = palette('dark');
  assert.ok(dark.borderWidthVp > light.borderWidthVp && light.borderWidthVp > 0);
  assert.ok(dark.shadowRadiusVp > dark.shadowOffsetVp && dark.shadowOffsetVp > 0);
  assert.ok(contrastRatio(color('persona_glass_rim'), color('persona_control')) > 1.5);
  assert.ok(relativeLuminance(color('persona_floating_shadow'), color('persona_surface')) < relativeLuminance(color('persona_surface')));
});

test('0.85–2×: line height follows role bounds and controls grow without shrinking the hit target', () => {
  assert.deepEqual([0.5, 0.85, 1, 2, 3, NaN, Infinity].map(clampFontScale), [0.85, 0.85, 1, 2, 2, 1, 1]);
  assert.equal(scaledControlMinHeight(10, 1, 0, 30), 44);
  assert.equal(scaledControlMinHeight(18, 2, 8), 52);
  for (const scale of scales) {
    for (const compact of [true, false]) {
      for (const role of ['codeBlock', 'caption', 'cardTitle', 'bodyUi', 'bodyReading', 'buttonPrimary', 'buttonSecondary']) {
        const line = parseFloat(Tokens.typeLineHeightVp(role, scale, compact));
        const effective = Math.min(Tokens.typeMaxScale(role), Math.max(Tokens.typeMinScale(role), scale));
        const font = Tokens.typeSize(role, compact);
        assert.ok(line > font * effective);
        assert.ok(Math.abs(line - scaledLineHeight(font * Tokens.typeLineHeightRatio(role), effective)) <= 1);
      }
      const height = scaledControlMinHeight(Tokens.lineHeightCaption, scale, Tokens.spaceS, Tokens.touch);
      assert.ok(height >= 48 && height >= parseFloat(Tokens.typeLineHeightVp('caption', scale, compact)) + 2 * Tokens.spaceS);
    }
  }
});

test('queue pending and error glyphs share a fixed 12vp slot; text remains role-scaled', () => {
  const chip = component('SessionComposerModeChip');
  assert.match(chip, /SymbolGlyph\(this\.modes\.queueState[^\n]+\s*\.fontSize\('12vp'\)/);
  assert.match(chip, /Text\(this\.queueNote\(\)\)[^]*?minFontScale\(Tokens\.typeMinScale\('caption'\)\)\.maxFontScale\(Tokens\.typeMaxScale\('caption'\)\)/);
});

test('review close target stays centered; only a wide patch needs a horizontal cue', () => {
  const sheet = component('TurnReviewSheet');
  const header = sheet.slice(sheet.indexOf('  build()'), sheet.indexOf('        Scroll()'));
  assert.match(header, /Stack\(\{ alignContent: Alignment.Center \}\)\s*\{\s*SymbolGlyph\(\$r\('sys.symbol.xmark'\)\)\.fontSize\('16vp'\)/);
  assert.match(header, /minWidth: Tokens.controlBar, minHeight: Tokens.controlBar[^]*?flexShrink\(0\)[^]*?floatingBorder[^]*?floatingElevation[^]*?'turn_review.close'[^]*?VerticalAlign.Center/);
  assert.equal(Tokens.controlBar, 44);
  assert.match(sheet, /left: Tokens.page, right: Tokens.page/);
  const workspace = component('WorkspacePatch');
  const sheetLayout = computed(sheet, 'widePatch');
  const patch = computed(workspace, 'lineWidth', 'cueClearance', 'contentWidth');
  const env = { fontScale: 1 };
  const scale = workspace.match(/private codeScale\(\)[^]*?\n  }/)[0];
  patch.codeScale = new Function('Tokens', 'nativeEnvironment',
    'return ' + stripTypeScriptTypes(`new class { ${scale} }().codeScale`))(Tokens, env);
  sheetLayout.patchViewport = patch.available = 360;
  const render = text => patchLines(gitReviewFilePatch({ path: 'long-folder/'.repeat(30),
    hunks: [{ old_start: 1, new_start: 1, lines: [text, '-short'] }] }), true);
  for (const compact of [true, false]) {
    patch.compact = compact;
    env.fontScale = 1;
    patch.lines = render('+short');
    assert.equal(patch.contentWidth, 360, 'file-only mode excludes path headers');
    assert.equal(patch.cueClearance, 0, 'the cue cannot cause overflow');
    sheetLayout.patchWidth = patch.contentWidth;
    assert.equal(sheetLayout.widePatch, false);
    env.fontScale = 2;
    assert.equal(patch.cueClearance, Tokens.spaceXl);
    patch.lines = render('+' + 'x'.repeat(100));
    for (const fontScale of scales) {
      env.fontScale = fontScale;
      sheetLayout.patchWidth = patch.contentWidth;
      assert.equal(sheetLayout.widePatch, true);
      assert.equal(patch.contentWidth - patch.lineWidth, Tokens.spaceXl);
    }
  }
  assert.match(sheet, /Stack\(\{ alignContent: Alignment.End \}\)\s*\{\s*WorkspacePatch\([^]*?showOverflowCue:\s*false[^]*?onPatchWidth:[^]*?\.width\('100%'\)\.height\('100%'\)\s*if \(this.widePatch\) \{\s*patchScrollCue\(\)[^]*?this.patchViewport = Number\(area.width\)/);
  assert.match(workspace, /@Param showOverflowCue:boolean = true;[^]*?Stack\(\{ alignContent: Alignment.End \}\)[^]*?this.patchScroller\(\)\s*if \(this.showOverflowCue && this.cueClearance > 0\) \{\s*patchScrollCue\(\)/);
  assert.match(workspace, /arrow_left_arrow_right'\)\)\.fontSize\('14vp'\)[^]*?GradientDirection.Right[^]*?HitTestMode.None\)\.accessibilityLevel\('no'\)/);
  assert.match(workspace, /\.width\(this.contentWidth\)[^]*?\.padding\(\{ right: this.cueClearance \}\)\s*\.backgroundColor\(this.fill\(entry.item.kind\)\)\s*\}.width\(this.contentWidth\)[^]*?\.width\(this.contentWidth\)[^]*?onPatchWidth\?\.\(Number\(size.width\)\)/);
});

test('permission highlights span the widest visible line and shrink when replaced', () => {
  const diff = component('PermissionDiffView');
  const layout = computed(diff, 'contentWidth');
  layout.env = { fontScale: 1.35, isCompactSlab: true };
  layout.getUIContext = () => ({ px2vp: n => n / 2, getMeasureUtils: () => ({
    measureText: ({ textContent, fontFamily, fontSize }) => {
      assert.equal(fontFamily, 'monospace');
      assert.equal(fontSize, Tokens.cappedFontVp('codeBlock', 1.35, true));
      return textContent.length * 17;
    }
  }) });
  layout.lineText = line => line.text;
  layout.visibleLines = () => [{ text: '+' }, { text: '-'.repeat(101) }, { text: '@@' }];
  assert.equal(layout.contentWidth, 859 + 2 * Tokens.spaceS);
  layout.visibleLines = () => [{ text: '+' }];
  assert.ok(layout.contentWidth < 360);
  assert.match(diff, /Text\(this.lineText\(line\)\)[^]*?\.width\('100%'\)[^]*?\.backgroundColor\(this.lineFill\(line.kind\)\)[^]*?\.width\(Math.max\(this.viewport, this.contentWidth\)\)/);
  assert.match(component('PermissionDiffView'), /@Monitor\('requestKey'\)[^]*?codeScroller.scrollTo\(\{ xOffset: 0, yOffset: 0 \}\)[^]*?Scroll\(this.codeScroller\)/);
  assert.match(component('PermissionDiffView'), /ForEach\(this.visibleLines\(\)[^]*?ScrollDirection.Horizontal[^]*?fadingEdge\(true[^]*?interaction.permission.diff.expand/);
});

test('board and tray keep title and note out of the chevron slot and leave scrollable end space', () => {
  const board = component('AssistantTaskBoard'), panel = component('AssistantTrayPanel');
  for (const [source, name] of [[board, 'boardRowContent'], [panel, 'trayRowContent']]) {
    const row = source.split(`function ${name}`)[1].split('@ComponentV2')[0];
    assert.match(row, /Row\(\{ space: Tokens.spaceM \}\)[^]*?TextOverflow.Ellipsis[^]*?\.alignItems\(HorizontalAlign.Start\)\.layoutWeight\(1\)[^]*?SymbolGlyph\(Symbols.expand\)[^]*?\.flexShrink\(0\)/);
  }
  assert.match(board, /nativeSheetInset\(this.getUIContext\(\), 'tasks-board', this.environment.safeBottomPx\)/);
  assert.match(board, /bottom: Tokens.spaceXl \+ this.bottomInsetVp/);
  const tasks = component('CoreTasksView');
  assert.match(tasks, /@Builder taskRow\([^\n]+\s+Row\(\{ space: Tokens.spaceS \}\)/);
  assert.match(tasks, /\.contentEndOffset\(Tokens.spaceXl\)\s*\.cachedCount\(this.model.listCachedCount\('core_tasks'/);
});

test('pinned plan reserves one measured footer outside faded rows, including when Start wraps above Edit/Dismiss', () => {
  const panel = component('AssistantTrayPanel'), cards = component('AssistantCards');
  assert.match(panel, /Scroll\(this.trayScroller\)[^]*?padding\(\{ bottom: Tokens.spaceM \}\)\s*\.onAreaChange[^]*?height\(this.rowsHeight\)[^]*?fadingEdge\(true\)\.id\('action-tray.rows'\)\s*if \(this.pinnedTrayPlan\) this.pinnedPlanActions/);
  assert.match(cards, /onFooterHeight:[^]*?this.planActionsHeight = height/);
  for (const id of ['tray.plan.start', 'tray.plan.edit', 'assistant.plan.dismiss']) assert.ok(cards.includes(`.id('${id}')`));
  assert.match(panel, /@Computed get combinePinnedScroll\(\): boolean \{/);
  assert.match(panel, /if \(!this.combinePinnedScroll\) \{\s*this.trayHeader\(\)/);
  assert.match(panel, /if \(this.combinePinnedScroll\) \{\s*this.trayHeader\(\)/);
  assert.doesNotMatch(panel, /constraintSize\([^)]*:\s*\{\s*\}\)/);
  const tray = computed(panel, 'pinnedBodyHeight', 'combinePinnedScroll', 'rowsHeight');
  const method = cards.match(/private trayHeight\(\)[^]*?\n  }/)[0];
  const host = new Function('return ' + stripTypeScriptTypes(`new class { ${method} }()`))();
  Object.assign(host, { expandedEntry: 'plan:p', composerHeight: 72, actionBarHeight: 44, pinnedTrayPlan: {}, trayBucket: 'needs' });
  tray.pinnedTrayPlan = host.pinnedTrayPlan;
  for (const scale of scales) {
    tray.headerHeight = scale > 1.25 ? 72 : 44;
    const button = scaledControlMinHeight(20, scale, Tokens.spaceS);
    for (const rows of [1, 2]) for (const room of [420, 583, 900]) for (const content of [64, 1000]) {
      host.planActionsHeight = rows * button + (rows + 1) * Tokens.spaceS + Tokens.hairline;
      host.dockRoom = room;
      tray.measuredRows = host.trayContentHeight = content;
      for (const keyboardHeightPx of [0, 400]) {
        host.environment = { keyboardHeightPx };
        tray.panelHeight = host.trayHeight();
        const outerLimit = Math.floor(room * (keyboardHeightPx ? 1 : 0.8));
        const edgesAndGaps = 8 + 16 + 2 + 3 * 8 + 3 * 4;
        const fixed = host.composerHeight + host.actionBarHeight + host.planActionsHeight + edgesAndGaps;
        const combined = tray.combinePinnedScroll;
        const bodyUsed = combined ? tray.rowsHeight : tray.headerHeight + tray.rowsHeight;
        const total = fixed + bodyUsed;
        assert.ok(total <= outerLimit, `whole dock ${total} exceeds ${outerLimit}`);
        if (fixed + tray.headerHeight + Tokens.touch > outerLimit) {
          assert.equal(combined, true, 'wrapped header leaving less than a touch row combines with rows in one scroller');
          assert.equal(tray.rowsHeight, tray.pinnedBodyHeight);
        } else {
          assert.equal(combined, false);
        }
        if (room === 583 && content === 1000 && !combined) {
          // Force a binding outer limit, even with a multi-line header and two footer rows.
          assert.equal(tray.rowsHeight, outerLimit - fixed - tray.headerHeight);
          assert.equal(total, outerLimit);
        }
        if (content === 64 && room >= 583 && !combined) assert.equal(tray.rowsHeight, content);
      }
    }
  }
  // Small positive remainder (< Tokens.touch) also combines header and rows into one scroller.
  tray.panelHeight = 65 + (8 + 16 + 2 + 3 * 8 + 3 * 4);
  tray.headerHeight = 64;
  tray.measuredRows = 200;
  assert.equal(tray.pinnedBodyHeight, 65);
  assert.equal(tray.combinePinnedScroll, true);
  assert.equal(tray.rowsHeight, 65);
});

test('retry and remove can wrap as whole capsules on compact phones', () => {
  const actions = component('TaskTrayStartActions');
  assert.match(actions, /minHeight: scaledControlMinHeight[^]*?maxWidth: '100%'[^]*?maxLines: 1[^]*?Colors.action[^]*?Colors.onAction/);
  assert.match(actions, /Flex\(\{\s*wrap: FlexWrap.Wrap, alignItems: ItemAlign.Center, alignContent: FlexAlign.Center,\s*space: \{ main: LengthMetrics.vp\(Tokens.spaceS\), cross: LengthMetrics.vp\(Tokens.spaceS\) \}\s*\}\) \{\s*this.action\('retry',[^]*?this.action\('remove',[^]*?\}.width\('100%'\)/);
});

test('git diff modal header centers its close/back glyph inside the circular badge', () => {
  const tools = component('SessionTools');
  assert.match(tools, /@Builder gitSheetHeader\(\)[^]*?Button\(\{type:ButtonType\.Circle\}\) \{\s*Stack\(\{alignContent:Alignment\.Center\}\) \{\s*SymbolGlyph\(this\.patchSubpage\(\) \? Symbols\.collapse : \$r\('sys\.symbol\.xmark'\)\)\.fontSize\('19vp'\)\.fontColor\(\[Colors\.ink\]\)\s*\}\.width\(this\.phoneGitReader \? 36 : 44\)\.height\(this\.phoneGitReader \? 36 : 44\)/);
});

test('phone route sync updates path and param atomically and NavigationContext.rowFrom rejects non-JSON params safely', () => {
  const routes = readFileSync(new URL('../entry/src/main/ets/models/ShellRoutes.ets', import.meta.url), 'utf8');
  const nav = readFileSync(new URL('../entry/src/main/ets/models/NavigationContext.ets', import.meta.url), 'utf8');
  assert.match(routes, /if \(this\.phoneParam !== nextParam\) this\.phonePath = \[\];\s*this\.phoneParam = nextParam;\s*this\.phonePath = path;/);
  assert.match(nav, /if \(!value \|\| !value\.trimStart\(\)\.startsWith\('\{'\)\) return new ResourceRow\(\);/);
  assert.match(component('AssistantCards'), /private supervised\(request: Decision \| undefined\): TaskQuestionRow \| undefined \{\s*if \(!request\) return undefined;/);
});
