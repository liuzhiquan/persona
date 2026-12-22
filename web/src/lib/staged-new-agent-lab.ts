// Settings › Labs: full-page staged New Agent canvas (/agents/new, #38552).
// Local to this browser (localStorage), off by default. Off preserves the existing New Agent modal dialog.
import { useSyncExternalStore } from "react";

export const STAGED_NEW_AGENT_LAB_KEY = "persona.labs.staged_new_agent";
const listeners = new Set<() => void>();

/** Whether the staged /agents/new page lab is enabled in this browser; unreadable storage reads as off. */
export function stagedNewAgentLab(): boolean {
  try {
    return localStorage.getItem(STAGED_NEW_AGENT_LAB_KEY) === "1";
  } catch {
    return false;
  }
}

export function writeStagedNewAgentLab(enabled: boolean): boolean {
  const raw = enabled ? "1" : null;
  try {
    if (raw === null) localStorage.removeItem(STAGED_NEW_AGENT_LAB_KEY);
    else localStorage.setItem(STAGED_NEW_AGENT_LAB_KEY, raw);
    if (localStorage.getItem(STAGED_NEW_AGENT_LAB_KEY) !== raw) return false;
  } catch {
    return false;
  }
  listeners.forEach((listener) => listener());
  return true;
}

export function subscribeStagedNewAgentLab(listener: () => void): () => void {
  listeners.add(listener);
  const onStorage = (event: StorageEvent) => {
    if (event.key === null || event.key === STAGED_NEW_AGENT_LAB_KEY) listener();
  };
  if (typeof window !== "undefined") window.addEventListener("storage", onStorage);
  return () => {
    listeners.delete(listener);
    if (typeof window !== "undefined") window.removeEventListener("storage", onStorage);
  };
}

/** Reactive browser-local flag for the staged /agents/new page lab (default false). */
export function useStagedNewAgentLab(): boolean {
  return useSyncExternalStore(subscribeStagedNewAgentLab, stagedNewAgentLab, () => false);
}
