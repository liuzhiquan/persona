// English distinguishes one from other. Chinese and Japanese supply the same
// counter in both resources, so callers never have to inspect the active locale.
export function isSingularCount(count: number): boolean {
  return Number.isFinite(count) && Math.abs(count) === 1;
}

export function formatCount(resolve: (key: string) => string, oneKey: string, otherKey: string, count: number): string {
  const safeCount = Number.isFinite(count) ? count : 0;
  return resolve(isSingularCount(safeCount) ? oneKey : otherKey).split('{count}').join(String(safeCount));
}

export function formatCountWith(resolve: (key: string) => string, oneKey: string, otherKey: string,
  count: number, keys: string[], values: string[]): string {
  const safeCount = Number.isFinite(count) ? count : 0;
  const text = resolve(isSingularCount(safeCount) ? oneKey : otherKey);
  const pairs = Math.min(keys.length, values.length);
  // Substitute in one pass: a folder or source name may itself contain {count} or $&.
  return text.replace(/\{\w+\}/g, (token: string): string => {
    if (token === '{count}') return String(safeCount);
    const index = keys.indexOf(token.slice(1, -1));
    return index >= 0 && index < pairs ? values[index] : token;
  });
}

// Only named and explicitly numbered arguments may move. Keep every occurrence.
export function extractPlaceholders(text: string): string[] {
  const tokens = text.match(/\{\w+\}|%%|%(?:\d+\$)?[-+0#]*\d*(?:\.\d+)?[sdifouxXegGc@]/g);
  if (!tokens) return [];
  const positional: string[] = [];
  const reorderable: string[] = [];
  for (const token of tokens) {
    if (token === '%%') continue;
    if (token.startsWith('{') || token.includes('$')) {
      reorderable.push(token);
    } else {
      positional.push(token);
    }
  }
  return positional.concat(reorderable.sort());
}
