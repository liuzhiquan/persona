// @vitest-environment jsdom
// Coverage for #38552:
// - Staged /agents/new page in web/src/pages/staged-new-agent/ with zero premature POST /sessions
// - Sidebar preset handoff (Space +, Group +, Worktree workspace, plain + reuse),
//   consecutive preset switching via presetRev while already on /agents/new
// - Quick Empty Start action (visible when first message optional, hidden when required)
// - Pre-session config strip popovers (computer, folder, more options, recent setups)
// - Bottom composer alignment with core/composer.actions while input & send stay host-protected
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { credentialOwner } from "../../lib/api";
import { defaultManager } from "../../lib/manager-choice";
import type { NewAgentPreset } from "../../lib/new-agent";
import { recentSetupsKey, type RecentSetup } from "../../lib/recent-setups";
import { href, parse } from "../../lib/router";
import { resetModelListsForTests } from "../../lib/session-models";
import type { Machine } from "../../lib/types";
import type { PublicPlacements } from "../../lib/ui-placements-client";
import {
  uIPlacementID, uIPlacementManagerID, uIPlacementRegionID, uIPlacementRevision, uIPlacementScope,
  type UIPlacementBucket, type UIPlacementVisibility,
} from "../../lib/ui-placements-wire";

const state = vi.hoisted(() => ({
  loaded: true,
  features: [] as string[],
  machines: [] as Machine[],
  placements: undefined as PublicPlacements | undefined,
  compact: false,
}));

vi.mock("../../lib/current-assistant", async () => {
  const store = (await import("../../lib/store")) as unknown as { useStore: <T>(select: (s: { machines: unknown[] }) => T) => T };
  return { useScopedMachines: () => store.useStore((s) => s.machines) };
});

vi.mock("../../lib/store", () => ({
  getState: () => state,
  useStore: (selector: (value: typeof state) => unknown) => selector(state),
  hubHas: (features: string[], feature: string, unknown = false) => (features.length ? features.includes(feature) : unknown),
  onUIPlacementMessage: () => () => {},
  onHubEvent: () => () => {},
  onAppSocket: () => () => {},
}));

vi.mock("../../lib/ui-placements-client", async (original) => ({
  ...(await original<typeof import("../../lib/ui-placements-client")>()),
  usePublicUIPlacements: () => state.placements,
}));

const launched = vi.hoisted(() => [] as Record<string, unknown>[]);
vi.mock("../../lib/new-agent", async (original) => ({
  ...(await original<typeof import("../../lib/new-agent")>()),
  launchAgent: (input: Record<string, unknown>) => {
    launched.push(input);
    return "local-staged-1";
  },
}));

import { StagedNewAgentPage } from "./StagedNewAgentPage";
import {
  AGENTS_LAUNCH_BAR_REGION,
  AGENTS_LAUNCH_COMPARE_RUNS,
  AGENTS_LAUNCH_EMPTY_START,
  AGENTS_LAUNCH_ENGINE_HOST,
  AGENTS_LAUNCH_MACHINE,
  AGENTS_LAUNCH_PROJECT_DOCUMENT,
  AGENTS_LAUNCH_RECENT_SETUPS,
  AGENTS_LAUNCH_WORKSPACE,
  AGENTS_LAUNCH_WORKTREE,
  DEFAULT_LAUNCH_BAR_LAYOUT,
  projectAgentsLaunchBar,
} from "./launch-bar-layout";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

function makeSnapshot(buckets: UIPlacementBucket[]): PublicPlacements {
  return {
    layout: {
      owner: { kind: "hub_public", hub_scope: "test", manager_id: uIPlacementManagerID("mgr") },
      revision: uIPlacementRevision("rev-1"),
      baseline: buckets,
      overrides: [],
    },
    recommendation: { digest: "digest-1", baseline: buckets },
    effective: buckets,
  };
}

function makeBucket(region: string, entries: [string, UIPlacementVisibility][], scope = "web:regular"): UIPlacementBucket {
  return {
    region_id: uIPlacementRegionID(region),
    scope: uIPlacementScope(scope),
    entries: entries.map(([id, visibility]) => ({
      id: uIPlacementID(id),
      visibility,
      binding: { hosts: ["web"] },
    })),
  };
}

let host: HTMLDivElement;
let root: Root;
let posts: string[];
let launchers: { name: string; agent: string; prompt_optional?: boolean }[];
const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
const q = <T extends HTMLElement = HTMLElement>(sel: string) => document.body.querySelector<T>(sel);

beforeEach(() => {
  resetModelListsForTests();
  state.machines = [
    { id: "mac", name: "MacBook", online: true, home: "/Users/me", engine_hosts: ["herdr", "orca"], engine_default: "herdr" },
    { id: "server", name: "Build Server", online: true, home: "/srv/home", engine_hosts: ["herdr", "paseo"], engine_default: "herdr" },
  ];
  state.placements = undefined;
  state.compact = false;
  launched.length = 0;
  posts = [];
  launchers = [{ name: "claude", agent: "claude" }];
  localStorage.clear();
  localStorage.setItem("new.machine", "mac");
  localStorage.setItem("new.cwd.mac", "/Users/me/code/remembered");
  localStorage.setItem("new.mode.mac", "plan");
  vi.stubGlobal("matchMedia", (query: string) => ({
    get matches() { return state.compact && query.includes("max-width"); },
    media: query,
    addEventListener() {},
    removeEventListener() {},
  }));
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (init?.method === "POST") posts.push(url);
    if (url.includes("/model-config/purposes/")) return json({ error: "not found" }, 404);
    if (url.includes("/launchers/") && url.includes("/models")) return json({ agent: launchers[0]?.agent ?? "claude", models: [] });
    if (url.includes("/launchers")) return json({ launchers });
    if (url.endsWith("/worktree/status")) return json({ path: "/Users/me/code/remembered", dirty: 0, unmerged: 0 });
    if (url.includes("/dirs?")) {
      const parsed = new URL(url, "http://hub.invalid");
      const p = parsed.searchParams.get("path") || "/Users/me";
      return json({ path: p, parent: "/", entries: [] });
    }
    return json({});
  }));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

describe("Staged /agents/new page, quick empty start, and sidebar preset handoff (#38552)", () => {
  it("parses and formats /agents/new as a dedicated frontend staged route", () => {
    expect(parse("/agents/new")).toEqual({ name: "agent-new" });
    expect(href({ name: "agent-new" })).toBe("/agents/new");
  });

  it("creates zero sessions on open/leave and supports Quick Empty Start when first message is optional", async () => {
    act(() => root.render(<StagedNewAgentPage open onClose={() => {}} />));
    await flush();

    expect(q('[data-testid="new-agent-page"]')).not.toBeNull();
    expect(posts).toHaveLength(0);

    const strip = q('[data-testid="new-agent-config-strip"]')!;
    const pinnedIds = [...strip.querySelectorAll<HTMLElement>("[data-ui-placement]")].map((el) => el.dataset.uiPlacement);
    expect(pinnedIds).toEqual([
      AGENTS_LAUNCH_MACHINE,
      AGENTS_LAUNCH_WORKSPACE,
      AGENTS_LAUNCH_EMPTY_START,
    ]);

    // Leaving without starting posts nothing.
    act(() => root.render(<StagedNewAgentPage open={false} onClose={() => {}} />));
    await flush();
    expect(posts).toHaveLength(0);
    expect(launched).toHaveLength(0);

    // Reopening and clicking Quick Empty Start launches immediately with empty text and remembered mode.
    act(() => root.render(<StagedNewAgentPage open onClose={() => {}} />));
    await flush();
    act(() => q<HTMLButtonElement>('[data-testid="new-agent-quick-start"]')!.click());
    expect(launched).toHaveLength(1);
    expect(launched[0]).toMatchObject({
      machineId: "mac",
      cwd: "/Users/me/code/remembered",
      permissionMode: "plan",
      text: "",
      attachments: [],
    });
  });

  it("puts the message before configuration and sends the draft once", async () => {
    localStorage.setItem("draft:new-agent", "Review the latest changes");
    act(() => root.render(<StagedNewAgentPage open />));
    await flush();
    const input = q<HTMLTextAreaElement>("textarea[data-composer-input]")!;
    const strip = q('[data-testid="new-agent-config-strip"]')!;
    expect(input.compareDocumentPosition(strip) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(q('[data-testid="new-agent-quick-start"]')).toBeNull();
    expect(posts).toHaveLength(0);
    const send = q<HTMLButtonElement>('[data-testid="new-agent-start"]')!;
    act(() => { send.click(); send.click(); });
    expect(launched).toMatchObject([{ text: "Review the latest changes" }]);
    expect(localStorage.getItem("draft:new-agent")).toBeNull();
  });

  it("hides Quick Empty Start when the launcher requires a first message", async () => {
    launchers = [{ name: "codex", agent: "codex", prompt_optional: false }];
    act(() => root.render(<StagedNewAgentPage open onClose={() => {}} />));
    await flush();
    expect(q('[data-testid="new-agent-quick-start"]')).toBeNull();
  });

  it("updates computer, folder, and workspace across consecutive sidebar + triggers and resets on plain +", async () => {
    const readFolder = () => {
      const trigger = q<HTMLButtonElement>('[data-testid="new-agent-folder-trigger"]')!;
      const wasOpen = trigger.getAttribute("aria-expanded") === "true";
      if (!wasOpen) act(() => trigger.click());
      const val = q<HTMLInputElement>("input[placeholder]")?.value ?? q('[data-testid="new-agent-workspace"]')?.textContent ?? "";
      if (!wasOpen) act(() => trigger.click());
      return val;
    };

    // 1. Space A + on MacBook
    const spaceA: NewAgentPreset = { machineId: "mac", cwd: "/Users/me/code/space-a" };
    act(() => root.render(<StagedNewAgentPage open preset={spaceA} presetRev={1} onClose={() => {}} />));
    await flush();
    expect(q('[data-testid="new-agent-machine-trigger"]')?.textContent).toContain("MacBook");
    expect(readFolder()).toBe("/Users/me/code/space-a");

    // 2. Group B + on the SAME machine while already on /agents/new
    const groupB: NewAgentPreset = { machineId: "mac", cwd: "/Users/me/code/group-b" };
    act(() => root.render(<StagedNewAgentPage open preset={groupB} presetRev={2} onClose={() => {}} />));
    await flush();
    expect(q('[data-testid="new-agent-machine-trigger"]')?.textContent).toContain("MacBook");
    expect(readFolder()).toBe("/Users/me/code/group-b");

    // 3. Worktree workspace menu on Build Server
    const worktreePreset: NewAgentPreset = {
      workspace: {
        machineId: "server",
        workspaceId: "ws-feat",
        host: "paseo",
        cwd: "/srv/code/feat",
        label: "Feature Worktree",
        owner: credentialOwner(),
        manager: defaultManager(),
      },
    };
    act(() => root.render(<StagedNewAgentPage open preset={worktreePreset} presetRev={3} onClose={() => {}} />));
    await flush();
    expect(q('[data-testid="new-agent-machine-trigger"]')?.textContent).toContain("Build Server");
    expect(q('[data-testid="new-agent-folder-trigger"]')?.textContent).toContain("Feature Worktree");
    expect(readFolder()).toContain("/srv/code/feat");

    // 4. Plain sidebar + (preset: null) resets workspace lock and restores remembered folder on the machine
    localStorage.setItem("new.cwd.server", "/srv/code/remembered-server");
    act(() => root.render(<StagedNewAgentPage open preset={null} presetRev={4} onClose={() => {}} />));
    await flush();
    expect(readFolder()).toBe("/srv/code/remembered-server");
    expect(q('[data-testid="new-agent-folder-trigger"]')?.textContent).not.toContain("Feature Worktree");
  });

  it("renders recent setups on empty open, fills fields without auto-starting, and opens Options popover", async () => {
    const recent: RecentSetup = {
      machine: "server", cwd: "/srv/code/app", launcher: "claude",
      model: "", agent_type: "claude", mode: "", effort: "", at: "2026-12-20T00:00:00Z",
    };
    localStorage.setItem(recentSetupsKey(), JSON.stringify([recent]));

    act(() => root.render(<StagedNewAgentPage open onClose={() => {}} />));
    await flush();

    const card = q<HTMLButtonElement>('[data-recent-setup]');
    expect(card).not.toBeNull();
    act(() => card!.click());
    await flush();
    expect(launched).toHaveLength(0);
    expect(q('[data-testid="new-agent-machine-trigger"]')?.textContent).toContain("Build Server");

    // Open More Options popover
    act(() => q<HTMLButtonElement>('[data-testid="new-agent-more-trigger"]')!.click());
    expect(q('[data-testid="new-agent-more-popover"]')).not.toBeNull();
    expect(q('[data-testid="start-host"]')).not.toBeNull();
  });

  it("aligns bottom composer optional controls with core/composer.actions while keeping input and send protected", async () => {
    state.placements = makeSnapshot([
      makeBucket("core/composer.actions", [
        ["core/composer.open-attachments", "hidden"],
        ["core/composer.permission-mode", "hidden"],
        ["core/composer.model", "hidden"],
      ]),
    ]);

    act(() => root.render(<StagedNewAgentPage open onClose={() => {}} />));
    await flush();

    expect(q('[data-ui-placement="core/composer.open-attachments"]')).toBeNull();
    expect(q('[data-ui-placement="core/composer.permission-mode"]')).toBeNull();
    expect(q('[data-ui-placement="core/composer.model"]')).toBeNull();
    // Host-protected input and send button remain mounted and usable.
    expect(q("[data-composer-input]")).not.toBeNull();
    expect(q('[data-testid="new-agent-start"]')).not.toBeNull();
  });

  it("projects core/agents.launch-bar live visibility, custom ordering, and graceful fallback", async () => {
    // 1. No snapshot falls back to DEFAULT_LAUNCH_BAR_LAYOUT.
    expect(projectAgentsLaunchBar(undefined, "regular")).toEqual(DEFAULT_LAUNCH_BAR_LAYOUT);

    // 2. Bucket limit demotes excess pinned controls to secondaryControls cleanly.
    const limited = projectAgentsLaunchBar(
      makeSnapshot([{
        ...makeBucket(AGENTS_LAUNCH_BAR_REGION, [
          [AGENTS_LAUNCH_MACHINE, "pinned"],
          [AGENTS_LAUNCH_WORKSPACE, "pinned"],
          [AGENTS_LAUNCH_EMPTY_START, "pinned"],
          [AGENTS_LAUNCH_RECENT_SETUPS, "pinned"],
        ]),
        limit: 2,
      }]),
      "regular",
    );
    expect(limited.pinnedBar).toEqual([AGENTS_LAUNCH_MACHINE, AGENTS_LAUNCH_WORKSPACE]);
    expect(limited.secondaryControls).toContain(AGENTS_LAUNCH_EMPTY_START);

    // 3. Live projection in StagedNewAgentPage: hide recent setups & empty start,
    // move machine to More, promote engine-host & worktree ahead of workspace.
    const recent: RecentSetup = {
      machine: "server", cwd: "/srv/code/app", launcher: "claude",
      model: "", agent_type: "claude", mode: "", effort: "", at: "2026-12-20T00:00:00Z",
    };
    localStorage.setItem(recentSetupsKey(), JSON.stringify([recent]));
    state.placements = makeSnapshot([
      makeBucket(AGENTS_LAUNCH_BAR_REGION, [
        [AGENTS_LAUNCH_ENGINE_HOST, "pinned"],
        [AGENTS_LAUNCH_WORKTREE, "pinned"],
        [AGENTS_LAUNCH_WORKSPACE, "pinned"],
        [AGENTS_LAUNCH_MACHINE, "more"],
        [AGENTS_LAUNCH_EMPTY_START, "hidden"],
        [AGENTS_LAUNCH_RECENT_SETUPS, "hidden"],
        [AGENTS_LAUNCH_COMPARE_RUNS, "hidden"],
        [AGENTS_LAUNCH_PROJECT_DOCUMENT, "hidden"],
      ]),
    ]);

    vi.useFakeTimers();
    try {
      act(() => root.render(<StagedNewAgentPage open onClose={() => {}} />));
      await flush();
      await act(async () => {
        vi.advanceTimersByTime(450);
      });
      await flush();

      // Recent setups and Quick Empty Start are hidden.
      expect(q('[data-testid="recent-setups"]')).toBeNull();
      expect(q('[data-testid="new-agent-quick-start"]')).toBeNull();

      // Strip shows promoted engine-host and worktree before workspace in projected order.
      const strip = q('[data-testid="new-agent-config-strip"]')!;
      const pinnedIds = [...strip.querySelectorAll<HTMLElement>("[data-ui-placement]")].map((el) => el.dataset.uiPlacement);
      expect(pinnedIds).toEqual([
        AGENTS_LAUNCH_ENGINE_HOST,
        AGENTS_LAUNCH_WORKTREE,
        AGENTS_LAUNCH_WORKSPACE,
      ]);

      // Machine was moved to More Options popover and clicking it opens the machine selector popover.
      act(() => q<HTMLButtonElement>('[data-testid="new-agent-more-trigger"]')!.click());
      const moreMachineBtn = q<HTMLButtonElement>(`[data-testid="new-agent-more-popover"] [data-ui-placement="${AGENTS_LAUNCH_MACHINE}"]`);
      expect(moreMachineBtn).not.toBeNull();
      act(() => moreMachineBtn!.click());
      expect(q('[data-testid="new-agent-machine-popover"]')).not.toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps blocked machine and workspace controls reachable even when hidden in UI placements", async () => {
    state.machines = [
      { id: "mac", name: "MacBook", online: false, home: "/Users/me", engine_hosts: ["herdr"], engine_default: "herdr" },
      { id: "server", name: "Build Server", online: true, home: "/srv/home", engine_hosts: ["herdr"], engine_default: "herdr" },
    ];
    localStorage.setItem("new.machine", "mac");
    localStorage.setItem("new.cwd.mac", "relative/not-absolute");
    state.placements = makeSnapshot([
      makeBucket(AGENTS_LAUNCH_BAR_REGION, [
        [AGENTS_LAUNCH_MACHINE, "hidden"],
        [AGENTS_LAUNCH_WORKSPACE, "hidden"],
        [AGENTS_LAUNCH_EMPTY_START, "hidden"],
        [AGENTS_LAUNCH_RECENT_SETUPS, "hidden"],
        [AGENTS_LAUNCH_WORKTREE, "hidden"],
        [AGENTS_LAUNCH_COMPARE_RUNS, "hidden"],
        [AGENTS_LAUNCH_PROJECT_DOCUMENT, "hidden"],
        [AGENTS_LAUNCH_ENGINE_HOST, "hidden"],
      ]),
    ]);

    // Preset targeting a workspace + offline machine: both controls stay fail-closed reachable.
    const preset: NewAgentPreset = {
      machineId: "mac",
      workspace: {
        machineId: "mac",
        workspaceId: "ws-offline",
        host: "paseo",
        cwd: "/Users/me/ws",
        label: "Offline Workspace",
        owner: credentialOwner(),
        manager: defaultManager(),
      },
    };
    act(() => root.render(<StagedNewAgentPage open preset={preset} presetRev={1} onClose={() => {}} />));
    await flush();

    expect(q('[data-testid="new-agent-machine-trigger"]')).not.toBeNull();
    expect(q('[data-testid="new-agent-folder-trigger"]')).not.toBeNull();
  });

  it("keeps effort selector available when all secondary launch controls are hidden, and keeps hidden active host controllable", async () => {
    // Launcher exposes effort options via the model catalog, and machine has a remembered non-default host.
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (init?.method === "POST") posts.push(url);
      if (url.includes("/model-config/purposes/")) return json({ error: "not found" }, 404);
      if (url.includes("/launchers/") && url.includes("/models")) {
        return json({ agent: "claude", models: [{ id: "claude-sonnet", efforts: ["low", "high"] }] });
      }
      if (url.includes("/launchers")) return json({ launchers: [{ name: "claude", agent: "claude" }] });
      if (url.endsWith("/worktree/status")) return json({ path: "/Users/me/code/remembered", dirty: 0, unmerged: 0 });
      if (url.includes("/dirs?")) return json({ path: "/Users/me/code/remembered", parent: "/Users/me/code", entries: [] });
      return json({});
    }));
    localStorage.setItem("new.launcher.mac", "claude");

    state.placements = makeSnapshot([
      makeBucket(AGENTS_LAUNCH_BAR_REGION, [
        [AGENTS_LAUNCH_MACHINE, "pinned"],
        [AGENTS_LAUNCH_WORKSPACE, "pinned"],
        [AGENTS_LAUNCH_EMPTY_START, "pinned"],
        [AGENTS_LAUNCH_RECENT_SETUPS, "hidden"],
        [AGENTS_LAUNCH_WORKTREE, "hidden"],
        [AGENTS_LAUNCH_COMPARE_RUNS, "hidden"],
        [AGENTS_LAUNCH_PROJECT_DOCUMENT, "hidden"],
        [AGENTS_LAUNCH_ENGINE_HOST, "hidden"],
      ]),
    ]);

    act(() => root.render(<StagedNewAgentPage open preset={{ machineId: "mac", host: "orca" }} presetRev={1} onClose={() => {}} />));
    await flush();

    // Active non-default host stays reachable through both its indicator and More popover.
    const hostIndicator = q<HTMLButtonElement>('[data-testid="new-agent-host-indicator"]');
    expect(hostIndicator).not.toBeNull();
    act(() => hostIndicator!.click());
    expect(q(`[data-testid="new-agent-more-popover"] [data-ui-placement="${AGENTS_LAUNCH_ENGINE_HOST}"]`)).not.toBeNull();
    expect(q('[data-testid="new-agent-more-popover"] [data-testid="new-agent-effort"]')).not.toBeNull();

    // Switching back to default host removes the host override from More, yet effort selector stays reachable.
    const defaultHostBtn = [...document.body.querySelectorAll<HTMLButtonElement>('[data-testid="start-host"] button')][0];
    act(() => defaultHostBtn.click());
    await flush();
    expect(q('[data-testid="new-agent-host-indicator"]')).toBeNull();
    expect(q(`[data-testid="new-agent-more-popover"] [data-ui-placement="${AGENTS_LAUNCH_ENGINE_HOST}"]`)).toBeNull();
    expect(q('[data-testid="new-agent-more-popover"] [data-testid="new-agent-effort"]')).not.toBeNull();
  });
});
