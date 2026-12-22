import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { readFileSync, readdirSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import { join } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { extractPlaceholders, formatCount, formatCountWith, isSingularCount } from '../entry/src/main/ets/core/LocalePluralize.ts';

const main = fileURLToPath(new URL('../entry/src/main/', import.meta.url));
const locales = ['base', 'en_US', 'zh_CN', 'ja_JP'];
const pluralFile = 'wave117_locale_plurals.json';
const element = locale => join(main, 'resources', locale, 'element');
const sources = new Map(readdirSync(join(main, 'ets'), { recursive: true })
  .filter(file => /\.(?:ets|ts)$/.test(file))
  .map(file => [file, readFileSync(join(main, 'ets', file), 'utf8')]));

function catalog(locale) {
  const files = new Map();
  const values = new Map();
  for (const file of readdirSync(element(locale)).filter(f => f.endsWith('.json')).sort()) {
    const { string: rows } = JSON.parse(readFileSync(join(element(locale), file), 'utf8'));
    if (rows === undefined) continue; // base also contains float and color resources
    const names = [];
    for (const { name, value } of rows) {
      const location = `${locale}/${file}: ${name}`;
      assert.ok(name && typeof value === 'string' && value.trim(), `empty string: ${location}`);
      assert.ok(!values.has(name), `duplicate string: ${location}`);
      names.push(name);
      values.set(name, value);
    }
    files.set(file, names.sort());
  }
  return { files, values };
}
const catalogs = new Map(locales.map(locale => [locale, catalog(locale)]));
const base = catalogs.get('base');
const en = catalogs.get('en_US').values;
const resolve = locale => key => catalogs.get(locale).values.get(key);

test('all string catalogs have identical files, keys and compatible placeholders in every locale', () => {
  assert.ok(base.files.size >= 125 && base.files.has(pluralFile));
  for (const [locale, { files, values }] of catalogs) {
    assert.deepEqual([...files.keys()], [...base.files.keys()], locale);
    for (const [file, keys] of base.files) assert.deepEqual(files.get(file), keys, `${locale}/${file}`);
    for (const [key, text] of base.values) {
      assert.deepEqual(extractPlaceholders(values.get(key)), extractPlaceholders(text), `${locale}: ${key}`);
    }
  }
});

test('static tr literals and both keys of every count formatter resolve in all four locales', () => {
  const references = new Map();
  for (const [file, source] of sources) {
    for (const [, , key] of source.matchAll(/\btr\s*\(\s*(['"`])([^'"`\r\n]*)\1\s*[,)]/g)) {
      if (!key.includes('${')) references.set(key, file);
    }
    for (const [, one, other] of source.matchAll(/\bformatCount(?:With)?\(\s*tr,\s*'([^']+)',\s*'([^']+)'/g)) {
      references.set(one, file);
      references.set(other, file);
      assert.ok(one.endsWith('_one'), `${file}: ${one}`);
      if (base.files.get(pluralFile).includes(one)) {
        assert.equal(other.replace(/_other$/, ''), one.slice(0, -4).replace(/^wave117_/, ''), `${file}: ${one} vs ${other}`);
        assert.deepEqual(extractPlaceholders(en.get(one)), extractPlaceholders(en.get(other)), one);
      }
    }
  }
  assert.ok(references.size > 5000, 'scan the entire ets tree, including pure TS');
  for (const [locale, { values }] of catalogs) {
    for (const [key, file] of references) assert.ok(values.has(key), `${file}: missing ${locale}/${key}`);
  }
});

test('only finite ±1 is singular, all count tokens are replaced and non-finite counts render as zero', () => {
  const lookup = key => `${key} {count}/{count}`;
  for (const n of [0, 1, -1, 2, -2, 1.5, 100, NaN, Infinity, -Infinity]) {
    const singular = n === 1 || n === -1;
    assert.equal(isSingularCount(n), singular);
    const safe = Number.isFinite(n) ? n : 0;
    assert.equal(formatCount(lookup, 'one', 'many', n), `${singular ? 'one' : 'many'} ${safe}/${safe}`);
  }
});

test('multi-placeholder interpolation respects localized order and treats supplied text literally', () => {
  const triage = n => formatCountWith(resolve('en_US'), 'inbox_triage_waiting_source_one',
    'inbox_triage_waiting_source', n, ['source'], ['Mail']);
  assert.equal(triage(1), '1 Mail message waiting for triage');
  assert.equal(triage(2), '2 Mail messages waiting for triage');
  const lookup = key => `${key}: {source} {count} {source} {count} {other}`;
  assert.equal(formatCountWith(lookup, 'one', 'many', NaN, ['source', 'other', 'count'], ['$&{count}{other}', '$1', 'bad']),
    'many: $&{count}{other} 0 $&{count}{other} 0 $1');
  assert.equal(formatCountWith(lookup, 'one', 'many', -1, ['source', 'other'], ['A']), 'one: A -1 A -1 {other}');
  assert.equal(formatCountWith(lookup, 'one', 'many', 2, ['other'], ['B', 'extra']), 'many: {source} 2 {source} 2 B');
});

test('strict ArkTS count calls never cast inline object literals to Record', () => {
  let calls = 0;
  for (const [file, source] of sources) {
    for (const match of source.matchAll(/\bformatCountWith\s*\(/g)) {
      if (source.slice(0, match.index).endsWith('function ')) continue;
      // Include nested calls in argument expressions and multiline replacements.
      let end = match.index + match[0].length;
      let depth = 1;
      while (depth && end < source.length) {
        const char = source[end++];
        if (char === '(') depth++;
        if (char === ')') depth--;
      }
      const call = source.slice(match.index, end);
      assert.doesNotMatch(call, /}\s*as\s+Record\s*<\s*string\s*,\s*string\s*>/, `${file}: ${call}`);
      calls++;
    }
  }
  assert.ok(calls >= 16);
});

test('only named and numbered placeholders can reorder across locales', () => {
  assert.notDeepEqual(extractPlaceholders('%s: %d'), extractPlaceholders('%d: %s'));
  assert.deepEqual(extractPlaceholders('{a} {b}'), extractPlaceholders('{b} {a}'));
  assert.deepEqual(extractPlaceholders('%1$s %2$d'), extractPlaceholders('%2$d %1$s'));
  assert.deepEqual(extractPlaceholders('{name} %s {1} %1$s %d {name} %2$04d %%s 50% left'),
    ['%s', '%d', '%1$s', '%2$04d', '{1}', '{name}', '{name}']);
  assert.deepEqual(extractPlaceholders('plain text'), []);
});

// Exercise the real label methods without loading ArkUI or native platform kits.
function labelMethod(file, name, bindings) {
  const method = sources.get(file).match(new RegExp(`^  (?:private )?${name}\\([\\s\\S]*?^  }`, 'm'))[0];
  const code = stripTypeScriptTypes(`class View {\n${method}\n}`);
  const View = new Function('tr', ...Object.keys(bindings), `${code}\nreturn View;`)(resolve('en_US'), ...Object.values(bindings));
  return View.prototype[name];
}

test('connector subtitles keep source names literal with and without member counts', () => {
  const subtitle = labelMethod(join('components', 'ConnectorThreadSheet.ets'), 'headerSubtitle', {
    formatCountWith, isGitHubThreadKind: () => false
  });
  const sourceTitle = 'Mail $& $1 $$ {source} {count}';
  for (const kind of ['group', 'channel']) {
    const chat = { kind, members: 0 };
    const view = { sourceTitle, workspace: { connectorThreadChat: chat } };
    assert.equal(subtitle.call(view), `${sourceTitle} ${kind}`);
    chat.members = 1;
    assert.equal(subtitle.call(view), `${sourceTitle} ${kind} · 1 ${kind === 'group' ? 'member' : 'subscriber'}`);
  }
});

test('project counts retain the sign and use the same counter in both forms', () => {
  for (const [page, expected] of [['AssistantSearchSheet', 1], ['PhoneConversationSearch', 1], ['ProjectsPage', 2], ['SessionSpaceTabs', 1]]) {
    const source = sources.get(join('components', `${page}.ets`));
    assert.equal(source.match(/formatCount\(tr, 'wave117_project_agent_count_one', 'project_agent_count',/g)?.length, expected, page);
  }
  for (const locale of locales) {
    for (const n of [-1, 1, 2]) {
      const text = formatCount(resolve(locale), 'wave117_project_agent_count_one', 'project_agent_count', n);
      const expected = locale === 'zh_CN' ? `${n} 个 Agent` : locale === 'ja_JP' ? `${n} 件のエージェント`
        : `${n} ${n === 2 ? 'agents' : 'agent'}`;
      assert.equal(text, expected, locale);
    }
  }
});

test('live view chooses the singular needs-you template for both signs', () => {
  const source = sources.get(join('platform', 'NativeLiveView.ets'));
  const fn = source.match(/^function fleetStrings\([\s\S]*?^}/m)[0];
  const fleetStrings = new Function('tr', 'isSingularCount', `${stripTypeScriptTypes(fn)}\nreturn fleetStrings;`)(
    resolve('en_US'), isSingularCount);
  for (const count of [-1, 1]) assert.equal(fleetStrings(count).needsYouCount, '{count} needs you');
  for (const count of [0, 2, NaN]) assert.equal(fleetStrings(count).needsYouCount, '{count} need you');
});

test('workstation handoff notices preserve signed counts and normalize non-finite inputs', () => {
  const batchHandoffNotice = labelMethod(join('models', 'ToastCenter.ets'), 'batchHandoffNotice', { formatCount });
  const handoff = labelMethod(join('models', 'ShellWorkstation.ets'), 'handleBatchHandoffPrompt', {
    toastCenter: { batchHandoffNotice }
  });
  const workstation = {
    detailModel: { isChat: () => false }, flushPendingDropSnippet() {},
    host: { openPersona() {}, shownName: () => 'chat', stackEmpty: () => false }
  };
  for (const [count, label] of [[-1, '-1 item'], [1, '1 item'], [2, '2 items'], [Infinity, '0 items']]) {
    handoff.call(workstation, 'draft', count);
    assert.equal(workstation.pendingDropNotice, `Prepared hand-off for ${label}`);
  }
});

test('Wave 88 export preview uses the actual message count, including empty and single-message exports', () => {
  const sheet = sources.get(join('components', 'ChatExportSheet.ets'));
  assert.match(sheet, /formatCount\(tr, 'export_preview_count_one', 'export_preview_count', this\.exported\.messageCount\)/);
  assert.doesNotMatch(sheet, /tr\('export_preview_count'\)/);
  for (const locale of locales) {
    const preview = n => formatCount(resolve(locale), 'export_preview_count_one', 'export_preview_count', n);
    for (const n of [0, 1, 2]) {
      const expected = locale === 'zh_CN' ? `共 ${n} 条消息` : locale === 'ja_JP' ? `${n} 件のメッセージ`
        : `${n} ${n === 1 ? 'message' : 'messages'}`;
      assert.equal(preview(n), expected, locale);
    }
  }
});

// A plural noun elsewhere in the sentence is fine (e.g. “1 chat with new messages”).
const pluralNoun = /\b1 (?:\{source\} |(?:generated Persona|working|unread|background|other|additional|bound|child|unsafe|later|open|trusted|finished|more|folded background|pending|declared|trashed|tool) )?(?:messages|items|files|tasks|photos|matches|steps|turns|commits|changes|results|agents|sessions|lines|chars|characters|notes|rules|rows|workers|meetings|threads|warnings|errors|topics|calls|chats|to-dos|models|entries|views|cores|folders|conversations|attachments|parts|points|activities|findings|paths|runs|subscribers|members|images|assets|terminals|watches|devices|settings|comments|alerts|features|processes|decisions|capabilities)\b/i;

test('new singulars are wired, preserve every argument and never show plural nouns after one', () => {
  const code = [...sources.values()].join('\n');
  for (const key of base.files.get(pluralFile)) {
    assert.ok(code.includes(`'${key}'`), `unused resource: ${key}`);
    const original = key.replace(/^wave117_/, '').replace(/_(?:one|other)$/, '');
    if (original === key) continue;
    for (const [locale, { values }] of catalogs) {
      assert.deepEqual(extractPlaceholders(values.get(key)), extractPlaceholders(values.get(original)), `${locale}/${key}`);
      if (key.endsWith('_one') && (locale === 'base' || locale === 'en_US')) {
        const singular = values.get(key).replace(/\{(?:count|custom|total)\}/g, '1');
        assert.doesNotMatch(singular, pluralNoun, key);
        assert.doesNotMatch(singular, /\(s\)/, key);
      }
    }
  }
});

test('no unguarded count-and-plural replacements on editable screens', () => {
  for (const [file, source] of sources) {
    if (!file.endsWith('.ets') || /(?:PermissionDiffView|TurnReviewSheet)\.ets$/.test(file)) continue;
    for (const match of source.matchAll(/\btr\('([a-z0-9_]+)'\)\s*\.replace\('\{count\}'/g)) {
      const key = match[1];
      const sample = en.get(key).replace('{count}', '1');
      if (!pluralNoun.test(sample) && !sample.includes('(s)')) continue;
      // Legacy pairs select a dedicated singular or suppress the label for one.
      const context = source.slice(Math.max(0, match.index - 380), match.index);
      assert.match(context, /(?:===?\s*1\b|[<>]=?\s*1\b|isSingularCount\()/, `${file}: ${key}`);
    }
  }
});

// Product names, keyboard legends, protocol fields and literal examples are not prose.
const technical = new Set(`API Key|Agent|Agents|Agent Worktree|Android|Antigravity agy|App Secret|AssetStore|Bcc|BeautifulUI|Board|Brief|CF Access|CF-Access-Client-Id|CF-Access-Client-Secret|Cc|Claude Code|Client ID|Client Secret|Cloudflare Access|Codex|Codex App|Command|ConfidentialSpace|Control|Core Tasks|Ctrl-C|DM|Enter|Esc|GPU|GPU {index}|Git|GitHub|Glass|HarmonyOS|Hub|In [{1}]|Island|LAN|LSP · {name} ({count})|Lark|Lark /agent|Liquid Glass|Mac|Magic Share|Markdown|OK|Option|Persona|Persona ToDo|RAG Kit|Shift|Spotlight|Swarm|Swarm {working}/{total}|Tab|To-Do|ToDo|URL: {value}|VRAM|Vision Kit|Web|Worktree|XiaoYi|example.md|ml|review|{amount} tokens|{used} / {window} token|~/workspaces_*/**/codex-home`.split('|'));

test('Chinese and Japanese do not fall back to English prose', () => {
  for (const locale of ['zh_CN', 'ja_JP']) {
    for (const [key, value] of catalogs.get(locale).values) {
      const text = value.replace(/\{\w+\}|%[sd]/g, '');
      if (!/[a-z]{2}/i.test(text) || technical.has(value) || /^(?:https|op):\/\/\S+$/.test(value)) continue;
      assert.match(text, /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}]/u, `${locale}/${key}: ${value}`);
      assert.doesNotMatch(text, /\b(?:Needs You|workflow|Oncall|Worker)\b/, `${locale}/${key}`);
    }
  }
});

test('compact labels stay short on 360vp phones', () => {
  // Static smoke budget, not font measurement: allow ~180vp at 15vp, counting CJK as full width.
  // These suffix matches are error messages, notification explanations or accessibility descriptions.
  const notControls = new Set(['pending_action', 'notif_held_not_owner_action', 'xy2_meeting_invalid_action',
    'xy2_watch_invalid_action', 'computer_screen_key_tab', 'phone_session_info_action']);
  for (const [locale, { values }] of catalogs) {
    for (const [key, text] of values) {
      if (!/_(?:btn|cta|action|pill|tab|chip)$/.test(key) || notControls.has(key)) continue;
      const units = text.replace(/\{\w+\}/g, '999').replace(/[^\x00-\x7f]/gu, '00').length;
      // The confirmation occupies a full row, not a shared row or chip.
      assert.ok(units <= (key === 'perm_unverified_confirm_action' ? 30 : 24), `${locale}/${key}: ${text}`);
    }
  }
});

test('Wave 117 leaves the shared string.json files byte-for-byte unchanged', () => {
  // Compare the introducing branch, not fixed hashes: unrelated waves can legitimately
  // add shared strings on main. A shallow checkout still catches local edits against HEAD.
  const options = { cwd: main, encoding: 'utf8' };
  const merge = spawnSync('git', ['merge-base', 'origin/main', 'HEAD'], options);
  const baseRef = merge.status === 0 ? merge.stdout.trim() : 'HEAD';
  const pluralPath = `resources/base/element/${pluralFile}`;
  const introduced = execFileSync('git', ['ls-tree', '--name-only', baseRef, '--', pluralPath], options).trim() === '';
  const paths = locales.map(locale => `resources/${locale}/element/string.json`);
  const changed = execFileSync('git', ['diff', '--name-only', introduced ? baseRef : 'HEAD', '--', ...paths], options);
  assert.equal(changed, '', 'Keep plural additions in the dedicated feature catalog');
});
