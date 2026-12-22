import { uiLabPreference } from "./ui-lab-preferences";
import { localUILabChoice, uiLabStorageKey } from "./labs-catalog";
import { useSyncExternalStore } from "react";
import { useStore } from "./store";
import { usePublicUIPlacements } from "./ui-placements-client";
import { effectiveUIPlacements } from "./ui-placements-effective";
import { webUIPlacementScope } from "./ui-placements-projection";
import { NARROW, useMedia } from "./viewport";

// Browser-kept Labs preferences (docs/web/web.md "Labs"). The terminal renderer switch graduated in #36568: both
// terminal views always start with WebGL (and fall back as before), and a saved persona.terminal.webgl is not read.

function storePreference(key: string, raw: string | null, subscribers: ReadonlySet<() => void>): boolean {
  try {
    if (raw === null) localStorage.removeItem(key);
    else localStorage.setItem(key, raw);
    if (localStorage.getItem(key) !== raw) return false;
  } catch {
    return false;
  }
  subscribers.forEach((listener) => listener());
  return true;
}

function subscribePreference(key: string, subscribers: Set<() => void>, listener: (event?: StorageEvent) => void): () => void {
  subscribers.add(listener);
  const storage = (e: StorageEvent) => {
    if (e.key === null || e.key === key) listener(e);
  };
  if (typeof window !== "undefined") window.addEventListener("storage", storage);
  return () => {
    subscribers.delete(listener);
    if (typeof window !== "undefined") window.removeEventListener("storage", storage);
  };
}

export const TERMINAL_LOCAL_OUTPUT_KEY = "persona.labs.terminal_local_output";
const terminalLocalOutputListeners = new Set<() => void>();

/** Local terminal output is opt-in on this installation. Unreadable or unknown values leave it off. */
export function terminalLocalOutputEnabled(): boolean {
  try {
    return localStorage.getItem(TERMINAL_LOCAL_OUTPUT_KEY) === "1";
  } catch {
    return false;
  }
}

export function writeTerminalLocalOutput(enabled: boolean): boolean {
  return storePreference(TERMINAL_LOCAL_OUTPUT_KEY, enabled ? "1" : null, terminalLocalOutputListeners);
}

export function subscribeTerminalLocalOutput(listener: (enabled: boolean) => void): () => void {
  return subscribePreference(TERMINAL_LOCAL_OUTPUT_KEY, terminalLocalOutputListeners, (event) => {
    // Storage events carry the historical change even if the tab sees both an off and an on after the fact.
    listener(event ? event.newValue === "1" : terminalLocalOutputEnabled());
  });
}

export const SIDEBAR_KEEP_PLACE_KEY = uiLabStorageKey("sidebar_keep_place");
export const DEFAULT_SIDEBAR_KEEP_PLACE = false;
export const readSidebarKeepPlace = () => localUILabChoice("sidebar_keep_place");
export const sidebarKeepPlacePreference = uiLabPreference("sidebar_keep_place");
export const sidebarKeepPlace = sidebarKeepPlacePreference.read;
export const writeSidebarKeepPlace = sidebarKeepPlacePreference.writeLocal;
export const subscribeSidebarKeepPlace = sidebarKeepPlacePreference.subscribe;

export const VERIFY_DRAWER_KEY = uiLabStorageKey("verify_drawer");
export const verifyDrawerEnabledPreference = uiLabPreference("verify_drawer");
export const verifyDrawerEnabled = verifyDrawerEnabledPreference.read;
export const writeVerifyDrawer = verifyDrawerEnabledPreference.writeLocal;
export const subscribeVerifyDrawer = verifyDrawerEnabledPreference.subscribe;

export const REVIEW_REPORT_KEY = uiLabStorageKey("review_report");
export const reviewReportLabPreference = uiLabPreference("review_report");
export const reviewReportLab = reviewReportLabPreference.read;
export const writeReviewReportLab = reviewReportLabPreference.writeLocal;
export const subscribeReviewReportLab = reviewReportLabPreference.subscribe;

export const SIDEBAR_DERIVED_NAV_KEY = "persona.labs.sidebar_derived_nav";

const sidebarDerivedNavListeners = new Set<() => void>();

/** Whether the 3-tab Assistant sidebar & derived work navigation lab is explicitly set in this browser (`null` when unset). */
export function localSidebarDerivedNavChoice(): boolean | null {
  try {
    const raw = localStorage.getItem(SIDEBAR_DERIVED_NAV_KEY);
    return raw === "1" ? true : raw === "0" ? false : null;
  } catch {
    return null;
  }
}

/** Whether the 3-tab Assistant sidebar & derived work navigation is enabled locally in this browser (false when unset). */
export function sidebarDerivedNav(): boolean {
  return localSidebarDerivedNavChoice() === true;
}

export function writeSidebarDerivedNav(on: boolean | null): boolean {
  return storePreference(
    SIDEBAR_DERIVED_NAV_KEY,
    on === null ? null : on ? "1" : "0",
    sidebarDerivedNavListeners,
  );
}

export function subscribeSidebarDerivedNav(listener: () => void): () => void {
  return subscribePreference(SIDEBAR_DERIVED_NAV_KEY, sidebarDerivedNavListeners, () => listener());
}

/** Whether the 3-tab Assistant sidebar & derived work navigation is active: respects saved Interface Layout variants (never switching uncustomized existing layouts silently), otherwise follows assistant.sidebar_derived_nav or the local browser preference. */
export function useSidebarDerivedNav(): boolean {
  const server = useStore((s) => s.assistant?.sidebar_derived_nav);
  const features = useStore((s) => s.assistant?.features);
  const localChoice = useSyncExternalStore(subscribeSidebarDerivedNav, localSidebarDerivedNavChoice, () => null);
  const placements = usePublicUIPlacements();
  const narrow = useMedia(NARROW);
  const scope = webUIPlacementScope(narrow ? "compact" : "regular");
  const region = "core/navigation.sidebar-conversations";
  const override = placements?.layout.overrides.find((bucket) => bucket.region_id === region && bucket.scope === scope);
  if (override?.variant === "three-column") return true;
  if (override?.variant === "default" || override?.variant === "compact") return false;
  const effective = effectiveUIPlacements(placements, scope).find((bucket) => bucket.region_id === region);
  if (effective?.variant === "default" || effective?.variant === "compact") return false;
  if (effective?.variant === "three-column") {
    const serverDecision = features?.find((f) => f.id === "sidebar_derived_nav");
    if (serverDecision?.source === "override") return serverDecision.effective;
    if (server === undefined && localChoice === false) return false;
    if (!serverDecision && server === false) return false;
    return true;
  }
  return typeof server === "boolean" ? server : localChoice === true;
}

// Settings › Labs: graph cards that stay readable at phone width. Local to this browser (localStorage), off by
// default. Off, a graph is drawn exactly as before: the view's own `direction` (right when it sets none), one line per
// node title, no arrowheads, and a card in the chat that is the full canvas. On, in a narrow card a graph with no
// `direction` is laid out top to bottom, opens fitted, lets the chat's own scroll through, draws a small arrowhead at
// the end of each edge, and wraps a node's title to two lines. Nothing is written to the hub: the look depends on the
// browser's width, which the hub cannot see.
export const GRAPH_NARROW_KEY = "persona.labs.graph_narrow";

const graphNarrowListeners = new Set<() => void>();

/** Whether the graph-card lab is on in this browser; an unreadable store reads as off. */
export function graphNarrowLab(): boolean {
  try {
    return localStorage.getItem(GRAPH_NARROW_KEY) === "1";
  } catch {
    return false;
  }
}

export function writeGraphNarrowLab(on: boolean): boolean {
  return storePreference(GRAPH_NARROW_KEY, on ? "1" : null, graphNarrowListeners);
}

export function subscribeGraphNarrowLab(listener: () => void): () => void {
  return subscribePreference(GRAPH_NARROW_KEY, graphNarrowListeners, () => listener());
}

/** The lab's value for drawing, subscribing so a toggle redraws open graphs: `useGraphNarrowLab`. */
export function useGraphNarrowLab(): boolean {
  return useSyncExternalStore(subscribeGraphNarrowLab, graphNarrowLab, () => false);
}

// Read on mouse release so a change in any tab applies to the next selection.
export const SELECTION_AUTOFOCUS_KEY = "persona.labs.selection_autofocus";
const selectionAutofocusListeners = new Set<() => void>();

export function selectionAutofocusLab(): boolean {
  try {
    return localStorage.getItem(SELECTION_AUTOFOCUS_KEY) === "1";
  } catch {
    return false;
  }
}

export function writeSelectionAutofocusLab(on: boolean | null): boolean {
  return storePreference(SELECTION_AUTOFOCUS_KEY, on === null ? null : on ? "1" : "0", selectionAutofocusListeners);
}

export function subscribeSelectionAutofocusLab(listener: () => void): () => void {
  return subscribePreference(SELECTION_AUTOFOCUS_KEY, selectionAutofocusListeners, listener);
}

export function useSelectionAutofocusLab(): boolean {
  return useSyncExternalStore(subscribeSelectionAutofocusLab, selectionAutofocusLab, () => false);
}

// Settings › Labs › "Right-hand workspace" (#30419, docs/web/web.md "Side panels"), as the chat header reads it while it
// draws (the switch is changed on the Labs page, away from any chat). The side panel's tabs (lib/workspace.ts) and the
// Labs page that writes it (lib/labs-workspace.ts) spell the same key in their lazy parts; a test holds the three equal.
export const WORKSPACE_LAB_KEY = "persona.labs.side_workspace";

export function workspaceLab(): boolean {
  try {
    return localStorage.getItem(WORKSPACE_LAB_KEY) === "1";
  } catch {
    return false;
  }
}
