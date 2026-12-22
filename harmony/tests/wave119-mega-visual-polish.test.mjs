import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import test from 'node:test';

const read = path => readFileSync(new URL(`../entry/src/${path}`, import.meta.url), 'utf8');
const component = name => read(`main/ets/components/${name}.ets`);
const { Tokens } = await import('data:text/javascript;base64,' +
  Buffer.from(stripTypeScriptTypes(read('main/ets/design/Tokens.ets'))).toString('base64'));
const cards = component('AssistantCards');
const catalog = read('ohosTest/ets/test/ModelCatalogSwitchAllE2E.test.ets');

function section(source, start, end) {
  const from = source.indexOf(start);
  const to = source.indexOf(end, from + start.length);
  assert.ok(from >= 0 && to > from, `${start} … ${end}`);
  return source.slice(from, to);
}

const palettes = ['base', 'dark'].map(mode => Object.fromEntries(
  JSON.parse(read(`main/resources/${mode}/element/color.json`)).color.map(({ name, value }) => [name, value])));

test('the task fade ignores its own end padding, scroll end, stylePage tint, jitter and unmeasured viewports', () => {
  const method = cards.match(/private actionBarHasOverflow\(\): boolean \{[^]*?\n  }/)[0];
  const bar = new Function('Tokens', 'return ' + stripTypeScriptTypes(`new class { ${method} }()`))(Tokens);
  const overflow = (viewport, chips, scrollX = 0) => {
    bar.actionBarViewportWidth = viewport;
    bar.actionBarContentWidth = chips + Tokens.spaceXl + Tokens.gap;
    bar.actionBarScrollX = scrollX;
    return bar.actionBarHasOverflow();
  };
  assert.equal(overflow(0, 400), false);
  for (const width of [0, 320, 375, 380, 381]) assert.equal(overflow(380, width), false);
  assert.equal(overflow(380, 381.5), true);
  assert.equal(overflow(380, 400, 0), true);
  assert.equal(overflow(380, 400, 18), true);
  assert.equal(overflow(380, 400, 19), false);
  assert.equal(overflow(380, 400, 20), false);
  assert.equal(overflow(600, 400), false);

  const strip = section(cards, 'if (this.hasSummaryEntry()) this.summaryEntry()', ".id('chat.tasks.edge_fade')");
  assert.match(strip, /\.onSizeChange\([^]*?Math\.abs\(w - this\.actionBarContentWidth\) > 0\.5[^]*?this\.actionBarContentWidth = w[^]*?right: Tokens\.spaceXl \+ Tokens\.gap/);
  assert.match(strip, /\.scrollable\(ScrollDirection\.Horizontal\)[^]*?\.onDidScroll\([^]*?this\.syncActionBarScroll\(\)\)[^]*?\.onAreaChange\([^]*?Math\.abs\(w - this\.actionBarViewportWidth\) > 0\.5[^]*?this\.actionBarViewportWidth = w/);
  assert.match(strip, /\[Colors\.canvasFogStart, 0\],\s*\[Colors\.canvasFogEnd, 1\]/);
  assert.doesNotMatch(strip, /Colors\.canvas\b/);
  assert.match(strip, /\.opacity\(!Colors\.stylePage && this\.actionBarHasOverflow\(\) \? 1 : 0\)\s*\.hitTestBehavior\(HitTestMode\.None\)/);
  assert.equal(palettes[1].persona_canvas_fog_end.slice(-6), '000000');
  assert.match(section(cards, "Text(tr('card_action_all_tasks'))", ".id('action-tray.board')"),
    /SymbolGlyph\(Symbols\.expand\)\s*\.fontSize\('11vp'\)\s*\.fontColor\(\[Colors\.secondary\]\)/);
});

test('the diff cue stays compact, blends into the code canvas, clips in TurnReviewSheet and passes taps through', () => {
  const cue = section(component('WorkspacePatch'), 'function patchScrollCue()', '@ComponentV2');
  assert.match(cue, /Stack\(\{ alignContent: Alignment\.Center \}\)[^]*?\.height\(Tokens\.spaceXl\)/);
  assert.doesNotMatch(cue, /height\('100%'\)|Colors\.codeHunk|Colors\.codeSurface/);
  assert.match(cue, /\.borderRadius\(\{ topLeft: Tokens\.radiusCapsule, bottomLeft: Tokens\.radiusCapsule \}\)/);
  assert.match(cue, /GradientDirection\.Right,\s*colors: \[\[Colors\.codeCanvasTransparent, 0\], \[Colors\.codeCanvas, 1\]\]/);
  assert.match(cue, /\.hitTestBehavior\(HitTestMode\.None\)\.accessibilityLevel\('no'\)/);
  assert.match(component('TurnReviewSheet'), /\.backgroundColor\(Colors\.codeCanvas\)\.clip\(true\)/);
  for (const palette of palettes) {
    assert.equal(palette.persona_code_canvas_transparent, '#00' + palette.persona_code_canvas.slice(1));
  }
});

test('permission metadata uses the same separator and a visible framed surface in all themes and styles', () => {
  const plan = component('AssistantPlanCard');
  const notice = section(plan, "Text(tr('perm_runtime_label')", 'if (this.taskGoal(task) ||');
  for (const key of ['perm_runtime_label', 'perm_workspace_label', 'perm_tool_permission']) {
    assert.ok(notice.includes(`tr('${key}') + ' · ' +`));
  }
  assert.match(notice, /this\.permissionModes\(item, index\)[^]*?\.backgroundColor\(Colors\.codeSurface\)\.borderRadius\(Tokens\.radiusControl\)\s*\.border\(\{ width: Tokens\.hairline, color: Colors\.styleEdge \|\| Colors\.hairlineGlass, radius: Tokens\.radiusControl \}\)/);
  assert.deepEqual(palettes.map(p => p.persona_code_surface), ['#F4F5F7', '#1C1C1E']);
});

test('tray details share a centered bounded trailing row with either chevron, outside the title column', () => {
  const row = section(component('AssistantTrayPanel'), 'function trayRowContent(', '@ComponentV2');
  const [main, trailing] = row.split('}.alignItems(HorizontalAlign.Start).layoutWeight(1)');
  assert.doesNotMatch(main, /Text\(detail\(\)\)/);
  assert.match(trailing, /^\s*Row\(\{ space: Tokens\.spaceXs \}\) \{\s*if \(detail\(\)\) \{\s*Text\(detail\(\)\)/);
  assert.match(trailing, /maxLines\(1\)\s*\.flexShrink\(1\)\.textOverflow\(\{ overflow: TextOverflow\.Ellipsis \}\)/);
  assert.match(trailing, /if \(expandable\(\)\) \{\s*DisclosureChevron\([^]*?else \{\s*SymbolGlyph\(Symbols\.expand\)[^]*?\}\s*\}\.alignItems\(VerticalAlign\.Center\)\.constraintSize\(\{ maxWidth: '38%' \}\)\.flexShrink\(0\)/);
  assert.match(trailing, /\.padding\(\{ left: 12, right: 16, top: 7, bottom: 7 \}\)/);
});

test('queue disclosure uses secondary ink and the expanded column clears the automatic scrollbar', () => {
  const queue = component('ComposerTopStrip');
  assert.match(section(queue, 'SymbolGlyph(Symbols.down)', ".id('composer.queue.toggle')"),
    /\.fontColor\(\[Colors.secondary\]\)\s*\.rotate/);
  const list = section(queue, 'if (this.expanded && this.queue.items.length > 0)', ".id('composer.queue.list')");
  assert.match(list, /Scroll\(\) \{\s*Column\([^]*?composer.queue.copy.[^]*?\.padding\(\{[^}]*right: Tokens.spaceSm[^}]*\}\)\s*\}\s*\.scrollable\(ScrollDirection.Vertical\)\s*\.scrollBar\(BarState.Auto\)/);
});

test('inspector uses the inline monospace row only for short single tokens, tighter on compact panes', () => {
  const info = section(component('FoldInspectorPanel'), '@Builder modelInfo(', '@Builder metaRow(');
  const condition = info.match(/if \((.+)\) \{\s*this\.metaRow\(label, value, true\)\s*\} else \{\s*Column\(/)[1];
  const inline = (value, isCompactPane) => new Function('value', `return ${condition}`).call({ isCompactPane }, value);
  for (const value of ['opus', 'haiku', 'gpt-5.5', 'x'.repeat(14)]) {
    assert.equal(inline(value, true), true);
    assert.equal(inline(value, false), true);
  }
  assert.equal(inline('x'.repeat(15), true), false);
  assert.equal(inline('x'.repeat(20), false), true);
  assert.equal(inline('x'.repeat(21), false), false);
  for (const value of ['Haiku 5.5', 'a\tb', 'a\nb']) assert.equal(inline(value, false), false);
  assert.match(info, /Text\(value\)[^]*?\.wordBreak\(WordBreak\.BREAK_ALL\)/);
});

// Run the real scoped TestKit polling functions against deterministic UI frames.
const ON = {
  id: id => ({ id, within: parent => ({ id, parent: parent.id }) }),
  text: text => ({ withinComponent: parent => ({ text, parent }) })
};
async function poll(driver, description, ready) {
  for (let i = 0; i < 12; i++) if (await ready()) return;
  assert.fail(`Timed out: ${description}`);
}
const helpers = section(catalog, 'const HOME =', 'async function tap(') +
  section(catalog, 'async function waitProviderLabel(', 'async function tapSaveInEditor(');
const { find, waitProviderLabel } = new Function('ON', 'waitForMockHubCondition',
  stripTypeScriptTypes(helpers) + '\nreturn { find, waitProviderLabel };')(ON, poll);
const bounds = top => ({ top, bottom: top + 40, left: 0, right: 300 });
const scroller = { getBounds: () => ({ ...bounds(0), bottom: 600 }) };

test('catalog reacquires a stationary hit after motion, missing frames and swipes', async () => {
  for (const interrupted of [null, -10, 580, 180]) {
    const frames = [100, interrupted, 100, 100];
    let swipes = 0;
    const driver = {
      swipe: () => swipes++,
      findComponent({ id }) {
        if (id === 'list') return scroller;
        const top = frames.shift();
        return top === null ? null : { getBounds: () => bounds(top), remaining: frames.length };
      }
    };
    const hit = await find(driver, 'item', 'list');
    assert.equal(hit.remaining, 0, `interrupted at ${interrupted}`);
    assert.equal(swipes, interrupted === -10 || interrupted === 580 ? 1 : 0);
  }
});

test('a stale or disabled provider cannot release the model picker, even if the old model is enabled', async () => {
  const edit = section(catalog, 'async function editPurpose(', 'async function waitPickerClosed(');
  assert.match(edit, /await selectMenuOption\(driver, PROVIDER, 'cc_main', EDITOR\);\s*await waitProviderLabel\(driver, 'cc_main'\);\s*await waitEnabled\(driver, 'model-purpose-model', true, EDITOR\);\s*await selectMenuOption\(driver, 'model-purpose-model', 'Haiku 5.5', EDITOR\)/);
  assert.match(section(catalog, 'async function checkPurpose(', 'async function waitProviderLabel('),
    /await waitProviderLabel\(driver, providerLabel\)/);
  for (const label of ['cc_main', 'Provider · cc_main', '']) {
    let attempts = 0;
    const provider = {
      getBounds: () => bounds(100),
      isEnabled: () => ++attempts !== 2,
      getText: () => attempts === 1 ? 'Automatic' : label
    };
    await waitProviderLabel({
      findComponent({ id, parent, text }) {
        if (id === 'settings.model.editor') return scroller;
        if (id === 'model-purpose-provider' && parent === 'settings.model.editor') return provider;
        return parent === provider && text === 'cc_main' && attempts === 3 && !label ? {} : null;
      }
    }, 'cc_main');
    assert.equal(attempts, 3);
  }
});
