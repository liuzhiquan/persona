// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import type { Session } from "../../lib/types";

const hub = vi.hoisted(() => ({
  fetched: [] as Session[],
  state: {
    features: ["conversation_pins_orthogonal"] as string[],
    assistant: null as unknown,
    sessions: {} as Record<string, unknown[]>,
  },
  listeners: new Set<() => void>(),
}));

vi.mock("../../lib/api", async (original) => {
  const real = await original<typeof import("../../lib/api")>();
  return {
    ...real,
    api: vi.fn(async (path: string) => {
      if (path === "/assistant?archived=1") return { conversations: hub.fetched };
      if (path === "/assistant/directions/lead/end") {
        const current = hub.state.assistant as { leaders?: string[] };
        hub.state = {
          ...hub.state,
          assistant: { ...current, leaders: [] },
        };
        hub.listeners.forEach((l) => l());
        return { ok: true };
      }
      if (path.startsWith("/assistant/directions/tree")) return { directions: [] };
      throw new real.ApiError(404, "not found", {});
    }),
  };
});

vi.mock("../../lib/store", async (original) => {
  const real = await original<typeof import("../../lib/store")>();
  const { useSyncExternalStore } = await import("react");
  return {
    ...real,
    refreshAssistant: async () => {},
    onHubEvent: () => () => {},
    useStore: <T,>(select: (s: ReturnType<typeof real.getState>) => T): T =>
      useSyncExternalStore(
        (l) => (hub.listeners.add(l), () => void hub.listeners.delete(l)),
        () => select({ ...real.getState(), ...hub.state } as ReturnType<typeof real.getState>),
      ),
  };
});

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.IS_REACT_ACT_ENVIRONMENT = true;
  g.matchMedia = (q: string) => ({ matches: q.includes("min-width"), addEventListener() {}, removeEventListener() {} });
  const css = ((globalThis as { CSS?: Partial<typeof CSS> }).CSS ??= {});
  css.escape ??= (s: string) => s.replace(/[^\w-]/g, (c) => `\\${c}`);
});

import { History } from "./History";

const conv = (sid: string, p: Partial<Session> = {}): Session =>
  ({
    machine_id: "server",
    session_id: sid,
    title: `Chat ${sid}`,
    status: "idle",
    assistant: true,
    updated_at: "2026-12-20T09:00:00Z",
    ...p,
  }) as Session;

let host: HTMLDivElement;
let root: Root;

const flush = async () => {
  for (let i = 0; i < 8; i++) {
    await act(async () => {
      await vi.dynamicImportSettled();
      await Promise.resolve();
    });
  }
};

beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(async () => {
  act(() => root.unmount());
  await flush();
  host.remove();
  document.querySelectorAll("[data-menu-leaving]").forEach((el) => el.remove());
});

describe("History direction assignment menu lifecycle (#38815)", () => {
  it("closes the row menu before opening DirectionAssignmentDialog so no stray menu remains", async () => {
    hub.fetched = [conv("main", { title: "Persona" }), conv("lead", { title: "Product direction" })];
    hub.state = {
      features: ["conversation_pins_orthogonal"],
      assistant: {
        machine_id: "server",
        main: "main",
        conversation_pins_orthogonal: true,
        conversations: hub.fetched,
        leaders: ["lead"],
        pinned_conversations: [],
      },
      sessions: { server: hub.fetched },
    };

    act(() => root.render(<History onToggleSidebar={() => {}} />));
    await flush();

    const rowLink = [...host.querySelectorAll("a")].find((a) => a.getAttribute("href")?.includes("/persona/lead"));
    expect(rowLink).toBeDefined();
    const moreBtn = rowLink!.parentElement?.querySelector<HTMLButtonElement>("button[aria-label]");
    expect(moreBtn).not.toBeNull();
    moreBtn!.getBoundingClientRect = () =>
      ({ left: 600, right: 628, top: 180, bottom: 208, width: 28, height: 28, x: 600, y: 180, toJSON: () => ({}) }) as DOMRect;

    act(() => moreBtn!.click());
    await flush();

    expect(document.querySelector('[role="menu"]')).not.toBeNull();
    const dirItem = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find(
      (el) => el.textContent?.includes(t("conversation-menu.direction_settings")),
    );
    expect(dirItem).toBeDefined();

    act(() => dirItem!.click());
    await flush();

    // The row menu must be closed as soon as DirectionAssignmentDialog opens.
    expect(document.querySelector('[role="menu"]')).toBeNull();
    expect(document.querySelector("[data-direction-assignment-dialog]")).not.toBeNull();

    // Ending the direction from the dialog closes cleanly without resurrecting or flashing the row menu.
    const endTrigger = document.querySelector<HTMLButtonElement>("[data-direction-end-trigger]");
    expect(endTrigger).not.toBeNull();
    act(() => endTrigger!.click());
    await flush();

    const endConfirm = document.querySelector<HTMLButtonElement>("[data-direction-end-confirm]");
    expect(endConfirm).not.toBeNull();
    act(() => endConfirm!.click());
    await flush();

    expect(document.querySelector("[data-direction-assignment-dialog]")).toBeNull();
    expect(document.querySelector('[role="menu"]')).toBeNull();
    expect(document.querySelector("[data-menu-leaving]")).toBeNull();
  });
});
