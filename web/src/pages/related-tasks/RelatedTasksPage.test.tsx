// @vitest-environment jsdom
// A conversation's All tasks page (#32798): the trays' rows under the Tasks page's filters, the conversation it lists
// named in its header, and a way on to every task.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { initI18n, t } from "../../i18n";
import { loadPages } from "../../lib/lazy-page";
import { getState, reset } from "../../lib/store";
import type { TaskSummary } from "../../lib/task-core-wire";
import { taskSummaryToTodo } from "../../lib/todo-domain-wire";
import type { Todo } from "../../lib/todos";
import type { Session } from "../../lib/types";
import { RelatedTasksPage } from "./RelatedTasksPage";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
beforeAll(() => loadPages(), 60_000);

const at = "2026-12-01T01:00:00Z";
const conversation = "side-chat";
const manager = "work";
const route = { name: "tasks" as const, conversation, manager };
const todo = (id: string, title: string, extra: Partial<Todo> = {}): Todo => ({ id, title, created_at: at, updated_at: at, origin: conversation, manager, ...extra });
const decide = todo("ask", "Pick the cache", { view: { phase: "needs_you", section: "needs_you", reason: "owner_decides", rank: 0 } });
const going = todo("going", "Fix the widget", { updated_at: "2026-12-01T03:00:00Z" });
const done = todo("done", "Align the buttons", { done_at: "2026-12-01T02:00:00Z" });

let host: HTMLDivElement;
let root: Root;

async function draw(rows: Todo[]) {
  await act(async () => root.render(<RelatedTasksPage route={route} manager={manager} rows={rows} />));
}
const titles = () => [...host.querySelectorAll("[data-conversation-task]")].map((row) => row.getAttribute("data-conversation-task"));
const filter = (id: string) => host.querySelector<HTMLButtonElement>(`[data-filter="${id}"]`)!;

beforeEach(async () => {
  await initI18n("en");
  reset();
  history.replaceState(null, "", "/tasks?conversation=side-chat&manager=work");
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

describe("a conversation's All tasks page (#32798)", () => {
  it("counts the conversation's tasks under the Tasks page's filters and opens on its open work, Needs you first", async () => {
    await draw([going, done, decide]);
    expect(filter("active").getAttribute("aria-checked")).toBe("true");
    expect(filter("active").textContent).toBe(`${t("tasks-core.filter_active")}2`);
    expect(filter("needs_you").textContent).toBe(`${t("tasks-core.filter_needs_you")}1`);
    expect(filter("done").textContent).toBe(`${t("tasks-core.filter_done")}1`);
    expect(titles()).toEqual(["ask", "going"]);
    // each row is the trays' row: its mark, its title and its state in their own columns
    const row = host.querySelector('[data-conversation-task="going"]')!;
    expect(row.querySelector("[data-task-mark]")).not.toBeNull();
    expect(row.querySelector("[data-task-status]")?.textContent?.trim()).not.toBe("");

    await act(async () => filter("needs_you").click());
    expect(titles()).toEqual(["ask"]);
    await act(async () => filter("done").click());
    expect(titles()).toEqual(["done"]);
  });

  it("lists open work in the hub's order: its sections first, then its rank, whatever moved last", async () => {
    const finished = todo("finished", "Write the release notes", { updated_at: "2026-12-01T05:00:00Z", view: { phase: "working", section: "just_finished", reason: "finished_unseen", rank: 0 } });
    const second = todo("second", "Run the tests", { updated_at: "2026-12-01T04:00:00Z", view: { phase: "working", section: "working", reason: "agent_running", rank: 1 } });
    const first = todo("first", "Fix the crash", { view: { phase: "working", section: "working", reason: "agent_running", rank: 0 } });
    await draw([finished, second, first, decide]);
    expect(titles()).toEqual(["ask", "first", "second", "finished"]);
  });

  it("opens on Done when everything the conversation started is done, and says when a filter is empty", async () => {
    await draw([done]);
    expect(filter("done").getAttribute("aria-checked")).toBe("true");
    expect(titles()).toEqual(["done"]);
    await act(async () => filter("needs_you").click());
    expect(titles()).toEqual([]);
    expect(host.textContent).toContain(t("tasks-core.empty_needs_you_title"));
  });

  it("opens a row's task in this conversation's address, and All tasks on the Tasks page", async () => {
    await draw([going]);
    await act(async () => host.querySelector<HTMLButtonElement>('[data-conversation-task="going"]')!.click());
    expect(location.pathname + location.search).toBe("/tasks/going?conversation=side-chat&manager=work");
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="conversation-tasks-all"]')!.click());
    expect(location.pathname + location.search).toBe("/tasks?manager=work");
  });

  it("names the conversation in the header, linked back to it, and leaves the name out while no list has it", async () => {
    await draw([going]);
    expect(host.querySelector("h1")?.textContent).toBe(t("sidepanel.conversation_tasks"));
    expect(host.querySelector("[data-conversation-link]")).toBeNull();

    const row = { machine_id: "computer", session_id: conversation, title: "Plan the trip", assistant: true, manager } as unknown as Session;
    getState().assistant = { machine_id: "computer", conversations: [row] };
    await act(async () => root.render(<RelatedTasksPage route={{ ...route }} manager={manager} rows={[going]} />));
    const link = host.querySelector<HTMLAnchorElement>("[data-conversation-link]");
    expect(link?.textContent).toBe("Plan the trip");
    expect(link?.getAttribute("href")).toBe("/persona/side-chat?manager=work");
  });

  it("keeps up with the store: a live copy replaces its read row, and a task the conversation starts later joins", async () => {
    getState().todos = [
      { ...going, done_at: "2026-12-01T04:00:00Z" }, todo("later", "Write the notes"),
      todo("filed", "File the receipts", { origin: "another-chat", conversation_id: conversation }),
      todo("unrelated", "Plan the trip", { origin: "another-chat" }),
    ];
    await draw([going]);
    expect(titles()).toEqual(["later", "filed"]);
    expect(filter("done").textContent).toBe(`${t("tasks-core.filter_done")}1`);
  });

  it("draws a Manager without Core Tasks the same page, read only, with its rows and All tasks on its To-dos address", async () => {
    const legacy = { name: "todos" as const, view: "list" as const, conversation, manager };
    history.replaceState(null, "", "/todos?view=list&conversation=side-chat&manager=work");
    await act(async () => root.render(<RelatedTasksPage route={legacy} manager={manager} rows={[going, done]} />));
    expect(host.textContent).toContain(t("todos-split.legacy_readonly"));
    expect(titles()).toEqual(["going"]);
    await act(async () => host.querySelector<HTMLButtonElement>('[data-conversation-task="going"]')!.click());
    expect(location.pathname + location.search).toBe("/todos?view=list&id=going&conversation=side-chat&manager=work");
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="conversation-tasks-all"]')!.click());
    expect(location.pathname + location.search).toBe("/todos?manager=work");
  });

  it("keeps a live task out of an address scoped to one direction when it is in another", async () => {
    getState().todos = [todo("here", "Write the notes", { direction_id: "release" }), todo("elsewhere", "Plan the trip", { direction_id: "travel" })];
    await act(async () => root.render(<RelatedTasksPage route={{ ...route, direction: "release" }} manager={manager} rows={[]} />));
    expect(titles()).toEqual(["here"]);
    expect(host.textContent).not.toContain(t("todos-split.legacy_readonly"));
  });

  // A hub with Core Tasks builds the store's rows from the narrow GET /api/v1/tasks summaries: no view, agents,
  // supervision or origin. These are that real shape, through the store's own adapter.
  const summary = (id: string, title: string, phase: TaskSummary["phase"], extra: Partial<TaskSummary> = {}) =>
    taskSummaryToTodo({ id, manager, title, phase, updated_at: "2026-12-01T09:00:00Z", ...extra } as TaskSummary);
  const working = (rank: number) => ({ phase: "working" as const, section: "working" as const, reason: "agent_running" as const, rank });
  const status = (id: string) => host.querySelector(`[data-conversation-task="${id}"] [data-task-status]`)?.getAttribute("data-task-status");

  it("keeps a running task's read row when the store's copy is a narrow Core summary: its state, its progress line, its place", async () => {
    const progress = { kind: "progress", step: 1, steps: 3, text: "Run the checks", at };
    const first = todo("first", "Fix the crash", { view: working(0), supervision: { supervisor: conversation, progress } } as Partial<Todo>);
    const second = todo("second", "Run the tests", { updated_at: "2026-12-01T04:00:00Z", view: working(1) });
    await draw([first, second]);
    const before = { order: titles(), first: status("first"), second: status("second") };
    expect(before).toEqual({ order: ["first", "second"], first: "working", second: "working" });

    // the store's copies are newer and narrow; the second one moved last, which would put it first by time alone
    getState().todos = [summary("first", "Fix the crash, retitled", "working", { updated_at: "2026-12-01T08:00:00Z" }), summary("second", "Run the tests", "working")];
    await draw([first, second]);
    expect({ order: titles(), first: status("first"), second: status("second") }).toEqual(before);
    const row = host.querySelector('[data-conversation-task="first"]')!;
    expect(row.textContent).toContain("Fix the crash, retitled");
    expect(row.textContent).toContain("Run the checks");
  });

  it("files Needs you as the Tasks page does: a task waiting for the owner's check and a quiet decision both count", async () => {
    const check = todo("check", "Check the release notes", { view: working(0) });
    const quiet = todo("quiet", "Pick a font", { quiet: true, view: { phase: "needs_you", section: "can_wait", reason: "owner_decides", rank: 0 } });
    getState().todos = [summary("check", "Check the release notes", "pending_review"), summary("quiet", "Pick a font", "needs_you", { quiet: true })];
    await draw([check, quiet]);
    expect(filter("needs_you").textContent).toBe(`${t("tasks-core.filter_needs_you")}2`);
    expect(filter("active").textContent).toBe(`${t("tasks-core.filter_active")}2`);
    await act(async () => filter("needs_you").click());
    expect(titles().sort()).toEqual(["check", "quiet"]);
  });

  it("moves a finished task to Done at once, drops a deleted one, and keeps a closed one the store's window lets go", async () => {
    const shipped = todo("shipped", "Ship the build", { view: working(0) });
    const dropped = todo("dropped", "Draft the email", { view: working(1) });
    const archived = todo("archived", "Close the sprint", { done_at: "2026-12-01T02:00:00Z", view: { phase: "done", section: "done", reason: "finished_unseen", rank: 0 } });
    const read = [shipped, dropped, archived];
    getState().todos = [summary("shipped", "Ship the build", "working"), summary("dropped", "Draft the email", "working"),
      summary("archived", "Close the sprint", "done", { done_at: "2026-12-01T02:00:00Z" })];
    await draw(read);
    expect(titles()).toEqual(["shipped", "dropped"]);

    // the store: shipped finished, dropped deleted (an open task the list no longer has), archived out of the closed window
    getState().todos = [summary("shipped", "Ship the build", "done", { done_at: "2026-12-01T09:30:00Z" })];
    await draw(read);
    expect(filter("active").textContent).toBe(`${t("tasks-core.filter_active")}0`);
    expect(filter("done").textContent).toBe(`${t("tasks-core.filter_done")}2`);
    // nothing open is left, so the page turns to Done by itself; the latest finished first
    expect(filter("done").getAttribute("aria-checked")).toBe("true");
    expect(titles()).toEqual(["shipped", "archived"]);

    // the hub answered 404 for it: gone, whatever the read said
    getState().todoGone = { archived: true };
    await draw(read);
    expect(titles()).toEqual(["shipped"]);
  });
});
