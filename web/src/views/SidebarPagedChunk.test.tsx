// @vitest-environment jsdom
// The sidebar's paged list is a chunk of its own (views/agents/paged-list.ts): a reload keeps the last list until the
// chunk is in, however soon the hub answers, and a chunk that does not load leaves the complete list in its place.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Machine, Session } from "../lib/types";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;

class FakeSocket {
  static OPEN = 1;
  static last: FakeSocket;
  readyState = 1;
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  constructor() { FakeSocket.last = this; }
  send() {}
  close() { this.readyState = 3; }
}
const mac: Machine = { id: "mac", name: "MacBook", online: true };
const agent = (id: string, title: string): Session => ({ machine_id: "mac", session_id: id, title, cwd: "/src/app", status: "working", state: "working", updated_at: "2026-12-01T09:00:00Z", space_id: "w1", space_name: "app" });
const json = (body: unknown) => Promise.resolve(new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } }));

let host: HTMLDivElement, root: Root, chunk: { arrive: () => void; fail: () => void }, cleanUp: () => void;
const flush = async () => { for (let i = 0; i < 12; i++) await act(async () => { await Promise.resolve(); }); };
/** The chunk in, and the lists it reads and draws by itself. */
const settle = () => vi.waitFor(async () => {
  await act(async () => { await vi.dynamicImportSettled(); });
  await flush();
  expect(block().textContent).toContain("Fresh agent");
});
const block = () => host.querySelector<HTMLElement>("[data-sidebar-agents]")!;
const paged = () => host.querySelector("[data-paged-sessions]");

/** The sidebar of a reload, drawn before the hub answers; the paged list's chunk waits for the test. */
async function reload(kept: boolean) {
  vi.resetModules();
  const gate = new Promise<void>((arrive, reject) => { chunk = { arrive, fail: () => reject(new Error("no chunk")) }; });
  vi.doMock("./agents/PagedSessionList", async (original) => { await gate; return original(); });
  const { writeSidebarDerivedNav } = await import("../lib/labs");
  const snapshot = await import("../lib/agents-snapshot");
  const store = await import("../lib/store");
  const { Sidebar } = await import("./shell/navigation/Sidebar");
  writeSidebarDerivedNav(false);
  if (kept) {
    snapshot.keepAgentsSnapshot([mac], [agent("old", "Last time's agent")]);
    window.dispatchEvent(new Event("pagehide"));
    snapshot.resetAgentsSnapshot(); // a new page: it reads what the last one kept
  }
  cleanUp = () => { store.reset(); snapshot.resetAgentsSnapshot(); };
  act(() => root.render(<Sidebar route={{ name: "home" }} onSearch={() => {}} onNewAgent={() => {}} />));
  await flush();
  return async () => {
    vi.stubGlobal("fetch", vi.fn((input: string) => {
      const url = new URL(input, "http://hub.example.com");
      if (url.pathname.endsWith("/sessions")) return json(url.searchParams.has("counts")
        ? { total: 1, state: { working: 1 }, machine: { mac: 1 }, group: {}, project: {}, revision: "r1" }
        : { sessions: [agent("new", "Fresh agent")], remove: [], has_more: false, revision: "r1", total: 1 });
      if (url.pathname.endsWith("/pins")) return json({ sessions: [], spaces: [] });
      if (url.pathname.endsWith("/machines")) return json({ machines: [mac] });
      if (url.pathname.endsWith("/todos")) return json({ todos: [] });
      return json({});
    }));
    act(() => {
      store.connect();
      FakeSocket.last.onopen?.();
      FakeSocket.last.onmessage?.({ data: JSON.stringify({ type: "hello", features: ["sessions_list", "sessions_lookup", "sessions_todo", "sessions_agents_only"] }) });
    });
    await act(async () => { await store.refresh(); });
    await flush();
  };
}

beforeEach(() => {
  localStorage.clear();
  localStorage.setItem("persona.token", "token");
  localStorage.setItem("persona.agentGrouping", "machine");
  vi.stubGlobal("WebSocket", FakeSocket);
  vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>(() => {})));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  cleanUp();
  vi.doUnmock("./agents/PagedSessionList");
  vi.unstubAllGlobals();
});

it("keeps the last list until the chunk is in, then draws the paged one", async () => {
  const answer = await reload(true);
  expect(block().textContent).toContain("Last time's agent");
  await answer();
  expect(paged()).toBeNull();
  expect(block().textContent).toContain("Last time's agent"); // not an empty block, nor a loading line
  chunk.arrive();
  await settle();
  expect(paged()).not.toBeNull();
  expect(block().textContent).not.toContain("Last time's agent");
});

it("says it is loading while a first visit waits for the chunk", async () => {
  const { t } = await import("../i18n");
  const answer = await reload(false);
  await answer();
  expect(paged()).toBeNull();
  expect(block().textContent).toContain(t("sidebar.loading"));
  chunk.arrive();
  await settle();
  expect(paged()).not.toBeNull();
});

it("draws the complete list when the chunk does not load", async () => {
  const answer = await reload(true);
  await answer();
  chunk.fail();
  await settle();
  expect(paged()).toBeNull();
  expect(block().textContent).not.toContain("Last time's agent");
});
