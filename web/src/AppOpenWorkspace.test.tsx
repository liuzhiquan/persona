// @vitest-environment jsdom
// "Open parent worktree" in the real App (#39064): the sidebar's Agents block and the Agents page both show the
// workspace in the By repository tree, whatever grouping the hub shares or this browser is on. It is navigation, not a
// choice of grouping, so nothing is saved, and the next grouping chosen ends it and is shared as always.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  globalThis.IntersectionObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof IntersectionObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});
const menu = vi.hoisted(() => ({ open: undefined as ((target: import("./lib/workspace-target").WorkspaceTarget) => void) | undefined }));
vi.mock("./views/WorktreeActions", async (load) => ({
  ...(await load<typeof import("./views/WorktreeActions")>()),
  WorktreeActionsHost: ({ onOpenWorkspace }: { onOpenWorkspace: typeof menu.open }) => { menu.open = onOpenWorkspace; return null; },
}));
vi.mock("./views/shell/chat/ChatView", () => ({ ChatView: () => null }));
vi.mock("./views/shell/overlays/Palette", () => ({ Palette: () => null }));
vi.mock("./views/NewAgent", () => ({ NewAgent: () => null }));
vi.mock("./views/shell/overlays/NewWorktreeHost", () => ({ NewWorktreeHost: () => null }));
vi.mock("./views/shell/overlays/SidePanel", () => ({ SidePanel: () => null }));
vi.mock("./views/shell/overlays/ShortcutHelp", () => ({ ShortcutHelp: () => null }));
vi.mock("./lib/store", async (load) => ({ ...(await load<typeof import("./lib/store")>()), connect: () => {}, disconnect: () => {} }));
import { App } from "./App";
import { t } from "./i18n";
import { refreshAgentsDisplay, resetAgentsDisplay } from "./lib/agents-display";
import { setToken } from "./lib/api";
import { readCodeProjectsView, setCodeProjectsView, writeCodeProjectsEnabled } from "./lib/code-projects-preferences";
import { writeSidebarDerivedNav } from "./lib/labs";
import { cycleGrouping, GROUPING_KEY, leaveHighlights, PREVIOUS_GROUPING_KEY } from "./lib/sidebar-api";
import { chooseManager, resetManagerChoice } from "./lib/manager-choice";
import { refresh, reset } from "./lib/store";
import { workspaceCatalogOwner, type HostWorkspace } from "./lib/workspace-catalog";
import { workspaceKey, workspaceTarget } from "./lib/workspace-catalog-more";
import { LocalAgentsTab } from "./views/agents/LocalAgentsTab";
import { groupingRadios, listMenuButton } from "./views/sidebar-grouping.testkit";

const workspace = (id: string, more: Partial<HostWorkspace> = {}): HostWorkspace => ({
  id: `m1/${id}`, machine_id: "m1", source: "orca", source_id: id, title: id, cwd: `/code/${id}`,
  project_id: "p1", project_name: "Atlas", online: true, available: true, ...more,
});
const PARENT = workspace("parent-tree");
const CHILD = workspace("child-tree", { parent_source_id: "parent-tree" });
// at work, as the local tab opens on its Working filter
const agent = (id: string, w: HostWorkspace) => ({
  session_id: id, machine_id: "m1", title: `Agent ${id}`, cwd: w.cwd, state: "working", status: "working", agent: "claude",
  space_kind: "orca", space_id: w.source_id, space_name: w.title, workspace_id: w.source_id, pane_id: `orca:${id}`,
});

let el: HTMLDivElement;
let root: Root;
/** The made-up hub's shared grouping, and every save of a display setting it was sent. */
let shared: string;
let saves: unknown[];

const json = (body: unknown) => new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } });
const settle = async () => {
  for (let i = 0; i < 6; i++) await act(async () => { await vi.dynamicImportSettled(); await new Promise((r) => setTimeout(r, 0)); });
};

beforeEach(() => {
  shared = "machine";
  saves = [];
  localStorage.clear();
  sessionStorage.clear();
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    const path = new URL(url, "http://fixture").pathname;
    if (path.endsWith("/agents/display-settings")) {
      if (init?.method === "PUT") {
        const body = JSON.parse(String(init.body)) as { grouping?: string };
        saves.push(body);
        shared = body.grouping ?? shared;
      }
      return json({ show_botmux: true, configured: true, grouping: shared, sort: "", row_style: "" });
    }
    if (path.endsWith("/agents/highlights")) return json({ mode: "rules", fallback_reason: "", generated_at: "2026-12-22T12:00:00Z", groups: [] });
    if (path.endsWith("/assistant")) return json({ manager: "assistant", agents_highlights: true, conversations: [] });
    if (path.endsWith("/machines")) return json({ machines: [{ id: "m1", name: "Workstation", online: true }] });
    if (path.endsWith("/sessions")) return json({ sessions: [agent("a1", PARENT), agent("a2", CHILD)] });
    if (path.endsWith("/workspaces")) return json({ workspaces: [PARENT, CHILD] });
    if (path.endsWith("/todos")) return json({ todos: [] });
    return json({});
  }));
  writeSidebarDerivedNav(false);
  history.replaceState(null, "", "/s/m1/a2");
  setToken("open-workspace-fixture");
  el = document.createElement("div");
  document.body.append(el);
  root = createRoot(el);
});

afterEach(() => {
  act(() => root.unmount());
  el.remove();
  reset();
  resetAgentsDisplay();
  resetManagerChoice();
  setToken("");
  localStorage.clear();
  vi.unstubAllGlobals();
});

/** The App, whose sidebar holds one list, and the local Agents tab, the other list that draws a grouping. */
const Lists = () => <>
  <App />
  <div data-local-agents>
    <LocalAgentsTab reg={() => () => {}} hover={() => {}} activeKey="" go={() => () => {}} onNewAgent={() => {}} hubUnreachable={false}
      localOnly={{ includeDispatched: true, onToggleIncludeDispatched: () => {}, dispatchedKeys: new Set<string>() }} />
  </div>
</>;
async function start() {
  await act(async () => { root.render(<Lists />); });
  await act(async () => { await refresh(); await refreshAgentsDisplay(); });
  await settle();
}
/** Chooses the parent in the worktree's menu, as the menu's row does. */
async function openParent() {
  const { owner, manager } = workspaceCatalogOwner();
  await act(async () => { menu.open!(workspaceTarget(PARENT, owner, manager)); });
  await settle();
}

const LISTS = { sidebar: "[data-sidebar-agents]", local: "[data-local-agents]" };
/** What a list does with the parent workspace: draws no row of it, draws it, or draws it marked as the one opened. */
function parentRow(list: HTMLElement) {
  const { owner, manager } = workspaceCatalogOwner();
  const row = [...list.querySelectorAll<HTMLElement>("[data-workspace-key]")].find((r) => r.dataset.workspaceKey === workspaceKey(PARENT, owner, manager));
  if (!row || row.closest("[inert]")) return "none";
  return row.querySelector('button[aria-pressed="true"]')?.textContent?.includes(PARENT.title) ? "opened" : "drawn";
}
const parentRows = () => Object.fromEntries(Object.entries(LISTS).map(([name, at]) => [name, parentRow(el.querySelector<HTMLElement>(at)!)]));
const OPENED = { sidebar: "opened", local: "opened" };
const NONE = { sidebar: "none", local: "none" };
const highlightsDrawn = () => el.querySelectorAll("[data-agents-highlights]").length;

/** The sidebar's ⋯ menu: the grouping it marks, and choosing one there. */
async function marked() {
  await act(async () => listMenuButton(el)!.click());
  const label = groupingRadios().find((b) => b.getAttribute("aria-checked") === "true")?.textContent?.trim();
  await act(async () => listMenuButton(el)!.click());
  return label;
}
async function choose(key: string) {
  await act(async () => listMenuButton(el)!.click());
  await act(async () => groupingRadios().find((b) => b.textContent?.trim() === t(`lib-agent-groups.${key}`))!.click());
  await settle();
}

describe("Open parent worktree", () => {
  it.each(["machine", "state", "space", "todo", "recent", ""])("shows the workspace in both lists and saves nothing, with the hub's grouping %j", async (grouping) => {
    shared = grouping;
    localStorage.setItem(GROUPING_KEY, "machine");
    await start();
    expect(parentRows()).toEqual(NONE);

    await openParent();
    expect(location.pathname).toBe("/agents");
    expect(parentRows()).toEqual(OPENED);
    expect(await marked()).toBe(t("lib-agent-groups.by_repo"));
    // nothing for a reload or another device to find
    expect(saves).toEqual([]);
    expect(shared).toBe(grouping);
    expect(localStorage.getItem(GROUPING_KEY)).toBe("machine");
  });

  it("shows it from Highlights, which this browser keeps for its next load", async () => {
    localStorage.setItem(GROUPING_KEY, "highlights");
    localStorage.setItem(PREVIOUS_GROUPING_KEY, "space");
    await start();
    expect(highlightsDrawn()).toBe(2);

    await openParent();
    expect(highlightsDrawn()).toBe(0);
    expect(parentRows()).toEqual(OPENED);
    expect(saves).toEqual([]);
    expect([localStorage.getItem(GROUPING_KEY), localStorage.getItem(PREVIOUS_GROUPING_KEY)]).toEqual(["highlights", "space"]);

    await choose("by_highlights");
    expect(highlightsDrawn()).toBe(2);
    expect(saves).toEqual([]);
  });

  it("stays when another device changes the shared grouping, and ends with the next one chosen, which is shared", async () => {
    await start();
    await openParent();
    shared = "state";
    await act(async () => { await refreshAgentsDisplay(); });
    await settle();
    expect(parentRows()).toEqual(OPENED);

    await choose("by_project");
    expect(parentRows()).toEqual(NONE);
    expect(await marked()).toBe(t("lib-agent-groups.by_project"));
    expect(saves).toEqual([{ grouping: "space" }]);
  });

  it("ends without a save on the grouping the hub already shares, and opens again", async () => {
    await start();
    await openParent();
    await choose("by_machine");
    expect(parentRows()).toEqual(NONE);
    expect(await marked()).toBe(t("lib-agent-groups.by_machine"));
    await openParent();
    expect(parentRows()).toEqual(OPENED);
    expect(saves).toEqual([]);
  });

  it("shares By repository when it is chosen while the tree is open", async () => {
    await start();
    await openParent();
    await choose("by_repo");
    expect(parentRows()).toEqual(OPENED);
    expect(saves).toEqual([{ grouping: "repo" }]);
  });

  it("gives the switch-grouping shortcut By repository to go on from", async () => {
    await start();
    await openParent();
    let next = "";
    await act(async () => { next = cycleGrouping(["machine", "repo", "space", "state"]); });
    await settle();
    expect(next).toBe("space");
    expect(parentRows()).toEqual(NONE);
    expect(saves).toEqual([{ grouping: "space" }]);
  });

  it("ends on another sign-in", async () => {
    await start();
    await openParent();
    expect(parentRows()).toEqual(OPENED);
    setToken("another-sign-in");
    await act(async () => { await refresh(); await refreshAgentsDisplay(); });
    await settle();
    expect(parentRows()).toEqual(NONE);
    expect(await marked()).toBe(t("lib-agent-groups.by_machine"));
  });

  it("ends when another assistant is chosen, back to the shared grouping", async () => {
    await start();
    await openParent();
    expect(await marked()).toBe(t("lib-agent-groups.by_repo"));
    await act(async () => { chooseManager("m-2"); });
    await settle();
    expect(await marked()).toBe(t("lib-agent-groups.by_machine"));
    expect(parentRows()).toEqual(NONE);
    expect(saves).toEqual([]);
  });

  it("stays when Highlights is left without a choice, as its late 404 does", async () => {
    localStorage.setItem(GROUPING_KEY, "highlights");
    await start();
    await openParent();
    await act(async () => { leaveHighlights(); });
    await settle();
    expect(parentRows()).toEqual(OPENED);
    expect(saves).toEqual([]);
  });

  // Code projects draws the same tree with the chats in it, and is where the menu can be opened under another grouping
  it("shows it in Code projects without leaving that view", async () => {
    writeCodeProjectsEnabled(true);
    setCodeProjectsView(true);
    await start();
    expect(parentRow(el.querySelector<HTMLElement>(LISTS.sidebar)!)).toBe("drawn");

    await openParent();
    expect(parentRows()).toEqual(OPENED);
    expect(await marked()).toBe(t("lib-agent-groups.by_code_projects"));
    expect(readCodeProjectsView()).toBe(true);
    expect(saves).toEqual([]);

    await choose("by_machine");
    expect(parentRows()).toEqual(NONE);
    expect(await marked()).toBe(t("lib-agent-groups.by_machine"));
  });

  it("ends when Code projects is chosen, so leaving that view goes back to the shared grouping", async () => {
    writeCodeProjectsEnabled(true);
    await start();
    await openParent();
    await choose("by_code_projects");
    expect(await marked()).toBe(t("lib-agent-groups.by_code_projects"));
    act(() => { writeCodeProjectsEnabled(false); });
    await settle();
    expect(await marked()).toBe(t("lib-agent-groups.by_machine"));
    expect(parentRows()).toEqual(NONE);
    expect(saves).toEqual([]);
  });
});
