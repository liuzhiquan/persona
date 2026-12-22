// @vitest-environment jsdom
// Opening a worktree's parent workspace shows it in this browser's Agents list, By repository. It is navigation, not a
// choice of grouping, so the grouping the hub shares with every device stays as it is (#38983).
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});
const host = vi.hoisted(() => ({ open: undefined as ((target: import("./lib/workspace-target").WorkspaceTarget) => void) | undefined }));
vi.mock("./views/WorktreeActions", async (load) => ({
  ...(await load<typeof import("./views/WorktreeActions")>()),
  WorktreeActionsHost: ({ onOpenWorkspace }: { onOpenWorkspace: typeof host.open }) => { host.open = onOpenWorkspace; return null; },
}));
vi.mock("./views/shell/navigation/Sidebar", () => ({ Sidebar: () => null, SidebarRail: () => null }));
vi.mock("./views/shell/chat/ChatView", () => ({ ChatView: () => null }));
vi.mock("./views/shell/overlays/Palette", () => ({ Palette: () => null }));
vi.mock("./views/NewAgent", () => ({ NewAgent: () => null }));
vi.mock("./views/shell/overlays/NewWorktreeHost", () => ({ NewWorktreeHost: () => null }));
vi.mock("./views/shell/overlays/SidePanel", () => ({ SidePanel: () => null }));
vi.mock("./views/shell/overlays/ShortcutHelp", () => ({ ShortcutHelp: () => null }));
vi.mock("./lib/store", async (load) => ({ ...(await load<typeof import("./lib/store")>()), connect: () => {}, disconnect: () => {} }));
import { App } from "./App";
import { currentHubGrouping, refreshAgentsDisplay, resetAgentsDisplay } from "./lib/agents-display";
import { setToken } from "./lib/api";
import { GROUPING_KEY } from "./lib/sidebar-api";
import { reset } from "./lib/store";

afterEach(() => {
  reset();
  resetAgentsDisplay();
  setToken("");
  localStorage.clear();
  vi.unstubAllGlobals();
});

it.each(["machine", ""])("opens a workspace by repository here and saves no grouping to the hub (its own: %j)", async (grouping) => {
  const saves: unknown[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    if (!new URL(url, "http://fixture").pathname.endsWith("/agents/display-settings")) return Response.json({});
    if (init?.method === "PUT") saves.push(JSON.parse(String(init.body)));
    return Response.json({ show_botmux: true, configured: true, grouping });
  }));
  history.replaceState(null, "", "/s/mac/s1");
  setToken("open-workspace-fixture");
  const el = document.createElement("div");
  document.body.append(el);
  const root = createRoot(el);
  try {
    await act(async () => { root.render(<App />); });
    await act(async () => { await refreshAgentsDisplay(); });
    expect(currentHubGrouping()).toBe(grouping || undefined);
    await act(async () => { host.open!({ machineId: "mac", workspaceId: "w1", host: "herdr", cwd: "/code/app" }); });
    expect(localStorage.getItem(GROUPING_KEY)).toBe("repo");
    expect(currentHubGrouping()).toBe(grouping || undefined);
    expect(saves).toEqual([]);
  } finally {
    act(() => root.unmount());
    el.remove();
  }
});
