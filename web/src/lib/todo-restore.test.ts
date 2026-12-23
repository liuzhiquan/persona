// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { getState } from "./store";
import { resetRestoredCache, restoreTodo, tellHubOfKeptRestores } from "./todo-restore";
import type { Todo } from "./todos";

const at = "2026-12-08T09:00:00Z";
const todo = (id: string, patch: Partial<Todo> = {}): Todo => ({ id, title: id, origin: "main", created_at: at, updated_at: at, ...patch });

describe("a restore from Shelved (#25810 D4)", () => {
  let puts: string[];
  /** PUT replies by path; the default is a successful empty task envelope. */
  let reply: (url: string, init?: RequestInit) => Response | Promise<Response>;
  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), {
    status, headers: { "Content-Type": "application/json" },
  });
  beforeEach(() => {
    localStorage.clear();
    resetRestoredCache();
    puts = [];
    reply = () => json({ task: {} });
    vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
      if (init?.method === "PUT") {
        puts.push(String(url));
        return reply(String(url), init);
      }
      return json({});
    }));
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    getState().features = [];
    getState().todos = [];
  });

  it("notifies a supporting hub once per distinct restore and keeps the latest time locally", async () => {
    getState().features = ["todo_view"];
    getState().todos = [todo("old")];
    const first = Date.parse(at);
    restoreTodo("old", first);
    restoreTodo("old", first); // Replaying the same restore must not notify the hub twice.
    restoreTodo("old", first + 1);
    await vi.waitFor(() => expect(puts).toHaveLength(2));
    expect(puts.every((url) => url.endsWith("/tasks/old/restored"))).toBe(true);
    expect(JSON.parse(localStorage.getItem("persona.todos.restored")!)).toHaveProperty("old", first + 1);
  });

  it("routes a personal-domain row to the module restore route", async () => {
    getState().features = ["todo_view"];
    getState().todos = [todo("p1", { item_type: "personal" })];
    restoreTodo("p1", Date.parse(at));
    await vi.waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0]).toContain("/modules/personal-todos/items/p1/restored");
    expect(puts[0]).not.toContain("/todos/");
    expect(puts[0]).not.toContain("/tasks/");
  });

  it("replays an AI restore once at /todos only after a proven pre-handler route 404", async () => {
    getState().features = ["todo_view"];
    getState().todos = [todo("old", { manager: "work" })];
    reply = (url) => url.includes("/tasks/")
      ? json({ code: "not_found", error: "Not Found" }, 404)
      : json({ todo: {} });
    restoreTodo("old", Date.parse(at));
    await vi.waitFor(() => expect(puts).toHaveLength(2));
    expect(puts[0]).toContain("/api/v1/tasks/old/restored");
    expect(puts[1]).toContain("/api/v1/todos/old/restored");
    // The owning manager selector is preserved across both attempts.
    const headers = vi.mocked(fetch).mock.calls.map(([, init]) => new Headers(init?.headers).get("X-Persona-Manager"));
    expect(headers).toEqual(["work", "work"]);
  });

  it("replays an AI restore once at /todos after the pre-dispatch tasks_contracts_unavailable 409 gate", async () => {
    getState().features = ["todo_view"];
    getState().todos = [todo("gate", { manager: "work" })];
    reply = (url) => url.includes("/tasks/")
      ? json({ code: "tasks_contracts_unavailable", error: "contracts unavailable" }, 409)
      : json({ todo: {} });
    restoreTodo("gate", Date.parse(at));
    await vi.waitFor(() => expect(puts).toHaveLength(2));
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(puts).toHaveLength(2);
    expect(puts[0]).toContain("/api/v1/tasks/gate/restored");
    expect(puts[1]).toContain("/api/v1/todos/gate/restored");
    const headers = vi.mocked(fetch).mock.calls.map(([, init]) => new Headers(init?.headers).get("X-Persona-Manager"));
    expect(headers).toEqual(["work", "work"]);
  });

  it.each([
    ["a business 404", 404, { code: "task_not_found", error: "task not found" }],
    ["a forbidden 403", 403, { code: "forbidden", error: "Forbidden" }],
    ["a conflict 409", 409, { code: "conflict", error: "conflict" }],
    ["another business 409", 409, { code: "todo_closed", error: "closed" }],
    ["a server error 500", 500, { code: "internal", error: "internal" }],
  ])("never replays the write after %s", async (_name, status, body) => {
    getState().features = ["todo_view"];
    const id = `refuse-${status}-${String(body && (body as { code?: string }).code)}`;
    getState().todos = [todo(id)];
    reply = () => json(body, status);
    restoreTodo(id, Date.parse(at));
    await vi.waitFor(() => expect(puts).toHaveLength(1));
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(puts[0]).toContain(`/tasks/${id}/restored`);
    expect(puts.some((url) => url.includes(`/todos/${id}/restored`))).toBe(false);
  });

  it.each([405, 501])("does not replay after a pre-handler-shaped %s refusal", async (status) => {
    getState().features = ["todo_view"];
    const id = `refuse-${status}`;
    getState().todos = [todo(id)];
    reply = () => new Response(status === 405 ? "Method Not Allowed" : "Not Implemented", { status });
    restoreTodo(id, Date.parse(at));
    await vi.waitFor(() => expect(puts).toHaveLength(1));
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(puts).toHaveLength(1);
    expect(puts[0]).toContain(`/tasks/${id}/restored`);
  });

  it("does not replay a timed-out request", async () => {
    getState().features = ["todo_view"];
    getState().todos = [todo("timeout")];
    reply = () => Promise.reject(new DOMException("The operation timed out.", "TimeoutError"));
    restoreTodo("timeout", Date.parse(at));
    await vi.waitFor(() => expect(puts).toHaveLength(1));
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(puts).toHaveLength(1);
  });

  it("stays this browser's on a hub without restores", async () => {
    getState().features = ["todos"];
    restoreTodo("old");
    await Promise.resolve();
    expect(puts).toEqual([]);
    expect(JSON.parse(localStorage.getItem("persona.todos.restored")!)).toHaveProperty("old");
  });

  it("tells the hub of the restores kept before, unless it has a later one or the to-do closed", async () => {
    const now = Date.now();
    localStorage.setItem("persona.todos.restored", JSON.stringify({ kept: now - 1000, known: now - 1000, closed: now - 1000 }));
    resetRestoredCache();
    getState().features = ["todo_view"];
    getState().todos = [todo("kept"), todo("known", { restored_at: new Date(now).toISOString() }), todo("closed", { done_at: at })];
    tellHubOfKeptRestores();
    tellHubOfKeptRestores();
    await vi.waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0]).toMatch(/\/tasks\/kept\/restored$/);
  });
});
