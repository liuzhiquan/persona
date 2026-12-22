// How the Agents list is grouped now, for every view that draws or asks about it: the sidebar's Agents block, the local
// Agents tab and the command palette. The rule itself is `shownGrouping` (sidebar-api.ts), which the switch-grouping
// shortcut asks too; this is its React side, with whether this hub offers Highlights.
import { useEffect, useState, useSyncExternalStore } from "react";
import { useHubGrouping } from "./agents-display";
import { onCredentialChange } from "./api";
import { storedValue } from "./compatibility";
import { onManagerChoice } from "./manager-choice";
import { GROUPING_KEY, onGrouping, onWorkspaceTree, PREVIOUS_GROUPING_KEY, setWorkspaceTree, shownGrouping, workspaceTreeShown, type ShownGrouping } from "./sidebar-api";
import { getState, useStore } from "./store";

// ── whether Highlights is offered ────────────────────────

let unsupported = false;
const listeners = new Set<() => void>();
const readUnsupported = () => unsupported;
const subscribe = (f: () => void) => { listeners.add(f); return () => { listeners.delete(f); }; };
function setUnsupported(next: boolean) {
  if (unsupported === next) return;
  unsupported = next;
  listeners.forEach((f) => f());
}

/** The hub answered 404 for Highlights: not offered again until the page reloads or signs in elsewhere. */
export const markHighlightsUnsupported = () => setUnsupported(true);
onCredentialChange(() => { setUnsupported(false); setWorkspaceTree(false); });
// the workspace opened is the assistant's that was shown (lib/workspace-selection.ts lets it go too)
onManagerChoice(() => setWorkspaceTree(false));
/** Tests: forget a 404. */
export const resetHighlightsUnsupportedForTest = () => setUnsupported(false);

/** Whether Highlights is offered: on in Labs, on a hub that has it. */
export const highlightsEnabled = () => getState().assistant?.agents_highlights === true && !unsupported;
export function useHighlightsEnabled(): boolean {
  const on = useStore((s) => s.assistant?.agents_highlights === true);
  return !useSyncExternalStore(subscribe, readUnsupported, () => false) && on;
}

// ── the grouping shown ───────────────────────────────────

/** The grouping shown now, following this browser's choice (setAgentGrouping), a workspace opened in its tree
 *  (setWorkspaceTree), the hub's and Labs. */
export function useShownGrouping(): ShownGrouping {
  const highlights = useHighlightsEnabled();
  const hub = useHubGrouping();
  const [local, setLocal] = useState(() => storedValue(GROUPING_KEY));
  useEffect(() => onGrouping(setLocal), []);
  const workspaceTree = useSyncExternalStore(onWorkspaceTree, workspaceTreeShown, workspaceTreeShown);
  return shownGrouping({ hub, local, previous: storedValue(PREVIOUS_GROUPING_KEY), highlights, workspaceTree });
}
