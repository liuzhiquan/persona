// Long scrolling screenshot slicer for HarmonyOS (parity with web/src/lib/image-slices.ts and Android LongImageSlices.kt,
// #35106 / #35218 / #35244; docs/protocol/protocol.md "Pictures in a message").
// Pure TypeScript — zero @kit.* or ArkUI imports so Node host tests execute the exact production arithmetic.

/** Tall aspect threshold; wide diagrams have a stricter 3:1 threshold (#36170). */
export const LONG_IMAGE_RATIO: number = 2.5;
/** Output pixels two neighbouring slices share so a line cut by one edge stays intact in the next. */
export const LONG_IMAGE_SLICE_OVERLAP: number = 48;
/** The narrowest short side the budget fallback may scale slices down to. */
export const LONG_IMAGE_MIN_SHORT_SIDE: number = 720;

export interface LongImageSliceRange {
  readonly start: number;
  readonly length: number;
}

export interface LongImageSliceRect {
  readonly sx: number;
  readonly sy: number;
  readonly sw: number;
  readonly sh: number;
  readonly width: number;
  readonly height: number;
}

export interface LongImageSliceStep {
  readonly short: number;
  readonly quality: number;
}

export interface LongImageSliceRoom {
  readonly count: number;
  readonly bytes: number;
}

export interface LongImageSliceLimits {
  readonly maxSide: number;
  readonly imageBytes: number;
}

export interface EncodedLongImageSlice {
  readonly mime: string;
  readonly data: string;
  readonly bytes: number;
}

export type LongImageSliceEncoder = (rect: LongImageSliceRect, quality: number) => Promise<EncodedLongImageSlice | null>;

export interface LongImageSliceChoice {
  readonly kind: 'all' | 'prefix' | 'none';
  readonly slices: EncodedLongImageSlice[];
  readonly total: number;
  readonly why?: 'count' | 'bytes';
}

export interface LongImageSliceNoteSpec {
  readonly attached: number;
  readonly total: number;
}

function validSide(side: number): boolean {
  return Number.isSafeInteger(side) && side > 0;
}

/** #36170: orientation, readability of the whole image, then rounded gain at the initial slice size. */
export function shouldSliceLongImage(width: number, height: number, maxSide: number): boolean {
  if (!validSide(width) || !validSide(height) || !validSide(maxSide)) return false;
  const short = Math.min(width, height);
  const longSide = Math.max(width, height);
  if (height >= width ? 2 * longSide <= 5 * short : longSide <= 3 * short) return false;
  if (short * maxSide >= 600 * longSide) return false;
  const s0 = Math.min(short, maxSide);
  const scaledLong = Math.floor((2 * longSide * s0 + short) / (2 * short));
  return 2 * scaledLong >= 3 * maxSide;
}

interface SliceGeometry {
  readonly length: number;
  readonly step: number;
  readonly count: number;
}

// Keep the badge and send paths independent of the number of off-budget regions in a huge capture.
function sliceGeometry(longSide: number, shortSide: number, targetShort: number, maxSide: number): SliceGeometry | undefined {
  if (!validSide(longSide) || !validSide(shortSide) || !validSide(targetShort) || !validSide(maxSide) ||
    targetShort > shortSide || targetShort > maxSide) return undefined;
  const length = Math.min(longSide, Math.floor(maxSide * shortSide / targetShort));
  const overlap = Math.ceil(LONG_IMAGE_SLICE_OVERLAP * shortSide / targetShort);
  const step = Math.max(1, length - overlap);
  const count = Math.ceil((longSide - length) / step) + 1;
  return { length, step, count };
}

function rangeAt(plan: SliceGeometry, longSide: number, index: number): LongImageSliceRange {
  const start = index === plan.count - 1 ? longSide - plan.length : index * plan.step;
  return { start, length: plan.length };
}

/** Source ranges overlap by at least 48 output pixels; the last one ends at the far edge. */
export function sliceLongImageRanges(
  longSide: number,
  shortSide: number,
  targetShort: number,
  maxSide: number
): LongImageSliceRange[] {
  const plan = sliceGeometry(longSide, shortSide, targetShort, maxSide);
  const ranges: LongImageSliceRange[] = [];
  if (plan) {
    for (let i = 0; i < plan.count; i++) ranges.push(rangeAt(plan, longSide, i));
  }
  return ranges;
}

function rectAt(plan: SliceGeometry, index: number, width: number, height: number,
  targetShort: number, maxSide: number): LongImageSliceRect {
  const r = rangeAt(plan, Math.max(width, height), index);
  const short = Math.min(width, height);
  const out = Math.min(maxSide, Math.floor((2 * r.length * targetShort + short) / (2 * short)));
  if (height >= width) {
    return { sx: 0, sy: r.start, sw: width, sh: r.length, width: targetShort, height: out };
  }
  return { sx: r.start, sy: 0, sw: r.length, sh: height, width: out, height: targetShort };
}

/** Source rectangles and output dimensions in reading order (top-to-bottom for tall, left-to-right for wide). */
export function planLongImageSlices(
  width: number,
  height: number,
  targetShort: number,
  maxSide: number
): LongImageSliceRect[] {
  const plan = sliceGeometry(Math.max(width, height), Math.min(width, height), targetShort, maxSide);
  const rects: LongImageSliceRect[] = [];
  if (plan) {
    for (let i = 0; i < plan.count; i++) rects.push(rectAt(plan, i, width, height, targetShort, maxSide));
  }
  return rects;
}

/** Short sides to attempt, widest first: `s0`, then `max(720, round(0.8 * s0))`, then `720`. */
export function longImageShortSides(s0: number): number[] {
  const safe = Math.floor(s0);
  if (!validSide(safe)) return [];
  const sides: number[] = [safe];
  const candidates: number[] = [Math.max(LONG_IMAGE_MIN_SHORT_SIDE, Math.floor((4 * safe + 2) / 5)), LONG_IMAGE_MIN_SHORT_SIDE];
  for (let i = 0; i < candidates.length; i++) {
    const s = candidates[i];
    if (s < sides[sides.length - 1] && s >= LONG_IMAGE_MIN_SHORT_SIDE) {
      sides.push(s);
    }
  }
  return sides;
}

/** Budget retry order: `(s0, 75)`, `(s0, 60)`, then each narrower short side at quality `60`. */
export function longImageSliceSteps(s0: number): LongImageSliceStep[] {
  const sides = longImageShortSides(s0);
  if (sides.length === 0) return [];
  const first = sides[0];
  const steps: LongImageSliceStep[] = [
    { short: first, quality: 75 },
    { short: first, quality: 60 }
  ];
  for (let i = 1; i < sides.length; i++) {
    steps.push({ short: sides[i], quality: 60 });
  }
  return steps;
}

/**
 * Picks the first step whose slices all fit `limits.imageBytes` and `room` (`count` & base64 `bytes`),
 * falling back to the longest fitting prefix of the final step. Returns `undefined` if encoding fails.
 */
export async function chooseLongImageSlices(
  width: number,
  height: number,
  limits: LongImageSliceLimits,
  room: LongImageSliceRoom,
  encode: LongImageSliceEncoder
): Promise<LongImageSliceChoice | undefined> {
  const s0 = Math.min(width, height, limits.maxSide);
  const steps = longImageSliceSteps(s0);
  if (steps.length === 0) return undefined;
  for (let i = 0; i < steps.length; i++) {
    const step = steps[i];
    const plan = sliceGeometry(Math.max(width, height), Math.min(width, height), step.short, limits.maxSide);
    if (!plan) return undefined;
    const isLast = i === steps.length - 1;
    if (!isLast && plan.count > room.count) continue;
    const slices: EncodedLongImageSlice[] = [];
    let used = 0;
    for (let j = 0; j < plan.count; j++) {
      if (slices.length >= room.count) break;
      const encoded = await encode(rectAt(plan, j, width, height, step.short, limits.maxSide), step.quality);
      if (!encoded) return undefined;
      if (encoded.bytes > limits.imageBytes || used + encoded.data.length > room.bytes) break;
      slices.push(encoded);
      used += encoded.data.length;
    }
    if (slices.length === plan.count) {
      return { kind: 'all', slices: slices, total: plan.count };
    }
    if (!isLast) continue;
    if (slices.length > 0) {
      return { kind: 'prefix', slices: slices, total: plan.count };
    }
    return { kind: 'none', slices: [], total: plan.count, why: room.count < 1 ? 'count' : 'bytes' };
  }
  return undefined;
}

/** Estimated slice count at full `s0` for the thumbnail badge (`0` when picture is not sliced). */
export function estimateLongImageSliceCount(width: number, height: number, maxSide: number): number {
  if (!shouldSliceLongImage(width, height, maxSide)) return 0;
  const s0 = Math.min(width, height, maxSide);
  return sliceGeometry(Math.max(width, height), Math.min(width, height), s0, maxSide)?.count ?? 0;
}

/** Appends a localized slice note cleanly after the user's trimmed text. */
export function appendLongImageSliceNote(
  text: string,
  attached: number,
  total: number,
  fullTemplate: string,
  partialTemplate: string
): string {
  if (attached <= 0 || total <= 1) return text;
  const template = attached < total ? partialTemplate : fullTemplate;
  const note = template
    .replace('{total}', String(total))
    .replace('{attached}', String(attached));
  const base = text.trimEnd();
  return base ? base + '\n' + note : note;
}
