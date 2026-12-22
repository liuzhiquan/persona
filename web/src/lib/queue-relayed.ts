// A Persona chat's queued line from another conversation, read apart for the queue panel (QueuePanel.tsx). Kept out of
// lib/queue.ts, which the first screen loads (ChatView), so only the panel's lazy chunk carries it.

/** Read the hub's queue label (queuedRelays in conversations.go). Quiet and deferred markers are held for now.
 * Other notices keep their own text. */
export function relayedFrom(raw: string): { from: string; text: string; noWake: boolean; deferred: boolean } | null {
  // One group per marker (2: no wake, 3: deferred wake), so the hub's fixed wording appears only in this pattern.
  const m = /^来自「([^\n]*?)」(?:（(?:(不唤醒)|(稍后唤醒))）)?：/.exec(raw);
  const from = m?.[1].trim();
  return m && from
    ? { from, text: raw.slice(m[0].length), noWake: m[2] !== undefined, deferred: m[3] !== undefined }
    : null;
}
