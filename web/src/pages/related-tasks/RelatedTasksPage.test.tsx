// @vitest-environment jsdom
// A conversation's All tasks page (#32798): the trays' rows under the Tasks page's filters, the conversation it lists
// named in its header, and a way on to every task.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n, t } from "../../i18n";
import { loadPages } from "../../lib/lazy-page";
import { stateName } from "../../lib/state-labels";
import { getState, reset } from "../../lib/store";
import type { TaskSummary } from "../../lib/task-core-wire";
import { taskSummaryToTodo } from "../../lib/todo-domain-wire";
import type { Todo } from "../../lib/todos";
import type { Session } from "../../lib/types";
import { RelatedTasksPage, REREAD_AFTER_MS, REREAD_WITHIN_MS, withLive } from "./RelatedTasksPage";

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
/** The page with its re-read; `rows` must stay the same array across draws, as TodoLinkList's read result does. */
async function drawWith(rows: Todo[], reread: (signal: AbortSignal) => Promise<Todo[]>) {
  await act(async () => root.render(<RelatedTasksPage route={route} manager={manager} rows={rows} reread={reread} />));
}
const waitOut = () => act(async () => { await vi.advanceTimersByTimeAsync(REREAD_AFTER_MS); });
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
  vi.useRealTimers();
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

  it("moves a finished task to Done at once, keeps a row the store stops listing, and drops one the hub answered 404 for", async () => {
    const shipped = todo("shipped", "Ship the build", { view: working(0) });
    const listed = todo("listed", "Draft the email", { view: working(1) });
    const read = [shipped, listed];
    getState().todos = [summary("shipped", "Ship the build", "working"), summary("listed", "Draft the email", "working")];
    await draw(read);
    expect(titles()).toEqual(["shipped", "listed"]);

    // the store: shipped finished; listed missing, as when a later page or a manager's closed window failed to read
    getState().todos = [summary("shipped", "Ship the build", "done", { done_at: "2026-12-01T09:30:00Z" })];
    await draw(read);
    expect(titles()).toEqual(["listed"]);
    expect(filter("done").textContent).toBe(`${t("tasks-core.filter_done")}1`);

    // the hub answered 404 for it: gone, whatever the read said; nothing open is left, so the page turns to Done
    getState().todoGone = { listed: true };
    await draw(read);
    expect(titles()).toEqual(["shipped"]);
  });

  it("re-reads its list when the store's changes: a task the conversation starts joins, one the store failed to list stays, a deleted one leaves", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const shipped = todo("shipped", "Ship the build", { view: working(0) });
    const read = [shipped];
    let answer: Todo[] = [shipped];
    const reread = vi.fn(async () => answer);
    getState().todos = [summary("shipped", "Ship the build", "working")];
    await drawWith(read, reread);
    await waitOut();
    expect(reread).not.toHaveBeenCalled(); // the read that opened the page is current

    // the conversation starts a task: the store gets its summary, which names no conversation; the hub's read lists it
    const started = todo("started", "Write the notes", { view: working(1) });
    answer = [shipped, started];
    getState().todos = [summary("shipped", "Ship the build", "working"), summary("started", "Write the notes", "working")];
    await drawWith(read, reread);
    expect(titles()).toEqual(["shipped"]);
    await waitOut();
    expect(reread).toHaveBeenCalledTimes(1);
    expect(titles()).toEqual(["shipped", "started"]);

    // shipped finishes while the store's closed window fails to read: the store lists only started
    answer = [{ ...shipped, done_at: "2026-12-01T09:30:00Z", view: { phase: "done", section: "done", reason: "finished_unseen", rank: 0 } }, started];
    getState().todos = [summary("started", "Write the notes", "working")];
    await drawWith(read, reread);
    expect(titles()).toEqual(["shipped", "started"]);
    await waitOut();
    expect(titles()).toEqual(["started"]);
    expect(filter("done").textContent).toBe(`${t("tasks-core.filter_done")}1`);

    // started is deleted: the store drops it and the hub's read leaves it out
    answer = [answer[0]];
    getState().todos = [];
    await drawWith(read, reread);
    await waitOut();
    expect(filter("active").textContent).toBe(`${t("tasks-core.filter_active")}0`);
    expect(titles()).toEqual(["shipped"]);
  });

  it("still reads, within REREAD_WITHIN_MS, while the store's list changes every 300 ms for 10 s", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const shipped = todo("shipped", "Ship the build", { view: working(0) });
    const started = todo("started", "Write the notes", { view: working(1) });
    const read = [shipped];
    const reread = vi.fn(async () => [shipped, started]);
    getState().todos = [summary("shipped", "Ship the build", "working")];
    await drawWith(read, reread);
    let joinedAt = -1;
    for (let ms = 300; ms <= 10_000; ms += 300) {
      getState().todos = [summary("shipped", "Ship the build", "working", { updated_at: new Date(Date.UTC(2026, 11, 1, 9, 0, 0, ms)).toISOString() })];
      await drawWith(read, reread);
      await act(async () => { await vi.advanceTimersByTimeAsync(300); });
      if (joinedAt < 0 && titles().includes("started")) joinedAt = ms;
    }
    expect(reread).toHaveBeenCalled();
    expect(joinedAt).toBeGreaterThan(0);
    expect(joinedAt).toBeLessThanOrEqual(300 + REREAD_WITHIN_MS);
  });

  it("lets a slow read finish when the store changes meanwhile, shows its rows, then reads once more", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const shipped = todo("shipped", "Ship the build", { view: working(0) });
    const started = todo("started", "Write the notes", { view: working(1) });
    const third = todo("third", "Book the venue", { view: working(2) });
    const read = [shipped];
    let answer: Todo[] = [shipped, started];
    // each read answers what the hub had when it was asked, 3 s later
    const reread = vi.fn((signal: AbortSignal) => {
      void signal;
      const rows = answer;
      return new Promise<Todo[]>((resolve) => setTimeout(() => resolve(rows), 3_000));
    });
    getState().todos = [summary("shipped", "Ship the build", "working")];
    await drawWith(read, reread);
    getState().todos = [summary("shipped", "Ship the build", "working"), summary("started", "Write the notes", "working")];
    await drawWith(read, reread);
    await waitOut();
    expect(reread).toHaveBeenCalledTimes(1);

    // the store changes again while that read is out: it is not cancelled, and no second read starts yet
    answer = [shipped, started, third];
    getState().todos = [...getState().todos, summary("third", "Book the venue", "working")];
    await drawWith(read, reread);
    await act(async () => { await vi.advanceTimersByTimeAsync(1_000); });
    expect(reread).toHaveBeenCalledTimes(1);
    await act(async () => { await vi.advanceTimersByTimeAsync(2_000); });
    expect(titles()).toEqual(["shipped", "started"]);
    expect(reread.mock.calls[0][0].aborted).toBe(false);

    // then one more read for the change it missed
    await waitOut();
    expect(reread).toHaveBeenCalledTimes(2);
    await act(async () => { await vi.advanceTimersByTimeAsync(3_000); });
    expect(titles()).toEqual(["shipped", "started", "third"]);
  });

  it("sends one read at a time when the page shows again while a read it asked for is out", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const shipped = todo("shipped", "Ship the build", { view: working(0) });
    const read = [shipped];
    const reread = vi.fn((signal: AbortSignal) => {
      void signal;
      return new Promise<Todo[]>((resolve) => setTimeout(() => resolve([shipped]), 3_000));
    });
    getState().todos = [summary("shipped", "Ship the build", "working")];
    await drawWith(read, reread);
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => "hidden" });
    try {
      getState().todos = [];
      await drawWith(read, reread);
      await waitOut(); // hidden: waits for the page to show
      expect(reread).not.toHaveBeenCalled();
    } finally {
      delete (document as { visibilityState?: unknown }).visibilityState;
    }
    // visible again, and a change's timer fires before the page hears it is shown
    getState().todos = [summary("shipped", "Ship the build", "working")];
    await drawWith(read, reread);
    await waitOut();
    expect(reread).toHaveBeenCalledTimes(1);
    await act(async () => { document.dispatchEvent(new Event("visibilitychange")); });
    expect(reread).toHaveBeenCalledTimes(1);
  });

  it("keeps the rows shown when a re-read fails, and does not re-read while the page is hidden", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const shipped = todo("shipped", "Ship the build", { view: working(0) });
    const read = [shipped];
    const reread = vi.fn(async (): Promise<Todo[]> => { throw new Error("offline"); });
    getState().todos = [summary("shipped", "Ship the build", "working")];
    await drawWith(read, reread);
    getState().todos = [];
    await drawWith(read, reread);
    await waitOut();
    expect(reread).toHaveBeenCalledTimes(1);
    expect(titles()).toEqual(["shipped"]);

    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => "hidden" });
    try {
      getState().todos = [summary("shipped", "Ship the build", "working")];
      await drawWith(read, reread);
      await waitOut();
      expect(reread).toHaveBeenCalledTimes(1);
    } finally {
      delete (document as { visibilityState?: unknown }).visibilityState;
    }
    await act(async () => { document.dispatchEvent(new Event("visibilitychange")); });
    expect(reread).toHaveBeenCalledTimes(2);
    expect(titles()).toEqual(["shipped"]);
  });

  it("settles a failed start retried elsewhere and an answered ask from the summary before the re-read lands", async () => {
    const retried = todo("retried", "Deploy the dashboard", { start_error: "rpc: connection closed", done_at: "2026-12-01T02:00:00Z" });
    const asked = todo("asked", "Pick a font", {
      view: { phase: "needs_you", section: "needs_you", reason: "owner_decides", rank: 0 },
      ask: { verdict: "blocked", outcome: "decide", asked_at: at, summary: "Serif or sans?" },
    } as Partial<Todo>);
    const read = [retried, asked];
    getState().todos = [summary("retried", "Deploy the dashboard", "idle", { idle: { reason: "start_failed" } } as Partial<TaskSummary>),
      summary("asked", "Pick a font", "needs_you", { ask_pending: true })];
    await draw(read);
    expect(status("retried")).toBe("failed");
    const state = (id: string) => host.querySelector(`[data-conversation-task="${id}"] [data-task-status]`)?.textContent?.trim();
    expect(state("asked")).toBe(stateName("needs_you"));

    // retried from another client, and the ask answered: the summaries say working, no ask pending
    getState().todos = [summary("retried", "Deploy the dashboard", "working"), summary("asked", "Pick a font", "working")];
    await draw(read);
    expect(status("retried")).not.toBe("failed");
    expect(host.querySelector('[data-conversation-task="retried"]')!.textContent).not.toContain("rpc: connection closed");
    expect(state("asked")).not.toBe(stateName("needs_you"));
    expect(filter("needs_you").textContent).toBe(`${t("tasks-core.filter_needs_you")}0`);
  });

  it("keeps an ask while the summary files the task under Needs you, the owner's check included, and drops it once it does not", () => {
    // the label of a task waiting for the owner's check does not come from its ask, so this is the merge itself
    const ask = { verdict: "blocked", outcome: "decide", asked_at: at, summary: "Ship with the known issue?" } as Todo["ask"];
    const read = todo("check", "Check the release notes", { supervision: { supervisor: conversation, state: "user_check" }, ask } as Partial<Todo>);
    expect(withLive(read, summary("check", "Check the release notes", "pending_review")).ask).toEqual(ask);
    expect(withLive(read, summary("check", "Check the release notes", "needs_you")).ask).toEqual(ask);
    expect(withLive(read, summary("check", "Check the release notes", "working", { ask_pending: true })).ask).toEqual(ask);
    expect(withLive(read, summary("check", "Check the release notes", "working")).ask).toBeUndefined();
    // a To-dos copy (a Manager without Core Tasks) stands in whole
    expect(withLive(read, { ...read, ask: undefined })).toEqual({ ...read, ask: undefined });
  });
});
