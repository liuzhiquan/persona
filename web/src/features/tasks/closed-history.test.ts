import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../lib/api";
import { resetRoster, setRoster } from "../../lib/managers";
import { getState, reset, updateTodoCache } from "../../lib/store";
import { closedHistoryError, loadConversationHistoryPage, loadOlderClosed } from "./closed-history";

const api = vi.hoisted(() => vi.fn<(path: string, init?: RequestInit) => Promise<unknown>>());
vi.mock("../../lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../lib/api")>()),
  api,
}));

beforeEach(() => {
  reset();
  // The strict `/tasks?filter=closed` transport is capability-gated; advertise the contract for these tests.
  getState().features = ["tasks_contracts_v1"];
  api.mockReset();
});

afterEach(() => {
  reset();
  resetRoster();
});

describe("conversation-scoped history: Core /tasks filter (#34745)", () => {
  const conv = "conv_target";
  const summary = {
    id: "task_closed", title: "Closed Core task", phase: "done", manager: "work",
    updated_at: "2026-12-20T00:00:00Z", done_at: "2026-12-20T00:00:00Z",
  };
  const legacyRow = {
    id: "legacy_closed", title: "Closed legacy task", done_at: "2026-12-19T00:00:00Z",
    created_at: "2026-12-01T00:00:00Z", updated_at: "2026-12-19T00:00:00Z", manager: "work",
  };
  const rosterWith = (flag: boolean | undefined, online = true) => setRoster({
    default: "work",
    managers: [{ id: "work", name: "Work", online, tasks_contracts_v1: true, tasks_conversation_filter_v1: flag }],
  });

  it("reads the closed Core page with the conversation query, manager header and cursor", async () => {
    rosterWith(true);
    api.mockResolvedValueOnce({ tasks: [summary], next_cursor: "task-cursor-2" });

    const result = await loadConversationHistoryPage({ conversationId: conv, manager: "work", cursor: "task-cursor-1" });

    const [path, init] = api.mock.calls[0]!;
    const url = new URL(path, "http://hub");
    expect(url.pathname).toBe("/tasks");
    expect(url.searchParams.get("related_conversation_id")).toBe(conv);
    expect(url.searchParams.get("filter")).toBe("closed");
    expect(url.searchParams.get("cursor")).toBe("task-cursor-1");
    expect(new Headers(init?.headers).get("X-Persona-Manager")).toBe("work");
    expect(result).toMatchObject({ nextCursor: "task-cursor-2", hasMore: true });
    expect(result.rows.map((row) => row.id)).toEqual(["task_closed"]);
    expect(getState().todos.map((row) => row.id)).toContain("task_closed");
    expect(getState().olderClosedTodos.map((row) => row.id)).toContain("task_closed");
    expect(api).toHaveBeenCalledTimes(1);
  });

  it("keeps the exact legacy /todos read when the target manager lacks the capability", async () => {
    rosterWith(false);
    api.mockResolvedValueOnce({ todos: [legacyRow], has_more: true, next_cursor: "legacy-2" });

    const result = await loadConversationHistoryPage({ conversationId: conv, manager: "work" });

    const [path] = api.mock.calls[0]!;
    const url = new URL(path, "http://hub");
    expect(url.pathname).toBe("/todos");
    expect(url.searchParams.get("related_conversation_id")).toBe(conv);
    expect(url.searchParams.get("fields")).toBe("list");
    expect(url.searchParams.get("filter")).toBeNull();
    expect(result).toMatchObject({ nextCursor: "legacy-2", hasMore: true });
    expect(result.rows.map((row) => row.id)).toEqual(["legacy_closed"]);
  });

  it("uses the aggregate hello flag only while the roster row is unknown", async () => {
    resetRoster();
    getState().features = ["tasks_contracts_v1", "tasks_conversation_filter_v1"];
    api.mockResolvedValueOnce({ tasks: [], next_cursor: undefined });
    await loadConversationHistoryPage({ conversationId: conv, manager: "work" });
    expect(new URL(api.mock.calls[0]![0], "http://hub").pathname).toBe("/tasks");
  });

  it("makes one legacy retry on a stale capability 409, then pages with the legacy cursor", async () => {
    rosterWith(true);
    const refusal = new ApiError(409, "conversation filter unavailable", { code: "task_conversation_filter_unavailable" });
    api.mockRejectedValueOnce(refusal);
    api.mockResolvedValueOnce({ todos: [legacyRow], has_more: true, next_cursor: "legacy-2" });
    api.mockResolvedValueOnce({ todos: [], has_more: false });

    const first = await loadConversationHistoryPage({ conversationId: conv, manager: "work" });
    expect(first).toMatchObject({ nextCursor: "legacy-2", transport: "legacy" });
    const second = await loadConversationHistoryPage({
      conversationId: conv, manager: "work", cursor: first.nextCursor, transport: first.transport,
    });
    expect(second.transport).toBe("legacy");
    expect(api.mock.calls).toHaveLength(3);
    expect(new URL(api.mock.calls[0]![0], "http://hub").pathname).toBe("/tasks");
    expect(new URL(api.mock.calls[1]![0], "http://hub").pathname).toBe("/todos");
    expect(new URL(api.mock.calls[2]![0], "http://hub").pathname).toBe("/todos");
    expect(new URL(api.mock.calls[2]![0], "http://hub").searchParams.get("cursor")).toBe("legacy-2");
  });

  it("does not replay a later Core cursor against /todos after an error", async () => {
    rosterWith(true);
    const refusal = new ApiError(400, "invalid cursor", { code: "invalid_task_cursor" });
    api.mockRejectedValueOnce(refusal);
    await expect(loadConversationHistoryPage({ conversationId: conv, manager: "work", cursor: "task-cursor-1" }))
      .rejects.toBe(refusal);
    expect(api).toHaveBeenCalledTimes(1);
  });
});

describe("closed to-do history (strict /tasks domain)", () => {
  it("keeps each manager's error until that manager's page succeeds", async () => {
    updateTodoCache(() => ({ closedCursors: {
      a: { has_more: true, next_cursor: "a-1" },
      b: { has_more: true, next_cursor: "b-1" },
    } }));
    api.mockRejectedValueOnce(new Error("First manager unavailable"));
    api.mockRejectedValueOnce(new Error("Second manager unavailable"));
    api.mockResolvedValueOnce({ tasks: [], next_cursor: undefined });

    await loadOlderClosed();
    expect(closedHistoryError(getState(), "a")).toBe("First manager unavailable");
    expect(closedHistoryError(getState(), "b")).toBe("Second manager unavailable");

    await loadOlderClosed("b");
    expect(closedHistoryError(getState(), "a")).toBe("First manager unavailable");
    expect(closedHistoryError(getState(), "b")).toBeNull();
    // Every non-session page now reads the Core closed domain with the manager header and the same owner_rows
    // projection the backbone seeded the cursor from.
    const paths = api.mock.calls.map(([path]) => path);
    expect(paths.every((p) => p.startsWith("/tasks?filter=closed&"))).toBe(true);
    expect(paths.every((p) => p.includes("include=owner_rows"))).toBe(true);
    expect(api.mock.calls.map(([, init]) => new Headers(init?.headers).get("X-Persona-Manager"))).toEqual(["a", "b", "b"]);
  });

  it("associates a failure with the cursor reached after skipping an empty page", async () => {
    updateTodoCache(() => ({ closedCursors: { a: { has_more: true, next_cursor: "a-1" } } }));
    api.mockResolvedValueOnce({ tasks: [], next_cursor: "a-2" });
    api.mockRejectedValueOnce(new Error("Page unavailable"));

    await loadOlderClosed("a");

    expect(getState().closedCursors.a).toEqual({ has_more: true, next_cursor: "a-2" });
    expect(closedHistoryError(getState(), "a")).toBe("Page unavailable");
    expect(api.mock.calls[0][0]).toContain("filter=closed");
    expect(api.mock.calls[0][0]).toContain("cursor=a-1");
  });

  it("maps closed task summaries into the cache and advances the opaque cursor", async () => {
    updateTodoCache(() => ({ closedCursors: { a: { has_more: true, next_cursor: "a-1" } } }));
    api.mockResolvedValueOnce({
      tasks: [
        { id: "todo_done", title: "Done", phase: "done", updated_at: "2026-12-01T00:00:00Z", done_at: "2026-12-01T00:00:00Z" },
        { id: "todo_open", title: "Open", phase: "working", updated_at: "2026-12-02T00:00:00Z" },
      ],
      next_cursor: "a-2",
    });

    await loadOlderClosed("a");

    const ids = getState().todos.map((t) => t.id);
    expect(ids).toContain("todo_done");
    // Only closed rows join the history cache.
    expect(getState().olderClosedTodos.map((t) => t.id)).toContain("todo_done");
    expect(getState().olderClosedTodos.map((t) => t.id)).not.toContain("todo_open");
    expect(getState().closedCursors.a).toEqual({ has_more: true, next_cursor: "a-2" });
  });

  it("routes a legacy base64 cursor to /todos even when the strict contract is advertised", async () => {
    const legacyCursor = Buffer.from(JSON.stringify({ created_at: "2026-10-01T00:00:00Z", id: "todo_boundary" })).toString("base64url");
    updateTodoCache(() => ({ closedCursors: { assistant: { has_more: true, next_cursor: legacyCursor } } }));
    api.mockResolvedValueOnce({
      todos: [{ id: "todo_legacy_older", title: "Older", done_at: "2026-10-01T00:00:00Z", created_at: "2026-10-01T00:00:00Z", updated_at: "2026-10-01T00:00:00Z" }],
      has_more: false,
    });

    await loadOlderClosed("assistant");

    expect(api.mock.calls[0]![0]).toContain("/todos?");
    expect(api.mock.calls[0]![0]).toContain(`cursor=${legacyCursor}`);
    expect(api.mock.calls[0]![0]).not.toContain("/tasks");
    expect(getState().todos.map((t) => t.id)).toContain("todo_legacy_older");
  });
});
