// Narrow Core rows (`GET /api/v1/tasks` summaries, #38519) against the wide `/todos` row of the same task (#38999).
// Each case is one task as the manager projects it twice: the To-dos row with its Agents, view, supervision and home,
// and the summary `task/projection.Summary` makes of the same facts (phase, and why it works, idles or needs the owner).
// A narrow row whose Agents are not at hand must read the way the wide row reads: status, words, section, trays, badge.
import { describe, expect, it } from "vitest";
import type { TaskSummary } from "../features/tasks/types";
import { assistantEntries, type AssistantEntries } from "./assistant-entries";
import { partitionRunningDetails } from "./assistant-overview";
import type { FeedItem } from "./feed";
import { stateName, waitName } from "./state-labels";
import { enrichDomainTaskRows, taskSummaryToTodo, withLinkedAgents } from "./todo-domain-wire";
import { ownerNeeds, todoBucket, triage } from "./todo-triage";
import { todoLook } from "./todo-wait-reason";
import { dockAgents, isClosedForHistory, isSupersededFailedStart, makeSessionLookup, shownStatus, todoStatus, type SessionLookup, type Todo } from "./todos";
import type { Session } from "./types";
import { applyCompleteSessions, getState, putTodo, reset } from "./store";
import { taskHandoffs } from "../views/assistant/HandoffGroup";

const NOW = Date.parse("2026-12-23T10:00:00Z");
const at = (minutesAgo: number) => new Date(NOW - minutesAgo * 60_000).toISOString();
const MAIN = "conv_main";
const DIR = "conv_direction";

const session = (id: string, todo: string | undefined, over: Partial<Session> = {}): Session =>
  ({ machine_id: "mac", session_id: id, manager: "m1", title: id, cwd: "/work", status: "idle", state: "idle", updated_at: at(5),
    ...(todo ? { todo: { id: todo, title: todo } } : {}), ...over }) as Session;
const agent = (id: string) => ({ machine_id: "mac", session_id: id, linked_at: at(60) });
const wide = (id: string, over: Partial<Todo>): Todo =>
  ({ id, title: id, manager: "m1", created_at: at(120), updated_at: at(10), origin: DIR, item_type: "task", ...over }) as Todo;
const narrow = (id: string, over: Partial<TaskSummary>): TaskSummary =>
  ({ id, title: id, manager: "m1", created_at: at(120), updated_at: at(10), effective_direction_id: DIR, ...over }) as unknown as TaskSummary;

interface Case { name: string; full: Todo; summary: TaskSummary; sessions: Session[] }

const CASES: Case[] = [
  {
    name: "running",
    full: wide("t_run", { agents: [agent("s_run")], view: { phase: "working", section: "working", reason: "agent_running", rank: 0 } }),
    summary: narrow("t_run", { phase: "working", working: { reason: "running" } }),
    sessions: [session("s_run", "t_run", { state: "working", status: "working" })],
  },
  {
    name: "starting",
    full: wide("t_start", { agents: [agent("s_start")], view: { phase: "working", section: "working", reason: "starting", rank: 0, since: at(1) } }),
    summary: narrow("t_start", { phase: "working", working: { reason: "starting", since: at(1) } }),
    sessions: [session("s_start", "t_start", { state: "working", status: "starting", starting: true })],
  },
  {
    name: "queued",
    full: wide("t_queue", { agents: [], view: { phase: "todo", section: "todo", reason: "queued", rank: 0, since: at(3) } }),
    summary: narrow("t_queue", { phase: "idle", idle: { reason: "queued", since: at(3) } }),
    sessions: [],
  },
  {
    name: "background",
    full: wide("t_bg", { agents: [agent("s_bg")], view: { phase: "working", section: "working", reason: "background", rank: 0, since: at(4) } }),
    summary: narrow("t_bg", { phase: "working", working: { reason: "background", since: at(4) } }),
    sessions: [session("s_bg", "t_bg", { state: "working", status: "working", background_working: true })],
  },
  {
    name: "idle, stopped",
    full: wide("t_idle", { agents: [agent("s_idle")], seen_at: at(30), view: { phase: "todo", section: "todo", reason: "finished_seen", rank: 0, since: at(40) } }),
    summary: narrow("t_idle", { phase: "idle", idle: { reason: "stopped", since: at(40) } }),
    sessions: [session("s_idle", "t_idle")],
  },
  {
    name: "not started",
    full: wide("t_new", { agents: [], view: { phase: "todo", section: "todo", reason: "rest", rank: 0 } }),
    summary: narrow("t_new", { phase: "idle", idle: { reason: "not_started" } }),
    sessions: [],
  },
  {
    name: "done in the last day",
    full: wide("t_done", { agents: [agent("s_done")], done_at: at(30), view: { phase: "done", section: "done", reason: "completed", rank: 0 } }),
    summary: narrow("t_done", { phase: "done", done_at: at(30) }),
    sessions: [session("s_done", undefined)],
  },
  {
    name: "its supervisor reviewing the result",
    full: wide("t_rev", { agents: [agent("s_rev")], supervision: { supervisor: DIR, state: "pending_review" },
      view: { phase: "working", section: "working", reason: "persona_working", rank: 0 } }),
    summary: narrow("t_rev", { phase: "working", working: { reason: "reviewing", since: at(6) } }),
    sessions: [session("s_rev", "t_rev", { state: "unread" })],
  },
  {
    name: "its Agent asks, no detail read",
    full: wide("t_ask", { agents: [agent("s_ask")], view: { phase: "needs_you", section: "needs_you", reason: "agent_asks", rank: 0 } }),
    summary: narrow("t_ask", { phase: "needs_you", needs: { kind: "question", since: at(2) } }),
    sessions: [session("s_ask", "t_ask", { state: "needs_you", status: "blocked" })],
  },
  {
    name: "the owner's check, no detail read",
    full: wide("t_check", { agents: [agent("s_check")], supervision: { supervisor: DIR, state: "user_check" },
      view: { phase: "ready", section: "just_finished", reason: "verify", rank: 0 } }),
    summary: narrow("t_check", { phase: "pending_review" }),
    sessions: [session("s_check", "t_check")],
  },
  {
    name: "a failed start the owner retries",
    full: wide("t_fail", { agents: [], done_at: at(15), start_error: "The computer is offline",
      view: { phase: "needs_you", section: "needs_you", reason: "failed_start", rank: 0 } }),
    summary: narrow("t_fail", { phase: "needs_you", needs: { kind: "retry", since: at(15) }, done_at: at(15), failed_start_superseded: false }),
    sessions: [],
  },
  {
    name: "a failed start its supervisor handles",
    full: wide("t_sfail", { agents: [], done_at: at(15), start_error: "The computer is offline", supervision: { supervisor: DIR, state: "" },
      view: { phase: "working", section: "working", reason: "persona_working", rank: 0 } }),
    summary: narrow("t_sfail", { phase: "idle", idle: { reason: "start_failed", since: at(15) }, done_at: at(15), failed_start_superseded: false }),
    sessions: [],
  },
  {
    name: "put off to Someday",
    full: wide("t_someday", { agents: [], someday_until: at(-60 * 24 * 30), view: { phase: "someday", section: "someday", reason: "deferred", rank: 0 } }),
    summary: narrow("t_someday", { phase: "idle" }),
    sessions: [],
  },
  {
    name: "held by its supervisor, no Agent",
    full: wide("t_held", { agents: [], supervision: { supervisor: DIR, state: "parked" }, wait: { kind: "parked", reason: "Waits for the vendor" },
      view: { phase: "waiting", section: "waiting", reason: "parked", rank: 0 } }),
    summary: narrow("t_held", { phase: "waiting", wait: { kind: "parked", reason: "Waits for the vendor" } }),
    sessions: [],
  },
  {
    name: "handed out by the main conversation",
    full: wide("t_main", { origin: MAIN, agents: [agent("s_main")], view: { phase: "working", section: "working", reason: "agent_running", rank: 0 } }),
    summary: narrow("t_main", { phase: "working", working: { reason: "running" }, effective_direction_id: undefined }),
    sessions: [session("s_main", "t_main", { state: "working", status: "working" })],
  },
  {
    name: "done, handed out by the main conversation",
    full: wide("t_main_done", { origin: MAIN, agents: [agent("s_main_done")], done_at: at(30), view: { phase: "done", section: "done", reason: "completed", rank: 0 } }),
    summary: narrow("t_main_done", { phase: "done", done_at: at(30), effective_direction_id: undefined }),
    sessions: [session("s_main_done", undefined)],
  },
];

const sessions = CASES.flatMap((c) => c.sessions);
const lookup = makeSessionLookup(sessions);
const fullRows = CASES.map((c) => c.full);
// the store's rows: the summaries as the backbone folds them, no detail read answered (the floor rows)
const thinRows = enrichDomainTaskRows(CASES.map((c) => c.summary), new Map());
const thin = (id: string) => thinRows.find((row) => row.id === id)!;
const full = (id: string) => fullRows.find((row) => row.id === id)!;
// the main conversation's feed names the tasks it handed out
const mainFeed: FeedItem[] = [
  { id: "f_main", conversation: MAIN, at: at(100), kind: "task", ref: "t_main" },
  { id: "f_main_done", conversation: MAIN, at: at(100), kind: "task", ref: "t_main_done" },
];

function reading(todo: Todo, rows: SessionLookup = lookup) {
  const status = todoStatus(todo, rows);
  return {
    shown: shownStatus(todo, status),
    label: todoLook(todo, status, undefined, undefined, NOW).label,
    section: triage(todo, rows, NOW).section,
    bucket: todoBucket(todo, rows, NOW),
  };
}

function placement(entries: AssistantEntries, id: string): string {
  const lists = ["needsYou", "verify", "running", "shelved", "parked", "review", "finished"] as const;
  return lists.filter((key) => (entries[key] as { kind: string; todo?: Todo }[]).some((item) => item.kind === "task" && item.todo?.id === id)).join("+") || "none";
}

function trays(rows: Todo[], conversation: string, feed: FeedItem[] = []) {
  return assistantEntries({ conversation, main: MAIN, todos: rows, sessions, interactions: [], plans: {}, feed, now: NOW });
}

describe("a narrow row whose Agents are not at hand reads as its To-dos row", () => {
  const same = CASES.filter((c) => c.name !== "done, handed out by the main conversation");
  it.each(same.map((c) => [c.name, c] as const))("%s", (_name, c) => {
    expect(reading(thin(c.full.id))).toEqual(reading(c.full));
  });

  it("names the six states the sidebar and the trays draw, none of them Not started", () => {
    expect(todoStatus(thin("t_run"), lookup)).toBe("working");
    expect(todoStatus(thin("t_start"), lookup)).toBe("working");
    expect(todoStatus(thin("t_queue"), lookup)).toBe("queued");
    expect(todoStatus(thin("t_bg"), lookup)).toBe("waiting");
    expect(todoStatus(thin("t_idle"), lookup)).toBe("follow_up");
    expect(todoStatus(thin("t_new"), lookup)).toBe("not_started");
  });

  it("files each row in the same tray of the main and the direction conversation", () => {
    for (const conversation of [MAIN, DIR]) {
      const feed = conversation === MAIN ? mainFeed : [];
      const wideTrays = trays(fullRows, conversation, feed);
      const narrowTrays = trays(thinRows, conversation, feed);
      for (const c of CASES) expect([conversation, c.name, placement(narrowTrays, c.full.id)]).toEqual([conversation, c.name, placement(wideTrays, c.full.id)]);
    }
  });

  it("keeps the main conversation's In progress drawer: running tasks at work, only the untouched one folded", () => {
    const partition = (rows: Todo[]) => {
      const entries = trays(rows, MAIN, mainFeed);
      const parts = partitionRunningDetails({ running: entries.running, shelved: entries.shelved, todos: rows, sessions, plans: {}, now: NOW });
      const ids = (items: readonly { kind: string; todo?: Todo }[]) => items.map((item) => item.todo?.id ?? "agent").sort();
      return { working: ids(parts.working), queued: ids(parts.queued.map((q) => q.item)), notStarted: ids(parts.notStarted) };
    };
    expect(partition(thinRows)).toEqual(partition(fullRows));
    expect(partition(thinRows).notStarted).toEqual(["t_new"]);
  });

  it("does not list a task's own Agent again beside its row", () => {
    expect(dockAgents(sessions, thinRows, MAIN, MAIN)).toEqual([]);
  });

  it("counts on the To-dos badge what the wide rows count", () => {
    expect([...ownerNeeds(thinRows, lookup, NOW)].sort()).toEqual([...ownerNeeds(fullRows, lookup, NOW)].sort());
  });
});

describe("what a summary cannot say", () => {
  it("names a pull request wait by its kind: the PR's checks are not on the summary", () => {
    const fullRow = wide("t_ci", { agents: [agent("s_ci")], pr_url: "https://example.com/o/r/pull/1",
      wait: { kind: "pr_merge", waiting_on: "o/r#1", reason: "Fix the layout", pr_blockers: ["checks_pending"] },
      view: { phase: "waiting", section: "waiting", reason: "pr_open", rank: 0 } });
    const row = taskSummaryToTodo(narrow("t_ci", { phase: "waiting", wait: { kind: "external", reason: "Fix the layout" } }));
    const ciLookup = makeSessionLookup([session("s_ci", "t_ci")]);
    expect(reading(row, ciLookup).section).toBe(reading(fullRow, ciLookup).section);
    expect(todoStatus(row, ciLookup)).toBe("waiting");
    expect(reading(row, ciLookup).label).toBe(waitName("external_event"));
  });

  it("reads finished work unseen only when seen_at says so", () => {
    const finished = (seen?: string) =>
      taskSummaryToTodo(narrow("t_unseen", { phase: "idle", idle: { reason: "finished", since: at(20) }, ...(seen ? { seen_at: seen } : {}) } as Partial<TaskSummary>));
    expect(todoStatus(finished(), lookup)).toBe("follow_up");
    expect(todoStatus(finished(at(60)), lookup)).toBe("unread");
    expect(todoStatus(finished(at(10)), lookup)).toBe("follow_up");
  });

  it("draws finished work new as the To-dos row does: until seen_at says the owner looked after it finished", () => {
    const fresh = (rows: Todo[]) => trays(rows, DIR).finished.find((item) => item.todo.id === "t_done")?.fresh;
    expect(fresh(thinRows)).toBe(fresh(fullRows));
    expect(fresh([{ ...thin("t_done"), seen_at: at(10) }])).toBe(false);
    expect(fresh([{ ...thin("t_done"), seen_at: at(60) }])).toBe(true);
    expect(fresh([{ ...full("t_done"), seen_at: at(10) }])).toBe(false);
  });
});

describe("failed starts on a narrow row", () => {
  it("reads failed_start_superseded false as a failed start, open for the owner to retry", () => {
    const row = thin("t_fail");
    expect(todoStatus(row, lookup)).toBe("failed");
    expect(isClosedForHistory(row)).toBe(false);
    expect(placement(trays(thinRows, DIR), "t_fail")).toBe("needsYou");
  });

  it("reads failed_start_superseded true as covered by a retry: closed, not failed and not Finished", () => {
    const row = taskSummaryToTodo(narrow("t_covered", { phase: "done", done_at: at(15), failed_start_superseded: true }));
    expect(isSupersededFailedStart(row)).toBe(true);
    expect(isClosedForHistory(row)).toBe(true);
    expect(todoStatus(row, lookup)).not.toBe("failed");
    expect(placement(trays([row], DIR), "t_covered")).toBe("none");
  });
});

describe("reasons this build does not know", () => {
  it("reads them by their phase, never as Not started", () => {
    const idle = taskSummaryToTodo(narrow("t_x", { phase: "idle", idle: { reason: "paused_by_owner" as never } }));
    const working = taskSummaryToTodo(narrow("t_y", { phase: "working", working: { reason: "thinking" as never } }));
    const phase = taskSummaryToTodo(narrow("t_z", { phase: "on_hold" as never }));
    expect(todoStatus(idle, lookup)).toBe("follow_up");
    expect(todoLook(idle, "follow_up").label).toBe(stateName("follow_up"));
    expect(todoStatus(working, lookup)).toBe("working");
    expect(todoStatus(phase, lookup)).toBe("follow_up");
  });
});

describe("Agents from the sessions' own task links", () => {
  const linked = withLinkedAgents(thinRows, sessions);
  const row = (id: string) => linked.find((todo) => todo.id === id)!;

  it("gives each narrow row the sessions that name it, and then it reads as its To-dos row", () => {
    expect(row("t_run").agents?.map((a) => a.session_id)).toEqual(["s_run"]);
    for (const c of CASES.filter((x) => x.name !== "done, handed out by the main conversation")) {
      expect([c.name, reading(row(c.full.id))]).toEqual([c.name, reading(c.full)]);
    }
  });

  it("reads finished work its Agent's owner has not opened as unseen, as the To-dos row does", () => {
    const fullRow = wide("t_unseen", { agents: [agent("s_unseen")], view: { phase: "ready", section: "just_finished", reason: "finished_unseen", rank: 0, since: at(20) } });
    const summary = narrow("t_unseen", { phase: "idle", idle: { reason: "finished", since: at(20) } });
    const rows = [session("s_unseen", "t_unseen", { state: "unread" })];
    const [narrowRow] = withLinkedAgents([taskSummaryToTodo(summary)], rows);
    const unseen = makeSessionLookup(rows);
    expect(todoStatus(narrowRow, unseen)).toBe("unread");
    expect(reading(narrowRow, unseen)).toEqual(reading(fullRow, unseen));
  });

  it("reads a Someday task with a stopped Agent as its To-dos row", () => {
    const fullRow = wide("t_later", { agents: [agent("s_later")], someday_until: at(-60 * 24 * 30), view: { phase: "someday", section: "someday", reason: "deferred", rank: 0 } });
    const rows = [session("s_later", "t_later")];
    const [narrowRow] = withLinkedAgents([taskSummaryToTodo(narrow("t_later", { phase: "idle" }))], rows);
    expect(reading(narrowRow, makeSessionLookup(rows))).toEqual(reading(fullRow, makeSessionLookup(rows)));
  });

  it("shows a running task's hand-off card at work, not starting", () => {
    const handoffs = taskHandoffs(row("t_run"), undefined, "started", {}, { loaded: true }, at(90));
    expect(handoffs.map((h) => `${h.mid}/${h.sid}`)).toEqual(["mac/s_run"]);
  });

  it("links no released Agent, no session of another manager and no deleted one", () => {
    const summary = taskSummaryToTodo(narrow("t_own", { phase: "working", working: { reason: "running" } }));
    const rows = [
      session("s_released", undefined, { completed_todo: { id: "t_own", title: "t_own" } }),
      session("s_other", "t_own", { manager: "m2" }),
      session("s_gone", "t_own", { deleted: true }),
      session("s_mine", "t_own", { manager: "m1" }),
    ];
    expect(withLinkedAgents([summary], rows)[0].agents?.map((a) => a.session_id)).toEqual(["s_mine"]);
  });

  it("leaves Agents a manager sent, rows with a view and To-dos rows alone", () => {
    const detail = { ...thin("t_ask"), agents: [agent("s_elsewhere")] };
    const rows = [detail, full("t_run"), { ...thin("t_new"), phase: undefined }];
    expect(withLinkedAgents(rows, [session("s_x", "t_ask"), session("s_y", "t_run"), session("s_z", "t_new")])).toBe(rows);
  });

  it("drops the Agents once no session names the task, and redoes a row copied with a spread", () => {
    const [once] = withLinkedAgents([thin("t_run")], [session("s_run", "t_run")]);
    const copy = { ...once, seen_at: at(1) };
    const [moved] = withLinkedAgents([copy], [session("s_run2", "t_run")]);
    expect(moved.agents?.map((a) => a.session_id)).toEqual(["s_run2"]);
    const [gone] = withLinkedAgents([moved], []);
    expect("agents" in gone).toBe(false);
    expect(todoStatus(gone, lookup)).toBe("working");
  });

  it("keeps the list and every row when the sessions are pushed again with the same links, 100 times", () => {
    let rows = linked;
    for (let i = 0; i < 100; i++) {
      const pushed = sessions.map((s) => ({ ...s, updated_at: at(-i) }));
      const next = withLinkedAgents(rows, pushed);
      expect(next).toBe(rows);
      rows = next;
    }
  });

  it("keeps the store's rows through 100 session pushes that change nothing of the links", () => {
    reset();
    for (const todo of thinRows) putTodo(todo, true);
    applyCompleteSessions(sessions);
    const before = getState().todos;
    expect(before.find((todo) => todo.id === "t_run")?.agents?.map((a) => a.session_id)).toEqual(["s_run"]);
    for (let i = 0; i < 100; i++) applyCompleteSessions(sessions.map((s) => ({ ...s, updated_at: at(-i - 1) })));
    expect(getState().todos).toBe(before);
    reset();
  });
});

describe("subtasks once the summary says whose they are (part_of, #39029)", () => {
  const goal = (over: Partial<Todo>) => wide("t_goal", { agents: [], view: { phase: "todo", section: "todo", reason: "rest", rank: 0 }, ...over });
  const piece = wide("t_piece", { part_of: "t_goal", agents: [agent("s_piece")], view: { phase: "working", section: "working", reason: "agent_running", rank: 0 } });
  const held = wide("t_held", { agents: [], supervision: { supervisor: DIR, state: "parked" },
    wait: { kind: "parked", reason: "Waits for the vendor" }, view: { phase: "waiting", section: "waiting", reason: "parked", rank: 0 } });
  const heldPiece = wide("t_held_piece", { part_of: "t_held", agents: [], view: { phase: "todo", section: "todo", reason: "rest", rank: 0 } });
  const fullRows = [goal({}), piece, held, heldPiece];
  const summaries = [
    narrow("t_goal", { phase: "idle", idle: { reason: "not_started" } }),
    narrow("t_piece", { phase: "working", working: { reason: "running" }, part_of: "t_goal" } as Partial<TaskSummary>),
    narrow("t_held", { phase: "waiting", wait: { kind: "parked", reason: "Waits for the vendor" } }),
    narrow("t_held_piece", { phase: "idle", idle: { reason: "not_started" }, part_of: "t_held" } as Partial<TaskSummary>),
  ];
  const rows = [session("s_piece", "t_piece", { state: "working", status: "working" })];
  const thinRows = withLinkedAgents(enrichDomainTaskRows(summaries, new Map()), rows);
  const entries = (todos: Todo[]) => assistantEntries({ conversation: DIR, main: MAIN, todos, sessions: rows, interactions: [], plans: {}, feed: [], now: NOW });

  it("files the goal, its working piece, the held task and its idle piece as the To-dos rows do", () => {
    const wideTrays = entries(fullRows);
    const narrowTrays = entries(thinRows);
    for (const id of ["t_goal", "t_piece", "t_held", "t_held_piece"]) expect([id, placement(narrowTrays, id)]).toEqual([id, placement(wideTrays, id)]);
    expect(placement(narrowTrays, "t_held_piece")).toBe("parked");
    expect([...narrowTrays.runningRoots]).toEqual([...wideTrays.runningRoots]);
  });
});
