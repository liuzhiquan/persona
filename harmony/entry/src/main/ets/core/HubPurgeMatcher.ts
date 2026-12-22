/** LocalStore writers use JSON tuples. Only the namespace and the suffix are colon-delimited.
 * Match the complete encoded first field (including its comma), never split a Hub ID on ':'
 * or treat the suffix, manager, or payload as another possible owner. */
const SCOPED: string[] = [
  'snapshot:', 'share-receipt:', 'view:', 'mutations:', 'attachments:', 'outbox:', 'own-sends:', 'xiaoyi:',
  'health:snapshot:', 'health:watch:types:', 'health:watch:snapshot:',
  'cache:', 'widget:', 'recording:', 'push:', 'continuation:', 'starred:', 'bgseen:', 'highlights:', 'relay:'
];
const TARGETED: string[] = ['draft:', 'draftmedia:', 'transcript:'];

export function matchesHubScopeKey(key: string, hubId: string): boolean {
  if (!hubId || !hubId.trim()) return false;
  const field = '[' + JSON.stringify(hubId) + ',';
  for (const prefix of SCOPED) {
    if (key.startsWith(prefix)) return key.startsWith(field, prefix.length);
  }
  // Chat targets wrap the scope string in another JSON tuple. Escape exactly once more.
  for (const prefix of TARGETED) {
    if (key.startsWith(prefix)) return key.startsWith('[' + JSON.stringify(field).slice(0, -1), prefix.length);
  }
  return false;
}

function canonicalDraftScope(scope: string): boolean {
  try {
    const owner = JSON.parse(scope) as string[];
    return Array.isArray(owner) && owner.length === 2 && typeof owner[0] === 'string' && owner[0].trim().length > 0 &&
      typeof owner[1] === 'string' && JSON.stringify(owner) === scope;
  } catch (_) { return false; }
}

// Bare legacy share keys have no owner. Never attribute them to a Hub through the purge matcher.
export function isLegacyShareDraft(key: string): boolean {
  if (!key.startsWith('draft:')) return false;
  const target = key.slice('draft:'.length);
  if (!target.startsWith('[')) return true;
  try {
    const parts = JSON.parse(target) as string[];
    return !Array.isArray(parts) || parts.length < 2 || typeof parts[0] !== 'string' ||
      !canonicalDraftScope(parts[0]) || JSON.stringify(parts) !== target;
  } catch (_) { return true; }
}

// Only an explicit, canonical scope in the saved payload proves ownership. The original
// share format saved only text, context and revision; those rows must be discarded.
export function legacyShareDestination(key: string, raw: string): string {
  const chatId = key.slice('draft:'.length);
  if (!chatId || chatId.startsWith('[')) return '';
  try {
    const payload = JSON.parse(raw) as Record<string, Object>;
    const scope = payload['scope'];
    if (typeof scope !== 'string' || !canonicalDraftScope(scope)) return '';
    return 'draft:' + JSON.stringify([scope, 'conversation', '', chatId]);
  } catch (_) { return ''; }
}
