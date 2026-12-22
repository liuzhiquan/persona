import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import * as web from '../../web/src/lib/image-slices.ts';
import * as slices from '../entry/src/main/ets/core/LongImageSlices.ts';
import { isAttachmentCopyName } from '../entry/src/main/ets/core/AttachmentTypes.ts';
import { ConversationMarkdownCache } from '../entry/src/main/ets/core/Markdown.ts';
import { chatCodeRuns } from '../entry/src/main/ets/core/ChatCode.ts';
import { inlineMathSpans, rewriteMathMarkdown } from '../entry/src/main/ets/core/MathMarkdown.ts';
import {
  MarkdownRenderMemoryCache, canRenderMarkdownSource, extractMermaidSummary, formatMathFallback,
  renderCacheKey, hasMatteForegroundPixels, extractMathAlphaFromWhiteMatte, extractRgbaFromWhiteBlackMatte
} from '../entry/src/main/ets/core/MarkdownRenderCache.ts';
import { computeMessagePictureBlock } from '../entry/src/main/ets/core/MessagePictureLayout.ts';

const readEts = path => readFileSync(new URL(`../entry/src/main/ets/${path}.ets`, import.meta.url), 'utf8');
const limits = { maxSide: 1600, imageBytes: 500 };

test('#36170 protocol and Android examples, with each binding gate isolated by one pixel', () => {
  const fixtures = [
    [1800, 850, 0], [2000, 900, 0], [2560, 1080, 0], [3200, 1200, 0], [1080, 2400, 0],
    [1080, 2600, 0], [400, 2000, 0], [4032, 3024, 0], [1170, 2532, 0], [1080, 2160, 0],
    [1080, 3000, 2], [1080, 8400, 6], [2160, 6000, 3], [4000, 1000, 3], [400, 3200, 3],
    [1000, 2500, 0, 1200], [1000, 2501, 3, 1200], [3000, 1000, 0], [3001, 1000, 2],
    [1080, 2880, 0], [1080, 2881, 2], [400, 2399, 0], [400, 2400, 2],
    [2399, 400, 0], [2400, 400, 2], [400, 2401, 0, 1601], [400, 2402, 2, 1601]
  ];
  for (const [w, h, count, max = 1600] of fixtures) {
    const label = `${w}x${h} at ${max}`;
    assert.equal(web.shouldSlice(w, h, max), count > 0, label);
    assert.equal(slices.shouldSliceLongImage(w, h, max), count > 0, label);
    assert.equal(slices.estimateLongImageSliceCount(w, h, max), count, label);
  }
  for (const bad of [0, -1, NaN, Infinity, 0.1]) {
    assert.equal(slices.shouldSliceLongImage(bad, 8400, 1600), false);
    assert.equal(slices.shouldSliceLongImage(1080, bad, 1600), false);
    assert.equal(slices.shouldSliceLongImage(1080, 8400, bad), false);
    assert.deepEqual(slices.sliceLongImageRanges(bad, 1080, 1080, 1600), []);
    assert.deepEqual(slices.planLongImageSlices(1080, 8400, bad, 1600), []);
  }
});

test('compare both orientations and every retry size to production web, including odd limits and ties', () => {
  assert.equal(slices.LONG_IMAGE_SLICE_OVERLAP, web.SLICE_OVERLAP);
  assert.equal(slices.LONG_IMAGE_MIN_SHORT_SIDE, web.MIN_SLICE_SHORT);
  for (const max of [1200, 1599, 1600, 1601, 2048]) {
    for (const short of [300, 719, 720, 721, 901, 1080, 1179, 1600, 2160, 3000]) {
      const initial = Math.min(max, short);
      assert.deepEqual(slices.longImageShortSides(initial), web.shortSides(initial));
      assert.deepEqual(slices.longImageSliceSteps(initial), web.sliceSteps(initial).map(step =>
        ({ short: step.short, quality: 100 * step.quality })));
      for (const line of [2.5 * short, 3 * short, short * max / 600, 1.5 * max, 7.77 * short, 40 * short]) {
        for (const delta of [-1, 0, 1]) {
          const long = Math.floor(line) + delta;
          if (long < short) continue;
          for (const [w, h] of [[short, long], [long, short]]) {
            assert.equal(slices.shouldSliceLongImage(w, h, max), web.shouldSlice(w, h, max));
            if (!web.shouldSlice(w, h, max)) continue;
            for (const side of web.shortSides(initial)) {
              const rects = slices.planLongImageSlices(w, h, side, max);
              assert.deepEqual(rects, web.planSlices(w, h, side, max));
              const ranges = slices.sliceLongImageRanges(long, short, side, max);
              assert.equal(ranges.at(-1).start + ranges.at(-1).length, long);
              for (let i = 1; i < ranges.length; i++) {
                const overlap = ranges[i - 1].start + ranges[i - 1].length - ranges[i].start;
                assert.ok(overlap * side >= 48 * short);
              }
            }
          }
        }
      }
    }
  }
  assert.deepEqual(slices.planLongImageSlices(1080, 8400, 1080, 1600).map(r => r.sy),
    [0, 1552, 3104, 4656, 6208, 6800]);
  assert.equal(slices.planLongImageSlices(1440, 2301, 720, 1600)[0].height, 1151);
});

test('budget matches web: stop at first oversized slice, reduce quality, then side, then prefix', async () => {
  for (const [count, bytes, kind, kept] of [[20, 400, 'all', 4], [20, 399, 'prefix', 3],
    [2, 400, 'prefix', 2], [1, 100, 'prefix', 1], [0, 400, 'none', 0], [20, 99, 'none', 0]]) {
    const room = { count, bytes };
    const calls = [];
    const encode = async (rect, quality) => {
      calls.push([rect.width, quality, rect.sy]);
      const size = rect.width > 720 ? 501 : 75;
      return { mime: 'image/jpeg', bytes: size, data: 'x'.repeat(4 * Math.ceil(size / 3)) };
    };
    const actual = await slices.chooseLongImageSlices(1080, 8400, limits, room, encode);
    const seen = calls.splice(0);
    const expected = await web.chooseSlices(1080, 8400, { max_side: 1600, image_bytes: 500 }, room,
      (rect, quality) => encode(rect, quality * 100));
    assert.deepEqual(seen, calls);
    assert.equal(actual.kind, kind);
    assert.equal(actual.total, 4);
    assert.equal(actual.slices.length, kept);
    if (kind === 'none') assert.equal(actual.why, expected.why);
    else assert.deepEqual(actual, expected);
    if (count === 20) assert.deepEqual(seen.slice(0, 4), [[1080, 75, 0], [1080, 60, 0], [864, 60, 0], [720, 60, 0]]);
    if (count < 4) assert.equal(seen.length, kept);
  }
  assert.equal(await slices.chooseLongImageSlices(1080, 8400, limits, { count: 10, bytes: 1000 }, async () => null), undefined);
  assert.equal(slices.appendLongImageSliceNote('text', 1, 1, 'split', 'prefix'), 'text');
  assert.equal(slices.appendLongImageSliceNote('text  ', 1, 4, 'split', 'first {attached} of {total}'), 'text\nfirst 1 of 4');
});

test('badge and count-limited send never materialize millions of off-budget regions', async () => {
  const count = slices.estimateLongImageSliceCount(1, 40_000_000, 49);
  assert.equal(count, 39_999_952);
  let encoded = 0;
  const result = await slices.chooseLongImageSlices(1, 40_000_000, { maxSide: 49, imageBytes: 4 },
    { count: 2, bytes: 8 }, async rect => {
      assert.equal(rect.sy, encoded++);
      return { mime: 'image/jpeg', data: 'AAAA', bytes: 3 };
    });
  assert.equal(result.total, count);
  assert.equal(result.kind, 'prefix');
  assert.equal(encoded, 2);
});

// Run the real draft lifecycle with in-memory storage and instrumented native handles. No global module hooks.
const attachmentSource = stripTypeScriptTypes(readEts('models/ChatAttachments')
  .replace(/^import [^;]+;/gm, '').replace(/^export /gm, '').replace(/@(?:ObservedV2|Trace)\b/g, ''));
async function openDraft(sizes, perMessage, fault = '') {
  const target = JSON.stringify(['hub', 'manager', 'machine', 'session']);
  const attachments = sizes.map(([width, height], index) => {
    const id = `00000000-0000-4000-8000-${String(index).padStart(12, '0')}`;
    return { id, kind: 'image', name: 'capture.png', localPath: `/sandbox/chat-attachments/${id}.png`,
      mime: 'image/png', size: 64, width, height, status: 'selected', revision: index + 1 };
  });
  let draft = JSON.stringify({ target, selectionRevision: sizes.length, attachments });
  let maxSide = 1600;
  let nextMaxSide;
  const handles = { source: 0, packer: 0, pixels: 0 };
  const calls = [];
  function handle(type) {
    handles[type]++;
    return async () => {
      handles[type]--;
      if (fault) throw new Error('release failure');
    };
  }
  const image = {
    CropAndScaleStrategy: { CROP_FIRST: 1 },
    createImageSource(path) {
      const [width, height] = sizes[attachments.findIndex(item => item.localPath === path)];
      return {
        release: handle('source'),
        async getImageInfo() { return { mimeType: 'image/png', size: { width, height } }; },
        async createPixelMap(options) {
          if (fault === 'decode') throw new Error('decode failure');
          assert.equal(handles.pixels, 0);
          return { options, release: handle('pixels') };
        }
      };
    },
    createImagePacker() {
      return {
        release: handle('packer'),
        async packToData(pixels) {
          calls.push(pixels.options);
          if (fault === 'pack') throw new Error('pack failure');
          return Uint8Array.of(calls.length).buffer;
        }
      };
    }
  };
  const dependencies = Object.assign({
    image, isAttachmentCopyName, ResourceRow: class {}, HttpFailure: class extends Error {},
    fileIo: { statSync() { return { size: 64 }; } },
    util: { Base64Helper: class { encodeToStringSync(bytes) { return Buffer.from(bytes).toString('base64'); } },
      TextEncoder: { create: () => ({ encodeInto: text => new TextEncoder().encode(text) }) } },
    LocalStore: class {
      async open() {} async close() {} revision() { return 1; } accepts() { return true; }
      async get() { return draft; }
      async put(_key, value) {
        draft = value;
        // A hub update can arrive between decoding the selection and planning the send.
        if (nextMaxSide !== undefined) {
          maxSide = nextMaxSide;
          nextMaxSide = undefined;
        }
      }
    },
    Wire: { parse: JSON.parse, text: (o, k) => o[k] ?? '', number: (o, k, d = 0) => o[k] ?? d,
      rows: (o, k) => o[k], payload: (keys, values) => Object.fromEntries(keys.map((key, i) => [key, values[i]])) },
    tr: key => ({ chat_long_image_note: 'split {total}', chat_long_image_note_partial: 'first {attached} of {total}' })[key] || key
  }, slices);
  const ChatAttachments = new Function(...Object.keys(dependencies), attachmentSource + '\nreturn ChatAttachments;')(...Object.values(dependencies));
  const repo = {};
  const row = { machine: 'machine', manager: 'manager', session: 'session' };
  const model = { profile: { id: 'hub' }, selected: row, target: () => target, scope: () => 'scope',
    pairingRevision: () => 1, connectionGeneration: () => 1, owns: () => true, canSend: () => true,
    repo: () => repo, imageLimits: () => ({ perMessage, maxSide, imageBytes: 500, requestBytes: 4 * 1024 * 1024 }) };
  const controller = new ChatAttachments();
  const reopen = async () => controller.open(model, { filesDir: '/sandbox' }, row);
  await reopen();
  assert.equal(controller.attachments.length, sizes.length);
  return { controller, calls, reopen, changeLimitDuringSend(side) { nextMaxSide = side; },
    checkReleased: () => assert.deepEqual(handles, { source: 0, packer: 0, pixels: 0 }) };
}

for (const slots of [1, 0]) {
  test(`draft restore keeps a measured ${slots}-slice result when only maxSide changes`, async () => {
    const { controller, reopen, changeLimitDuringSend } = await openDraft([[1080, 8400]], slots);
    // Stop before the upload status transition can write the draft again.
    controller.uploadAttachment = async () => { throw new Error('upload paused'); };
    for (const side of [1600, 1200]) {
      changeLimitDuringSend(side);
      const sending = controller.prepareSend('read');
      if (slots) assert.equal((await sending).images.length, 1);
      else await assert.rejects(sending, /upload paused/);
      await reopen();
      const [item] = controller.attachments;
      assert.equal(item.sliceCount, slots);
      assert.equal(item.sliceMaxSide, side);
      assert.equal(item.overflowReason, slots ? '' : 'count');
    }
    await controller.close();
  });
}

test('two captures share one budget, carry ordered notes, and restore one measured badge per picture', async () => {
  const { controller, calls, reopen, checkReleased } = await openDraft([[1080, 8400], [8400, 1080]], 8);
  assert.deepEqual(controller.attachments.map(item => item.sliceCount), [6, 6]);
  const prepared = await controller.prepareSend('read');
  assert.deepEqual(prepared.images.map(img => Buffer.from(img.data, 'base64')[0]), [1, 2, 3, 4, 5, 6, 7, 8]);
  assert.equal(prepared.text, 'read\nsplit 6\nfirst 2 of 4');
  assert.ok(calls.every(call => call.cropAndScaleStrategy === 1));
  assert.deepEqual(calls[7].desiredSize, { width: 1600, height: 720 });
  assert.equal(calls[7].desiredRegion.x, 2328);
  checkReleased();
  await reopen();
  assert.deepEqual(controller.attachments.map(item => item.sliceCount), [6, 2]);
  await controller.close();
});

test('ImageKit stress: cancellation and native failures release each handle even when cleanup throws', async () => {
  for (const size of [[1080, 8400], [3200, 1200]]) {
    for (const fault of ['decode', 'pack', 'cancel', 'release']) {
      const { controller, calls, checkReleased } = await openDraft([size], 8, fault);
      const sending = controller.prepareSend('read', () => fault !== 'cancel' || calls.length === 0);
      if (fault === 'release') {
        const result = await sending;
        assert.equal(result.images.length, size[0] === 1080 ? 6 : 1);
        if (size[0] === 3200) assert.equal(result.text, 'read');
      } else {
        await assert.rejects(sending, fault === 'cancel' ? /chat_attachment_target_unavailable/ : /chat_attachment_image_unsupported/);
        assert.equal(calls.length, fault === 'decode' ? 0 : 1);
      }
      assert.equal(controller.busy, false);
      checkReleased();
      await controller.close();
    }
  }
});

test('64 rich messages: large code remains copyable, diagrams and math survive eviction and pressure', () => {
  const documents = new ConversationMarkdownCache();
  const render = new MarkdownRenderMemoryCache(128 * 1024, 8, 12);
  const all = [];
  for (let i = 0; i < 64; i++) {
    const code = `const id = ${i};\n` + 'const sample = "$notMath$";\n'.repeat(800);
    const graph = `flowchart LR\n  A${i} --> B\n` + '  B --> C\n'.repeat(150);
    const tex = `\\frac{${i}}{2}` + '+x^{2}'.repeat(220);
    const raw = `Message ${i} $a+b$\n\n\`\`\`ts\n${code}\`\`\`\n\n\`\`\`mermaid\n${graph}\`\`\`\n\n$$\n${tex}\n$$\n\n![image](img-${i}.png)`;
    const rewritten = rewriteMathMarkdown(raw);
    const blocks = documents.parse(rewritten);
    assert.equal(documents.parse(rewritten), blocks);
    assert.deepEqual(blocks.filter(b => b.kind === 'code').map(b => b.language), ['ts', 'mermaid', 'math']);
    assert.equal(chatCodeRuns(blocks[1].text, 'ts').map(run => run.text).join('').trimEnd(), code.trimEnd());
    assert.ok(blocks[0].inlines.some(node => node.kind === 'math'));
    assert.ok(documents.characterCount() <= 128 * 1024 && documents.entryCount() <= 32);
    for (const [kind, source] of [['mermaid', graph], ['displayMath', tex], ['inlineMath', `x_${i}`]]) {
      assert.ok(canRenderMarkdownSource(kind, source));
      const key = renderCacheKey(kind, source, i % 2 === 0, 17);
      assert.equal(render.enqueue({ key, kind, source, dark: i % 2 === 0, points: 17 }, `w${i}`), true);
      all.push(key);
    }
  }
  assert.equal(render.pendingCount(), 192);
  for (let i = 0; i < all.length; i++) {
    const job = render.nextPending();
    assert.equal(job.key, all[i]);
    assert.equal(render.nextPending(), undefined);
    const payload = 'x'.repeat(8192);
    const result = render.completeActiveEvicting({ key: job.key, kind: job.kind, widthVp: 128, heightVp: 32,
      pngBase64: payload, svgMarkup: job.kind === 'mermaid' ? payload : '', byteCost: 1 });
    assert.equal(result.admitted, true);
    assert.deepEqual(result.waiters, [`w${Math.floor(i / 3)}`]);
    assert.ok(render.byteSize() <= 128 * 1024 && render.byteSize() >= 2 * payload.length);
    assert.ok(render.entryCount() <= 8);
    render.storeFailure(`bad-${i}`, 'malformed'.repeat(4096));
    assert.ok(render.failureCount() <= 8);
  }
  assert.equal(render.pendingCount(), 0);
  assert.equal(render.isDrawing(), false);
  assert.equal(render.peekCached(all[0]), undefined);
  assert.ok(render.peekCached(all.at(-1)));
  assert.ok(render.trimToBytes(0).length > 0);
  assert.equal(render.byteSize(), 0);
  assert.ok(documents.clear() > 0);
  assert.equal(documents.characterCount(), 0);
});

test('tiny entries obey an independent LRU cap; invalid dimensions and oversized payloads are not retained', () => {
  const cache = new MarkdownRenderMemoryCache(4096, 4, 3);
  const put = (key, widthVp = 8, svgMarkup = '') => cache.storeSuccessChecked({
    key, kind: 'mermaid', widthVp, heightVp: 8, byteCost: 1, svgMarkup
  });
  put('a'); put('b'); put('c');
  assert.ok(cache.getCached('a'));
  assert.ok(cache.peekCached('b'));
  assert.deepEqual(put('d').evictedKeys, ['b']);
  assert.equal(put('bad', Infinity).admitted, false);
  assert.deepEqual(put('c', 8, 'x'.repeat(2049)), { admitted: false, evictedKeys: ['c'] });
  assert.equal(cache.entryCount(), 2);
  assert.equal(cache.byteSize(), 2);
  const pixels = new Uint8Array(8);
  for (const height of [0, 2.5, NaN, Infinity, 10_000_000]) {
    assert.equal(hasMatteForegroundPixels(pixels, 2, height, 8, false), false);
    assert.equal(extractMathAlphaFromWhiteMatte(pixels, 2, height, 8, false).length, 0);
    assert.equal(extractRgbaFromWhiteBlackMatte(pixels, pixels, 2, height, 8, false).length, 0);
  }
});

test('Mermaid sequence messages are prose, not structural delimiters', () => {
  const sequence = '%% preamble [\nsequenceDiagram\n';
  assert.ok(canRenderMarkdownSource('mermaid', sequence + 'Alice->>Bob: Send the opening ('));
  assert.ok(canRenderMarkdownSource('mermaid', sequence + 'Bob-->>Alice: [;Alice-)Bob: unmatched "'));
  assert.ok(canRenderMarkdownSource('mermaid', 'graph LR\nA["("] --> B %% [\n'));
  for (const separator of ['\n', ';']) {
    assert.equal(canRenderMarkdownSource('mermaid', sequence + 'A->B: (' + separator + 'participant C[broken'), false);
  }
  assert.equal(canRenderMarkdownSource('mermaid', 'flowchart LR\nA --> B: [broken'), false);
  assert.ok(canRenderMarkdownSource('mermaid', 'flowchart LR\nsequenceDiagram --> A\nA --> B[Status: ok]'));
  assert.ok(canRenderMarkdownSource('mermaid', sequence + 'participant A\nNote over A: Rollout (v1->v2: done)'));
  assert.ok(canRenderMarkdownSource('mermaid', sequence + 'A-|/B: Opening (\nB->>A: Closing )'));
  assert.ok(canRenderMarkdownSource('mermaid', sequence + 'A->>B: "left#59;right"'));
  assert.equal(canRenderMarkdownSource('mermaid', sequence + 'A->>B: #59; (;participant C[broken'), false);
});

test('math ignores braces in comments but counts braces after a literal percent or a line break', () => {
  assert.ok(canRenderMarkdownSource('displayMath', 'x % }\n+ y'));
  assert.ok(canRenderMarkdownSource('displayMath', 'x % {\r}'));
  assert.ok(canRenderMarkdownSource('displayMath', String.raw`{\verb|50%|}`));
  assert.ok(canRenderMarkdownSource('displayMath', String.raw`{\verb*+}%+}`));
  assert.equal(canRenderMarkdownSource('displayMath', String.raw`\verb|50%|}`), false);
  assert.ok(canRenderMarkdownSource('displayMath', '{x % {\r\n+ y}'));
  assert.ok(canRenderMarkdownSource('inlineMath', 'x \\\\% }'));
  assert.equal(canRenderMarkdownSource('inlineMath', 'x \\% }'), false);
  assert.equal(canRenderMarkdownSource('displayMath', 'x % {\n}'), false);
  assert.ok(canRenderMarkdownSource('inlineMath', String.raw`\href{https://example.org/a%20b}{x}`));
  assert.ok(canRenderMarkdownSource('inlineMath', String.raw`\url{https://example.org/a%20b/c%7D}`));
  assert.equal(canRenderMarkdownSource('inlineMath', String.raw`\href{https://example.org/a%20b}{x`), false);
});

test('broken and deeply nested sources degrade to readable text without recursive parsing or suffix rescans', () => {
  for (const source of ['{'.repeat(1000) + 'x' + '}'.repeat(1000), '\\frac{1}{', 'x}', 'x'.repeat(500_000)]) {
    assert.equal(canRenderMarkdownSource('displayMath', source), false);
    assert.ok(formatMathFallback(source).length <= 16 * 1024 + 1);
  }
  for (const source of ['graph TD\n' + 'subgraph group\n'.repeat(512) + 'end\n'.repeat(512),
    'graph TD\nA' + '['.repeat(200) + ']'.repeat(200), 'graph TD\nA[broken', '%%\n'.repeat(100_000)]) {
    assert.equal(canRenderMarkdownSource('mermaid', source), false);
    assert.ok(extractMermaidSummary(source).length <= 257);
  }
  assert.equal(canRenderMarkdownSource('mermaid', 'flowchart LR\nsubgraph one\nA["("] --> B\nend'), true);
  assert.equal(canRenderMarkdownSource('mermaid', 'flowchart LR\nA[/Trapezoid\\] --> B'), true);
  assert.equal(canRenderMarkdownSource('inlineMath', '\\left[0, 1\\right) \\{x\\}'), true);
  assert.equal(extractMermaidSummary('%% comment\r\nflowchart TD\nA --> B'), 'flowchart TD');
  const unclosed = '  \\[  \n' + 'a + b\n'.repeat(5000);
  assert.equal(rewriteMathMarkdown(unclosed), unclosed);
  const broken = '\\('.repeat(100_000) + ' still valid: $x$';
  assert.deepEqual(inlineMathSpans(broken).map(span => span.tex), ['x']);
  const fence = '`'.repeat(50_000) + '\u2028\n$x$';
  assert.equal(rewriteMathMarkdown(fence), fence);
});

test('64 picture blocks: extreme aspects and narrow columns stay finite, ordered, and within their frames', () => {
  for (let count = 1; count <= 64; count++) {
    for (const aspect of [undefined, -1, 0, NaN, Infinity, Number.MIN_VALUE, Number.MAX_VALUE, 1, 1 / 8400, 8400]) {
      for (const column of [NaN, Infinity, 0, 1, 8, 9, 148.5, 280, 1024]) {
        const plan = computeMessagePictureBlock(count, aspect, column);
        assert.equal(plan.tiles.length, Math.min(9, count));
        assert.equal(plan.more, count > 9 ? count - 8 : 0);
        if (column > 0) assert.ok(plan.size.width <= column);
        for (const [index, tile] of plan.tiles.entries()) {
          assert.equal(tile.index, index);
          assert.ok(Number.isSafeInteger(tile.width) && tile.width > 0);
          assert.ok(Number.isSafeInteger(tile.height) && tile.height > 0);
          assert.ok(tile.x >= 0 && tile.x + tile.width <= plan.size.width);
          assert.ok(tile.y >= 0 && tile.y + tile.height <= plan.size.height);
          if (tile.column === plan.rows[tile.row] - 1) assert.equal(tile.x + tile.width, plan.size.width);
        }
      }
    }
  }
});

// Exercise production lifecycle methods rather than relying on source checks for asynchronous ownership.
function renderHarness(source, from, until, dependencies, prelude = '') {
  const start = source.indexOf(from);
  const end = source.indexOf(until, start);
  assert.ok(start >= 0 && end > start);
  const body = stripTypeScriptTypes(`${prelude}\nclass Host { ${source.slice(start, end)} }`);
  const scope = Object.assign({
    canRenderMarkdownSource,
    createMarkdownRenderCancelHandle: () => ({ cancelled: false, cancel() { this.cancelled = true; } })
  }, dependencies);
  const Host = new Function(...Object.keys(scope), body + '\nreturn Host;')(...Object.values(scope));
  return Object.assign(new Host(), { getUIContext: () => ({ getHostContext() {} }), isDarkTheme: () => false });
}

test('64 inline formulas: cap concurrent decodes, drop late pixels, and fall back when the column narrows', async () => {
  const source = readEts('components/MarkdownText');
  const prelude = source.slice(source.indexOf('const INLINE_MATH_LIMIT'), source.indexOf('interface InlineMathRequest'));
  const pending = [];
  let released = 0;
  const queue = {
    async render() { return { byteCost: 4096, widthVp: 100, heightVp: 18 }; },
    decodePixelMap() { return new Promise(resolve => pending.push(resolve)); }
  };
  const host = renderHarness(source, 'private retireInlineMath(', 'private mathTintFilter(', { markdownRenderQueue: queue }, prelude);
  Object.assign(host, { inlineMathRequests: new Map(), inlineMathRevision: 0, fixedType: true, proseSize: 16 });
  const raw = Array.from({ length: 64 }, (_, i) => `$x_${i}$`).join(' ');
  const blocks = new ConversationMarkdownCache().parse(rewriteMathMarkdown(raw));
  host.prefetchInlineMath(blocks);
  host.prefetchInlineMath(blocks);
  await Promise.resolve();
  assert.equal(pending.length, 24);
  const pixels = () => ({ async release() { released++; } });
  pending.shift()(pixels());
  await Promise.resolve();
  assert.equal(host.inlineMathSlot('x_0', 16).widthVp, 100);
  host.containerWidth = 80;
  assert.equal(host.inlineMathSlot('x_0', 16), undefined);
  host.releaseInlineMath();
  for (const finish of pending) finish(pixels());
  await Promise.resolve();
  assert.equal(released, 24);
  assert.equal(host.inlineMathRequests.size, 0);
});

test('offscreen diagrams retain geometry, not pixels; capped snapshots and malformed sources use text', async () => {
  const source = readEts('components/MarkdownDiagramView');
  const host = renderHarness(source, 'private visibilityChanged(', '@Builder zoomContent(', { RENDER_MAX_WIDTH_VP: 2048 });
  let released = 0;
  let renders = 0;
  let width = 1800;
  Object.assign(host, { ticket: 0, kind: 'mermaid', source: 'graph TD; A --> B', visible: true, points: 16,
    forceTheme: 'auto', queue: {
      async render() { renders++; return { widthVp: width, heightVp: 300 }; },
      async decodePixelMap() { return { async release() { released++; } }; }
    } });
  await host.loadDiagram();
  assert.ok(host.pixelMap);
  host.visibilityChanged(false);
  assert.equal(host.pixelMap, undefined);
  assert.deepEqual(host.entry, { widthVp: 1800, heightVp: 300 });
  assert.equal(released, 1);
  width = 2048;
  await host.loadDiagram();
  assert.equal(host.entry, undefined);
  assert.equal(host.pixelMap, undefined);
  host.source = 'graph TD; A[broken';
  await host.loadDiagram();
  assert.equal(renders, 2);
  assert.equal(host.loading, false);
});

test('picture keys use a typed string array and distinguish index, source, version and total', () => {
  const pictures = readEts('components/MessagePictureBlock');
  assert.match(pictures, /const keyParts: string\[\] = \[/);
  assert.match(pictures, /=> this.tileKey\(tileIdx\)/);
  const host = renderHarness(pictures, 'private tileKey(', 'private tileA11yLabel(', {});
  const entry = { key: 'photo:1' };
  const values = [[0, [entry]], [0, [entry, entry]], [1, [entry, entry]],
    [0, [{ ...entry, imageVersion: '1' }]], [0, [{ key: 'photo' }]]].map(([index, sources]) => {
    host.sources = sources;
    const value = host.tileKey(index);
    assert.ok(JSON.parse(value).every(part => typeof part === 'string'));
    return value;
  });
  assert.equal(new Set(values).size, values.length);
});

test('contained slices keep the clipped tile, scrim and preview target at full size without an inner frame', () => {
  const pictures = readEts('components/MessagePictureBlock');
  const image = readEts('components/TranscriptImage');
  assert.match(pictures, /fillTile: true,\s*containInTile: true/);
  assert.match(pictures, /tileRadius: single \? Tokens.bubble : MESSAGE_PICTURE_INNER_RADIUS/);
  assert.match(pictures, /moreOverlayCount: moreCount/);
  assert.match(image, /@Param containInTile: boolean = false/);
  assert.match(image, /\.objectFit\(this.fillTile && !this.containInTile \? ImageFit.Cover : ImageFit.Contain\)/);
  for (const dimension of ['Width', 'Height']) {
    assert.ok(image.includes(`this.fillTile && this.maximumThumbnail${dimension} > 0 ? this.maximumThumbnail${dimension} :`));
  }
  assert.match(image, /\.width\('100%'\)\s*\.height\('100%'\)\s*\.backgroundColor\(Colors.subtleScrim\)/);
  assert.match(image, /\.width\('100%'\)\.height\(this.fillTile .*'100%' : undefined\)\s*\.onClick\(\(\) => this.preview\(\)\)/);
  assert.match(image, /\.borderRadius\(this.tileRadius .*\n\s*\.border\(\{ width: !this.fillTile .*Tokens.hairline : 0,.*\n\s*\.clip\(this.fillTile /);
});

test('ArkUI uses contained thumbnails and bounded horizontal viewports for rich content', () => {
  const pictures = readEts('components/MessagePictureBlock');
  const markdown = readEts('components/MarkdownText');
  const diagrams = readEts('components/MarkdownDiagramView');
  assert.match(pictures, /clampedPictureAspect\(ratio\)/);
  for (const ui of [pictures, readEts('components/TranscriptImage'), markdown, diagrams]) {
    assert.match(ui, /@ComponentV2/);
    assert.doesNotMatch(ui, /@(?:State|Prop|Link|Component)\b|['"]#[0-9a-f]{6,8}['"]|SymbolGlyph\([^\n]+\.fontSize\(\d+\)/i);
  }
  for (const ui of [markdown, diagrams]) {
    assert.match(ui, /canRenderMarkdownSource\(/);
    assert.ok((ui.match(/\.scrollable\(ScrollDirection\.Horizontal\)[\s\S]{0,220}?\.clip\(true\)/g) || []).length >= 2);
  }
});

test('streaming Markdown tail keys advance with live text while completed chunks stay stable', () => {
  const markdown = readEts('components/MarkdownText');
  assert.match(markdown, /entryKey\.startsWith\('t'\)\s*\?\s*entryKey \+ ':' \+ \(block\.source \|\| block\.text \|\| ''\)\s*:\s*entryKey/);
});
