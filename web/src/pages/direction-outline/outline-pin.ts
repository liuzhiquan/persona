// Whether a conversation's pinned outline is open (#38708). It starts open; the owner's close is kept per conversation in
// this browser, and the header's reopen button and the panel's close read and write the same value.
import { useSyncExternalStore } from "react";

const PREFIX = "persona.outline.closed.";
const listeners = new Set<() => void>();
const memory = new Map<string, boolean>();

function storage(): Storage | null {
  try {
    return typeof localStorage === "undefined" ? null : localStorage;
  } catch {
    return null;
  }
}

export function isOutlineOpen(key: string): boolean {
  if (memory.has(key)) return !memory.get(key);
  return storage()?.getItem(PREFIX + key) !== "1";
}

export function setOutlineOpen(key: string, open: boolean): void {
  memory.set(key, !open);
  try {
    if (open) storage()?.removeItem(PREFIX + key);
    else storage()?.setItem(PREFIX + key, "1");
  } catch {
    // A full or blocked storage keeps the choice for this page only.
  }
  for (const l of listeners) l();
}

function subscribe(fn: () => void): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

/** The open state of one conversation's pinned outline, and its setter. */
export function useOutlineOpen(key: string): [boolean, (open: boolean) => void] {
  const open = useSyncExternalStore(subscribe, () => isOutlineOpen(key), () => true);
  return [open, (v: boolean) => setOutlineOpen(key, v)];
}

/** Tests only. */
export function resetOutlinePinForTest(): void {
  memory.clear();
  listeners.clear();
}
