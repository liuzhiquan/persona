// @vitest-environment jsdom
// Unit tests for Settings v2 Admission Gate subpage (#26889).
import { act, Suspense } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

const mediaState = vi.hoisted(() => ({ phone: false }));
vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({
    get matches() {
      if (query.includes("max-width")) return mediaState.phone;
      return false;
    },
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});

import { connectModuleHub, resetModulesForTest } from "../../core/module-host";
import { forgetModuleSwitches } from "../../core/module-switch";
import { initI18n, t } from "../../i18n";
import { loadPages } from "../../lib/lazy-page";
import { MANAGER_HEADER, resetManagerChoice, setRosterDefault } from "../../lib/manager-choice";
import { writeSettingsScrollMode } from "../../lib/settings/scroll-mode";
import { getState, refreshAssistant, reset as resetStore, subscribe } from "../../lib/store";
import { BYTES_PER_GIB, type AdmissionView } from "./admission-api";
import { AdmissionSettingsPage } from "./AdmissionSettingsPage";
import { SettingsV2Shell } from "./SettingsV2Shell";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let appShell: HTMLDivElement;
let root: Root;

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

const flush = async (times = 10) => {
  for (let i = 0; i < times; i++) {
    await act(async () => {
      await Promise.resolve();
    });
  }
};

function setInputValue(input: HTMLInputElement, value: string) {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
  input.dispatchEvent(new Event("input", { bubbles: true }));
}

function makeView(overrides?: Partial<AdmissionView>): AdmissionView {
  return {
    revision: 4,
    settings: {
      revision: 4,
      min_memory_bytes: 8 * BYTES_PER_GIB,
      max_claude_procs: 4,
      machines: {
        laptop: {
          windows: [
            {
              name: "workday",
              start: "09:00",
              end: "18:00",
              days: [1, 2, 3, 4, 5],
              min_memory_bytes: 12 * BYTES_PER_GIB,
              max_claude_procs: 2,
            },
          ],
        },
      },
    },
    defaults: {
      min_memory_bytes: 2 * BYTES_PER_GIB,
      hub_min_memory_bytes: 1 * BYTES_PER_GIB,
      darwin_min_memory_bytes: 3 * BYTES_PER_GIB,
      max_claude_procs: 20,
      hub_max_claude_procs: 16,
      load_per_core: 4,
      max_swap_percent: 80,
    },
    machines: [
      {
        id: "laptop",
        name: "Example Laptop",
        os: "darwin",
        is_hub: false,
        effective: {
          min_memory_bytes: 12 * BYTES_PER_GIB,
          max_claude_procs: 2,
          load_per_core: 4,
          max_swap_percent: 80,
          min_free_disk_bytes: 0,
        },
        active_window: "workday",
        timezone: "America/Los_Angeles",
        timezone_source: "node",
      },
      {
        id: "hub-example",
        name: "Example Hub",
        os: "linux",
        is_hub: true,
        effective: {
          min_memory_bytes: 8 * BYTES_PER_GIB,
          max_claude_procs: 4,
          load_per_core: 4,
          max_swap_percent: 80,
          min_free_disk_bytes: 20 * BYTES_PER_GIB,
        },
        timezone: "UTC",
        timezone_source: "utc",
      },
    ],
    ...overrides,
  };
}

function makeViewWithoutOverrides(overrides?: Partial<AdmissionView>): AdmissionView {
  const view = makeView(overrides);
  return { ...view, settings: { ...view.settings, machines: {} } };
}

function machineOverrideGroup(): HTMLElement {
  const group = host.querySelector<HTMLElement>('[data-settings-group="admission-per-machine"]');
  expect(group).not.toBeNull();
  return group!;
}

function machineOverrideToggle(): HTMLButtonElement {
  const toggle = machineOverrideGroup().querySelector<HTMLButtonElement>('[data-group-title] button[aria-expanded]');
  expect(toggle).not.toBeNull();
  return toggle!;
}

function expectMachineOverrideOpen(open: boolean) {
  expect(machineOverrideToggle().getAttribute("aria-expanded")).toBe(String(open));
  const body = machineOverrideGroup().querySelector(".rounded-card");
  expect(body).not.toBeNull();
  expect(body!.closest("[inert]") !== null).toBe(!open);
}

async function settleMachineOverrideFold() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 500));
  });
  await flush();
}

function installAdmissionFetch(view: AdmissionView, assistant: Record<string, unknown> = {}) {
  return vi.fn(async (input: RequestInfo | URL) => {
    const path = String(input).split("?")[0];
    if (path.endsWith("/assistant/admission")) return json(view);
    if (path.endsWith("/assistant")) return json({ manager: "assistant", start_requested_tasks: true, ...assistant });
    if (path.endsWith("/assistant/tasks")) return json({ tasks: [] });
    if (path.endsWith("/settings/inbox-twin")) return json({ enabled: false, writable: true });
    if (path.endsWith("/agents/triage")) return json({ enabled: false });
    if (path.endsWith("/managers")) {
      return json({ default: "assistant", managers: [{ id: "assistant", name: "Personal", online: true }] });
    }
    return json({});
  });
}

async function renderAdmissionDirect(view: AdmissionView) {
  vi.stubGlobal("fetch", installAdmissionFetch(view));
  await act(async () => root.render(<AdmissionSettingsPage manager="assistant" />));
  await flush();
}

async function renderAdmissionShell(
  view: AdmissionView,
  path = "/settings?tab=automation&sub=admission",
  assistant: Record<string, unknown> = {},
) {
  vi.stubGlobal("fetch", installAdmissionFetch(view, assistant));
  history.replaceState(null, "", path);
  await act(async () => {
    root.render(
      <Suspense fallback={null}>
        <SettingsV2Shell onToggleSidebar={() => {}} />
      </Suspense>,
    );
  });
  await act(async () => vi.dynamicImportSettled());
  await flush(12);
}

function installObservers() {
  class FakeResizeObserver {
    private cb: ResizeObserverCallback;
    constructor(cb: ResizeObserverCallback) {
      this.cb = cb;
    }
    observe(target: Element) {
      Object.defineProperty(target, "clientWidth", { configurable: true, value: 1080 });
      this.cb([{ contentRect: { width: 1080 } } as ResizeObserverEntry], {} as ResizeObserver);
    }
    unobserve() {}
    disconnect() {}
  }
  class FakeIntersectionObserver {
    observe() {}
    unobserve() {}
    disconnect() {}
  }
  vi.stubGlobal("ResizeObserver", FakeResizeObserver);
  vi.stubGlobal("IntersectionObserver", FakeIntersectionObserver);
}

beforeAll(async () => {
  await loadPages();
});

beforeEach(async () => {
  mediaState.phone = false;
  localStorage.clear();
  connectModuleHub(getState, subscribe);
  forgetModuleSwitches();
  resetModulesForTest();
  resetStore();
  writeSettingsScrollMode(false);
  resetManagerChoice();
  setRosterDefault("assistant");
  await initI18n("en");
  installObservers();

  appShell = document.createElement("div");
  appShell.setAttribute("data-app-shell", "");
  host = document.createElement("div");
  appShell.append(host);
  document.body.append(appShell);
  root = createRoot(host);
});

afterEach(async () => {
  act(() => root.unmount());
  appShell.remove();
  resetStore();
  resetModulesForTest();
  forgetModuleSwitches();
  localStorage.clear();
  writeSettingsScrollMode(false);
  history.replaceState(null, "", "/settings");
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  await initI18n("zh-Hans");
});

describe("Settings v2 AdmissionSettingsPage", () => {
  it("opens from Automation entry row, shows live effective limits, active window, timezone sources, and server defaults", async () => {
    const view = makeView();
    const fetcher = vi.fn(async (input: RequestInfo | URL) => {
      const path = String(input).split("?")[0];
      if (path.endsWith("/assistant/admission")) return json(view);
      if (path.endsWith("/assistant")) return json({ manager: "assistant", start_requested_tasks: true });
      if (path.endsWith("/assistant/tasks")) return json({ tasks: [] });
      if (path.endsWith("/settings/inbox-twin")) return json({ enabled: false, writable: true });
      if (path.endsWith("/agents/triage")) return json({ enabled: false });
      if (path.endsWith("/managers")) return json({ default: "assistant", managers: [{ id: "assistant", name: "Personal" }] });
      return json({});
    });
    vi.stubGlobal("fetch", fetcher);

    history.replaceState(null, "", "/settings?tab=automation");
    await act(async () => {
      root.render(
        <Suspense fallback={null}>
          <SettingsV2Shell onToggleSidebar={() => {}} />
        </Suspense>,
      );
    });
    await act(async () => vi.dynamicImportSettled());
    await flush();

    const entryRow = host.querySelector<HTMLButtonElement>('[data-settings-row="admission-gate"]');
    expect(entryRow).not.toBeNull();
    await act(async () => entryRow!.click());
    await act(async () => vi.dynamicImportSettled());
    await flush();

    expect(host.querySelector('[data-settings-v2-page="automation-admission"]')).not.toBeNull();
    expect(host.querySelector("h1")?.textContent).toBe(t("settings-admission.title"));

    // Live effective values for both computers
    const laptop = host.querySelector('[data-admission-machine="laptop"]')!;
    expect(laptop.textContent).toContain("Example Laptop");
    expect(laptop.textContent).toContain("12 GiB");
    expect(laptop.textContent).toContain("Window: workday");
    expect(laptop.textContent).toContain("America/Los_Angeles");
    expect(laptop.textContent).toContain("Reported by the computer");

    const hub = host.querySelector('[data-admission-machine="hub-example"]')!;
    expect(hub.textContent).toContain("Example Hub");
    expect(hub.textContent).toContain("Static floor");
    expect(hub.textContent).toContain("20 GiB");
    expect(hub.textContent).toContain("UTC");

    // Placeholders come from server defaults, never hardcoded
    const globalMem = host.querySelector<HTMLInputElement>('[data-admission-input="global-min-memory"]')!;
    expect(globalMem.placeholder).toContain("2 GiB");
    const machineMem = host.querySelector<HTMLInputElement>('[data-admission-input="machine-laptop-min-memory"]')!;
    expect(machineMem.placeholder).toContain("3 GiB");
  });

  it("keeps the linked assistant on Admission, after a cold mount, and on return to Automation", async () => {
    const admissionReads: (string | null)[] = [];
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).split("?")[0];
      const manager = new Headers(init?.headers).get(MANAGER_HEADER);
      if (path.endsWith("/assistant/admission")) {
        admissionReads.push(manager);
        return json(makeView());
      }
      if (path.endsWith("/assistant")) return json({ manager, start_requested_tasks: true });
      if (path.endsWith("/assistant/tasks")) return json({ tasks: [] });
      if (path.endsWith("/managers")) return json({ default: "assistant", managers: [{ id: "assistant", name: "Personal" }, { id: "work", name: "Work" }] });
      return json({});
    }));

    const mountShell = async () => {
      await act(async () => root.render(<SettingsV2Shell onToggleSidebar={() => {}} />));
      await act(async () => vi.dynamicImportSettled());
      await flush();
    };
    history.replaceState(null, "", "/settings?tab=automation&manager=work&safe_ui=1#admission-gate");
    await mountShell();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-settings-row="admission-gate"]')!.click());
    await act(async () => vi.dynamicImportSettled());
    await flush();

    expect(location.search).toBe("?tab=automation&sub=admission&manager=work&safe_ui=1");
    expect(admissionReads).toEqual(["work"]);
    expect(host.querySelector("[data-safe-ui-banner]")).not.toBeNull();

    await act(async () => root.render(null));
    await mountShell();
    expect(admissionReads).toEqual(["work", "work"]);
    expect(host.querySelector('[data-settings-v2-page="automation-admission"]')).not.toBeNull();

    await act(async () => host.querySelector<HTMLButtonElement>("[data-settings-subpage-back]")!.click());
    expect(location.search).toBe("?tab=automation&manager=work&safe_ui=1");
    expect(host.querySelector('[data-settings-row="admission-gate"]')).not.toBeNull();
  });

  it("adds an overnight window, converts GiB to bytes, and submits PUT with expected_revision", async () => {
    const view = makeView();
    const puts: Array<{ expected_revision: number; settings: Record<string, unknown> }> = [];
    const fetcher = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).split("?")[0];
      const method = (init?.method ?? "GET").toUpperCase();
      if (path.endsWith("/assistant/admission") && method === "GET") return json(view);
      if (path.endsWith("/assistant/admission") && method === "PUT") {
        const body = JSON.parse(String(init?.body ?? "{}")) as { expected_revision: number; settings: Record<string, unknown> };
        puts.push(body);
        return json({
          ...view,
          revision: 5,
          settings: { ...body.settings, revision: 5 },
        });
      }
      return json({});
    });
    vi.stubGlobal("fetch", fetcher);

    await act(async () => {
      root.render(<AdmissionSettingsPage manager="assistant" />);
    });
    await flush();

    // Add a per-machine overnight window on laptop (adjacent to existing 09:00-18:00 workday window)
    const addBtn = host.querySelector<HTMLButtonElement>('[data-testid="admission-add-window-machine-laptop"]')!;
    await act(async () => addBtn.click());
    await flush();

    // Suggested second window is 18:00-09:00 overnight!
    expect(host.querySelector("[data-admission-overnight]")).not.toBeNull();

    // Override memory to 4 GiB and max procs to 6, leave other fields blank to inherit static floor
    const memInput = host.querySelector<HTMLInputElement>('[data-admission-window-field="machine-laptop-1-min-memory"]')!;
    const procsInput = host.querySelector<HTMLInputElement>('[data-admission-window-field="machine-laptop-1-max-procs"]')!;
    await act(async () => {
      setInputValue(memInput, "4");
      setInputValue(procsInput, "6");
    });

    const saveBtn = host.querySelector<HTMLButtonElement>('[data-testid="admission-save-btn"]')!;
    expect(saveBtn.disabled).toBe(false);
    await act(async () => saveBtn.click());
    await flush();

    expect(puts).toHaveLength(1);
    expect(puts[0].expected_revision).toBe(4);
    const machines = puts[0].settings.machines as Record<string, { windows?: Array<Record<string, unknown>> }>;
    expect(machines.laptop.windows).toHaveLength(2);
    expect(machines.laptop.windows![1]).toEqual({
      name: "overnight",
      start: "18:00",
      end: "09:00",
      min_memory_bytes: 4 * BYTES_PER_GIB,
      max_claude_procs: 6,
    });
    expect(host.querySelector('[data-settings-v2-page="automation-admission"]')?.getAttribute("data-admission-revision")).toBe("5");
  });

  it("blocks zero/negative inputs and overlapping windows before sending PUT", async () => {
    const view = makeView();
    const putCalls = vi.fn();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const path = String(input).split("?")[0];
        if ((init?.method ?? "GET").toUpperCase() === "PUT") {
          putCalls();
          return json(view);
        }
        if (path.endsWith("/assistant/admission")) return json(view);
        return json({});
      }),
    );

    await act(async () => {
      root.render(<AdmissionSettingsPage manager="assistant" />);
    });
    await flush();

    // Enter 0 in global memory
    const globalMem = host.querySelector<HTMLInputElement>('[data-admission-input="global-min-memory"]')!;
    await act(async () => setInputValue(globalMem, "0"));
    expect(host.textContent).toContain("must be greater than 0");
    expect(host.querySelector<HTMLButtonElement>('[data-testid="admission-save-btn"]')!.disabled).toBe(true);

    // Fix memory back to 8, then create an overlapping window on laptop
    await act(async () => setInputValue(globalMem, "8"));
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="admission-add-window-machine-laptop"]')!.click();
    });
    const startInput = host.querySelector<HTMLInputElement>('[data-admission-window-field="machine-laptop-1-start"]')!;
    const endInput = host.querySelector<HTMLInputElement>('[data-admission-window-field="machine-laptop-1-end"]')!;
    await act(async () => {
      setInputValue(startInput, "12:00");
      setInputValue(endInput, "20:00");
    });

    const errBox = host.querySelector('[data-admission-window-errors="machine-laptop-1"]')!;
    expect(errBox.textContent).toContain("overlap");
    expect(host.querySelector<HTMLButtonElement>('[data-testid="admission-save-btn"]')!.disabled).toBe(true);
    expect(putCalls).not.toHaveBeenCalled();
  });

  it("shows 409 conflict banner and reloads latest revision on click", async () => {
    let getCount = 0;
    const rev4 = makeView({ revision: 4 });
    const rev5 = makeView({
      revision: 5,
      settings: { ...rev4.settings, revision: 5, max_claude_procs: 8 },
    });
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const path = String(input).split("?")[0];
        const method = (init?.method ?? "GET").toUpperCase();
        if (path.endsWith("/assistant/admission") && method === "GET") {
          getCount += 1;
          return json(getCount === 1 ? rev4 : rev5);
        }
        if (path.endsWith("/assistant/admission") && method === "PUT") {
          return json({ error: "the admission setting changed since expected_revision; read it again" }, 409);
        }
        return json({});
      }),
    );

    await act(async () => {
      root.render(<AdmissionSettingsPage manager="assistant" />);
    });
    await flush();

    const procs = host.querySelector<HTMLInputElement>('[data-admission-input="global-max-procs"]')!;
    await act(async () => setInputValue(procs, "6"));
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="admission-save-btn"]')!.click();
    });
    await flush();

    expect(host.querySelector("[data-admission-conflict]")).not.toBeNull();
    // Draft is preserved until reload
    expect(procs.value).toBe("6");

    const reloadBtn = host.querySelector<HTMLButtonElement>('[data-testid="admission-reload-btn"]')!;
    await act(async () => reloadBtn.click());
    await flush();

    expect(host.querySelector("[data-admission-conflict]")).toBeNull();
    expect(host.querySelector('[data-settings-v2-page="automation-admission"]')?.getAttribute("data-admission-revision")).toBe("5");
    expect(host.querySelector<HTMLInputElement>('[data-admission-input="global-max-procs"]')!.value).toBe("8");
  });

  it("guards against stale out-of-order responses across manager switch (ABA race)", async () => {
    const resolvers: Array<(res: Response) => void> = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(() => new Promise<Response>((resolve) => { resolvers.push(resolve); })),
    );

    await act(async () => {
      root.render(<AdmissionSettingsPage manager="alpha" />);
    });
    await flush(3);
    expect(resolvers).toHaveLength(1);

    // Switch to manager beta before alpha's fetch completes
    await act(async () => {
      root.render(<AdmissionSettingsPage manager="beta" />);
    });
    await flush(3);
    expect(resolvers).toHaveLength(2);

    // Resolve beta first (rev 9), then resolve stale alpha (rev 1)
    await act(async () => {
      resolvers[1](json(makeView({ revision: 9 })));
    });
    await flush();
    expect(host.querySelector('[data-settings-v2-page="automation-admission"]')?.getAttribute("data-admission-revision")).toBe("9");

    await act(async () => {
      resolvers[0](json(makeView({ revision: 1 })));
    });
    await flush();
    expect(host.querySelector('[data-settings-v2-page="automation-admission"]')?.getAttribute("data-admission-revision")).toBe("9");
  });

  it("folds only per-computer overrides by default and supports a manual round trip", async () => {
    await renderAdmissionDirect(makeViewWithoutOverrides());

    expectMachineOverrideOpen(false);
    expect(host.querySelector('[data-settings-group="admission-machines"] [data-group-title] button')).toBeNull();
    expect(host.querySelector('[data-settings-group="admission-global"] [data-group-title] button')).toBeNull();
    expect(machineOverrideGroup().querySelector("[data-settings-group]")).toBeNull();
    expect(machineOverrideGroup().querySelectorAll('[data-group-title] button[aria-expanded]')).toHaveLength(1);

    await act(async () => machineOverrideToggle().click());
    await flush();
    expectMachineOverrideOpen(true);
    const input = host.querySelector<HTMLInputElement>('[data-admission-input="machine-laptop-min-memory"]')!;
    expect(input.closest("[inert]")).toBeNull();
    await act(async () => setInputValue(input, "9"));
    expect(input.value).toBe("9");

    await act(async () => machineOverrideToggle().click());
    await settleMachineOverrideFold();
    expectMachineOverrideOpen(false);
  });

  it("reveals saved machine overrides and a newly introduced machine validation error", async () => {
    await renderAdmissionDirect(makeView());
    expectMachineOverrideOpen(true);

    await act(async () => machineOverrideToggle().click());
    await settleMachineOverrideFold();
    expectMachineOverrideOpen(false);

    const machineMemory = host.querySelector<HTMLInputElement>('[data-admission-input="machine-laptop-min-memory"]')!;
    await act(async () => setInputValue(machineMemory, "0"));
    await flush();
    expectMachineOverrideOpen(true);
    const alert = machineOverrideGroup().querySelector('[data-admission-thresholds="machine-laptop"] [role="alert"]')!;
    expect(alert.textContent).toContain("must be greater than 0");
    expect(alert.closest("[inert]")).toBeNull();
  });

  it("reveals an unsaved machine draft but respects a later manual fold across global edits and refreshes", async () => {
    await renderAdmissionDirect(makeViewWithoutOverrides());
    expectMachineOverrideOpen(false);

    const machineMemory = host.querySelector<HTMLInputElement>('[data-admission-input="machine-laptop-min-memory"]')!;
    await act(async () => setInputValue(machineMemory, "9"));
    await flush();
    expectMachineOverrideOpen(true);

    await act(async () => machineOverrideToggle().click());
    await settleMachineOverrideFold();
    expectMachineOverrideOpen(false);

    const globalProcs = host.querySelector<HTMLInputElement>('[data-admission-input="global-max-procs"]')!;
    await act(async () => setInputValue(globalProcs, "6"));
    await flush();
    expectMachineOverrideOpen(false);

    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="admission-refresh-btn"]')!.click());
    await flush();
    expectMachineOverrideOpen(false);
  });

  it("reveals the selected machine and moves focus when a machine overview action jumps to overrides", async () => {
    await renderAdmissionDirect(makeView());
    await act(async () => machineOverrideToggle().click());
    await settleMachineOverrideFold();
    expectMachineOverrideOpen(false);

    const scrollTarget = machineOverrideGroup().parentElement!;
    const scrollIntoView = vi.fn();
    Object.defineProperty(scrollTarget, "scrollIntoView", { configurable: true, value: scrollIntoView });
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="admission-customize-hub-example"]')!.click();
      await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
    });
    await flush();

    expectMachineOverrideOpen(true);
    const selectedTab = host.querySelector<HTMLButtonElement>('[data-testid="admission-machine-tab-hub-example"]')!;
    expect(selectedTab.getAttribute("aria-selected")).toBe("true");
    expect(document.activeElement).toBe(selectedTab);
    expect(scrollIntoView).toHaveBeenCalledWith({ behavior: "smooth", block: "start" });
  });

  it("reveals per-computer overrides for a direct anchor link", async () => {
    await renderAdmissionShell(
      makeViewWithoutOverrides(),
      "/settings?tab=automation&sub=admission#admission-per-machine",
    );
    expectMachineOverrideOpen(true);
    expect(host.querySelector('[data-admission-input="machine-laptop-min-memory"]')!.closest("[inert]")).toBeNull();
  });

  it("reveals per-computer overrides from a Settings search result", async () => {
    await renderAdmissionShell(makeViewWithoutOverrides(), "/settings");
    const search = host.querySelector<HTMLInputElement>("[data-settings-search-input]")!;
    await act(async () => {
      setInputValue(search, t("settings-admission.section_machines_override"));
    });
    await flush();
    const result = [...host.querySelectorAll<HTMLButtonElement>(".sv2-search-result")]
      .find((button) => button.textContent?.includes(t("settings-admission.section_machines_override")));
    expect(result).not.toBeUndefined();

    await act(async () => result!.click());
    await act(async () => vi.dynamicImportSettled());
    await flush();
    expect(location.search + location.hash).toBe("?tab=automation&sub=admission#admission-per-machine");
    expectMachineOverrideOpen(true);
  });

  it("reveals per-computer overrides for Modified only without undoing a later manual fold", async () => {
    await renderAdmissionShell(
      makeViewWithoutOverrides(),
      "/settings?tab=automation&sub=admission",
      { auto_supervision_mode: "off" },
    );
    expectMachineOverrideOpen(false);

    await act(async () => {
      await refreshAssistant();
    });
    await flush();
    expect((getState().assistant as unknown as { auto_supervision_mode?: string } | null)?.auto_supervision_mode).toBe("off");
    await act(async () => host.querySelector<HTMLButtonElement>("[data-settings-modified-filter]")!.click());
    await flush();
    expect(host.querySelector("[data-settings-modified-filter]")?.getAttribute("aria-pressed")).toBe("true");
    expectMachineOverrideOpen(true);

    await act(async () => machineOverrideToggle().click());
    await settleMachineOverrideFold();
    expectMachineOverrideOpen(false);
    const globalProcs = host.querySelector<HTMLInputElement>('[data-admission-input="global-max-procs"]')!;
    await act(async () => setInputValue(globalProcs, "6"));
    await flush();
    expectMachineOverrideOpen(false);
  });

  it.each(["en", "zh-Hans", "ja"])("never uses disable/turn-off-protection wording in %s", async (lang) => {
    await initI18n(lang);
    const guidance = t("settings-admission.guidance");
    const limitsHint = t("settings-admission.window_limits_hint");
    expect(guidance).not.toMatch(/turn off|disable gate|set to 0|关闭保护|禁用闸门|设为\s*0|保護をオフ|無効化/i);
    expect(limitsHint).not.toMatch(/turn off|disable gate|set to 0|关闭保护|禁用闸门|设为\s*0|保護をオフ|無効化/i);
  });
});
