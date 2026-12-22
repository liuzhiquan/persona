// @vitest-environment jsdom
// Before declaring a settled trailing turn "No response returned", ChatView must force one bounded,
// deduplicated full-page reread (readPage) so in-place completions written at an already-covered seq
// (such as Antigravity PLANNER_RESPONSE RUNNING -> DONE) are recovered instead of flashing empty.
// Degraded partial reads and pushes must keep the page stale and never falsely report empty.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Item, ItemsPage, Session } from "../../lib/types";
import { FakeSocket, SyncHub, type SyncCase } from "./sync/fake-hub";

const placements = vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = (q: string) => ({ matches: /pointer: *fine|hover: *hover/.test(q), addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
  return { hideQueue: false };
});

vi.mock("../../lib/panel", async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/panel")>(), usePanel: () => null }));
vi.mock("./conversation-chrome-placements", async (importOriginal) => {
  const real = await importOriginal<typeof import("./conversation-chrome-placements")>();
  return {
    ...real,
    projectConversationChrome: (...args: Parameters<typeof real.projectConversationChrome>) => {
      const chrome = real.projectConversationChrome(...args);
      return placements.hideQueue ? { ...chrome, showQueueStrip: false } : chrome;
    },
  };
});
vi.mock("../assistant/Persona", () => ({ usePersona: () => ({ name: "Persona" }), PersonaAvatar: () => null }));
vi.mock("../assistant/AssistantChat", () => ({
  AssistantFace: () => null,
  CompactionStrip: () => null,
  useAssistantMenu: () => ({ items: [], dialogs: null }),
}));
vi.mock("../assistant/Readiness", () => ({
  useReadinessGate: () => ({ readiness: null, step: null, blocked: undefined, dialog: null, help() {}, confirm() {} }),
  ReadinessCard: () => null,
  ChatOnlyNote: () => null,
  FailureCard: () => null,
}));
vi.mock("../assistant/Tasks", () => ({
  DayLine: () => null,
  FeedLineView: () => null,
  QuickResultCard: () => null,
  RouteChip: () => null,
  AssistantActionBar: () => null,
  TaskDock: () => null,
  TaskQuestions: () => null,
}));

const store = await import("../../lib/store");
const { setToken } = await import("../../lib/api");
const { t } = await import("../../i18n");
const { ChatView } = await import("../shell/chat/ChatView");
const { resetStalePullsForTests } = await import("./useTranscript");
const { loadPages } = await import("../../lib/lazy-page");
await loadPages();
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const MID = "m1";
const SID = "s1";
const question: Item = { id: "u#0", seq: 10, role: "user", kind: "text", text: "Summarize the logs", ts: "2026-01-02T03:00:00Z" };
const thinking: Item = { id: "p#thinking", seq: 11, role: "assistant", kind: "thinking", text: "Inspecting logs...", ts: "2026-01-02T03:00:01Z" };
const inPlaceAnswer: Item = { id: "p#text", seq: 11, role: "assistant", kind: "text", text: "All checks are green.", ts: "2026-01-02T03:00:02Z" };

function makeCase(session: Partial<Session>, lines: Item[] = [question, thinking]): SyncCase {
  return {
    name: "empty_confirm",
    description: "",
    chat: { machine_id: MID, session_id: SID, assistant: false },
    devices: ["a"],
    start: {
      hub: {
        history: "h1",
        lines,
        to_seq: lines.at(-1)?.seq ?? 0,
        interactions: [],
        session: { state: "working", status: "working", ...session },
        event_stream: "e1",
        event_seq: 0,
      },
    },
    steps: [],
    end: {},
  };
}

let host: HTMLDivElement;
let root: Root;
let hub: SyncHub;

beforeEach(() => {
  placements.hideQueue = false;
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date", "requestAnimationFrame", "cancelAnimationFrame"] });
  vi.setSystemTime(new Date("2026-01-02T03:05:00Z"));
  vi.stubGlobal("WebSocket", FakeSocket);
  localStorage.clear();
  setToken("tok");
  host = document.createElement("div");
  document.body.appendChild(host);
});

afterEach(async () => {
  await act(async () => root?.unmount());
  host.remove();
  store.disconnect();
  store.reset();
  resetStalePullsForTests();
  FakeSocket.hub = null;
  vi.unstubAllGlobals();
  vi.useRealTimers();
  localStorage.clear();
});

async function settle(ms = 0) {
  for (let i = 0; i < 4; i++) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(i === 0 ? ms : 17);
    });
  }
}

const noReply = () => host.textContent?.includes(t("chat-empty-response.no_response")) ?? false;
const retryButton = () => [...host.querySelectorAll("button")].find((b) => b.textContent === t("chat-lines.retry"));

describe("ChatView empty-response confirmation reread and partial protection", () => {
  it("recovers an in-place same-seq reply via one full-page readPage on working -> idle without flashing No response returned", async () => {
    hub = new SyncHub(makeCase({ state: "working", status: "working" }), "a");
    FakeSocket.hub = hub;
    let fullPageCalls = 0;
    let holdConfirm: ((res: Response) => void) | undefined;
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/items?") && url.includes("turns=")) {
        fullPageCalls++;
        if (fullPageCalls === 2) {
          return new Promise<Response>((resolve) => {
            holdConfirm = resolve;
          });
        }
      }
      return hub.fetch(input, init);
    });

    store.connect();
    await settle();
    root = createRoot(host);
    await act(async () => root.render(<ChatView mid={MID} sid={SID} />));
    await settle(100);
    await act(async () => { await vi.dynamicImportSettled(); });
    expect(fullPageCalls).toBe(1);
    expect(noReply()).toBe(false);

    // Session transitions working -> idle while the in-place seq=11 answer was not pushed over WS.
    const current = store.getSession(MID, SID)!;
    await act(async () => {
      hub.push({ type: "sessions", machine_id: MID, sessions: [{ ...current, state: "idle", status: "done", view: { phase: "done", reason: { kind: "seen" }, rank: 40 } }] });
    });
    await settle(20);

    // While the confirming full-page reread is in flight, "No response returned" must stay suppressed.
    expect(fullPageCalls).toBe(2);
    expect(holdConfirm).toBeDefined();
    expect(noReply()).toBe(false);
    expect(retryButton()).toBeUndefined();

    // Confirming readPage returns the in-place completed seq=11 text alongside seq=11 thinking.
    const page: ItemsPage = { items: [question, thinking, inPlaceAnswer], history: "h1", has_more: false, to_seq: 11 };
    await act(async () => {
      holdConfirm!(new Response(JSON.stringify(page), { status: 200, headers: { "Content-Type": "application/json" } }));
    });
    await settle(100);
    await act(async () => { await vi.dynamicImportSettled(); });

    expect(host.textContent).toContain("All checks are green.");
    expect(noReply()).toBe(false);
    expect(retryButton()).toBeUndefined();
    expect(fullPageCalls).toBe(2);
  });

  it("shows No response returned after one confirming full-page reread and the post-working grace", async () => {
    hub = new SyncHub(makeCase({ state: "working", status: "working" }), "a");
    FakeSocket.hub = hub;
    let fullPageCalls = 0;
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/items?") && url.includes("turns=")) fullPageCalls++;
      return hub.fetch(input, init);
    });

    store.connect();
    await settle();
    root = createRoot(host);
    await act(async () => root.render(<ChatView mid={MID} sid={SID} />));
    await settle(100);
    await act(async () => { await vi.dynamicImportSettled(); });
    expect(fullPageCalls).toBe(1);

    const current = store.getSession(MID, SID)!;
    await act(async () => {
      hub.push({ type: "sessions", machine_id: MID, sessions: [{ ...current, state: "idle", status: "idle", view: { phase: "idle", reason: { kind: "seen" }, rank: 40 } }] });
    });
    await settle(100);
    await act(async () => { await vi.dynamicImportSettled(); });

    // Confirming readPage already ran, and the post-working settle grace still suppresses an immediate empty flash.
    expect(fullPageCalls).toBe(2);
    expect(noReply()).toBe(false);
    expect(retryButton()).toBeUndefined();

    // Once the brief settle grace elapses with still no reply, No response returned and Retry appear without extra rereads.
    await settle(1000);
    await act(async () => { await vi.dynamicImportSettled(); });

    expect(fullPageCalls).toBe(2);
    expect(noReply()).toBe(true);
    expect(retryButton()).toBeDefined();

    await settle(125_000);
    expect(fullPageCalls).toBe(8); // The initial page, one confirmation, and six catch-up reads.
    await settle(120_000);
    expect(fullPageCalls).toBe(8);
  });

  it("does not flash No response returned when final assistant text arrives via WebSocket shortly after working -> idle", async () => {
    hub = new SyncHub(makeCase({ state: "working", status: "working" }), "a");
    FakeSocket.hub = hub;
    let fullPageCalls = 0;
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/items?") && url.includes("turns=")) fullPageCalls++;
      return hub.fetch(input, init);
    });

    store.connect();
    await settle();
    root = createRoot(host);
    await act(async () => root.render(<ChatView mid={MID} sid={SID} />));
    await settle(100);
    await act(async () => { await vi.dynamicImportSettled(); });
    expect(fullPageCalls).toBe(1);

    // Session reports idle before the final persisted reply pushes over WebSocket.
    const current = store.getSession(MID, SID)!;
    await act(async () => {
      hub.push({ type: "sessions", machine_id: MID, sessions: [{ ...current, state: "idle", status: "done", view: { phase: "done", reason: { kind: "seen" }, rank: 40 } }] });
    });
    await settle(250);
    expect(fullPageCalls).toBe(2);
    expect(noReply()).toBe(false);
    expect(retryButton()).toBeUndefined();

    // Final assistant text lands within the settle grace window.
    const lateAnswer: Item = { id: "a#12", seq: 12, role: "assistant", kind: "text", text: "Completed after flush.", ts: "2026-01-02T03:00:03Z" };
    await act(async () => {
      hub.push({ type: "items", machine_id: MID, session_id: SID, history: "h1", items: [lateAnswer], from_seq: 11, to_seq: 12 });
    });
    await settle(1000);
    await act(async () => { await vi.dynamicImportSettled(); });

    expect(host.textContent).toContain("Completed after flush.");
    expect(noReply()).toBe(false);
    expect(retryButton()).toBeUndefined();
    await settle(8000);
    expect(fullPageCalls).toBe(2);
  });

  it("keeps an ended streamed reply visible across turn end and history rotation without flashing No response returned", async () => {
    const assistantCase = makeCase({ state: "working", status: "working", assistant: true });
    assistantCase.chat.assistant = true;
    hub = new SyncHub(assistantCase, "a");
    FakeSocket.hub = hub;
    let fullPageCalls = 0;
    let rotated = false;
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/items?") && url.includes("turns=")) {
        fullPageCalls++;
        if (rotated) {
          const page: ItemsPage = { items: [question, thinking], history: "h2", has_more: false, to_seq: 11 };
          return new Response(JSON.stringify(page), { status: 200, headers: { "Content-Type": "application/json" } });
        }
      }
      return hub.fetch(input, init);
    });

    store.connect();
    await settle();
    root = createRoot(host);
    await act(async () => root.render(<ChatView mid={MID} sid={SID} assistant />));
    await settle(100);
    await act(async () => { await vi.dynamicImportSettled(); });
    expect(fullPageCalls).toBe(1);

    // Stream the full reply, then end the stream and flip the session to idle while history rotates.
    await act(async () => {
      hub.push({ type: "delta", machine_id: MID, session_id: SID, text: "Streamed final answer." });
    });
    await settle(150);
    expect(host.textContent).toContain("Streamed final answer.");

    rotated = true;
    const current = store.getSession(MID, SID)!;
    await act(async () => {
      hub.push({ type: "delta", machine_id: MID, session_id: SID, text: "" });
      hub.push({ type: "sessions", machine_id: MID, sessions: [{ ...current, state: "idle", status: "done", view: { phase: "done", reason: { kind: "seen" }, rank: 40 } }] });
    });
    await settle(250);

    // Streamed preview stays on screen; no premature confirming reread or No response returned flash.
    expect(host.textContent).toContain("Streamed final answer.");
    expect(noReply()).toBe(false);
    expect(retryButton()).toBeUndefined();
    expect(fullPageCalls).toBe(1);

    // Even if a history rotation push arrives before the persisted reply, the preview survives until the reply lands.
    await act(async () => {
      hub.push({ type: "items", machine_id: MID, session_id: SID, history: "h2", items: [thinking], from_seq: 10, to_seq: 11 });
    });
    await settle(150);
    expect(host.textContent).toContain("Streamed final answer.");
    expect(noReply()).toBe(false);

    const persisted: Item = { id: "a#12", seq: 12, role: "assistant", kind: "text", text: "Streamed final answer.", ts: "2026-01-02T03:00:03Z" };
    await act(async () => {
      hub.push({ type: "items", machine_id: MID, session_id: SID, history: "h2", items: [persisted], from_seq: 11, to_seq: 12 });
    });
    await settle(150);
    expect(host.textContent).toContain("Streamed final answer.");
    expect(noReply()).toBe(false);
    expect(retryButton()).toBeUndefined();
  });

  it("keeps empty-response suppressed on partial fallback and recovers once after_seq clears partial", async () => {
    hub = new SyncHub(makeCase({ state: "working", status: "working" }), "a");
    FakeSocket.hub = hub;
    let fullPageCalls = 0;
    let degraded = true;
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/items?") && url.includes("after_seq=")) {
        const body: ItemsPage = degraded
          ? { items: [], history: "h1", to_seq: 11, partial: true, fallback: true }
          : { items: [], history: "h1", to_seq: 11 };
        return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
      }
      if (url.includes("/items?") && url.includes("turns=")) {
        fullPageCalls++;
        if (fullPageCalls === 1) return hub.fetch(input, init);
        const body: ItemsPage = degraded
          ? { items: [question, thinking], history: "h2-old", has_more: false, to_seq: 11, partial: true, fallback: true }
          : { items: [question, thinking, inPlaceAnswer], history: "h1", has_more: false, to_seq: 11 };
        return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
      }
      return hub.fetch(input, init);
    });

    store.connect();
    await settle();
    root = createRoot(host);
    await act(async () => root.render(<ChatView mid={MID} sid={SID} />));
    await settle(100);
    await act(async () => { await vi.dynamicImportSettled(); });
    expect(fullPageCalls).toBe(1);

    // Transition to idle while hub degrades the confirming readPage to a partial fallback.
    const current = store.getSession(MID, SID)!;
    await act(async () => {
      hub.push({ type: "sessions", machine_id: MID, sessions: [{ ...current, state: "idle", status: "done", view: { phase: "done", reason: { kind: "seen" }, rank: 40 } }] });
    });
    await settle(100);
    await act(async () => { await vi.dynamicImportSettled(); });

    expect(fullPageCalls).toBe(2);
    expect(noReply()).toBe(false);
    expect(retryButton()).toBeUndefined();
    expect(host.querySelector('[data-testid="chat-not-live"]')).not.toBeNull();

    // Hub recovers: gap-fill after_seq=11 returns empty non-partial (cannot see same-seq update),
    // clearing partial -> ChatView forces one bounded full-page reread and recovers the in-place answer.
    degraded = false;
    await settle(2000);
    await act(async () => { await vi.dynamicImportSettled(); });

    expect(fullPageCalls).toBe(3);
    expect(host.textContent).toContain("All checks are green.");
    expect(noReply()).toBe(false);
    expect(retryButton()).toBeUndefined();
  });

  it("does not run an extra full-page reread on initial mount of an already-idle empty session", async () => {
    hub = new SyncHub(makeCase({ state: "idle", status: "idle" }), "a");
    FakeSocket.hub = hub;
    let fullPageCalls = 0;
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/items?") && url.includes("turns=")) fullPageCalls++;
      return hub.fetch(input, init);
    });

    store.connect();
    await settle();
    root = createRoot(host);
    await act(async () => root.render(<ChatView mid={MID} sid={SID} />));
    await settle(100);
    await act(async () => { await vi.dynamicImportSettled(); });

    expect(fullPageCalls).toBe(1);
    expect(noReply()).toBe(true);
    expect(retryButton()).toBeDefined();
  });

  it("keeps empty unconfirmed when the confirming reread fails with 502 or timeout instead of showing No response returned", async () => {
    for (const mode of ["502", "timeout"] as const) {
      await act(async () => root?.unmount());
      store.disconnect();
      store.reset();
      resetStalePullsForTests();
      localStorage.clear();
      setToken("tok");

      hub = new SyncHub(makeCase({ state: "working", status: "working" }), "a");
      FakeSocket.hub = hub;
      let fullPageCalls = 0;
      let failRereads = true;
      vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
        if (url.includes("/items?") && url.includes("turns=")) {
          fullPageCalls++;
          if (fullPageCalls >= 2 && failRereads) {
            if (mode === "502") {
              return new Response(JSON.stringify({ code: "node_unreachable", error: "upstream 502" }), {
                status: 502,
                headers: { "Content-Type": "application/json" },
              });
            }
            throw new TypeError("Failed to fetch");
          }
        }
        return hub.fetch(input, init);
      });

      store.connect();
      await settle();
      root = createRoot(host);
      await act(async () => root.render(<ChatView mid={MID} sid={SID} />));
      await settle(100);
      await act(async () => { await vi.dynamicImportSettled(); });
      expect(fullPageCalls).toBe(1);

      const current = store.getSession(MID, SID)!;
      await act(async () => {
        hub.push({ type: "sessions", machine_id: MID, sessions: [{ ...current, state: "idle", status: "done", view: { phase: "done", reason: { kind: "seen" }, rank: 40 } }] });
      });
      await settle(1500);
      await act(async () => { await vi.dynamicImportSettled(); });

      expect(fullPageCalls).toBeGreaterThanOrEqual(2);
      expect(noReply()).toBe(false);
      expect(retryButton()).toBeUndefined();

      // Advance further while reads still fail: empty fallback stays suppressed without storm-retrying.
      const callsWhileFailing = fullPageCalls;
      await settle(3000);
      expect(noReply()).toBe(false);
      expect(retryButton()).toBeUndefined();
      expect(fullPageCalls).toBe(callsWhileFailing);

      // Once reads recover and a fresh authoritative page lands (e.g. on reconnect), No response returned appears normally.
      failRereads = false;
      hub.truth.state = "idle";
      await act(async () => {
        hub.drop();
        hub.accepting = true;
      });
      await settle(3000);
      await act(async () => { await vi.dynamicImportSettled(); });
      expect(noReply()).toBe(true);
      expect(retryButton()).toBeDefined();
    }
  });
});

describe("ChatView catches up when the main chat's live delivery goes quiet", () => {
  const answer: Item = { ...inPlaceAnswer, seq: 12, ts: "2026-01-02T03:00:03Z" };
  const followUp: Item = { id: "u#13", seq: 13, role: "user", kind: "text", text: "Check the next run", ts: "2026-01-02T03:00:04Z" };
  const sent = "Check today's run";
  const narratedWork = (seq: number): Item[] => [
    { ...answer, id: "p#narration", seq, text: "I will check the last file." },
    { id: "p#tool", seq: seq + 1, role: "assistant", kind: "tool_use", tool_name: "Read", tool_use_id: "read-log" },
  ];
  const foldedWork: Item = { id: "work", seq: 14, role: "assistant", kind: "fold", fold: { items: 1, tools: 1, thoughts: 0, through_seq: 14 } };

  async function mountMain(state: "idle" | "working", initial: Item[]) {
    const main = makeCase({ state, assistant: true }, initial);
    main.chat.assistant = true;
    hub = new SyncHub(main, "a");
    FakeSocket.hub = hub;
    // Only explicit test pushes carry conversation events, even if send feedback asks for a replay.
    hub.fromPage = (_socket, raw) => {
      const { type, id } = JSON.parse(raw);
      if (type === "ping") hub.push({ type: "pong", id });
    };
    let page = initial;
    const newestReads: number[] = [];
    const afterReads: number[] = [];
    const json = (data: unknown) => new Response(JSON.stringify(data), { headers: { "Content-Type": "application/json" } });
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(input instanceof Request ? input.url : String(input), window.location.href);
      if (url.pathname.endsWith("/api/v1/assistant")) return json({ machine_id: MID, main: SID, conversations: [] });
      if (url.pathname.endsWith(`/sessions/${MID}/${SID}/items`)) {
        if (url.searchParams.has("after_seq")) afterReads.push(Date.now());
        if (url.searchParams.has("turns") && !url.searchParams.has("before_seq")) {
          newestReads.push(Date.now());
          return json({ history: "h1", items: page, to_seq: page.at(-1)?.seq ?? 0, has_more: false });
        }
      }
      return hub.fetch(input, init);
    });
    await act(async () => {
      store.connect();
      await store.refreshAssistant();
    });
    await settle();
    root = createRoot(host);
    await act(async () => root.render(<ChatView mid={MID} sid={SID} assistant mainCache={{ scope: "catch-up-test" }} />));
    await settle(100);
    await act(async () => { await vi.dynamicImportSettled(); });
    expect(newestReads).toHaveLength(1);
    return { newestReads, afterReads, setPage: (items: Item[]) => { page = items; } };
  }

  async function acceptSend(body?: { waits_on_computer?: boolean; queued?: boolean }, beforeReply?: () => Promise<void>) {
    hub.expectSend("send", sent);
    const box = host.querySelector<HTMLTextAreaElement>("[data-chat-dock] textarea")!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box, sent);
      box.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-composer.send")}"]`)!.click());
    await settle();
    expect(hub.inFlight("messages", "send")).toBe(true);
    await beforeReply?.();
    await act(async () => hub.reply({ device: hub.device, write: "send", status: 200, body }));
    await settle();
    await act(async () => { await vi.dynamicImportSettled(); });
    return { ...followUp, text: sent, ts: new Date().toISOString(), client_msg_id: "send" };
  }

  it("keeps catching up through work and narration before the final reply", async () => {
    const prefix = [question, thinking];
    const { newestReads, afterReads, setPage } = await mountMain("working", prefix);
    expect(host.textContent).toContain(question.text);
    expect(noReply()).toBe(false);

    const row = store.getSession(MID, SID)!;
    await act(async () => {
      hub.apply({ session: { state: "idle" } });
      hub.push({ type: "sessions", machine_id: MID, sessions: [{ ...row, status: "idle", state: "idle" }] });
    });
    await settle(100);
    await settle(1050);
    await act(async () => { await vi.dynamicImportSettled(); });
    expect(newestReads).toHaveLength(2);
    expect(noReply()).toBe(true);

    const moreWork: Item = { ...thinking, id: "p#more", seq: 12, text: "Inspecting the remaining logs..." };
    setPage([...prefix, moreWork]);
    await settle(2100); // The first catch-up finds more work for the same turn.
    expect(newestReads).toHaveLength(3);
    expect(noReply()).toBe(true);
    const work = [...prefix, moreWork, ...narratedWork(13)];
    setPage(work);
    await settle(4200);
    expect(newestReads).toHaveLength(4);
    expect(host.textContent).not.toContain(answer.text);

    const laterReply: Item = { ...answer, id: "a#14", seq: 17, text: "The next run passed too.", ts: followUp.ts };
    setPage([...work, { ...answer, seq: 15 }, { ...followUp, seq: 16 }, laterReply]);
    await settle(8200);
    expect(host.textContent).toContain(answer.text);
    expect(host.textContent).toContain(followUp.text);
    expect(noReply()).toBe(false);
    expect(newestReads).toHaveLength(5);
    await settle(125_000);
    expect(newestReads).toHaveLength(5);
    expect(afterReads).toHaveLength(0);
  });

  it("starts catch-up when the confirming reread already contains narration before a tool call", async () => {
    const prefix = [question, thinking];
    const { newestReads, afterReads, setPage } = await mountMain("working", prefix);
    const row = store.getSession(MID, SID)!;
    const work = [...prefix, ...narratedWork(12)];
    setPage(work);
    await act(async () => {
      hub.apply({ session: { state: "idle" } });
      hub.push({ type: "sessions", machine_id: MID, sessions: [{ ...row, status: "idle", state: "idle" }] });
    });
    await settle(150);
    await act(async () => { await vi.dynamicImportSettled(); });
    expect(newestReads).toHaveLength(2);
    expect(noReply()).toBe(false);
    expect(host.textContent).not.toContain(answer.text);

    setPage([...work, { ...answer, seq: 14 }]);
    await settle(2300);
    expect(host.textContent).toContain(answer.text);
    expect(newestReads).toHaveLength(3);
    expect(afterReads).toHaveLength(0);
  });

  it("recovers the persisted echo after a send returns 200 without any live delivery", async () => {
    const prefix = [question, answer];
    const { newestReads, afterReads, setPage } = await mountMain("idle", prefix);
    const echo = await acceptSend();
    expect(host.querySelector('[data-user-bubble][data-items="u#13"]')).toBeNull();
    expect(newestReads).toHaveLength(1);

    const reply: Item = { ...answer, id: "a#14", seq: 14, text: "Today's run passed.", ts: echo.ts };
    setPage([...prefix, hub.tie(echo), reply]);
    await settle(2100);
    expect(host.querySelector('[data-user-bubble][data-items="u#13"]')?.textContent).toContain(sent);
    expect(host.textContent).toContain(reply.text);
    expect(newestReads).toHaveLength(2);
    await settle(125_000);
    expect(newestReads).toHaveLength(2);
    expect(afterReads).toHaveLength(0);
  });

  it.each([
    { kind: "folded work", interjection: false, folded: true },
    { kind: "narration before a tool call", interjection: false, folded: false },
    { kind: "a queued interjection before narration and a tool call", interjection: true, folded: false },
    { kind: "a queued interjection followed only by folded work", interjection: true, folded: true },
  ])("keeps recovering when a send echoes into an idle session with $kind", async ({ interjection, folded }) => {
    const prefix = interjection ? [question, thinking] : [question, answer];
    const { newestReads, afterReads, setPage } = await mountMain("idle", prefix);
    const echo = await acceptSend();
    const work = [...prefix, hub.tie(interjection ? { ...echo, queued: true } : echo), ...(folded ? [foldedWork] : narratedWork(14))];
    setPage(work);
    await settle(2100);
    expect(store.getSession(MID, SID)?.state).toBe("idle");
    expect(host.querySelector('[data-user-bubble][data-items="u#13"]')?.textContent).toContain(sent);
    await settle(1100);
    await act(async () => { await vi.dynamicImportSettled(); });
    expect(noReply()).toBe(folded && !interjection);
    const beforeReply = newestReads.length;

    const reply: Item = { ...answer, id: "a#16", seq: 16, text: "Today's run passed after checking the logs.", ts: echo.ts };
    setPage([...work, reply]);
    await settle(2300);
    expect(host.textContent).toContain(reply.text);
    expect(noReply()).toBe(false);
    expect(newestReads).toHaveLength(beforeReply + 1);
    expect(afterReads).toHaveLength(0);
  });

  it("recovers the reply when another client's tag comes first in a merged queued echo", async () => {
    const prefix = [question, thinking];
    const { newestReads, afterReads, setPage } = await mountMain("idle", prefix);
    const echo = await acceptSend();
    const first: Item = { ...echo, id: "merged#0", text: "Check yesterday's run too", client_msg_id: "another-client", queued: true };
    const work = [...prefix, first, hub.tie({ ...echo, id: "merged#1", queued: true }), ...narratedWork(14)];
    setPage(work);
    await settle(2100);
    const merged = host.querySelector('[data-user-bubble][data-items="merged#0"]');
    expect(merged?.textContent).toContain(first.text);
    expect(merged?.textContent).toContain(sent);
    expect(newestReads).toHaveLength(2);

    const reply: Item = { ...answer, id: "a#16", seq: 16, text: "Both runs passed.", ts: echo.ts };
    setPage([...work, reply]);
    await settle(2300);
    expect(host.textContent).toContain(reply.text);
    await settle(125_000);
    expect(newestReads).toHaveLength(3);
    expect(afterReads).toHaveLength(0);
  });

  it("keeps a queued POST's tag through empty-response confirmation after a late non-queued echo", async () => {
    const prefix = [question, answer];
    const { newestReads, afterReads, setPage } = await mountMain("idle", prefix);
    const echo = await acceptSend({ queued: true });
    await settle(40_000);
    expect(host.querySelector('[data-user-bubble][data-items="u#13"]')).toBeNull();
    const beforeEcho = newestReads.length;

    const work = [...prefix, hub.tie(echo), foldedWork];
    setPage(work);
    await act(async () => hub.push({ type: "items", machine_id: MID, session_id: SID, history: "h1", items: [echo, foldedWork], from_seq: 12, to_seq: 14 }));
    await settle(100);
    expect(noReply()).toBe(false);
    await settle(1050);
    expect(store.getSession(MID, SID)?.state).toBe("idle");
    expect(host.querySelector('[data-user-bubble][data-items="u#13"]')?.textContent).toContain(sent);
    expect(noReply()).toBe(true);
    const beforeReply = newestReads.length;
    expect(beforeReply).toBe(beforeEcho + 1);

    const reply: Item = { ...answer, id: "a#15", seq: 15, text: "Today's run passed after the queued send.", ts: echo.ts };
    setPage([...work, reply]);
    await settle(2300);
    expect(host.textContent).toContain(reply.text);
    expect(noReply()).toBe(false);
    await settle(125_000);
    expect(newestReads).toHaveLength(beforeReply + 1);
    expect(afterReads).toHaveLength(0);
  });

  it("recovers the reply after a tagged echo arrives past the pending bubble's expiry", async () => {
    const prefix = [question, answer];
    const { newestReads, afterReads, setPage } = await mountMain("idle", prefix);
    const echo = await acceptSend();
    expect(host.textContent).toContain(sent);
    await settle(61_000);
    expect(host.textContent).not.toContain(sent);
    expect(newestReads).toHaveLength(6);

    const work = [...prefix, hub.tie(echo), ...narratedWork(14)];
    setPage(work);
    await settle(45_000); // The last echo read is roughly 105 seconds after acceptance.
    await act(async () => { await vi.dynamicImportSettled(); });
    expect(newestReads).toHaveLength(7);
    expect(store.getSession(MID, SID)?.state).toBe("idle");
    expect(host.querySelector('[data-user-bubble][data-items="u#13"]')?.textContent).toContain(sent);

    const reply: Item = { ...answer, id: "a#16", seq: 16, text: "Today's run passed after checking the logs.", ts: echo.ts };
    expect(host.textContent).not.toContain(reply.text);
    setPage([...work, reply]);
    await settle(2300);
    expect(host.textContent).toContain(reply.text);
    expect(noReply()).toBe(false);
    await settle(125_000);
    expect(newestReads).toHaveLength(8);
    expect(afterReads).toHaveLength(0);
  });

  it.each(["visible", "hidden"] as const)("recovers a queued send whose enqueue and dequeue share one frame (%s queue strip)", async (strip) => {
    placements.hideQueue = strip === "hidden";
    const prefix = [question, answer];
    const { newestReads, afterReads, setPage } = await mountMain("idle", prefix);
    const echo = await acceptSend({ queued: true });
    const row = store.getSession(MID, SID)!;
    await act(async () => {
      for (const queued of [[sent], []]) {
        hub.apply({ session: { state: "working", queued } });
        hub.push({ type: "sessions", machine_id: MID, sessions: [{ ...row, status: "working", state: "working", queued }] });
      }
    });
    expect(store.getSession(MID, SID)?.queued ?? []).toHaveLength(0);
    expect(host.querySelector('[data-user-bubble][data-items="u#13"]')).toBeNull();
    expect(newestReads).toHaveLength(1);

    setPage([...prefix, hub.tie(echo)]);
    await settle(2300);
    expect(host.querySelector('[data-user-bubble][data-items="u#13"]')?.textContent).toContain(sent);
    expect(newestReads).toHaveLength(2);
    expect(afterReads).toHaveLength(0);
  });

  it.each(["queue before POST reply", "queue after POST reply", "computer wait", "hidden queue strip"] as const)("waits for dequeue before looking for an echo (%s)", async (acceptance) => {
    placements.hideQueue = acceptance === "hidden queue strip";
    const prefix = [question, answer];
    const { newestReads, setPage } = await mountMain("idle", prefix);
    const row = store.getSession(MID, SID)!;
    const queue = async (queued: string[]) => {
      await act(async () => {
        hub.apply({ session: { state: "working", queued } });
        hub.push({ type: "sessions", machine_id: MID, sessions: [{ ...row, status: "working", state: "working", queued }] });
      });
      await act(async () => { await vi.dynamicImportSettled(); });
      await settle();
    };
    const echo = await acceptSend(
      acceptance === "computer wait" ? { waits_on_computer: true } : placements.hideQueue ? { queued: true } : undefined,
      acceptance === "queue before POST reply" ? () => queue([sent]) : undefined,
    );
    if (acceptance === "computer wait") {
      await settle(2100);
      expect(newestReads).toHaveLength(1);
    }
    if (acceptance !== "queue before POST reply") await queue([sent]);
    if (placements.hideQueue) expect(host.querySelector("[data-queue-panel]")).toBeNull();
    await settle(8000);
    expect(newestReads).toHaveLength(1);

    setPage([...prefix, hub.tie(echo)]);
    await queue([]);
    await settle(2100);
    expect(host.querySelector('[data-user-bubble][data-items="u#13"]')?.textContent).toContain(sent);
    expect(newestReads).toHaveLength(2);
  });

  it("makes no extra reads when the accepted send and reply arrive over the socket", async () => {
    const { newestReads, afterReads } = await mountMain("idle", [question, answer]);
    const echo = await acceptSend();
    const reply: Item = { ...answer, id: "a#14", seq: 14, text: "Today's run passed.", ts: echo.ts };
    const row = store.getSession(MID, SID)!;
    await act(async () => {
      hub.push({ type: "sessions", machine_id: MID, sessions: [{ ...row, status: "working", state: "working" }] });
      hub.push({ type: "items", machine_id: MID, session_id: SID, history: "h1", items: [echo, reply], from_seq: 12, to_seq: 14 });
    });
    await settle(150);
    await act(async () => hub.push({ type: "sessions", machine_id: MID, sessions: [row] }));
    await settle(125_000);
    expect(host.querySelector('[data-user-bubble][data-items="u#13"]')?.textContent).toContain(sent);
    expect(host.textContent).toContain(reply.text);
    expect(noReply()).toBe(false);
    expect(newestReads).toHaveLength(1);
    expect(afterReads).toHaveLength(0);
  });
});
