// @vitest-environment jsdom
// Highlights beside the hub's shared grouping (#38983), in both lists that offer it: the sidebar's Agents block and the
// local Agents tab. The hub keeps one ordinary grouping for every device and has no word for Highlights, so choosing
// Highlights stays in this browser and must still win over the shared one.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  globalThis.IntersectionObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof IntersectionObserver;
  window.matchMedia ??= ((query: string) => ({
    matches: false, media: query, onchange: null,
    addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
  })) as typeof window.matchMedia;
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

import { t } from "../../i18n";
import { resetHighlightsCacheForTest } from "../../lib/agent-highlights";
import { refreshAgentsDisplay, resetAgentsDisplay } from "../../lib/agents-display";
import { setToken } from "../../lib/api";
import { writeSidebarDerivedNav } from "../../lib/labs";
import { cycleGrouping, GROUPING_KEY, PREVIOUS_GROUPING_KEY, setAgentGrouping } from "../../lib/sidebar-api";
import { patchAssistant, refresh, reset } from "../../lib/store";
import { resetHighlightsUnsupportedForTest, Sidebar } from "../shell/navigation/Sidebar";
import { groupingRadios, listMenuButton } from "../sidebar-grouping.testkit";
import { LocalAgentsTab } from "./LocalAgentsTab";

const HIGHLIGHTS = t("lib-agent-groups.by_highlights");
const MACHINE = t("lib-agent-groups.by_machine");
const PROJECT = t("lib-agent-groups.by_project");
const TODO = t("lib-agent-groups.by_todo");
const STATE = t("lib-agent-groups.by_state");

const localOnly = { includeDispatched: true, onToggleIncludeDispatched: () => {}, dispatchedKeys: new Set<string>() };
const VIEWS = [
  { name: "the sidebar", draw: () => <Sidebar route={{ name: "home" }} onSearch={() => {}} onNewAgent={() => {}} /> },
  { name: "the local Agents tab", draw: () => <LocalAgentsTab reg={() => () => {}} hover={() => {}} activeKey="" go={() => () => {}} onNewAgent={() => {}} localOnly={localOnly} hubUnreachable={false} /> },
];

let host: HTMLDivElement;
let root: Root;
/** The made-up hub: its shared grouping, whether Labs has Highlights on, and how its endpoint answers. */
let hub: { grouping: string; highlights: boolean; highlightsStatus: number; saveStatus: number };
let saves: string[];
/** Every save of a display setting, whatever it says. */
let puts: number;
let highlightsReads: number;
/** Holds the next saves open until released. */
let holdSave: Promise<void> | undefined;

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

beforeEach(() => {
  hub = { grouping: "machine", highlights: true, highlightsStatus: 200, saveStatus: 200 };
  saves = [];
  puts = 0;
  highlightsReads = 0;
  holdSave = undefined;
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    const path = new URL(url, "http://fixture").pathname;
    if (path.endsWith("/agents/display-settings")) {
      if (init?.method === "PUT") {
        puts++;
        const body = JSON.parse(String(init.body)) as { grouping?: string };
        if (body.grouping !== undefined) saves.push(body.grouping);
        await holdSave;
        if (hub.saveStatus !== 200) return json({ error: "offline" }, hub.saveStatus);
        if (body.grouping !== undefined) hub.grouping = body.grouping;
      }
      return json({ show_botmux: true, configured: true, grouping: hub.grouping, sort: "", row_style: "" });
    }
    if (path.endsWith("/agents/highlights")) {
      highlightsReads++;
      if (hub.highlightsStatus !== 200) return json({ error: "not found" }, hub.highlightsStatus);
      return json({ mode: "rules", fallback_reason: "", generated_at: "2026-12-22T12:00:00Z", groups: [] });
    }
    if (path.endsWith("/assistant")) return json({ manager: "assistant", agents_highlights: hub.highlights, conversations: [] });
    if (path.endsWith("/machines")) return json({ machines: [{ id: "m1", name: "Workstation", online: true }] });
    if (path.endsWith("/sessions")) return json({ sessions: [] });
    if (path.endsWith("/todos")) return json({ todos: [] });
    return json({});
  }));
  localStorage.clear();
  sessionStorage.clear();
  writeSidebarDerivedNav(false);
  forget();
  setToken("shared-grouping-fixture");
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  forget();
  setToken("");
  vi.unstubAllGlobals();
  localStorage.clear();
});

/** Everything a page holds in memory, gone as a reload loses it; localStorage stays. */
function forget() {
  reset();
  resetAgentsDisplay();
  resetHighlightsCacheForTest();
  resetHighlightsUnsupportedForTest();
}

const settle = async () => {
  for (let i = 0; i < 4; i++) {
    await act(async () => { await vi.dynamicImportSettled(); await new Promise((r) => setTimeout(r, 0)); });
  }
};
const highlightsShown = () => host.querySelector("[data-agents-highlights]") !== null;

async function open(draw: () => React.ReactNode) {
  await act(async () => { await refresh(); await refreshAgentsDisplay(); });
  act(() => root.render(draw()));
  await settle();
}
async function reload(draw: () => React.ReactNode) {
  act(() => root.unmount());
  forget();
  root = createRoot(host);
  await open(draw);
}
/** The grouping menu's button: its own beside the local tab's title, the sidebar's ⋯. */
const pressMenu = () => act(async () => (host.querySelector<HTMLButtonElement>("[data-grouping-trigger]") ?? listMenuButton(host)!).click());
async function offered() {
  await pressMenu();
  const items = groupingRadios();
  const shown = { labels: items.map((b) => b.textContent?.trim() ?? ""), checked: items.find((b) => b.getAttribute("aria-checked") === "true")?.textContent?.trim() };
  await pressMenu();
  return shown;
}
const checked = async () => (await offered()).checked;
async function choose(label: string) {
  await pressMenu();
  const item = groupingRadios().find((b) => b.textContent?.trim() === label);
  if (!item) throw new Error(`no grouping "${label}" offered`);
  await act(async () => item.click());
  await settle();
}

describe.each(VIEWS)("Highlights with a grouping shared by the hub, in $name", ({ name, draw }) => {
  it("switches to Highlights at once, tells the hub nothing, and is still there after a reload", async () => {
    await open(draw);
    expect(await checked()).toBe(MACHINE);

    await choose(HIGHLIGHTS);
    expect(highlightsShown()).toBe(true);
    expect(await checked()).toBe(HIGHLIGHTS);
    expect(saves).toEqual([]);

    await reload(draw);
    expect(hub.grouping).toBe("machine");
    expect(highlightsShown()).toBe(true);
    expect(await checked()).toBe(HIGHLIGHTS);
  });

  it("leaves Highlights for another grouping and shares it", async () => {
    await open(draw);
    await choose(HIGHLIGHTS);
    expect(highlightsShown()).toBe(true);

    await choose(PROJECT);
    expect(highlightsShown()).toBe(false);
    expect(await checked()).toBe(PROJECT);
    expect(saves).toEqual(["space"]);

    await reload(draw);
    expect(highlightsShown()).toBe(false);
    expect(await checked()).toBe(PROJECT);
  });

  it("leaves Highlights for the grouping the hub already shares", async () => {
    await open(draw);
    await choose(HIGHLIGHTS);
    expect(highlightsShown()).toBe(true);
    await choose(MACHINE);
    expect(highlightsShown()).toBe(false);
    expect(await checked()).toBe(MACHINE);
    expect(saves).toEqual([]);
  });

  it("stays on Highlights when another device changes the shared grouping, and View all goes to the new one", async () => {
    await open(draw);
    await choose(HIGHLIGHTS);
    hub.grouping = "state";
    await act(async () => { await refreshAgentsDisplay(); });
    await settle();
    expect(highlightsShown()).toBe(true);

    await act(async () => host.querySelector<HTMLButtonElement>("[data-highlights-view-all]")!.click());
    await settle();
    expect(await checked()).toBe(STATE);
    expect(saves).toEqual([]);
  });

  it("falls back to the shared grouping while Labs has Highlights off, and comes back with it", async () => {
    localStorage.setItem(PREVIOUS_GROUPING_KEY, "space");
    await open(draw);
    await choose(HIGHLIGHTS);
    expect(highlightsShown()).toBe(true);

    hub.highlights = false;
    act(() => patchAssistant({ agents_highlights: false }));
    await settle();
    expect(highlightsShown()).toBe(false);
    const off = await offered();
    expect(off.labels).not.toContain(HIGHLIGHTS);
    expect(off.checked).toBe(MACHINE);
    await reload(draw);
    expect(await checked()).toBe(MACHINE);
    expect(saves).toEqual([]);

    act(() => patchAssistant({ agents_highlights: true }));
    await settle();
    expect(highlightsShown()).toBe(true);
  });

  it("falls back once to the shared grouping when the endpoint answers 404, and never overwrites it", async () => {
    localStorage.setItem(PREVIOUS_GROUPING_KEY, "space");
    hub.highlightsStatus = 404;
    await open(draw);
    await choose(HIGHLIGHTS);
    await settle();
    expect(highlightsReads).toBe(1);
    expect(highlightsShown()).toBe(false);
    const after = await offered();
    expect(after.labels).not.toContain(HIGHLIGHTS);
    expect(after.checked).toBe(MACHINE);
    expect(saves).toEqual([]);

    await reload(draw);
    expect(highlightsReads).toBe(1);
    expect(await checked()).toBe(MACHINE);
  });

  // no grouping saved, one only the phone offers, and one the local tab draws by machine: leaving Highlights is no
  // choice of grouping, so none of them is written over
  describe.each(["todo", "", "recent"])("with the hub's grouping %j", (shared) => {
    const back = shared === "todo" ? (name === "the sidebar" ? TODO : MACHINE) : PROJECT;
    beforeEach(() => {
      hub.grouping = shared;
      localStorage.setItem(PREVIOUS_GROUPING_KEY, "space");
      localStorage.setItem(GROUPING_KEY, "space");
    });

    it("saves nothing to the hub on a 404", async () => {
      hub.highlightsStatus = 404;
      await open(draw);
      expect(await checked()).toBe(back);
      await choose(HIGHLIGHTS);
      expect(highlightsReads).toBe(1);
      expect(await checked()).toBe(back);
      await reload(draw);
      expect(highlightsReads).toBe(1);
      expect(await checked()).toBe(back);
      expect(puts).toBe(0);
      expect(hub.grouping).toBe(shared);
    });

    it("saves nothing to the hub on View all", async () => {
      await open(draw);
      await choose(HIGHLIGHTS);
      expect(highlightsShown()).toBe(true);
      await act(async () => host.querySelector<HTMLButtonElement>("[data-highlights-view-all]")!.click());
      await settle();
      expect(highlightsShown()).toBe(false);
      expect(await checked()).toBe(back);
      await reload(draw);
      expect(await checked()).toBe(back);
      expect(puts).toBe(0);
      expect(hub.grouping).toBe(shared);
    });
  });

  it("follows the switch-grouping shortcut from the grouping shown, and shares its choice", async () => {
    // this browser last chose something else; the list shows the hub's
    localStorage.setItem(GROUPING_KEY, "state");
    await open(draw);
    const groupings = ["highlights", "machine", "repo", "space", "state"] as const;
    let next = "";
    await act(async () => { next = cycleGrouping(groupings); });
    await settle();
    expect(next).toBe("repo");
    expect(await checked()).toBe(t("lib-agent-groups.by_repo"));
    expect(saves).toEqual(["repo"]);

    act(() => setAgentGrouping("highlights"));
    await settle();
    expect(highlightsShown()).toBe(true);
    await act(async () => { next = cycleGrouping(groupings); });
    await settle();
    expect(next).toBe("machine");
    expect(highlightsShown()).toBe(false);
    expect(await checked()).toBe(MACHINE);
  });

  it("shows the choice while the hub saves it, and the shared grouping again if the save fails", async () => {
    await open(draw);
    let release = () => {};
    holdSave = new Promise((r) => { release = r; });
    hub.saveStatus = 503;
    await choose(PROJECT);
    expect(await checked()).toBe(PROJECT);
    release();
    await settle();
    expect(await checked()).toBe(MACHINE);
  });
});
