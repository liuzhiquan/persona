// End-to-end regression for the #38519 domain-backbone cutover: narrow `/tasks` summaries must be enriched with the
// rich projections the Needs-you / To-verify surfaces need, otherwise the decisions and user_check cards vanish from
// the main conversation tray, a direction conversation and the Overview.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { assistantEntries } from "./assistant-entries";
import { homeNeedsYouDecisions } from "./home-needs-you";
import { getState, putTodo, refreshTodos, reset } from "./store";
import { taskInConversation } from "./task-cards";
import { taskSummaryToTodo } from "./todo-domain-wire";
import { dismissTaskDecision } from "../features/tasks/api";
import type { Todo } from "./todos";

const T1 = "2026-12-10T08:00:00Z";
const T2 = "2026-12-12T09:30:00Z";
const MAIN = "main-conv";
const DIR_A = "dir-a";

// The exact narrow shape `GET /api/v1/tasks?filter=active` returns for a waiting decision.
const decisionSummary = {
  id: "todo_decision_1",
  manager: "assistant",
  title: "Choose the rollout plan",
  phase: "needs_you",
  ask_pending: true,
  effective_direction_id: DIR_A,
  created_at: T1,
  updated_at: T2,
};

// The exact narrow shape the captured production report had for a six-task user_check batch.
// The captured production rows carry no effective_direction_id: they belong to the main conversation through the
// rich detail's origin/supervision, which the narrow summary omits.
const verifySummary = {
  id: "todo_verify_1",
  manager: "assistant",
  title: "Summarize the knowledge video",
  phase: "pending_review",
  ask_pending: true,
  quiet: true,
  created_at: "2026-12-12T08:45:45Z",
  updated_at: "2026-12-17T04:28:22Z",
};

const workingSummary = {
  id: "todo_working_1",
  manager: "assistant",
  title: "Still implementing",
  phase: "working",
  created_at: T1,
  updated_at: T2,
};

const decisionDetail = {
  ...decisionSummary,
  notes: "Pick one plan",
  origin: DIR_A,
  quiet: false,
  agents: [{ machine_id: "m1", session_id: "s1" }],
  supervision: { supervisor: DIR_A, state: "needs_user", reviews: [{ at: T2, verdict: "needs_user" }] },
  ask: {
    verdict: "needs_decision",
    asked_at: T2,
    outcome: "decide",
    question: "Which rollout plan?",
    options: [{ label: "Plan A" }, { label: "Plan B" }],
  },
};

const verifyDetail = {
  ...verifySummary,
  notes: "Finished and accepted by the supervisor",
  origin: MAIN,
  quiet: true,
  agents: [{ machine_id: "m1", session_id: "s2", released_at: T2 }],
  supervision: {
    supervisor: MAIN,
    state: "user_check",
    reviews: [{ at: T2, verdict: "accepted", user_check: true }],
  },
  // The captured production user_check ask carries verdict/asked_at/card but no outcome/questions.
  ask: { verdict: "done", asked_at: T2 },
};

function json(body: unknown, init?: ResponseInit) {
  // The strict active reader (#38720) treats a missing X-Persona-Tasks-Owner-Rows marker as an N-1 hub and falls
  // back to the legacy /todos ledger. These mocks emulate a manager that honors include=owner_rows.
  return new Response(JSON.stringify(body), {
    headers: { "Content-Type": "application/json", "X-Persona-Tasks-Owner-Rows": "1" },
    ...init,
  });
}

beforeEach(() => {
  reset();
  getState().features = ["tasks_contracts_v1"];
  vi.stubGlobal("localStorage", { getItem: () => "mock-token", setItem: () => {}, removeItem: () => {} });
});

afterEach(() => {
  reset();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function stubHubFetch() {
  const detailCalls: string[] = [];
  const fetchMock = vi.fn((url: string) => {
    const u = new URL(url, "http://hub");
    const path = u.pathname;
    if (path === "/api/v1/tasks" && u.searchParams.get("filter") === "active") {
      return json({ tasks: [decisionSummary, verifySummary, workingSummary] });
    }
    if (path === "/api/v1/tasks") return json({ tasks: [] });
    if (path.startsWith("/api/v1/tasks/") && !path.includes("/timeline")) {
      const id = path.split("/").pop() ?? "";
      detailCalls.push(id);
      if (id === decisionSummary.id) return json({ task: decisionDetail, decisions: [], rounds: [], criteria: [] });
      if (id === verifySummary.id) return json({ task: verifyDetail, decisions: [], rounds: [], criteria: [] });
      return json({ error: "task_not_found" }, { status: 404 });
    }
    if (path === "/api/v1/todos") return json({ todos: [] });
    return json({});
  });
  vi.stubGlobal("fetch", fetchMock);
  return { fetchMock, detailCalls };
}

describe("domain backbone needs-you regression (#38519)", () => {
  it("the narrow summary adapter alone carries no rich decision fields (the production defect)", () => {
    const narrow = taskSummaryToTodo(decisionSummary as never);
    expect(narrow.ask).toBeUndefined();
    expect(narrow.supervision).toBeUndefined();
    expect(narrow.view).toBeUndefined();
    // its home is the direction the summary resolved (#38999); the decision itself still needs the detail read
    expect(narrow.origin).toBe(DIR_A);
  });

  it("enriches waiting rows with bounded detail reads and renders them in all three surfaces", async () => {
    const { detailCalls } = stubHubFetch();
    await refreshTodos();

    const byId = new Map(getState().todos.map((t) => [t.id, t]));
    const decision = byId.get(decisionSummary.id);
    const verify = byId.get(verifySummary.id);
    const working = byId.get(workingSummary.id);
    expect(decision).toBeDefined();
    expect(verify).toBeDefined();
    // Rich projections were folded onto the cache rows.
    expect(decision?.ask?.outcome).toBe("decide");
    expect(decision?.supervision?.state).toBe("needs_user");
    expect(decision?.origin).toBe(DIR_A);
    expect(verify?.supervision?.state).toBe("user_check");
    expect(verify?.ask?.asked_at).toBe(T2);
    expect(verify?.origin).toBe(MAIN);
    // Only the two waiting rows got detail reads; the ordinary working row did not (no N+1 storm).
    expect(detailCalls.sort()).toEqual([decisionSummary.id, verifySummary.id].sort());
    expect(working?.ask).toBeUndefined();

    // A second unchanged backbone refresh reuses the detail cache: no duplicate detail fan-out.
    await refreshTodos();
    expect(detailCalls).toHaveLength(2);

    // Main conversation bottom tray: the decision is Needs you; the user_check row is To verify, not Running.
    const mainEntries = assistantEntries({
      conversation: MAIN,
      main: MAIN,
      todos: getState().todos,
      sessions: [],
      interactions: [],
      plans: {},
      feed: [],
      now: Date.parse(T2) + 1000,
    });
    const needsIds = mainEntries.needsYou.map((i) => i.kind === "task" ? i.todo.id : i.key);
    expect(needsIds).toContain(decisionSummary.id);
    const verifyIds = mainEntries.verify.map((i) => i.todo.id);
    expect(verifyIds).toContain(verifySummary.id);
    expect(verifyIds).not.toContain(decisionSummary.id);
    expect(mainEntries.running.map((i) => i.kind === "task" ? i.todo.id : i.key)).not.toContain(verifySummary.id);

    // Direction conversation bottom tray: the decision homes to dir-a via origin/effective direction.
    const dirEntries = assistantEntries({
      conversation: DIR_A,
      todos: getState().todos,
      sessions: [],
      interactions: [],
      plans: {},
      feed: [],
      now: Date.parse(T2) + 1000,
    });
    const dirNeedsIds = dirEntries.needsYou.map((i) => i.kind === "task" ? i.todo.id : i.key);
    expect(dirNeedsIds).toContain(decisionSummary.id);
    // The verify row belongs to the main direction, not dir-a.
    expect(dirEntries.verify.map((i) => i.todo.id)).not.toContain(verifySummary.id);

    // Overview "Needs you" decisions.
    const home = homeNeedsYouDecisions(getState().todos);
    expect(home.map((t) => t.id)).toContain(decisionSummary.id);
    // user_check is the calm verification layer, not an owner decision in the Overview decision list.
    expect(home.map((t) => t.id)).not.toContain(verifySummary.id);
  });

  it("keeps a waiting row visible when its detail read fails (classification fallback, no silent drop)", async () => {
    const fetchMock = vi.fn((url: string) => {
      const u = new URL(url, "http://hub");
      const path = u.pathname;
      if (path === "/api/v1/tasks" && u.searchParams.get("filter") === "active") {
        return json({ tasks: [decisionSummary, verifySummary] });
      }
      if (path === "/api/v1/tasks") return json({ tasks: [] });
      if (path.startsWith("/api/v1/tasks/")) return json({ error: "boom" }, { status: 500 });
      return json({});
    });
    vi.stubGlobal("fetch", fetchMock);
    await refreshTodos();

    const mainEntries = assistantEntries({
      conversation: MAIN,
      main: MAIN,
      todos: getState().todos,
      sessions: [],
      interactions: [],
      plans: {},
      feed: [],
      now: Date.parse(T2) + 1000,
    });
    // The decision fallback stays in Needs you rather than disappearing.
    expect(mainEntries.needsYou.map((i) => i.kind === "task" ? i.todo.id : i.key)).toContain(decisionSummary.id);
    // The user_check fallback still reaches To verify and is not misfiled as Running.
    expect(mainEntries.verify.map((i) => i.todo.id)).toContain(verifySummary.id);
    expect(mainEntries.running.map((i) => i.kind === "task" ? i.todo.id : i.key)).not.toContain(verifySummary.id);
  });

  it("homes a direction row whose detail lacks origin/supervisor via the wire origin fallback (#35045)", async () => {
    // A Core detail that carries the effective direction but neither origin nor supervision supervisor.
    const bareSummary = {
      id: "todo_bare_dir",
      manager: "assistant",
      title: "Bare direction decision",
      phase: "needs_you",
      ask_pending: true,
      effective_direction_id: DIR_A,
      created_at: T1,
      updated_at: T2,
    };
    const bareDetail = {
      id: bareSummary.id,
      manager: "assistant",
      title: bareSummary.title,
      phase: "needs_you",
      updated_at: T2,
      created_at: T1,
      effective_direction_id: DIR_A,
      agents: [],
      ask: { verdict: "decide", asked_at: T2, outcome: "decide", question: "Which way?" },
    };
    const fetchMock = vi.fn((url: string) => {
      const u = new URL(url, "http://hub");
      const path = u.pathname;
      if (path === "/api/v1/tasks" && u.searchParams.get("filter") === "active") {
        return json({ tasks: [bareSummary] });
      }
      if (path === "/api/v1/tasks") return json({ tasks: [] });
      if (path === `/api/v1/tasks/${bareSummary.id}`) return json({ task: bareDetail, decisions: [], rounds: [], criteria: [] });
      return json({});
    });
    vi.stubGlobal("fetch", fetchMock);
    await refreshTodos();

    const row = getState().todos.find((t) => t.id === bareSummary.id);
    expect(row?.origin).toBe(DIR_A);
    // The unchanged task-cards membership rule (including #35045's todoBelongsToConversation) now homes it.
    expect(taskInConversation(row!, DIR_A)).toBe(true);
    expect(taskInConversation(row!, "dir-other")).toBe(false);

    const dirEntries = assistantEntries({
      conversation: DIR_A,
      todos: getState().todos,
      sessions: [],
      interactions: [],
      plans: {},
      feed: [],
      now: Date.parse(T2) + 1000,
    });
    expect(dirEntries.needsYou.map((i) => i.kind === "task" ? i.todo.id : i.key)).toContain(bareSummary.id);
  });

  it("does not replay a cached pre-write decision_later when updated_at stays unchanged (#38691 P2)", async () => {
    const laterSummary = {
      id: "todo_later_1",
      manager: "assistant",
      title: "Defer this decision",
      phase: "needs_you",
      ask_pending: true,
      effective_direction_id: DIR_A,
      created_at: T1,
      updated_at: T2, // deliberately unchanged by the decision-later write
    };
    let laterValue: unknown = null;
    const detailCalls: string[] = [];
    const fetchMock = vi.fn((url: string) => {
      const u = new URL(url, "http://hub");
      const path = u.pathname;
      if (path === "/api/v1/tasks" && u.searchParams.get("filter") === "active") {
        return json({ tasks: [laterSummary] });
      }
      if (path === "/api/v1/tasks") return json({ tasks: [] });
      if (path.startsWith("/api/v1/tasks/") && !path.includes("/timeline")) {
        detailCalls.push(path);
        return json({
          task: { ...laterSummary, ask: { verdict: "decide", asked_at: T2, outcome: "decide" }, decision_later: laterValue },
          decisions: [], rounds: [], criteria: [],
        });
      }
      if (path === "/api/v1/todos") return json({ todos: [] });
      return json({});
    });
    vi.stubGlobal("fetch", fetchMock);

    await refreshTodos();
    const first = getState().todos.find((t) => t.id === laterSummary.id);
    expect(first?.decision_later).toBeFalsy();
    expect(detailCalls).toHaveLength(1);

    // The user defers: the write stores decision_later outside the task row, so updated_at stays T2. The local
    // confirmed-write path (DecisionLater.saved -> putTodo) invalidates the detail cache before refresh.
    laterValue = { round_at: T2, later_until: "2026-12-23T08:00:00Z", receipt: "later_r1" };
    putTodo({ id: laterSummary.id, decision_later: laterValue } as Todo);
    await refreshTodos();

    const after = getState().todos.find((t) => t.id === laterSummary.id);
    expect(after?.decision_later?.receipt).toBe("later_r1");
    // The stale cached detail must not be reused: a second detail read happened.
    expect(detailCalls.length).toBeGreaterThanOrEqual(2);

    // Resume (DELETE decision-later): the server state is gone but the summary timestamp still does not move.
    laterValue = null;
    putTodo({ id: laterSummary.id, decision_later: undefined } as Todo);
    await refreshTodos();
    const resumed = getState().todos.find((t) => t.id === laterSummary.id);
    expect(resumed?.decision_later).toBeFalsy();
  });

  it("invalidates the detail cache when decision-dismiss writes land through the tasks API (#38691 P2)", async () => {
    const dismissSummary = {
      id: "todo_dismiss_1",
      manager: "assistant",
      title: "Dismissable review",
      phase: "needs_you",
      ask_pending: true,
      effective_direction_id: DIR_A,
      created_at: T1,
      updated_at: T2,
    };
    let review: unknown = null;
    const detailCalls: string[] = [];
    const fetchMock = vi.fn((url: string, init?: RequestInit) => {
      const u = new URL(url, "http://hub");
      const path = u.pathname;
      if (path === "/api/v1/tasks" && u.searchParams.get("filter") === "active") {
        return json({ tasks: [dismissSummary] });
      }
      if (path.includes("/decision-dismiss")) {
        return json({ review_at: T2, dismissal_id: "dismiss_1" });
      }
      if (path.includes("/decision-undo-dismiss")) {
        return json({ review_at: T2 });
      }
      if (path === "/api/v1/tasks") return json({ tasks: [] });
      if (path.startsWith("/api/v1/tasks/") && !path.includes("/timeline")) {
        detailCalls.push(`${init?.method ?? "GET"} ${path}`);
        return json({
          task: { ...dismissSummary, ask: { verdict: "decide", asked_at: T2, outcome: "decide" }, decision_review: review },
          decisions: [], rounds: [], criteria: [],
        });
      }
      if (path === "/api/v1/todos") return json({ todos: [] });
      return json({});
    });
    vi.stubGlobal("fetch", fetchMock);

    await refreshTodos();
    expect(detailCalls).toHaveLength(1);

    review = { review_at: T2, dismissal_id: "dismiss_1" };
    await dismissTaskDecision(dismissSummary.id, T2, "assistant");
    await refreshTodos();

    const row = getState().todos.find((t) => t.id === dismissSummary.id);
    expect(row?.decision_review?.dismissal_id).toBe("dismiss_1");
    expect(detailCalls.filter((c) => c.startsWith("GET"))).toHaveLength(2);
  });

  it("refetches details on the push-shaped invalidating refresh so cross-device writes are not masked (#38691 P2)", async () => {
    const remoteSummary = {
      id: "todo_remote_1",
      manager: "assistant",
      title: "Changed on another device",
      phase: "needs_you",
      ask_pending: true,
      effective_direction_id: DIR_A,
      created_at: T1,
      updated_at: T2,
    };
    let laterValue: unknown = null;
    const detailCalls: string[] = [];
    const fetchMock = vi.fn((url: string) => {
      const u = new URL(url, "http://hub");
      const path = u.pathname;
      if (path === "/api/v1/tasks" && u.searchParams.get("filter") === "active") {
        return json({ tasks: [remoteSummary] });
      }
      if (path === "/api/v1/tasks/revision") {
        return new Response("{}", { status: 404, headers: { "Content-Type": "application/json" } });
      }
      if (path === "/api/v1/tasks") return json({ tasks: [] });
      if (path.startsWith("/api/v1/tasks/") && !path.includes("/timeline")) {
        detailCalls.push(path);
        return json({
          task: { ...remoteSummary, ask: { verdict: "decide", asked_at: T2, outcome: "decide" }, decision_later: laterValue },
          decisions: [], rounds: [], criteria: [],
        });
      }
      if (path === "/api/v1/todos") return json({ todos: [] });
      return json({});
    });
    vi.stubGlobal("fetch", fetchMock);

    await refreshTodos();
    expect(detailCalls).toHaveLength(1);

    // A ordinary refresh still reuses the fresh cache (no N+1 storm).
    await refreshTodos();
    expect(detailCalls).toHaveLength(1);

    // Another device defers the decision; this tab only learns via the WS todos push. The push hook wired in
    // todosPushed calls refreshTodos({ invalidateDetails: true }); that option must drop the cache and refetch.
    laterValue = { round_at: T2, later_until: "2026-12-23T08:00:00Z", receipt: "later_remote" };
    await refreshTodos({ invalidateDetails: true });

    const row = getState().todos.find((t) => t.id === remoteSummary.id);
    expect(row?.decision_later?.receipt).toBe("later_remote");
    expect(detailCalls.length).toBeGreaterThanOrEqual(2);
  });
});
