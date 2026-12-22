// Harmony resources use #AARRGGBB, not CSS's trailing alpha. Keep fractional
// channels until after compositing: rounding a ratio can turn a failure into a pass.
export class SrgbColor {
  readonly red: number;
  readonly green: number;
  readonly blue: number;
  readonly alpha: number;

  constructor(red: number, green: number, blue: number, alpha: number = 1) {
    this.red = red;
    this.green = green;
    this.blue = blue;
    this.alpha = alpha;
  }

  over(ground: SrgbColor): SrgbColor {
    if (ground.alpha !== 1) throw new Error('Expected an opaque canvas');
    const rest = 1 - this.alpha;
    return new SrgbColor(this.red * this.alpha + ground.red * rest,
      this.green * this.alpha + ground.green * rest, this.blue * this.alpha + ground.blue * rest);
  }
}

export function parseHexColor(hex: string): SrgbColor {
  if (!/^#(?:[0-9a-f]{6}|[0-9a-f]{8})$/i.test(hex)) throw new Error('Expected #RRGGBB or #AARRGGBB');
  const rgb = hex.slice(-6);
  return new SrgbColor(Number.parseInt(rgb.slice(0, 2), 16), Number.parseInt(rgb.slice(2, 4), 16),
    Number.parseInt(rgb.slice(4), 16), hex.length === 9 ? Number.parseInt(hex.slice(1, 3), 16) / 255 : 1);
}

function linear(channel: number): number {
  const s = channel / 255;
  return s <= 0.04045 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
}

function luminance(color: SrgbColor): number {
  return 0.2126 * linear(color.red) + 0.7152 * linear(color.green) + 0.0722 * linear(color.blue);
}

export function relativeLuminance(hex: string, canvas: string = '#FFFFFF'): number {
  return luminance(parseHexColor(hex).over(parseHexColor(canvas)));
}

export function contrastRatio(ink: string, fill: string, canvas: string = '#FFFFFF'): number {
  const ground = parseHexColor(fill).over(parseHexColor(canvas));
  const a = luminance(parseHexColor(ink).over(ground));
  const b = luminance(ground);
  return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
}

export function meetsWcagAA(ink: string, fill: string, largeText: boolean = false, canvas: string = '#FFFFFF'): boolean {
  return contrastRatio(ink, fill, canvas) >= (largeText ? 3 : 4.5);
}

export function meetsWcagAAA(ink: string, fill: string, largeText: boolean = false, canvas: string = '#FFFFFF'): boolean {
  return contrastRatio(ink, fill, canvas) >= (largeText ? 4.5 : 7);
}

// A shadow alone disappears on a near-black canvas. PhoneStyle resolves the
// actual rim and shadow colors for the selected style.
export class ElevationSpec {
  readonly borderWidthVp: number;
  readonly shadowRadiusVp: number;
  readonly shadowOffsetVp: number;

  constructor(dark: boolean) {
    this.borderWidthVp = dark ? 1 : 0.5;
    this.shadowRadiusVp = dark ? 14 : 12;
    this.shadowOffsetVp = dark ? 4 : 3;
  }
}

export function darkElevationSpec(dark: boolean = true): ElevationSpec {
  return new ElevationSpec(dark);
}

export function clampFontScale(scale: number): number {
  if (!Number.isFinite(scale) || scale <= 0) return 1;
  return Math.max(0.85, Math.min(2, scale));
}

export function scaledLineHeight(baseLineVp: number, scale: number): number {
  return Math.ceil(baseLineVp * clampFontScale(scale));
}

// A minimum, never a fixed height. ArkUI can still grow for taller native text.
export function scaledControlMinHeight(baseLineVp: number, scale: number, insetVp: number, targetVp: number = 48): number {
  return Math.max(44, targetVp, scaledLineHeight(baseLineVp, scale) + 2 * Math.max(0, insetVp));
}
