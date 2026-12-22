// @vitest-environment jsdom
// `core/message.add-to-outline` (#38708) in the message footer: hidden until placed, a row under the message when
// pinned, a menu row when in More, and only for a direction's or the main conversation of the shown assistant.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n, t } from "../../i18n";
import { setPairedToken } from "../../lib/api";
import { UI_PLACEMENTS_FEATURE } from "../../lib/early-contract";
import type { PublicPlacements } from "../../lib/ui-placements-client";
import {
  uIPlacementID,
  uIPlacementManagerID,
  uIPlacementRevision,
  uIPlacementScope,
  type UIPlacementBucket,
  type UIPlacementOwnerRef,
  type UIPlacementVisibility,
} from "../../lib/ui-placements-wire";

// The outline reads which conversations are the shown assistant's main one and its directions from the store.
const roles = vi.hoisted(() => ({ current: { main: "main-1", leaders: ["dir-1"] } }));
vi.mock("../../lib/store", async (original) => {
  const m = await original<typeof import("../../lib/store")>();
  return {
    ...m,
    useStore: <T,>(pick: (s: ReturnType<typeof m.getState>) => T) =>
      m.useStore((s) => pick({ ...s, assistant: { ...(s.assistant ?? {}), ...roles.current } as typeof s.assistant })),
  };
});

import { connect, reset as resetStore } from "../../lib/store";
import { resetOutlineAnchorsForTest } from "../../pages/direction-outline/AddToOutline";
import { isOutlineOpen, resetOutlinePinForTest, setOutlineOpen } from "../../pages/direction-outline/outline-pin";
import { MessageActions } from "../shell/chat/MessageActions";
import { ChatActionsContext, type ChatActions } from "./chat-actions";
import { MESSAGE_FOOTER_DEFAULTS, MESSAGE_FOOTER_ENTRY_IDS, MESSAGE_FOOTER_REGION, resolveMessageFooterPlacements } from "./message-footer-placements";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ID = "core/message.add-to-outline";

class FakeSocket {
  static OPEN = 1;
  static last: FakeSocket;
  readyState = FakeSocket.OPEN;
  onopen?: () => void;
  onmessage?: (event: { data: string }) => void;
  constructor() { FakeSocket.last = this; }
  send() {}
  close() { this.readyState = 3; }
  push(message: Record<string, unknown>) { this.onmessage?.({ data: JSON.stringify(message) }); }
}

const OWNER: UIPlacementOwnerRef = { kind: "hub_public", hub_scope: "hub-outline-test", manager_id: uIPlacementManagerID("m-owner") };

function snapshot(visibility?: UIPlacementVisibility): PublicPlacements {
  const baseline: UIPlacementBucket = {
    scope: uIPlacementScope("global"),
    region_id: MESSAGE_FOOTER_REGION,
    entries: MESSAGE_FOOTER_ENTRY_IDS.map((id) => ({ id: uIPlacementID(id), visibility: MESSAGE_FOOTER_DEFAULTS[id], binding: { hosts: ["web"] } })),
  };
  const overrides: UIPlacementBucket[] = visibility
    ? [{ scope: uIPlacementScope("web:regular"), region_id: MESSAGE_FOOTER_REGION, entries: [{ id: uIPlacementID(ID), visibility }] }]
    : [];
  return {
    layout: { owner: OWNER, revision: uIPlacementRevision(`rev-${visibility ?? "default"}`), baseline: [baseline], overrides },
    recommendation: { digest: "digest-outline", baseline: [baseline] },
  };
}

interface Call { method: string; path: string; body?: Record<string, unknown> }
let calls: Call[] = [];
let inOutline: string[] = [];

function installFetch(placements: PublicPlacements) {
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const path = new URL(url, "http://localhost").pathname;
    const method = init?.method ?? "GET";
    const json = (v: unknown) => new Response(JSON.stringify(v), { status: 200, headers: { "Content-Type": "application/json" } });
    if (path === "/api/v1/navigation/placements") return json(placements);
    if (path.startsWith("/api/v1/assistant/overview-outline")) {
      calls.push({ method, path, body: init?.body ? JSON.parse(String(init.body)) : undefined });
      if (method === "POST" && path.endsWith("/nodes")) return json({ id: "n-new", kind: "question", title: "t" });
      return json({ sections: [{ key: "dir-1", nodes: inOutline.map((a, i) => ({ id: `n${i}`, kind: "question", source_message_anchor: a })) }] });
    }
    return new Response("{}", { status: 404 });
  }));
}

const flush = async (times = 8) => {
  for (let i = 0; i < times; i++) {
    await act(async () => {
      await vi.dynamicImportSettled();
      await new Promise((r) => setTimeout(r, 5));
    });
  }
};

async function connectHub() {
  setPairedToken("outline-test-token");
  connect();
  FakeSocket.last.onopen?.();
  FakeSocket.last.push({ type: "hello", features: [UI_PLACEMENTS_FEATURE], ui_placements_owner: OWNER });
  await flush();
}

function chatOf(sid: string, sourceManager?: string): ChatActions {
  return { draftKey: `m/${sid}`, source: { mid: "m", sid }, sourceManager, canCompose: true, speaker: "Persona", title: "Chat", images: () => [] };
}

let host: HTMLDivElement;
let root: Root;

async function renderReply(chat: ChatActions, text = "Why did the job stop?\nThe quota ran out.") {
  await act(async () => {
    root.render(
      <ChatActionsContext.Provider value={chat}>
        <MessageActions text={text} bar itemId="r7#0" ts="2026-12-22T10:00:00Z"><p>{text}</p></MessageActions>
      </ChatActionsContext.Provider>,
    );
  });
  await flush();
}

const outlineRow = () => host.querySelector<HTMLElement>("[data-outline-message]");
const button = (label: string) => [...host.querySelectorAll("button")].find((b) => b.textContent?.includes(label));
const menuLabels = () => [...document.querySelectorAll('[role="menuitem"]')].map((el) => el.textContent?.trim());
const outlineReads = () => calls.filter((c) => c.method === "GET");

beforeEach(async () => {
  await initI18n("en");
  localStorage.clear();
  resetStore();
  resetOutlineAnchorsForTest();
  resetOutlinePinForTest();
  calls = [];
  inOutline = [];
  roles.current = { main: "main-1", leaders: ["dir-1"] };
  vi.stubGlobal("WebSocket", FakeSocket);
  vi.stubGlobal("matchMedia", (q: string) => ({
    matches: q.includes("fine") || q === "(hover: hover)",
    media: q,
    addEventListener() {},
    removeEventListener() {},
  }));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  resetStore();
  localStorage.clear();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("core/message.add-to-outline placement", () => {
  it("is registered hidden by default, with no bundled fallback exposure", () => {
    expect(MESSAGE_FOOTER_DEFAULTS[ID]).toBe("hidden");
    const bundled = resolveMessageFooterPlacements(undefined, "regular");
    expect(bundled.pinned).not.toContain(ID);
    expect(bundled.more).not.toContain(ID);
  });

  it("draws nothing and reads no outline while hidden (fresh install and upgrade)", async () => {
    installFetch(snapshot());
    await connectHub();
    await renderReply(chatOf("dir-1"));
    expect(outlineRow()).toBeNull();
    expect(host.querySelector('[data-ui-placement="core/message.add-to-outline"]')).toBeNull();
    expect(outlineReads()).toHaveLength(0);
    act(() => { host.querySelector("p")!.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, clientX: 5, clientY: 5 })); });
    await flush(3);
    expect(menuLabels()).toContain(t("chat-messageactions.copy"));
    expect(menuLabels()).not.toContain(t("chat-messageactions.add_to_outline"));
  });

  it("pinned: adds the reply with its direction, exact ?at= anchor and drafted title, then shows ✓ In outline that reopens the outline", async () => {
    installFetch(snapshot("pinned"));
    await connectHub();
    await renderReply(chatOf("dir-1"));
    expect(outlineRow()?.dataset.outlineMessage).toBe("out");
    await act(async () => { button(t("direction-outline.add"))!.click(); });
    const form = host.querySelector("[data-outline-add]");
    expect(form).not.toBeNull();
    expect((form!.querySelector("input") as HTMLInputElement).value).toBe("Why did the job stop?");
    await act(async () => { (form!.querySelector('button[type="submit"]') as HTMLButtonElement).click(); });
    await flush(3);
    const post = calls.find((c) => c.method === "POST");
    expect(post?.path).toBe("/api/v1/assistant/overview-outline/nodes");
    expect(post?.body).toMatchObject({ direction_id: "dir-1", title: "Why did the job stop?", source_conversation_id: "dir-1", source_message_anchor: "r7#0", source_kind: "chat" });
    expect(outlineRow()?.dataset.outlineMessage).toBe("in");
    setOutlineOpen("dir-1", false);
    await act(async () => { button(t("direction-outline.in_outline"))!.click(); });
    expect(isOutlineOpen("dir-1")).toBe(true);
  });

  it("pinned: a message already in the main conversation's outline says ✓ In outline", async () => {
    inOutline = ["r7#0"];
    installFetch(snapshot("pinned"));
    await connectHub();
    await renderReply(chatOf("main-1"));
    expect(outlineReads()[0]?.path).toBe("/api/v1/assistant/overview-outline");
    expect(outlineRow()?.dataset.outlineMessage).toBe("in");
    expect(outlineRow()?.textContent).toContain(t("direction-outline.in_outline"));
  });

  it("more: a menu row opens the form, and for a message already in the outline it opens the outline instead", async () => {
    installFetch(snapshot("more"));
    await connectHub();
    await renderReply(chatOf("dir-1"));
    expect(outlineRow()).toBeNull();
    act(() => { host.querySelector("p")!.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, clientX: 5, clientY: 5 })); });
    await flush(3);
    const row = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((el) => el.textContent?.trim() === t("chat-messageactions.add_to_outline"));
    expect(row).toBeTruthy();
    await act(async () => { row!.click(); });
    await flush(4);
    expect(host.querySelector("[data-outline-add]")).not.toBeNull();
    await act(async () => { button(t("direction-outline.add_cancel"))!.click(); });
    expect(host.querySelector("[data-outline-add]")).toBeNull();

    resetOutlineAnchorsForTest();
    inOutline = ["r7#0"];
    setOutlineOpen("dir-1", false);
    act(() => { host.querySelector("p")!.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, clientX: 5, clientY: 5 })); });
    await flush(3);
    const again = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((el) => el.textContent?.trim() === t("chat-messageactions.add_to_outline"));
    await act(async () => { again!.click(); });
    await flush(4);
    expect(host.querySelector("[data-outline-add]")).toBeNull();
    expect(isOutlineOpen("dir-1")).toBe(true);
  });

  const openMenu = async () => {
    act(() => { host.querySelector("p")!.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, clientX: 5, clientY: 5 })); });
    await flush(3);
  };
  const closeMenu = async () => {
    act(() => { document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })); });
    await flush(2);
  };

  it("more: offers the row in a direction's and in the main conversation, and it opens the form in both", async () => {
    installFetch(snapshot("more"));
    await connectHub();
    for (const sid of ["dir-1", "main-1"]) {
      await renderReply(chatOf(sid));
      await openMenu();
      expect(menuLabels()).toContain(t("chat-messageactions.copy"));
      const row = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((el) => el.textContent?.trim() === t("chat-messageactions.add_to_outline"));
      expect(row, sid).toBeTruthy();
      await act(async () => { row!.click(); });
      await flush(4);
      expect(host.querySelector("[data-outline-add]"), sid).not.toBeNull();
      await act(async () => { button(t("direction-outline.add_cancel"))!.click(); });
      expect(host.querySelector("[data-outline-add]")).toBeNull();
    }
  });

  it("more: offers no row in a conversation that is not a direction or the main one", async () => {
    installFetch(snapshot("more"));
    await connectHub();
    await renderReply(chatOf("plain-chat"));
    await openMenu();
    expect(menuLabels()).toContain(t("chat-messageactions.copy"));
    expect(menuLabels()).not.toContain(t("chat-messageactions.add_to_outline"));
    expect(outlineReads()).toHaveLength(0);
  });

  it("more: offers no row in a direction conversation of another manager than the shown one", async () => {
    installFetch(snapshot("more"));
    await connectHub();
    await renderReply(chatOf("dir-1", "another-manager"));
    await openMenu();
    expect(menuLabels()).toContain(t("chat-messageactions.copy"));
    expect(menuLabels()).not.toContain(t("chat-messageactions.add_to_outline"));
    await closeMenu();
    // The same direction under the shown manager does get the row.
    await renderReply(chatOf("dir-1"));
    await openMenu();
    expect(menuLabels()).toContain(t("chat-messageactions.add_to_outline"));
    expect(outlineReads()).toHaveLength(0);
  });

  it("pinned: skips conversations that are not a direction or the main one, and another manager's conversation", async () => {
    installFetch(snapshot("pinned"));
    await connectHub();
    await renderReply(chatOf("plain-chat"));
    expect(outlineRow()).toBeNull();
    await renderReply(chatOf("dir-1", "another-manager"));
    expect(outlineRow()).toBeNull();
    expect(outlineReads()).toHaveLength(0);
  });
});
