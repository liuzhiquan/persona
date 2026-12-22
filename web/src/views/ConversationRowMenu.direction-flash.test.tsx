// @vitest-environment jsdom
import { act, useEffect } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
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
  const css = ((globalThis as { CSS?: Partial<typeof CSS> }).CSS ??= {});
  css.escape ??= (s: string) => s.replace(/[^\w-]/g, (c) => `\\${c}`);
});

import { t } from "../i18n";
import { resetDirectionNames } from "../lib/direction-names";
import { resetDirectionTree } from "../lib/direction-tree";
import { writeSidebarDerivedNav } from "../lib/labs";
import { getState, patchAssistant, refresh, reset, setConversationArchived, upsertSession } from "../lib/store";
import type { AssistantInfo, Session } from "../lib/types";
import { ConversationRowMenu } from "./ConversationRowMenu";
import { DerivedChatsPopover } from "./assistant/DerivedChatsPopover";
import { Sidebar } from "./shell/navigation/Sidebar";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const originalAnimate = Object.getOwnPropertyDescriptor(Element.prototype, "animate");

function stubAnimate() {
  Object.defineProperty(Element.prototype, "animate", {
    configurable: true,
    writable: true,
    value() {
      return { finished: Promise.resolve(), cancel() {} } as unknown as Animation;
    },
  });
}

function makeConversation(session_id: string, title: string): Session {
  return {
    machine_id: "hub",
    manager: "assistant",
    session_id,
    title,
    cwd: "/persona",
    status: "idle",
    state: "idle",
    assistant: true,
    origin: "user",
    updated_at: "2026-12-20T10:00:00Z",
  };
}

function json(body: unknown) {
  return Promise.resolve(new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } }));
}

async function flush() {
  for (let i = 0; i < 8; i++) {
    await act(async () => {
      await vi.dynamicImportSettled();
      await Promise.resolve();
    });
  }
}

function isTopLeftMenu(el: HTMLElement | null): boolean {
  if (!el) return false;
  return el.style.visibility !== "hidden" && el.style.left === "8px" && el.style.top === "8px";
}

describe("ConversationRowMenu stability and sidebar direction actions (#38815)", () => {
  let host: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    stubAnimate();
    localStorage.clear();
    reset();
    resetDirectionTree();
    resetDirectionNames();
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    act(() => root.unmount());
    await flush();
    host.remove();
    document.querySelectorAll("[data-menu-leaving]").forEach((el) => el.remove());
    reset();
    resetDirectionTree();
    resetDirectionNames();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    if (originalAnimate) Object.defineProperty(Element.prototype, "animate", originalAnimate);
    else delete (Element.prototype as { animate?: unknown }).animate;
  });

  it("does not unmount or remount ConversationRowMenuBody when leader flips from true to false in non-orthogonal mode", () => {
    const s = makeConversation("dir-1", "Launch plan");
    getState().assistant = {
      machine_id: "hub",
      main: "main",
      leaders: ["dir-1"],
      conversations: [makeConversation("main", "Persona"), s],
    } as AssistantInfo;
    upsertSession(s);

    const anchor = document.createElement("button");
    anchor.getBoundingClientRect = () =>
      ({ left: 220, right: 244, top: 140, bottom: 164, width: 24, height: 24, x: 220, y: 140, toJSON: () => ({}) }) as DOMRect;
    document.body.append(anchor);

    const mounts = vi.fn();
    const unmounts = vi.fn();
    function Probe() {
      useEffect(() => {
        mounts();
        return () => unmounts();
      }, []);
      return <div data-testid="menu-probe" />;
    }

    try {
      act(() => {
        root.render(
          <ConversationRowMenu
            s={s}
            main={false}
            leader
            anchor={anchor}
            onClose={() => {}}
            deps={{
              canDelete: false,
              renderMenu: () => <Probe />,
            }}
          />,
        );
      });
      expect(mounts).toHaveBeenCalledTimes(1);
      expect(unmounts).toHaveBeenCalledTimes(0);

      // Flip leader to false while menu stays open (no deps.canMoveToDirection override).
      act(() => {
        root.render(
          <ConversationRowMenu
            s={s}
            main={false}
            leader={false}
            anchor={anchor}
            onClose={() => {}}
            deps={{
              canDelete: false,
              renderMenu: () => <Probe />,
            }}
          />,
        );
      });
      expect(mounts).toHaveBeenCalledTimes(1);
      expect(unmounts).toHaveBeenCalledTimes(0);
    } finally {
      anchor.remove();
    }
  });

  it.each([
    { layout: "Sidebar", derived: false, orthogonal: true },
    { layout: "Sidebar", derived: false, orthogonal: false },
    { layout: "SidebarDerived", derived: true, orthogonal: true },
    { layout: "SidebarDerived", derived: true, orthogonal: false },
  ])("$layout (orthogonal=$orthogonal): archiving a direction never flashes a top-left menu", async ({ derived, orthogonal }) => {
    writeSidebarDerivedNav(derived);
    const main = makeConversation("main", "Persona");
    const dir = makeConversation("dir-1", "Roadmap direction");
    let archived = false;
    let resolveArchive!: () => void;
    const archiveGate = new Promise<void>((r) => {
      resolveArchive = r;
    });

    const assistantSnapshot = (): AssistantInfo => ({
      machine_id: "hub",
      main: "main",
      conversation_pins_orthogonal: orthogonal,
      leaders: archived ? [] : ["dir-1"],
      pinned_conversations: orthogonal && !archived ? [{ conversation_id: "dir-1", machine_id: "hub" }] : [],
      conversations: archived ? [main] : [main, dir],
    });

    vi.stubGlobal(
      "fetch",
      vi.fn((url: string) => {
        const path = new URL(url, "http://x").pathname;
        if (path === "/api/v1/assistant/conversations/dir-1/archive") {
          archived = true;
          return archiveGate.then(() => json({ ok: true }));
        }
        if (path === "/api/v1/assistant") return json(assistantSnapshot());
        if (path === "/api/v1/sessions") return json({ sessions: archived ? [main] : [main, dir] });
        if (path === "/api/v1/machines") return json({ machines: [{ id: "hub", name: "Hub", online: true }] });
        if (path === "/api/v1/assistant/directions/tree") return json({ directions: [] });
        return json({});
      }),
    );

    if (orthogonal) getState().features = ["conversation_pins_orthogonal"];
    await act(() => refresh());
    if (orthogonal) getState().features = ["conversation_pins_orthogonal"];

    act(() => root.render(<Sidebar route={{ name: "home" }} onSearch={() => {}} onNewAgent={() => {}} />));
    await flush();

    const rowLink = [...host.querySelectorAll("a")].find((a) => a.textContent?.includes("Roadmap direction"));
    expect(rowLink).toBeDefined();
    const rowBox = rowLink!.closest<HTMLElement>(".group\\/row")!;
    const moreBtn = rowBox.querySelector<HTMLButtonElement>('button[aria-haspopup="menu"]');
    expect(moreBtn).not.toBeNull();
    // SessionRow passes the .group/row container as the menu anchor: give it a real rect while connected and (0,0) when detached.
    rowBox.getBoundingClientRect = () =>
      rowBox.isConnected
        ? ({ left: 16, right: 244, top: 180, bottom: 212, width: 228, height: 32, x: 16, y: 180, toJSON: () => ({}) } as DOMRect)
        : ({ left: 0, right: 0, top: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) } as DOMRect);

    // Observe every style/DOM mutation on body so even a single-frame flash at (8px, 8px) is caught.
    const topLeftFlashes: string[] = [];
    const observer = new MutationObserver(() => {
      for (const el of document.querySelectorAll<HTMLElement>("[data-menu], [data-menu-leaving]")) {
        if (isTopLeftMenu(el)) {
          topLeftFlashes.push(`${el.hasAttribute("data-menu-leaving") ? "leaving" : "menu"}@${el.style.left},${el.style.top}`);
        }
      }
    });
    observer.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ["style", "data-menu", "data-menu-leaving"] });

    try {
      act(() => moreBtn!.click());
      await flush();

      const archiveBtn = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find(
        (el) => el.textContent?.includes(t("conversation-menu.direction_archive")),
      );
      expect(archiveBtn).toBeDefined();
      act(() => archiveBtn!.click());
      await flush();

      const confirmBtn = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find(
        (el) => el.textContent?.includes(t("conversation-menu.direction_archive_confirm")),
      );
      expect(confirmBtn).toBeDefined();
      act(() => confirmBtn!.click());
      await flush();

      // Simulate the hub pushing the updated assistant snapshot before the HTTP response returns:
      // the direction row unmounts (!anchor.isConnected) and leader flips true -> false while <Menu> is still open.
      act(() => {
        setConversationArchived(dir.machine_id, dir.session_id, true);
        patchAssistant({
          leaders: [],
          pinned_conversations: [],
        });
      });
      await flush();

      resolveArchive();
      await flush();

      expect(rowBox.isConnected).toBe(false);
      expect(document.querySelector('[role="menu"]')).toBeNull();
      expect(document.querySelector("[data-menu-leaving]")).toBeNull();
      expect(topLeftFlashes).toEqual([]);
    } finally {
      observer.disconnect();
    }
  });

  it.each([
    { layout: "Sidebar", derived: false },
    { layout: "SidebarDerived", derived: true },
  ])("$layout (non-orthogonal): ending a direction never flashes a top-left menu", async ({ derived }) => {
    writeSidebarDerivedNav(derived);
    const main = makeConversation("main", "Persona");
    const dir = makeConversation("dir-1", "Roadmap direction");
    let ended = false;
    let resolveEnd!: () => void;
    const endGate = new Promise<void>((r) => {
      resolveEnd = r;
    });

    const assistantSnapshot = (): AssistantInfo => ({
      machine_id: "hub",
      main: "main",
      conversation_pins_orthogonal: false,
      leaders: ended ? [] : ["dir-1"],
      pinned_conversations: [],
      conversations: [main, dir],
    });

    vi.stubGlobal(
      "fetch",
      vi.fn((url: string) => {
        const path = new URL(url, "http://x").pathname;
        if (path === "/api/v1/assistant/directions/dir-1/end") {
          ended = true;
          return endGate.then(() => json({ ok: true }));
        }
        if (path === "/api/v1/assistant") return json(assistantSnapshot());
        if (path === "/api/v1/sessions") return json({ sessions: [main, dir] });
        if (path === "/api/v1/machines") return json({ machines: [{ id: "hub", name: "Hub", online: true }] });
        if (path === "/api/v1/assistant/directions/tree") return json({ directions: [] });
        return json({});
      }),
    );

    await act(() => refresh());
    act(() => root.render(<Sidebar route={{ name: "home" }} onSearch={() => {}} onNewAgent={() => {}} />));
    await flush();

    const rowLink = [...host.querySelectorAll("a")].find((a) => a.textContent?.includes("Roadmap direction"));
    const rowBox = rowLink!.closest<HTMLElement>(".group\\/row")!;
    const moreBtn = rowBox.querySelector<HTMLButtonElement>('button[aria-haspopup="menu"]');
    expect(moreBtn).not.toBeNull();
    rowBox.getBoundingClientRect = () =>
      rowBox.isConnected
        ? ({ left: 16, right: 244, top: 180, bottom: 212, width: 228, height: 32, x: 16, y: 180, toJSON: () => ({}) } as DOMRect)
        : ({ left: 0, right: 0, top: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) } as DOMRect);

    const topLeftFlashes: string[] = [];
    const observer = new MutationObserver(() => {
      for (const el of document.querySelectorAll<HTMLElement>("[data-menu], [data-menu-leaving]")) {
        if (isTopLeftMenu(el)) {
          topLeftFlashes.push(`${el.hasAttribute("data-menu-leaving") ? "leaving" : "menu"}@${el.style.left},${el.style.top}`);
        }
      }
    });
    observer.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ["style", "data-menu", "data-menu-leaving"] });

    try {
      act(() => moreBtn!.click());
      await flush();

      const endItem = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find(
        (el) => el.textContent?.includes(t("conversation-menu.end_leader")),
      );
      expect(endItem).toBeDefined();
      act(() => endItem!.click());
      await flush();

      const confirmItem = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find(
        (el) => el.textContent?.includes(t("conversation-menu.end_leader_confirm")),
      );
      expect(confirmItem).toBeDefined();
      act(() => confirmItem!.click());
      await flush();

      // Hub WS push removes dir-1 from leaders while inline request is still resolving: row moves from Directions to Recent.
      act(() => {
        patchAssistant({ leaders: [] });
      });
      await flush();

      resolveEnd();
      await flush();

      expect(ended).toBe(true);
      expect(document.querySelector('[role="menu"]')).toBeNull();
      expect(document.querySelector("[data-menu-leaving]")).toBeNull();
      expect(topLeftFlashes).toEqual([]);
    } finally {
      observer.disconnect();
    }
  });

  it.each([
    { layout: "Sidebar", derived: false },
    { layout: "SidebarDerived", derived: true },
  ])("$layout (orthogonal): ending a direction via Direction assignment dialog never flashes a top-left menu", async ({ derived }) => {
    writeSidebarDerivedNav(derived);
    const main = makeConversation("main", "Persona");
    const dir = makeConversation("dir-1", "Roadmap direction");
    let ended = false;

    const assistantSnapshot = (): AssistantInfo => ({
      machine_id: "hub",
      main: "main",
      conversation_pins_orthogonal: true,
      leaders: ended ? [] : ["dir-1"],
      pinned_conversations: [{ conversation_id: "dir-1", machine_id: "hub" }],
      conversations: [main, dir],
    });

    vi.stubGlobal(
      "fetch",
      vi.fn((url: string) => {
        const path = new URL(url, "http://x").pathname;
        if (path === "/api/v1/assistant/directions/dir-1/end") {
          ended = true;
          return json({ ok: true });
        }
        if (path === "/api/v1/assistant") return json(assistantSnapshot());
        if (path === "/api/v1/sessions") return json({ sessions: [main, dir] });
        if (path === "/api/v1/machines") return json({ machines: [{ id: "hub", name: "Hub", online: true }] });
        if (path === "/api/v1/assistant/directions/tree") return json({ directions: [] });
        return json({});
      }),
    );

    getState().features = ["conversation_pins_orthogonal"];
    await act(() => refresh());
    getState().features = ["conversation_pins_orthogonal"];

    act(() => root.render(<Sidebar route={{ name: "home" }} onSearch={() => {}} onNewAgent={() => {}} />));
    await flush();

    const rowLink = [...host.querySelectorAll("a")].find((a) => a.textContent?.includes("Roadmap direction"));
    const rowBox = rowLink!.closest<HTMLElement>(".group\\/row")!;
    const moreBtn = rowBox.querySelector<HTMLButtonElement>('button[aria-haspopup="menu"]');
    expect(moreBtn).not.toBeNull();
    rowBox.getBoundingClientRect = () =>
      rowBox.isConnected
        ? ({ left: 16, right: 244, top: 180, bottom: 212, width: 228, height: 32, x: 16, y: 180, toJSON: () => ({}) } as DOMRect)
        : ({ left: 0, right: 0, top: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) } as DOMRect);

    const topLeftFlashes: string[] = [];
    const observer = new MutationObserver(() => {
      for (const el of document.querySelectorAll<HTMLElement>("[data-menu], [data-menu-leaving]")) {
        if (isTopLeftMenu(el)) {
          topLeftFlashes.push(`${el.hasAttribute("data-menu-leaving") ? "leaving" : "menu"}@${el.style.left},${el.style.top}`);
        }
      }
    });
    observer.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ["style", "data-menu", "data-menu-leaving"] });

    try {
      act(() => moreBtn!.click());
      await flush();

      const directionBtn = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find(
        (el) => el.textContent?.includes(t("conversation-menu.direction_settings")),
      );
      expect(directionBtn).toBeDefined();
      act(() => directionBtn!.click());
      await flush();

      // Dialog is open and the row menu is closed.
      expect(document.querySelector("[data-direction-assignment-dialog]")).not.toBeNull();
      expect(document.querySelector('[role="menu"]')).toBeNull();

      const endTrigger = document.querySelector<HTMLButtonElement>("[data-direction-end-trigger]");
      expect(endTrigger).not.toBeNull();
      act(() => endTrigger!.click());
      await flush();

      const endConfirm = document.querySelector<HTMLButtonElement>("[data-direction-end-confirm]");
      expect(endConfirm).not.toBeNull();
      act(() => endConfirm!.click());
      await flush();

      expect(ended).toBe(true);
      expect(document.querySelector("[data-direction-assignment-dialog]")).toBeNull();
      expect(document.querySelector('[role="menu"]')).toBeNull();
      expect(topLeftFlashes).toEqual([]);
    } finally {
      observer.disconnect();
    }
  });

  it("DerivedChatsPopover closes instead of positioning at top-left when its anchor detaches", async () => {
    const conv = makeConversation("dir-1", "Roadmap direction");
    const anchor = document.createElement("button");
    anchor.getBoundingClientRect = () =>
      ({ left: 0, right: 0, top: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect;
    // Anchor is NOT connected to document.body.
    const onClose = vi.fn();

    act(() => {
      root.render(
        <DerivedChatsPopover
          open
          onClose={onClose}
          anchor={anchor}
          target={{ kind: "conversation", conversation: conv }}
          conversations={[conv]}
          activeKey=""
        />,
      );
    });
    await flush();

    expect(onClose).toHaveBeenCalled();
    expect(document.body.querySelector("[data-derived-chats]")).toBeNull();
  });
});
