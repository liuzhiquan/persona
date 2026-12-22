// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n, t } from "../../i18n";
import { readSettingsScrollMode } from "../../lib/settings/scroll-mode";
import { avatarParts } from "../../ui/CodingAgentAvatar";
import { SETTINGS_TOC_REVEAL_EVENT } from "../settings/SettingsToc";
import { SettingsAdvancedReveal } from "../settings/SettingsParts";
import { AppearancePage } from "./AppearancePage";

vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

const flush = async (times = 5) => {
  for (let i = 0; i < times; i++) await act(async () => void await Promise.resolve());
};

beforeAll(() => avatarParts.load());

beforeEach(async () => {
  localStorage.clear();
  history.replaceState(null, "", "/settings?tab=appearance");
  vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(Response.json({}))));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await initI18n("en");
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  localStorage.clear();
  history.replaceState(null, "", "/settings?tab=appearance");
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  await initI18n("zh-Hans");
});

async function renderPage(key = "appearance", modifiedOnly = false) {
  await act(async () => root.render(
    <SettingsAdvancedReveal.Provider value={modifiedOnly}>
      <AppearancePage key={key} onOpenInterfaceLayout={() => {}} />
    </SettingsAdvancedReveal.Provider>,
  ));
  await flush();
}

const group = (anchor: string) => host.querySelector<HTMLElement>(`[data-settings-group="${anchor}"]`)!;
const row = (anchor: string) => host.querySelector<HTMLElement>(`[data-settings-row="${anchor}"]`)!;
const groupToggle = (anchor: string) => group(anchor).querySelector<HTMLButtonElement>('[data-group-title] button[aria-expanded]')!;

function expectGroupOpen(anchor: string, open: boolean) {
  expect(groupToggle(anchor).getAttribute("aria-expanded")).toBe(String(open));
  expect(group(anchor).querySelector(".rounded-card")!.closest("[inert]") !== null).toBe(!open);
}

const settleFold = async () => {
  await act(async () => void await new Promise((resolve) => setTimeout(resolve, 500)));
  await flush();
};

const deepLinks = [
  ...[
    "agent-icon-backdrop",
    "agent-engine-badge",
    "sidebar-icons",
    "directions-max-visible",
    "directions-order",
    "recent-chats",
    "sidebar-time-sort",
    "sidebar-conversation-tree",
    "sidebar-usage",
    "sidebar-usage-alert",
    "usage",
    "phone-nav",
    "conversation-topics-bar",
    "nav-rail-side",
    "scroll-mode",
  ].map((target) => ({ group: "icons-nav", target })),
  ...["turn-loading-icon", "turn-loading-surface", "assistant-token-speed"]
    .map((target) => ({ group: "turn-loading", target })),
  { group: "icons-nav", target: "icons-nav" },
  { group: "turn-loading", target: "turn-loading" },
];

describe("Settings v2 AppearancePage low-frequency folds", () => {
  it("keeps the frequent groups direct and folds only icons navigation and turn loading", async () => {
    await renderPage();

    for (const anchor of ["appearance", "typography", "interface-layout-entry"]) {
      expect(group(anchor).querySelector('[data-group-title] button[aria-expanded]')).toBeNull();
      expect(group(anchor).querySelector(".rounded-card")!.closest("[inert]")).toBeNull();
    }
    expectGroupOpen("icons-nav", false);
    expectGroupOpen("turn-loading", false);
  });

  it.each(["icons-nav", "turn-loading"])("gives %s an accessible one-click round trip", async (anchor) => {
    await renderPage();
    const toggle = groupToggle(anchor);
    expect(toggle.getAttribute("aria-controls")).toBe(group(anchor).querySelector(".grid > div > div")?.id);

    await act(async () => toggle.click());
    expectGroupOpen(anchor, true);
    await act(async () => toggle.click());
    await settleFold();
    expectGroupOpen(anchor, false);
  });

  it.each(deepLinks)("reveals $group for a direct #$target link", async ({ group: anchor, target }) => {
    history.replaceState(null, "", `/settings?tab=appearance#${target}`);
    await renderPage(`deep-${target}`);

    expectGroupOpen(anchor, true);
    if (target !== anchor) expect(row(target).closest("[inert]")).toBeNull();
  });

  it("reveals search-style hash navigation without remounting the page", async () => {
    await renderPage("search-navigation");
    expectGroupOpen("icons-nav", false);
    expectGroupOpen("turn-loading", false);

    history.replaceState(null, "", "/settings?tab=appearance#scroll-mode");
    await renderPage("search-navigation");
    expectGroupOpen("icons-nav", true);
    expect(row("scroll-mode").closest("[inert]")).toBeNull();

    history.replaceState(null, "", "/settings?tab=appearance#turn-loading-surface");
    await renderPage("search-navigation");
    expectGroupOpen("turn-loading", true);
    expect(row("turn-loading-surface").closest("[inert]")).toBeNull();
  });

  it("reveals a folded group from its table-of-contents event", async () => {
    await renderPage();
    for (const anchor of ["icons-nav", "turn-loading"]) {
      await act(async () => group(anchor).dispatchEvent(new Event(SETTINGS_TOC_REVEAL_EVENT)));
      expectGroupOpen(anchor, true);
    }
  });

  it("reveals both groups for Modified only and respects a later manual fold", async () => {
    await renderPage("modified-only", true);
    expectGroupOpen("icons-nav", true);
    expectGroupOpen("turn-loading", true);

    for (const anchor of ["icons-nav", "turn-loading"]) {
      await act(async () => groupToggle(anchor).click());
    }
    await settleFold();
    await renderPage("modified-only", true);
    expectGroupOpen("icons-nav", false);
    expectGroupOpen("turn-loading", false);

    await renderPage("modified-only", false);
    await renderPage("modified-only", true);
    expectGroupOpen("icons-nav", true);
    expectGroupOpen("turn-loading", true);
  });

  it.each(["icons-nav", "turn-loading"])("does not reopen %s after a manual fold during unrelated renders", async (anchor) => {
    history.replaceState(null, "", `/settings?tab=appearance#${anchor}`);
    await renderPage(`manual-${anchor}`);
    expectGroupOpen(anchor, true);

    await act(async () => groupToggle(anchor).click());
    await settleFold();
    await renderPage(`manual-${anchor}`);
    expectGroupOpen(anchor, false);
  });

  it("keeps expanded controls writable", async () => {
    await renderPage();
    await act(async () => groupToggle("icons-nav").click());
    await act(async () => row("scroll-mode").querySelector<HTMLButtonElement>('[role="switch"]')!.click());
    expect(readSettingsScrollMode()).toBe(true);

    await act(async () => groupToggle("turn-loading").click());
    const grid = [...row("turn-loading-icon").querySelectorAll<HTMLButtonElement>('[role="radio"]')]
      .find((button) => button.getAttribute("aria-label") === t("ui-look.turn_loading_icon_grid"))!;
    await act(async () => grid.click());
    expect(localStorage.getItem("persona.turn-loading-icon")).toBe("grid");
  });

  it("updates the conversation preview without a nested collapse", async () => {
    await renderPage();
    await act(async () => groupToggle("icons-nav").click());
    const topics = group("icons-nav").querySelector<HTMLElement>("[data-topics-shown]")!;
    const toggle = row("conversation-topics-bar").querySelector<HTMLButtonElement>('[role="switch"]')!;

    expect(topics.dataset.topicsShown).toBe("false");
    expect(topics.childElementCount).toBe(0);
    expect(topics.querySelector(".grid")).toBeNull();
    await act(async () => toggle.click());
    expect(topics.dataset.topicsShown).toBe("true");
    expect(topics.childElementCount).toBe(1);
    expect(topics.querySelector(".grid")).toBeNull();
    await act(async () => toggle.click());
    expect(topics.dataset.topicsShown).toBe("false");
    expect(topics.childElementCount).toBe(0);
  });
});
