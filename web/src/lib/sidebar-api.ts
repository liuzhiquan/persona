import { browserStorage, storedValue, storeValue } from "./compatibility";
// What the sidebar offers the keyboard shortcuts (docs/web/web.md "Keyboard shortcuts"): fold or open every group, switch how Agents are
// grouped, walk the rows. The sidebar's groups subscribe through useFolded (`onFoldAll`), Sidebar.tsx subscribes to
// `onGrouping` and marks its list `data-sidebar-rows`, and the shortcuts call the rest. Kept out of the sidebar's views
// so they only gain the few lines that listen.
import { AGENT_GROUPINGS, agentGrouping, HIGHLIGHTS_GROUPING, type AgentGrouping, type OrdinaryAgentGrouping } from "./agent-groups";
import { currentHubGrouping, shareGrouping } from "./agents-display";
import { noteFoldAll } from "./fold-all";
import { noteSidebarWalk } from "./sidebar-engaged";

export const GROUPING_KEY = "persona.agentGrouping";
export const PREVIOUS_GROUPING_KEY = "persona.agentPreviousGrouping";

/** Whether the Agents block draws the hub's paged list (`BoundedAgentsBlock`) rather than the complete one (#6662): every
 *  grouping but By repository, whose worktree level needs every session, and By to-do only on a hub that lists sessions by
 *  to-do; pins and several assistants' scopes need the complete list. ⌘K's "Filter Agents list" asks it too (#6589). */
export function pagedAgentList(o: { bounded: boolean; byTodo: boolean; todosSupported: boolean; pins: { sessions: string[]; spaces: string[] }; stored: string | null; several: boolean }): boolean {
  const grouping = agentGrouping(o.stored);
  // a hub without todos shows by machine, a by-todo choice kept for when it has them
  const shown = !o.todosSupported && grouping === "todo" ? "machine" : grouping;
  return o.bounded && !o.several && o.pins.sessions.length === 0 && o.pins.spaces.length === 0 && shown !== "repo" && (shown !== "todo" || o.byTodo);
}

// ── fold all / open all ──────────────────────────────────

const foldListeners = new Map<(folded: boolean) => void, string | undefined>();

/** The Agents block's groups (its list menu folds or opens only them, #3027). */
export const AGENTS_FOLD = "agents";

/** Every foldable group of the sidebar follows (the sidebar's useFolded subscribes here); `scope`: the block it is in. */
export function onFoldAll(listener: (folded: boolean) => void, scope?: string): () => void {
  foldListeners.set(listener, scope);
  return () => void foldListeners.delete(listener);
}

/** Folds or opens every group, or only those of `scope`: the ones mounted now, and those not drawn now (under a folded
 *  group, in a long group's parts out of view) when they are next drawn (lib/fold-all.ts). */
export function setAllFolded(folded: boolean, scope?: string) {
  noteFoldAll(folded, scope);
  foldListeners.forEach((s, f) => (scope === undefined || s === scope) && f(folded));
}

/** The Agents list menu's "Collapse all" / "Expand all" (#3027, the app's foldAll): every group of the Agents block. Opening also
 *  opens the spaces and tab groups folded by hand that are not drawn now (another grouping, inside a folded group), so
 *  switching to them later finds them open too (Android #2792). */
export function setAgentsFolded(folded: boolean, store?: Pick<Storage, "length" | "key" | "getItem" | "setItem">) {
  if (!folded) {
    const s = store ?? browserStorage();
    if (s) {
      try {
        const keys: string[] = [];
        for (let i = 0; i < s.length; i++) {
          const k = s.key(i);
          if (k && /^fold:(space|tree):/.test(k) && s.getItem(k) === "1") keys.push(k);
        }
        keys.forEach((k) => s.setItem(k, "0"));
      } catch {
        // storage blocked or full
      }
    }
  }
  setAllFolded(folded, AGENTS_FOLD);
}

/** What the Agents title row's fold-all button does now (#6447): a click always changes what is on screen. */
export type AgentsFoldAction = "open-block" | "fold-groups" | "open-groups";

/** `blockFolded`: the list is folded under the Agents title (its own click, #2524); `flat`: the list is drawn without
 *  groups (the chat-list view; its Pinned and Recent sections at the ends are not the list); `groups` / `open`: the group
 *  headings on screen and whether any is open. The button acts on the list under the controls only: Collapse all folds
 *  the groups to their headings while any is open, Expand all opens them when none is, and the Agents title, grouping
 *  tabs, quick filters, search and Filter stay. Folded under its title, the list opens with every group in it. A flat
 *  list, or one with no groups (a grouping still loading, nothing listed), has nothing to fold to, so there is no button:
 *  folding its rows would leave a blank under the search that reads as an empty list, and the design system invents no
 *  heading over a flat list (docs/design/DESIGN_SYSTEM.md 3.4). Before #6447 it acted on the groups alone, so there a
 *  click only flipped its label or opened a section out of sight; a first fix folded the whole block, controls too. */
export function agentsFoldAction({ blockFolded, flat = false, groups, open }: { blockFolded: boolean; flat?: boolean; groups: number; open: boolean }): AgentsFoldAction | null {
  if (blockFolded) return "open-block";
  if (flat || groups === 0) return null;
  return open ? "fold-groups" : "open-groups";
}

// ── how Agents are grouped ───────────────────────────────

/** `grouping`: what the list shows; `ordinary`: the same without Highlights, what leaving Highlights goes back to. */
export interface ShownGrouping { grouping: AgentGrouping; ordinary: OrdinaryAgentGrouping }

/** The one rule for how the Agents list is grouped (#38983). The hub keeps one ordinary grouping for every device
 *  (`hub`, #18750), which wins over this browser's (`local`). Highlights is this browser's alone, as the hub has no word
 *  for it: chosen here and offered (`highlights`), it stays until this browser chooses another, whatever the hub's
 *  becomes. Not offered (off in Labs, or a 404), the list is the hub's grouping, else the last ordinary one chosen here
 *  (`previous`); so is one the hub names that this browser does not offer. Over them all, a workspace opened in its tree
 *  (`workspaceTree`, #39064) shows By repository, the only grouping that draws it. */
export function shownGrouping({ hub, local, previous, highlights, workspaceTree }: { hub: string | undefined; local: string | null; previous: string | null; highlights: boolean; workspaceTree: boolean }): ShownGrouping {
  if (workspaceTree) return { grouping: "repo", ordinary: "repo" };
  const chosen = local === "highlights";
  const ordinary = AGENT_GROUPINGS.find((g) => g.key === hub)?.key ?? agentGrouping(chosen ? previous : local);
  return { grouping: chosen && highlights ? "highlights" : ordinary, ordinary };
}

const groupingListeners = new Set<(g: AgentGrouping) => void>();

export function onGrouping(listener: (g: AgentGrouping) => void): () => void {
  groupingListeners.add(listener);
  return () => void groupingListeners.delete(listener);
}

/** The grouping after `current`, among those offered (a hub without todos has no "By to-do"). */
export function nextGrouping(current: AgentGrouping, offered: readonly AgentGrouping[] = AGENT_GROUPINGS.map((g) => g.key)): AgentGrouping {
  // a choice the hub cannot offer is shown as the first one (the sidebar does the same)
  const i = Math.max(0, offered.indexOf(current));
  return offered[(i + 1) % offered.length] ?? current;
}

// "Open parent worktree" is navigation, not a choice of grouping (#39064): the tree it opens is kept in this page's
// memory only, over the hub's grouping and this browser's, which both stay as they are. The user choosing a grouping
// ends it, as do a reload and another sign-in or assistant (agents-grouping.ts); a late 404 from Highlights does not.
// Apart from `onGrouping`, on which the sidebar leaves Code projects: that view draws the same tree, so a workspace
// opened there is shown where it is.
let workspaceTree = false;
const workspaceTreeListeners = new Set<() => void>();
export const workspaceTreeShown = (): boolean => workspaceTree;
export function onWorkspaceTree(listener: () => void): () => void {
  workspaceTreeListeners.add(listener);
  return () => void workspaceTreeListeners.delete(listener);
}

/** Shows the list By repository, to open a workspace in it, or ends that. Nothing is saved, here or to the hub. */
export function setWorkspaceTree(shown: boolean): void {
  workspaceTree = shown;
  workspaceTreeListeners.forEach((listener) => listener());
}

/** Sets this browser's grouping alone, keeping its mounted lists in sync. */
export function setAgentGrouping(grouping: AgentGrouping): void {
  if (grouping !== "highlights") storeValue(PREVIOUS_GROUPING_KEY, grouping);
  storeValue(GROUPING_KEY, grouping);
  groupingListeners.forEach((listener) => listener(grouping));
}

/** The user's own choice, from a list's menu or the shortcut: this browser's, and every device's through the hub unless
 *  it is Highlights, which the hub has no word for. It ends a workspace opened in its tree. */
export function chooseAgentGrouping(grouping: AgentGrouping): void {
  setAgentGrouping(grouping);
  setWorkspaceTree(false);
  if (grouping !== "highlights") shareGrouping(grouping);
}

/** Leaves Highlights without choosing a grouping (a 404, "View all Agents"): back to this browser's last ordinary one,
 *  under the hub's as always. Nothing is saved to the hub, so no other device changes. */
export const leaveHighlights = (): void => setAgentGrouping(agentGrouping(storedValue(PREVIOUS_GROUPING_KEY)));

/** Switches the list to the grouping after the one it shows, as the menu's choice would; returns it. */
export function cycleGrouping(offered?: readonly AgentGrouping[]): AgentGrouping {
  const { grouping } = shownGrouping({
    hub: currentHubGrouping(), local: storedValue(GROUPING_KEY), previous: storedValue(PREVIOUS_GROUPING_KEY),
    highlights: offered?.includes("highlights") ?? false, workspaceTree,
  });
  const next = nextGrouping(grouping, offered);
  chooseAgentGrouping(next);
  return next;
}

export const groupingLabel = (g: AgentGrouping) => (g === "highlights" ? HIGHLIGHTS_GROUPING.label : AGENT_GROUPINGS.find((x) => x.key === g)?.label ?? "");

// ── walking the rows ─────────────────────────────────────

/** The row after (`dir` 1) or before (-1) `current` among `count`, wrapping round; none is current → the first / last. */
export function stepIndex(count: number, current: number, dir: 1 | -1): number {
  if (count <= 0) return -1;
  if (current < 0) return dir === 1 ? 0 : count - 1;
  return (current + dir + count) % count;
}

/** Opens the previous / next row of the sidebar's list: the one you can see (not inside a folded group) and that is a page. */
export function stepSidebarRow(dir: 1 | -1, root: ParentNode = document): boolean {
  const rows = [...root.querySelectorAll<HTMLAnchorElement>("[data-sidebar-rows] a[href]:not([aria-label])")].filter((a) => !a.closest("[inert]") && a.getClientRects().length > 0);
  if (!rows.length) return false;
  const to = rows[stepIndex(rows.length, rows.findIndex((a) => a.getAttribute("aria-current") === "page"), dir)];
  if (!to) return false;
  // the row's own click opens it (and closes a drawer), as a tap would; the order holds still for the next step
  noteSidebarWalk();
  to.click();
  to.scrollIntoView({ block: "nearest" });
  return true;
}

// A move that leaves the sidebar's scroll where it is (the pinned Agents' chip, the owner 2026-12-02: the reader may not
// want the list to jump to its Pinned group at the top): for a moment the newly open row of this key is not brought
// into view. Keyed and timed rather than taken once, as more than one list follows the open row.
let held: { key: string; until: number } | null = null;
export function holdSidebarScroll(key: string, now = Date.now()) {
  held = { key, until: now + 2000 };
}
export function sidebarScrollHeld(key: string, now = Date.now()): boolean {
  return held !== null && held.key === key && now < held.until;
}

// ── locate current conversation in sidebar ───────────────

export interface SidebarLocateTarget {
  /** Sidebar row key matching `sidebarActiveKey` / `rowKey` (`s:<mid>/<sid>`, `j:<sid>`, or `persona`). */
  key: string;
  /** Structured Agent identity so different machines with the same title never collide and filter checks stay exact. */
  session?: { machineId: string; sessionId: string };
}

export interface SidebarLocateRequest extends SidebarLocateTarget {
  id: number;
}

/** Computes the sidebar target identity for the conversation currently shown in ChatView. Titles never participate. */
export function sidebarLocateTarget({ mid, sid, assistant, main, mainId }: {
  mid: string;
  sid: string;
  assistant?: boolean;
  main?: boolean;
  mainId?: string;
}): SidebarLocateTarget {
  if (assistant) {
    return { key: main || !sid || (mainId !== undefined && sid === mainId) ? "persona" : `j:${sid}` };
  }
  return {
    key: `s:${mid}/${sid}`,
    session: { machineId: mid, sessionId: sid },
  };
}

let locateSeq = 0;
let pendingLocate: SidebarLocateRequest | null = null;
const locateListeners = new Set<(req: SidebarLocateRequest) => void>();

/** Requests the sidebar to open (if collapsed), unfold only the groups along the path to `target`, and scroll to it.
 *  Re-clicking while the same target's locate is still pending collapses into that in-flight request. */
export function locateInSidebar(target: SidebarLocateTarget): SidebarLocateRequest {
  if (held?.key === target.key) held = null;
  if (pendingLocate && pendingLocate.key === target.key) {
    const req = pendingLocate;
    locateListeners.forEach((f) => f(req));
    return req;
  }
  const req: SidebarLocateRequest = {
    id: ++locateSeq,
    key: target.key,
    ...(target.session ? { session: { ...target.session } } : {}),
  };
  pendingLocate = req;
  locateListeners.forEach((f) => f(req));
  return req;
}

export function getPendingSidebarLocate(): SidebarLocateRequest | null {
  return pendingLocate;
}

export function clearSidebarLocate(id?: number): void {
  if (id === undefined || pendingLocate?.id === id) pendingLocate = null;
}

export function onSidebarLocate(listener: (req: SidebarLocateRequest) => void): () => void {
  locateListeners.add(listener);
  return () => void locateListeners.delete(listener);
}
