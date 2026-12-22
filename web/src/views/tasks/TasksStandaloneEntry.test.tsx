// @vitest-environment jsdom
// End-to-end regression for opening a specific task from the conversation sidebar's direction tree vs
// the top standalone Tasks entry:
// - Clicking a task under a direction in "Persona chats" omits the middle task list column (header,
//   filters, search, quick-add, workspace board, splitter, rail toggle), lets the detail use the freed
//   width, and keeps both the global sidebar and the right-hand Agent session pane.
// - Clicking the top standalone Tasks entry still shows the full list/workspace and detail without
//   leaking entry state across paths. Switching tasks, Back/Forward, refresh, and narrow viewports stay intact.
import { act, Suspense } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { PanelChrome } from "../shell/chat/ChatView";

const screen = vi.hoisted(() => ({ onePane: false, narrow: false }));

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;
  window.matchMedia = ((query: string) => ({
    get matches() {
      if (query === "(max-width: 767px)") return screen.onePane;
      if (query === "(max-width: 1023px)") return screen.narrow;
      return false;
    },
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});

vi.mock("../shell/chat/ChatView", async (original) => ({
  ...(await original<typeof import("../shell/chat/ChatView")>()),
  ChatView: ({ mid, sid, panel }: { mid: string; sid: string; panel: PanelChrome }) => (
    <div data-testid="pane-chat" data-session={`${mid}/${sid}`}>
      <div data-testid="pane-chat-lead">{panel.lead}</div>
      <div data-testid="pane-chat-eyebrow">{panel.eyebrow}</div>
      {panel.openPage}
    </div>
  ),
}));

import { connectModuleHub, registerModule, resetModulesForTest, type TasksPageSlotProps } from "../../core/module-host";
import { clearTaskCache, taskID, taskManagerID, type TaskDetailsResponse } from "../../features/tasks";
import { t } from "../../i18n";
import { resetDirectionNames } from "../../lib/direction-names";
import { resetDirectionTree, type DirectionTree } from "../../lib/direction-tree";
import { writeSidebarDerivedNav } from "../../lib/labs";
import { resetManagerChoice, settleRosterDefault } from "../../lib/manager-choice";
import { resetRoster, setRoster } from "../../lib/managers";
import { routePath, useRoute } from "../../lib/router";
import { applyCompleteSessions, getState, refresh, reset, subscribe } from "../../lib/store";
import type { Session } from "../../lib/types";
import { Sidebar } from "../shell/navigation/Sidebar";
import { TodosSplitGate } from "../TodosSplitGate";
import { TasksBasicPage } from "./TasksBasicPage";
import { resetTaskPanesForTest } from "./tasks-session-layout";
import { readTasksRailCollapsed, resetTasksRailCollapsedForTest } from "./tasks-split-layout";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const AT = "2026-12-20T09:00:00Z";
const conversation = (session_id: string, title: string): Session => ({
  machine_id: "hub",
  session_id,
  title,
  cwd: "/persona",
  status: "idle",
  state: "idle",
  assistant: true,
  origin: "user",
  updated_at: AT,
});
const agentSession = (session_id: string, title: string, state: NonNullable<Session["state"]>): Session => ({
  machine_id: "mac",
  session_id,
  title,
  cwd: "/repo",
  status: state,
  state,
  updated_at: AT,
});

const TREE: DirectionTree = {
  directions: [
    {
      id: "lead-a",
      name: "Product",
      counts: { working: 1, needs_you: 1, stuck: 0, review: 0 },
      running: true,
      tasks: [
        {
          id: "t-ask",
          title: "Pick the icon",
          state: "needs_you",
          agents: [{ machine_id: "mac", session_id: "s1", title: "Icon worker", state: "needs_you" }],
        },
        {
          id: "t-run",
          title: "Write tests",
          state: "working",
          agents: [{ machine_id: "mac", session_id: "s2", title: "Test worker", state: "working" }],
        },
      ],
    },
  ],
};

const DETAILS: Record<string, TaskDetailsResponse> = {
  "t-ask": {
    task: {
      id: taskID("t-ask"),
      manager: taskManagerID("assistant"),
      title: "Pick the icon",
      notes: "Compare the light and dark variants.",
      phase: "needs_you",
      created_at: AT,
      updated_at: AT,
      done_at: null,
      quiet: false,
      agents: [{ machine_id: "mac", session_id: "s1", linked_at: AT, title: "Icon worker", agent: "claude" }],
    },
    criteria: [],
    rounds: [],
    decisions: [],
    links: [],
    gates: [],
    handoffs: [],
  },
  "t-run": {
    task: {
      id: taskID("t-run"),
      manager: taskManagerID("assistant"),
      title: "Write tests",
      notes: "Cover both task entry paths.",
      phase: "working",
      created_at: AT,
      updated_at: AT,
      done_at: null,
      quiet: false,
      agents: [{ machine_id: "mac", session_id: "s2", linked_at: AT, title: "Test worker", agent: "claude" }],
    },
    criteria: [],
    rounds: [],
    decisions: [],
    links: [],
    gates: [],
    handoffs: [],
  },
};

const TASK_SUMMARIES = Object.values(DETAILS).map((d) => ({
  id: d.task.id,
  manager: d.task.manager,
  title: d.task.title,
  phase: d.task.phase,
  created_at: d.task.created_at,
  updated_at: d.task.updated_at,
  done_at: d.task.done_at,
  quiet: d.task.quiet,
}));

function MockWorkspaceBoard({ selectedId, onSelectTask, onSwitchToBasic, detailPane }: TasksPageSlotProps) {
  return (
    <div data-testid="mock-workspace-board">
      <button type="button" data-testid="mock-workspace-select-ask" onClick={() => onSelectTask("t-ask", "assistant")}>
        Pick the icon
      </button>
      <button type="button" data-testid="mock-workspace-to-basic" onClick={onSwitchToBasic}>
        Basic
      </button>
      {selectedId && <span data-testid="mock-workspace-selected">{selectedId}</span>}
      {detailPane}
    </div>
  );
}

function Harness({ onToggleSidebar }: { onToggleSidebar?: () => void }) {
  const route = useRoute();
  return (
    <div className="flex h-full">
      <aside data-testid="global-sidebar">
        <Sidebar route={route} onSearch={() => {}} onNewAgent={() => {}} />
      </aside>
      <main data-testid="main-stage" className="flex flex-1 min-w-0">
        <Suspense fallback={<div data-testid="suspense-loading" />}>
          {route.name === "todos" ? (
            <TodosSplitGate route={route} onToggleSidebar={onToggleSidebar} />
          ) : route.name === "tasks" ? (
            <TasksBasicPage
              selectedId={route.id}
              manager={route.manager}
              standalone={route.standalone}
              onToggleSidebar={onToggleSidebar}
            />
          ) : (
            <div data-testid="other-page">{routePath(route)}</div>
          )}
        </Suspense>
      </main>
    </div>
  );
}

let host: HTMLDivElement;
let root: Root;
let listCalls: string[];

const flush = async (times = 10) => {
  await act(async () => {
    await vi.dynamicImportSettled();
  });
  for (let i = 0; i < times; i++) {
    await act(async () => {
      await Promise.resolve();
    });
  }
};

const moveHistory = async (move: () => void) => {
  await act(async () => {
    const done = new Promise<void>((resolve) => window.addEventListener("popstate", () => resolve(), { once: true }));
    move();
    await done;
  });
  await flush();
};

const mockDetailHostWidth = () =>
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    if (this.classList.contains("tasks-core-detail-host")) {
      const hasList = Boolean(this.parentElement?.querySelector(".tasks-core-list-pane, [data-testid='mock-workspace-board']"));
      const width = hasList ? 872 : 1156;
      return { x: 0, y: 0, width, height: 800, top: 0, left: 0, right: width, bottom: 800, toJSON: () => ({}) } as DOMRect;
    }
    return { x: 0, y: 0, width: 1200, height: 800, top: 0, left: 0, right: 1200, bottom: 800, toJSON: () => ({}) } as DOMRect;
  });

function registerWorkspaceModule() {
  connectModuleHub(
    () => ({ ...getState(), features: ["modules", "tasks_contracts_v1", "module.task-workspace"] }),
    subscribe,
    {
      read: () => ["modules", "module.task-workspace"],
      subscribe: () => () => {},
    },
  );
  registerModule({
    id: "task-workspace",
    feature: "module.task-workspace",
    title: () => "Task Workspace",
    description: () => "",
    tasksSlots: ["tasks.page"],
    load: async () => ({ tasks: { "tasks.page": MockWorkspaceBoard } }),
  });
}

beforeEach(() => {
  localStorage.clear();
  writeSidebarDerivedNav(false);
  screen.onePane = false;
  screen.narrow = false;
  listCalls = [];
  clearTaskCache();
  resetTaskPanesForTest();
  resetTasksRailCollapsedForTest();
  resetManagerChoice();
  settleRosterDefault();
  const rosterPayload = {
    default: "assistant",
    managers: [{ id: "assistant", name: "Home", online: true, tasks_contracts_v1: true, module_features: ["modules", "module.task-workspace"] }],
  };
  setRoster(rosterPayload);
  vi.stubGlobal(
    "fetch",
    vi.fn((input: string) => {
      const url = new URL(input, location.origin);
      const path = url.pathname;
      if (path === "/api/v1/managers") return Promise.resolve(Response.json(rosterPayload));
      if (path === "/api/v1/assistant") {
        return Promise.resolve(
          Response.json({
            machine_id: "hub",
            main: "main",
            tasks_kernel: true,
            leaders: ["lead-a"],
            conversations: [conversation("main", "Persona"), conversation("lead-a", "Product")],
          }),
        );
      }
      if (path === "/api/v1/assistant/directions/tree") return Promise.resolve(Response.json(TREE));
      if (path === "/api/v1/assistant/leaders") return Promise.resolve(Response.json({ leaders: [{ id: "lead-a", name: "Product" }] }));
      if (path === "/api/v1/machines") return Promise.resolve(Response.json({ machines: [{ id: "hub", name: "Hub", online: true }, { id: "mac", name: "Mac", online: true }] }));
      if (path === "/api/v1/tasks") {
        listCalls.push(url.pathname + url.search);
        return Promise.resolve(Response.json({ tasks: TASK_SUMMARIES, counts: { open: 2, closed: 0, needs_you: 1 } }));
      }
      const detailMatch = path.match(/^\/api\/v1\/tasks\/([^/]+)$/);
      if (detailMatch && DETAILS[detailMatch[1]!]) {
        return Promise.resolve(Response.json(DETAILS[detailMatch[1]!]));
      }
      const timelineMatch = path.match(/^\/api\/v1\/tasks\/([^/]+)\/timeline$/);
      if (timelineMatch) {
        return Promise.resolve(Response.json({ id: timelineMatch[1], manager: "assistant", events: [] }));
      }
      return Promise.resolve(Response.json({}));
    }),
  );
  history.replaceState(null, "", "/persona/lead-a");
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  resetDirectionNames();
  resetDirectionTree();
  resetModulesForTest();
  resetRoster();
  resetManagerChoice();
  clearTaskCache();
  resetTaskPanesForTest();
  resetTasksRailCollapsedForTest();
  localStorage.clear();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function mountApp(onToggleSidebar?: () => void) {
  await act(() => refresh());
  applyCompleteSessions(
    [agentSession("s1", "Icon worker", "needs_you"), agentSession("s2", "Test worker", "working")],
    [],
    {
      assistant: {
        manager: "assistant",
        machine_id: "hub",
        main: "main",
        tasks_kernel: true,
        leaders: ["lead-a"],
        conversations: [conversation("main", "Persona"), conversation("lead-a", "Product")],
        task_detail_tabs: false,
      },
      features: ["modules", "tasks_contracts_v1", "module.task-workspace"],
    },
  );
  await act(async () => {
    root.render(<Harness onToggleSidebar={onToggleSidebar} />);
  });
  await flush();
}

const directionToggle = () =>
  host.querySelector<HTMLButtonElement>('[data-direction="lead-a"] button[aria-expanded]')!;
const directionTaskLink = (id: string) =>
  [...host.querySelectorAll<HTMLAnchorElement>('[data-direction="lead-a"] a')].find(
    (a) => a.getAttribute("href") === `/todos?id=${id}&standalone=1`,
  )!;
const topTasksNavLink = () =>
  host.querySelector<HTMLAnchorElement>('[data-testid="global-sidebar"] a[href="/tasks"]')!;

describe("conversation sidebar task entry vs standalone Tasks entry", () => {
  it("opens only task detail + Agent session from a direction task row (no list column, workspace, splitter, or rail toggle) and keeps standalone Tasks intact", async () => {
    mockDetailHostWidth();
    registerWorkspaceModule();
    await mountApp();

    // Expand direction under Persona chats and click a specific task row.
    act(() => directionToggle().click());
    await flush();
    const askLink = directionTaskLink("t-ask");
    expect(askLink).not.toBeNull();
    act(() => askLink.click());
    await flush();

    // Canonical URL preserves standalone=1 and skips the entire middle list column (workspace & basic).
    expect(location.pathname + location.search).toBe("/tasks/t-ask?standalone=1");
    expect(host.querySelector('[data-testid="global-sidebar"]')).not.toBeNull();
    expect(host.querySelector('[data-testid="tasks-standalone-page"]')).not.toBeNull();
    expect(host.querySelector('[data-testid="mock-workspace-board"]')).toBeNull();
    expect(host.querySelector(".tasks-core-list-pane")).toBeNull();
    expect(host.querySelector('[data-testid="tasks-toggle-rail"]')).toBeNull();
    expect(host.querySelector('[data-testid="tasks-new-btn"]')).toBeNull();
    expect(host.querySelector('[data-testid="tasks-quick-add"]')).toBeNull();
    expect(listCalls).toHaveLength(0);

    // .tasks-core-body contains only .tasks-core-detail-host (no empty list slot or left splitter).
    const body = host.querySelector<HTMLElement>(".tasks-core-body")!;
    expect([...body.children].map((el) => el.className)).toEqual(["tasks-core-detail-host"]);
    expect(body.querySelectorAll(':scope > [role="separator"]')).toHaveLength(0);

    // Detail + right-hand Agent session pane are both open and use the freed room.
    expect(host.querySelector('[data-testid="task-detail-view"]')?.getAttribute("data-task-id")).toBe("t-ask");
    expect(host.querySelector('[data-testid="tasks-panes"]')?.getAttribute("data-detail")).toBe("open");
    expect(host.querySelector('[data-testid="tasks-panes"]')?.getAttribute("data-session")).toBe("open");
    expect(host.querySelector('[data-testid="pane-chat"]')?.getAttribute("data-session")).toBe("mac/s1");
    // The splitter between detail and Agent session remains available and reflects the freed 1156px room (1156 - 360 = 796).
    const standaloneSplitter = host.querySelector<HTMLElement>('.tasks-panes > [role="separator"]')!;
    expect(standaloneSplitter).not.toBeNull();
    expect(standaloneSplitter.getAttribute("aria-valuemax")).toBe("796");
    expect(readTasksRailCollapsed()).toBe(false);

    // Switching to another task from the direction keeps standalone single-task layout.
    act(() => directionTaskLink("t-run").click());
    await flush();
    expect(location.pathname + location.search).toBe("/tasks/t-run?standalone=1");
    expect(host.querySelector('[data-testid="task-detail-view"]')?.getAttribute("data-task-id")).toBe("t-run");
    expect(host.querySelector('[data-testid="pane-chat"]')?.getAttribute("data-session")).toBe("mac/s2");
    expect(host.querySelector('[data-testid="mock-workspace-board"]')).toBeNull();
    expect(host.querySelector(".tasks-core-list-pane")).toBeNull();

    // Browser Back returns to the previous standalone task, then to the original conversation.
    await moveHistory(() => history.back());
    expect(location.pathname + location.search).toBe("/tasks/t-ask?standalone=1");
    expect(host.querySelector('[data-testid="task-detail-view"]')?.getAttribute("data-task-id")).toBe("t-ask");
    expect(host.querySelector('[data-testid="mock-workspace-board"]')).toBeNull();

    await moveHistory(() => history.back());
    expect(location.pathname + location.search).toBe("/persona/lead-a");
    expect(host.querySelector('[data-testid="other-page"]')?.textContent).toBe("/persona/lead-a");

    // Forward restores standalone detail cleanly.
    await moveHistory(() => history.forward());
    expect(location.pathname + location.search).toBe("/tasks/t-ask?standalone=1");
    expect(host.querySelector('[data-testid="mock-workspace-board"]')).toBeNull();

    // Top standalone "Tasks" entry shows the full workspace/list without any leaked entry state.
    act(() => topTasksNavLink().click());
    await flush();
    expect(location.pathname + location.search).toBe("/tasks");
    expect(host.querySelector('[data-testid="mock-workspace-board"]')).not.toBeNull();
    expect(host.querySelector('[data-testid="tasks-standalone-page"]')).toBeNull();
    expect(readTasksRailCollapsed()).toBe(false);

    // Selecting a task inside the standalone Tasks entry shows both list/workspace AND detail + Agent session,
    // and re-measures the narrower detail host room (872 - 360 = 512).
    act(() => host.querySelector<HTMLButtonElement>('[data-testid="mock-workspace-select-ask"]')!.click());
    await flush();
    expect(location.pathname).toBe("/tasks/t-ask");
    expect(new URLSearchParams(location.search).get("standalone")).toBeNull();
    expect(host.querySelector('[data-testid="mock-workspace-board"]')).not.toBeNull();
    expect(host.querySelector('[data-testid="task-detail-view"]')?.getAttribute("data-task-id")).toBe("t-ask");
    expect(host.querySelector('[data-testid="tasks-toggle-rail"]')).not.toBeNull();
    expect(host.querySelector('[data-testid="pane-chat"]')?.getAttribute("data-session")).toBe("mac/s1");
    expect(host.querySelector('.tasks-panes > [role="separator"]')?.getAttribute("aria-valuemax")).toBe("512");

    // Re-clicking the same task from the conversation sidebar switches to standalone (hiding the list)
    // and re-measures back to the full 1156px room; Back restores the full Tasks list + detail view.
    act(() => directionTaskLink("t-ask").click());
    await flush();
    expect(location.pathname + location.search).toBe("/tasks/t-ask?standalone=1");
    expect(host.querySelector('[data-testid="mock-workspace-board"]')).toBeNull();
    expect(host.querySelector('[data-testid="tasks-toggle-rail"]')).toBeNull();
    expect(host.querySelector('.tasks-panes > [role="separator"]')?.getAttribute("aria-valuemax")).toBe("796");

    await moveHistory(() => history.back());
    expect(location.pathname).toBe("/tasks/t-ask");
    expect(new URLSearchParams(location.search).get("standalone")).toBeNull();
    expect(host.querySelector('[data-testid="mock-workspace-board"]')).not.toBeNull();
    expect(host.querySelector('[data-testid="tasks-toggle-rail"]')).not.toBeNull();
    expect(host.querySelector('.tasks-panes > [role="separator"]')?.getAttribute("aria-valuemax")).toBe("512");
  });

  it("omits the basic flat list pane + splitter in standalone mode, preserves standalone across refresh, and keeps basic list working from /tasks", async () => {
    mockDetailHostWidth();
    // Simulate a cold refresh directly on /tasks/t-ask?standalone=1 (no workspace module registered, history.state null).
    history.replaceState(null, "", "/tasks/t-ask?standalone=1");
    await mountApp();

    expect(host.querySelector('[data-testid="tasks-standalone-page"]')).not.toBeNull();
    expect(host.querySelector(".tasks-core-list-pane")).toBeNull();
    expect(host.querySelector('[data-testid="tasks-toggle-rail"]')).toBeNull();
    expect(host.querySelector('[data-testid="task-detail-view"]')?.getAttribute("data-task-id")).toBe("t-ask");
    expect(host.querySelector('[data-testid="pane-chat"]')?.getAttribute("data-session")).toBe("mac/s1");
    expect(listCalls).toHaveLength(0);

    // Clicking the top standalone Tasks entry loads the basic list + splitter + rail toggle normally.
    act(() => topTasksNavLink().click());
    await flush();
    expect(location.pathname + location.search).toBe("/tasks");
    expect(host.querySelector(".tasks-core-list-pane")).not.toBeNull();
    expect(host.querySelector('[data-testid="tasks-flat-list"]')).not.toBeNull();
    expect(host.querySelector('[data-testid="tasks-toggle-rail"]')).not.toBeNull();
    expect(host.querySelectorAll('.tasks-core-body > [role="separator"]')).toHaveLength(1);
    expect(listCalls.length).toBeGreaterThan(0);

    // Selecting a row in the basic list shows list + left splitter + detail + Agent session (no standalone=1).
    act(() => host.querySelector<HTMLButtonElement>('[data-task-row="t-run"]')!.click());
    await flush();
    expect(location.pathname).toBe("/tasks/t-run");
    expect(new URLSearchParams(location.search).get("standalone")).toBeNull();
    expect(host.querySelector(".tasks-core-list-pane")).not.toBeNull();
    expect(host.querySelectorAll('.tasks-core-body > [role="separator"]')).toHaveLength(1);
    expect(host.querySelector('[data-testid="task-detail-view"]')?.getAttribute("data-task-id")).toBe("t-run");
    expect(host.querySelector('[data-testid="pane-chat"]')?.getAttribute("data-session")).toBe("mac/s2");
  });

  it("preserves narrow-screen single-pane detail and Back-to-list navigation", async () => {
    screen.onePane = true;
    screen.narrow = true;
    const toggleSidebar = vi.fn();
    history.replaceState(null, "", "/tasks/t-ask?standalone=1");
    await mountApp(toggleSidebar);

    expect(host.querySelector(".tasks-core-list-pane")).toBeNull();
    expect(host.querySelector('[data-testid="tasks-panes"]')).toBeNull();
    expect(host.querySelector('[data-testid="task-detail-view"]')?.getAttribute("data-task-id")).toBe("t-ask");

    // Narrow screen keeps its Back-to-list button and navigates cleanly to /tasks list.
    const backBtn = [...host.querySelectorAll<HTMLButtonElement>("button")].find(
      (btn) => btn.textContent?.includes(t("tasks-core.back_to_list")),
    );
    expect(backBtn).toBeDefined();
    act(() => backBtn!.click());
    await flush();
    expect(location.pathname + location.search).toBe("/tasks");
    expect(host.querySelector(".tasks-core-list-pane")).not.toBeNull();
    expect(host.querySelector('[data-testid="tasks-flat-list"]')).not.toBeNull();
  });
});
