// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, HubTimeoutError, setToken } from "./api";
import { isBackoffFailure, jitteredDelay, ListBackoff } from "./read-backoff";
import {
  refreshDirectionTree,
  resetDirectionTree,
} from "./direction-tree";
import {
  listSpaceConversations,
  resetSpaceConversationsBackoff,
  spaceConversationsBackoffError,
  spaceConversationsBackoffMs,
  startSpaceConversation,
} from "./tracks";
import { connect, getState, refreshAssistant, refreshTodos, reset } from "./store";

function makeStorage() {
  const map = new Map<string, string>();
  return {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => void map.set(k, v),
    removeItem: (k: string) => void map.delete(k),
  };
}

class FakeSocket {
  static OPEN = 1;
  static all: FakeSocket[] = [];
  readyState = 0;
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onclose: ((ev: { code: number }) => void) | null = null;
  constructor() { FakeSocket.all.push(this); }
  send() {}
  close() { this.readyState = 3; }
  open() { this.readyState = 1; this.onopen?.(); }
  push(msg: Record<string, unknown>) { this.onmessage?.({ data: JSON.stringify(msg) }); }
}

describe("read-backoff utilities", () => {
  it("computes equal-jitter delays within [0.5 * base, base]", () => {
    expect(jitteredDelay(0)).toBe(0);
    expect(jitteredDelay(-100)).toBe(0);
    expect(jitteredDelay(1000, () => 0)).toBe(500);
    expect(jitteredDelay(1000, () => 0.5)).toBe(750);
    expect(jitteredDelay(1000, () => 1)).toBe(1000);
  });

  it("classifies timeout, transient 5xx, network errors, and 429 as backoff failures only", () => {
    expect(isBackoffFailure(new HubTimeoutError())).toBe(true);
    expect(isBackoffFailure(new TypeError("Failed to fetch"))).toBe(true);
    expect(isBackoffFailure(new ApiError(503, "busy", {}, false))).toBe(true);
    expect(isBackoffFailure(new ApiError(429, "rate limited", {}, true))).toBe(true);
    expect(isBackoffFailure(new DOMException("aborted", "AbortError"))).toBe(false);
    expect(isBackoffFailure(new ApiError(404, "not found", {}, true))).toBe(false);
    expect(isBackoffFailure(new ApiError(500, "internal", {}, true))).toBe(false);
    expect(isBackoffFailure(new ApiError(503, "offline", { code: "assistant_offline" }, true))).toBe(false);
  });

  it("escalates exponentially with jitter, honors Retry-After, and resets on success", () => {
    let clock = 10_000;
    const backoff = new ListBackoff({
      baseMs: 2_000,
      maxMs: 16_000,
      now: () => clock,
      random: () => 1,
    });

    expect(backoff.recordFailure("/todos", new HubTimeoutError())).toBe(2_000);
    expect(backoff.remainingMs("/todos")).toBe(2_000);
    clock += 500;
    expect(backoff.remainingMs("/todos")).toBe(1_500);

    expect(backoff.recordFailure("/todos", new ApiError(503, "overload", {}, false))).toBe(4_000);
    expect(backoff.recordFailure("/todos", new ApiError(503, "overload", {}, false))).toBe(8_000);
    expect(backoff.recordFailure("/todos", new ApiError(503, "overload", {}, false))).toBe(16_000);
    expect(backoff.recordFailure("/todos", new ApiError(503, "overload", {}, false))).toBe(16_000);

    // Retry-After larger than jittered delay is respected (capped at maxMs).
    const backoffSmall = new ListBackoff({ baseMs: 1_000, maxMs: 30_000, now: () => clock, random: () => 0 });
    expect(backoffSmall.recordFailure("/assistant", new ApiError(429, "slow down", {}, true, undefined, "/assistant", 7))).toBe(7_000);

    // Non-transient error does not increment streak.
    expect(backoff.recordFailure("/todos", new ApiError(404, "missing", {}, true))).toBe(0);
    expect(backoff.failureCount("/todos")).toBe(5);

    backoff.recordSuccess("/todos");
    expect(backoff.remainingMs("/todos")).toBe(0);
    expect(backoff.failureCount("/todos")).toBe(0);
  });
});

describe("list endpoint dedupe and backoff integration", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.stubGlobal("localStorage", makeStorage());
    setToken("token-backoff");
    reset();
    resetDirectionTree();
    resetSpaceConversationsBackoff();
  });

  afterEach(() => {
    reset();
    resetDirectionTree();
    resetSpaceConversationsBackoff();
    vi.useRealTimers();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("coalesces concurrent space conversation reads and resets backoff on write or force reload", async () => {
    let resolveFirst!: (r: Response) => void;
    const fetcher = vi.fn()
      .mockImplementationOnce(() => new Promise<Response>((r) => { resolveFirst = r; }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "busy" }), { status: 503 }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ session: { session_id: "s-new" } }), { status: 200 }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ machine_id: "m1", conversations: [{ session_id: "s-new" }] }), { status: 200 }));
    vi.stubGlobal("fetch", fetcher);

    // Concurrent calls for the same space share one in-flight fetch.
    const a = listSpaceConversations("health");
    const b = listSpaceConversations("health");
    expect(fetcher).toHaveBeenCalledTimes(1);
    resolveFirst(new Response(JSON.stringify({ machine_id: "m1", conversations: [{ session_id: "s1" }] }), { status: 200 }));
    const [ra, rb] = await Promise.all([a, b]);
    expect(ra.conversations?.[0]?.session_id).toBe("s1");
    expect(rb.conversations?.[0]?.session_id).toBe("s1");

    // Transient 503 records per-space backoff and retains retryable error text for cold page mounts.
    await expect(listSpaceConversations("health")).rejects.toBeInstanceOf(ApiError);
    expect(spaceConversationsBackoffMs("health")).toBeGreaterThan(0);
    expect(spaceConversationsBackoffError("health")).toBeTruthy();

    // Starting a new conversation in the space clears backoff and error immediately for post-write refresh.
    await startSpaceConversation("health", { message: "checkup" });
    expect(spaceConversationsBackoffMs("health")).toBe(0);
    expect(spaceConversationsBackoffError("health")).toBe("");
    const fresh = await listSpaceConversations("health");
    expect(fresh.conversations?.[0]?.session_id).toBe("s-new");
  });

  it("bypasses direction-tree backoff immediately when force is true after a write", async () => {
    vi.spyOn(Math, "random").mockReturnValue(1);
    const tree = { directions: [{ id: "main", name: "", secretary: true, counts: { working: 0, needs_you: 0, stuck: 0, review: 0, planned: 0 }, running: false, tasks: [] }] };
    const fetcher = vi.fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "busy" }), { status: 503 }))
      .mockResolvedValueOnce(new Response(JSON.stringify(tree), { status: 200 }));
    vi.stubGlobal("fetch", fetcher);

    expect(await refreshDirectionTree()).toBeNull();
    expect(fetcher).toHaveBeenCalledTimes(1);

    // Passive push is held in backoff.
    const passive = refreshDirectionTree();
    await vi.advanceTimersByTimeAsync(200);
    expect(fetcher).toHaveBeenCalledTimes(1);

    // Post-write forced refresh clears backoff and reads immediately without waiting out 2000ms.
    const forced = await refreshDirectionTree({ force: true });
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(forced?.directions).toHaveLength(1);
    expect((await passive)?.directions).toHaveLength(1);
  });

  it("defers missing-conversation assistant re-reads during backoff without coalescing into pre-push fetches", async () => {
    vi.spyOn(Math, "random").mockReturnValue(1);
    FakeSocket.all = [];
    vi.stubGlobal("WebSocket", FakeSocket);
    vi.stubGlobal("location", { protocol: "http:", host: "hub" });
    let assistantGets = 0;
    let failAssistant = false;
    let includeSecond = false;
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      const path = new URL(url, "http://hub").pathname;
      if (path.endsWith("/assistant")) {
        assistantGets++;
        if (failAssistant) {
          failAssistant = false;
          return new Response(JSON.stringify({ error: "busy" }), { status: 503 });
        }
        const conversations = includeSecond
          ? [{ session_id: "c1", title: "Main" }, { session_id: "c2", title: "New chat" }]
          : [{ session_id: "c1", title: "Main" }];
        return new Response(JSON.stringify({
          machine_id: "m1",
          main_session_id: "c1",
          conversations,
          sidebar: { unarchived_chat_count: conversations.length },
        }), { status: 200 });
      }
      return new Response("{}", { status: 200 });
    }));

    connect();
    const sock = FakeSocket.all.at(-1)!;
    sock.open();
    sock.push({ type: "hello", server_version: "v1", event_stream: "s1", event_seq: 1, features: [] });
    await vi.dynamicImportSettled();
    await vi.advanceTimersByTimeAsync(0);
    expect(getState().assistant?.conversations).toHaveLength(1);

    // Put /assistant into 2000ms backoff via a transient 503.
    failAssistant = true;
    await expect(refreshAssistant()).rejects.toBeInstanceOf(ApiError);
    const getsAfterFail = assistantGets;

    // A sidebar push reports a new conversation (#31841) while /assistant is in backoff.
    includeSecond = true;
    sock.push({ type: "assistant_settings", manager: "assistant", sidebar: { unarchived_chat_count: 2 } });
    await vi.advanceTimersByTimeAsync(1_500);
    expect(assistantGets).toBe(getsAfterFail);

    // Once backoff expires, the deferred missing-conversation read fires fresh and brings in c2.
    await vi.advanceTimersByTimeAsync(500);
    expect(assistantGets).toBe(getsAfterFail + 1);
    expect(getState().assistant?.conversations?.map((c) => c.session_id)).toEqual(["c1", "c2"]);
  });

  it("backs off direction-tree refresh loops after transient 503 failures and recovers cleanly", async () => {
    vi.spyOn(Math, "random").mockReturnValue(1);
    const tree = { directions: [{ id: "main", name: "", secretary: true, counts: { working: 0, needs_you: 0, stuck: 0, review: 0, planned: 0 }, running: false, tasks: [] }] };
    const fetcher = vi.fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "busy" }), { status: 503 }))
      .mockResolvedValueOnce(new Response(JSON.stringify(tree), { status: 200 }));
    vi.stubGlobal("fetch", fetcher);

    expect(await refreshDirectionTree()).toBeNull();
    expect(fetcher).toHaveBeenCalledTimes(1);

    // Multiple pushes during the 2000ms backoff window coalesce into a single deferred retry.
    const p1 = refreshDirectionTree();
    const p2 = refreshDirectionTree();
    await vi.advanceTimersByTimeAsync(1_500);
    expect(fetcher).toHaveBeenCalledTimes(1);

    await vi.advanceTimersByTimeAsync(500);
    const [r1, r2] = await Promise.all([p1, p2]);
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(r1?.directions).toHaveLength(1);
    expect(r2?.directions).toHaveLength(1);
  });

  it("escalates todo push retry gap after repeated 503s while invalidate bypasses backoff immediately", async () => {
    vi.spyOn(Math, "random").mockReturnValue(1);
    FakeSocket.all = [];
    vi.stubGlobal("WebSocket", FakeSocket);
    vi.stubGlobal("location", { protocol: "http:", host: "hub" });
    let failCount = 0;
    let todoGets = 0;
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      const path = new URL(url, "http://hub").pathname;
      if (path.endsWith("/todos/revision")) {
        const etag = 'W/"r-next"';
        return new Response(JSON.stringify({ revision: etag }), {
          status: 200,
          headers: { ETag: etag, "X-Persona-Todos-Revision": etag },
        });
      }
      if (path.endsWith("/todos")) {
        todoGets++;
        if (failCount > 0) {
          failCount--;
          return new Response(JSON.stringify({ error: "overloaded" }), { status: 503 });
        }
        return new Response(JSON.stringify({ todos: [{ id: "t1", title: "Ready", created_at: "", updated_at: "", spaces: [] }] }), {
          status: 200,
          headers: { ETag: 'W/"b1"', "X-Persona-Todos-Revision": 'W/"r1"' },
        });
      }
      return new Response("{}", { status: 200 });
    }));

    connect();
    const sock = FakeSocket.all.at(-1)!;
    sock.open();
    sock.push({ type: "hello", server_version: "v1", event_stream: "s1", event_seq: 1, features: ["todo_revision"] });
    await vi.dynamicImportSettled();
    await vi.advanceTimersByTimeAsync(0);
    const baseGets = todoGets;

    // 1st failure (503) -> 2s backoff; 2nd failure (503) -> 4s backoff.
    failCount = 2;
    sock.push({ type: "todos" });
    await vi.dynamicImportSettled();
    await vi.advanceTimersByTimeAsync(250);
    expect(todoGets).toBe(baseGets + 1);

    sock.push({ type: "todos" });
    await vi.advanceTimersByTimeAsync(2_250);
    expect(todoGets).toBe(baseGets + 2);

    // After 2nd consecutive 503, push retry waits > 2s (up to 4s) instead of hammering every 2s.
    sock.push({ type: "todos" });
    await vi.advanceTimersByTimeAsync(2_500);
    expect(todoGets).toBe(baseGets + 2);

    // Explicit invalidation (post-write refresh) bypasses backoff immediately.
    await refreshTodos({ invalidate: true });
    expect(todoGets).toBe(baseGets + 3);
    expect(getState().todosError).toBeNull();
  });
});
