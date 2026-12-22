// @vitest-environment jsdom
// The health module (#13434, the web pilot of #13430; docs/web/web.md "Modules"): its page, its sidebar entry and its
// strings come from the module host. Switched off, or registered behind a hub flag the hub does not name, it is absent:
// no entry, neither its chunk (./Health) nor its catalog is ever requested, and old addresses open the read-only
// default-panel archive. On, the page opens at /health as before, and its chunk and strings load when it is first
// drawn, the strings first.
import { act, Suspense } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
// the page as a mark: what matters here is whether its chunk is requested, and what it is given
vi.mock("./Health", () => ({ HealthPage: ({ path }: { path: readonly string[] }) => <div data-testid="health-page">{path.join("/")}</div> }));
import { connectModuleHub, hubServes, MODULES_FEATURE, moduleExtensionAt, moduleOn, registerModule, resetModulesForTest, type ModuleDescriptor } from "../../core/module-host";
import { ModuleExtensionPage, ModulePage } from "../../core/ModulePage";
import { preloadPages } from "../../lib/lazy-page";
import { forgetModuleSwitches, setModuleSwitchedOff } from "../../core/module-switch";
import { t } from "../../i18n";
import { setSidebarCollapsed } from "../../lib/layout";
import { href, parse } from "../../lib/router";
import { getState, reset, subscribe } from "../../lib/store";
import { Sidebar } from "../../views/shell/navigation/Sidebar";
import { health } from "./module";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

/** The descriptor as registered, with its chunk's import and its catalog loaders counted. */
const chunk = vi.fn();
const catalog = vi.fn();
function counted(over: Partial<ModuleDescriptor> = {}): ModuleDescriptor {
  const locales = Object.fromEntries(Object.entries(health.locales!).map(([lang, load]) => [lang, () => (catalog(lang), load())]));
  return { ...health, locales, load: () => (chunk(), health.load()), ...over };
}

let host: HTMLDivElement;
let root: Root;
const flush = async () => {
  for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
};
const links = () => [...host.querySelectorAll<HTMLAnchorElement>("a")].map((a) => a.textContent?.trim() ?? "");
// the pages under More, in their order (the sidebar's page list, SidebarPageList)
const moreLinks = () => [...host.querySelectorAll<HTMLAnchorElement>('[data-page-group="more"] a')].map((a) => a.textContent?.trim() ?? "");
const sidebar = async () => {
  act(() => root.render(<Sidebar route={{ name: "home" }} onSearch={() => {}} onNewAgent={() => {}} />));
  await flush();
};

beforeEach(() => {
  connectModuleHub(getState, subscribe);
  localStorage.clear();
  localStorage.setItem("fold:pages:more", "0"); // More open: a page that waits under it is drawn
  forgetModuleSwitches();
  resetModulesForTest();
  chunk.mockClear();
  catalog.mockClear();
  setSidebarCollapsed(false);
  vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response("{}", { headers: { "Content-Type": "application/json" } }))));
  history.replaceState(null, "", "/");
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  resetModulesForTest();
  localStorage.clear();
  forgetModuleSwitches();
  vi.unstubAllGlobals();
});

describe("the health module", () => {
  it("is off before handshake and while disconnected; once enabled by hello, its entry appears under More, its addresses route to it, and its chunk loads on draw", async () => {
    registerModule(counted());
    // Before handshake: default-off fail-closed, archive fallback stays reachable without loading the module.
    expect(parse("/health")).toEqual({ name: "track", slug: "health", fresh: true });
    // Once a publishing hub enables module.health:
    Object.assign(getState(), { loaded: true, conn: "online", features: [MODULES_FEATURE, "module.health"] });
    await sidebar();
    const pages = links();
    expect(pages).toContain(t("sidebar.nav_health"));
    expect(moreLinks()[0]).toBe(t("sidebar.nav_health"));
    // the sidebar drew it without its code or its strings
    expect(chunk).not.toHaveBeenCalled();
    expect(catalog).not.toHaveBeenCalled();

    expect(parse("/health")).toEqual({ name: "module", module: "health", base: "health", path: [] });
    expect(parse("/health/new")).toEqual({ name: "module", module: "health", base: "health", path: ["new"] });
    expect(parse("/tracks/health/h1")).toEqual({ name: "module", module: "health", base: "health", path: ["h1"] });
    // and its links are the addresses they always were
    expect(href({ name: "module", module: "health", base: "health", path: [] })).toBe("/health");
    expect(href({ name: "module", module: "health", base: "health", path: ["new"] })).toBe("/health/new");
    expect(href({ name: "module", module: "health", base: "health", path: ["c 1"] })).toBe("/health/c%201");
    const route = parse("/health/h1");
    if (route.name !== "module") throw new Error("not a module route");
    act(() => root.render(<Suspense fallback={null}><ModulePage route={route} /></Suspense>));
    await vi.waitFor(async () => {
      await flush();
      expect(host.querySelector('[data-testid="health-page"]')?.textContent).toBe("h1");
    }, { timeout: 4000 });
    expect(catalog).toHaveBeenCalledTimes(1);
    expect(chunk).toHaveBeenCalledTimes(1);
  });

  it("switched off in this browser: no entry or chunk, while old Health addresses open the read-only default-panel archive", async () => {
    setModuleSwitchedOff("health", true);
    registerModule(counted());
    await sidebar();
    expect(links()).not.toContain(t("sidebar.nav_health"));
    expect(parse("/health")).toEqual({ name: "track", slug: "health", fresh: true });
    expect(parse("/health/new")).toEqual({ name: "track", slug: "health", fresh: true });
    expect(parse("/health/h1")).toEqual({ name: "track", slug: "health", sid: "h1" });
    expect(parse("/tracks/health/h1")).toEqual({ name: "track", slug: "health", sid: "h1" });
    act(() => root.render(<ModulePage route={{ name: "module", module: "health", base: "health", path: [] }} />));
    await flush();
    expect(host.querySelector('[data-testid="health-page"]')).toBeNull();
    expect(chunk).not.toHaveBeenCalled();
    expect(catalog).not.toHaveBeenCalled();
  });

  it("on a hub that publishes module flags without module.health: the default-panel archive remains reachable, with nothing requested; there once the hello names it", async () => {
    registerModule(counted());
    Object.assign(getState(), { loaded: true, features: [MODULES_FEATURE, "other"] });
    await sidebar();
    expect(links()).not.toContain(t("sidebar.nav_health"));
    expect(parse("/health")).toEqual({ name: "track", slug: "health", fresh: true });
    expect(parse("/tracks/health")).toEqual({ name: "track", slug: "health", fresh: true });
    act(() => root.render(<ModulePage route={{ name: "module", module: "health", base: "health", path: [] }} />));
    await flush();
    expect(chunk).not.toHaveBeenCalled();
    expect(catalog).not.toHaveBeenCalled();

    Object.assign(getState(), { loaded: true, conn: "online", features: [MODULES_FEATURE, "other", "module.health"] });
    act(() => root.render(<Suspense fallback={null}><ModulePage key="on" route={{ name: "module", module: "health", base: "health", path: [] }} /></Suspense>));
    await vi.waitFor(async () => {
      await flush();
      expect(host.querySelector('[data-testid="health-page"]')).not.toBeNull();
    }, { timeout: 4000 });
    expect(chunk).toHaveBeenCalledTimes(1);
  });

  describe("warming its page before it is opened: on link intent only, as on main", () => {
    /** The idle tier run, then a link to /health reached by the pointer, through lib/lazy-page.ts preloadPages: what
     *  each of them requested. */
    async function warm(loads: boolean) {
      let idle: (() => void) | undefined;
      const stop = preloadPages({ document, requestIdleCallback: (run) => ((idle = run), 1), cancelIdleCallback: () => {} });
      idle?.();
      await flush();
      const idled = { chunk: chunk.mock.calls.length, catalog: catalog.mock.calls.length };
      const link = document.createElement("a");
      link.href = "/health";
      document.body.append(link);
      link.dispatchEvent(new Event("pointerover", { bubbles: true }));
      // the strings, then the code: wait for both by time, not by a count of turns, which a loaded machine can outrun
      // (#13846); for a module that is not on, give it as long as a load takes here and see that nothing came
      if (loads) await vi.waitFor(() => expect(chunk).toHaveBeenCalled(), { timeout: 5000, interval: 10 });
      else for (let i = 0; i < 40; i++) await flush();
      const hovered = { chunk: chunk.mock.calls.length, catalog: catalog.mock.calls.length };
      stop();
      link.remove();
      return { idled, hovered };
    }

    it("on: nothing at idle; a link's hover loads its strings and chunk, once", async () => {
      Object.assign(getState(), { loaded: true, conn: "online", features: [MODULES_FEATURE, "module.health"] });
      registerModule(counted());
      expect(await warm(true)).toEqual({ idled: { chunk: 0, catalog: 0 }, hovered: { chunk: 1, catalog: 1 } });
    });

    it("off, or behind a flag the hub lacks: nothing ever, idle or hover", async () => {
      const none = { idled: { chunk: 0, catalog: 0 }, hovered: { chunk: 0, catalog: 0 } };
      setModuleSwitchedOff("health", true);
      registerModule(counted());
      expect(await warm(false)).toEqual(none);
      resetModulesForTest();
      setModuleSwitchedOff("health", false);
      registerModule(counted());
      Object.assign(getState(), { loaded: true, features: [MODULES_FEATURE, "other"] });
      expect(await warm(false)).toEqual(none);
    });
  });

  it("draws its water and protein pages (/extension/-health-intake/…) while on; off, they are unknown addresses", async () => {
    Object.assign(getState(), { loaded: true, conn: "online", features: [MODULES_FEATURE, "module.health"] });
    registerModule(counted());
    expect(parse("/extension/-health-intake/pages")).toEqual({ name: "extension", extension: "-health-intake", ui: "pages" });
    expect(moduleExtensionAt("-health-intake")).toMatchObject({ id: "health" });
    resetModulesForTest();
    setModuleSwitchedOff("health", true);
    registerModule(counted());
    expect(parse("/extension/-health-intake/pages")).toEqual({ name: "not-found", path: "/extension/-health-intake/pages" });
    act(() => root.render(<ModuleExtensionPage extension="-health-intake" ui="pages" />));
    await flush();
    expect(chunk).not.toHaveBeenCalled();
    expect(catalog).not.toHaveBeenCalled();
  });

  it("handles unconnected -> disabled -> disconnected -> reconnected enabled -> switched off -> older hub -> stale manager cache without affecting default-on modules", () => {
    registerModule(counted());
    // Also register a default-on module (no defaultOff) to verify legacy compatibility is untouched for other modules.
    registerModule({
      id: "mail",
      feature: "module.mail",
      title: () => "Mail",
      description: () => "Mail",
      load: () => Promise.resolve({}),
    });
    // 1. Not yet handshaked -> health off, default-on mail stays on
    Object.assign(getState(), { loaded: false, conn: "connecting", features: [] });
    expect(moduleExtensionAt("-health-intake")).toBe("absent");
    expect(moduleOn("mail")).toBe(true);
    // 2. Connected publishing hub without module.health -> off
    Object.assign(getState(), { loaded: true, conn: "online", features: [MODULES_FEATURE, "module.mail"] });
    expect(moduleExtensionAt("-health-intake")).toBe("absent");
    expect(moduleOn("mail")).toBe(true);
    // 3. Disconnected -> stays off
    Object.assign(getState(), { loaded: true, conn: "offline", features: [MODULES_FEATURE, "module.mail"] });
    expect(moduleExtensionAt("-health-intake")).toBe("absent");
    // 4. Reconnected publishing hub WITH module.health -> on
    Object.assign(getState(), { loaded: true, conn: "online", features: [MODULES_FEATURE, "module.health"] });
    expect(moduleExtensionAt("-health-intake")).toMatchObject({ id: "health" });
    // 5. Disconnect while enabled -> immediately off
    Object.assign(getState(), { loaded: true, conn: "offline", features: [MODULES_FEATURE, "module.health"] });
    expect(moduleExtensionAt("-health-intake")).toBe("absent");
    // 6. Switched to disabled -> off
    Object.assign(getState(), { loaded: true, conn: "online", features: [MODULES_FEATURE] });
    expect(moduleExtensionAt("-health-intake")).toBe("absent");
    // 7. Older hub without MODULES_FEATURE: health stays OFF (cannot express opt-in), default-on mail stays ON!
    Object.assign(getState(), { loaded: true, conn: "online", features: ["file_upload"] });
    expect(moduleExtensionAt("-health-intake")).toBe("absent");
    expect(moduleOn("mail")).toBe(true);
    // 8. Stale managerServes cache MUST NOT bypass offline, unshaken/switching, or older-hub checks!
    let cachedManagerFeatures: readonly string[] | undefined = [MODULES_FEATURE, "module.health"];
    connectModuleHub(getState, subscribe, { read: () => cachedManagerFeatures, subscribe: () => () => {} });
    // 8a. Offline with stale manager cache -> still OFF
    Object.assign(getState(), { loaded: true, conn: "offline", features: [MODULES_FEATURE, "module.health"] });
    expect(hubServes("module.health", getState(), undefined, true)).toBe(false);
    expect(moduleExtensionAt("-health-intake")).toBe("absent");
    // 8b. Switching / connecting with stale loaded=true + stale features + stale manager cache -> still OFF
    Object.assign(getState(), { loaded: true, conn: "connecting", features: [MODULES_FEATURE, "module.health"] });
    expect(hubServes("module.health", getState(), undefined, true)).toBe(false);
    expect(moduleExtensionAt("-health-intake")).toBe("absent");
    Object.assign(getState(), { loaded: false, conn: "connecting", features: [] });
    expect(hubServes("module.health", getState(), undefined, true)).toBe(false);
    expect(moduleExtensionAt("-health-intake")).toBe("absent");
    // 8c. Older hub without MODULES_FEATURE with stale manager cache -> still OFF
    Object.assign(getState(), { loaded: true, conn: "online", features: ["file_upload"] });
    expect(hubServes("module.health", getState(), undefined, true)).toBe(false);
    expect(moduleExtensionAt("-health-intake")).toBe("absent");
    // 8d. Live publishing hub -> manager override works cleanly (on -> switched to off)
    Object.assign(getState(), { loaded: true, conn: "online", features: [MODULES_FEATURE, "module.health"] });
    expect(moduleExtensionAt("-health-intake")).toMatchObject({ id: "health" });
    cachedManagerFeatures = [MODULES_FEATURE];
    expect(moduleExtensionAt("-health-intake")).toBe("absent");
  });

  it("without a registered Health descriptor, as in a core-only build, old addresses still open the archive", () => {
    expect(parse("/health")).toEqual({ name: "track", slug: "health", fresh: true });
    expect(parse("/health/kept")).toEqual({ name: "track", slug: "health", sid: "kept" });
    expect(parse("/tracks/health/kept")).toEqual({ name: "track", slug: "health", sid: "kept" });
    expect(parse("/health", "?at=message")).toEqual({ name: "track", slug: "health", fresh: true });
  });

  it("declares what it contributes, and its hub flag module.health", () => {
    expect(health.id).toBe("health");
    expect(health.feature).toBe("module.health");
    expect(health.i18nNamespaces).toEqual(["health"]);
    expect(health.chatSlots ?? []).toEqual([]);
    expect(health.settingsTabs ?? []).toEqual([]);
  });
});
