// @vitest-environment jsdom
// A task row with a collaboration pipeline keeps the rail and its swap control outside the row button, so keyboard
// activation of the row opens the task and never triggers a nested control.
import { act, Suspense } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { collaborationRoleSlug, rolePipelineStageID, type RolePipelineSummary } from "../../lib/task-core-wire";
import type { Todo } from "../../lib/todos";

const api = vi.hoisted(() => vi.fn());
const openTask = vi.hoisted(() => vi.fn());
vi.mock("../../lib/api", async (orig) => ({ ...(await orig<typeof import("../../lib/api")>()), api }));
vi.mock("../../lib/handoff", async (orig) => ({ ...(await orig<typeof import("../../lib/handoff")>()), openTask }));

import { getState } from "../../lib/store";
import { ProgressTaskRow } from "./TaskRows";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

const summary: RolePipelineSummary = {
  state: "running", current: 0, total: 2, rework_rounds: 0, max_rework_rounds: 2,
  stages: [
    { id: rolePipelineStageID("investigate"), kind: "investigate", role: collaborationRoleSlug("@codeinsight"), current: true },
    { id: rolePipelineStageID("review"), kind: "review", role: collaborationRoleSlug("@review") },
  ],
  updated_at: "2026-12-22T08:00:00Z",
};

beforeEach(() => {
  api.mockReset();
  openTask.mockReset();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const now = "2026-12-22T08:00:00Z";
  const todo = {
    id: "todo_1", title: "Fix the login crash", manager: "assistant", status: "working",
    created_at: now, updated_at: now, role_pipeline: summary,
    agents: [{ machine_id: "m1", session_id: "s1", linked_at: now }],
  } as unknown as Todo;
  Object.assign(getState(), {
    assistant: { manager: "assistant", main: "conv-main", collaboration_roles: true, conversations: [] },
    todos: [todo],
    sessions: { m1: [{ machine_id: "m1", session_id: "s1", title: "Fix", cwd: "/code", state: "working", status: "working", updated_at: now }] },
    interactions: [], answered: [], sessionSummaries: [],
  });
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

it("keeps the pipeline rail outside the task row button so keyboard activation opens the task", async () => {
  await act(async () => {
    root.render(
      <Suspense fallback={null}>
        <ProgressTaskRow
          card={{ id: "card_1", todo_id: "todo_1", at: "2026-12-22T08:00:00Z", updated_at: "2026-12-22T08:00:00Z", state: "working" }}
          conversation="conv-main"
          countsOpen={false}
        />
      </Suspense>,
    );
  });
  await vi.waitFor(() => expect(host.querySelector("[data-role-pipeline-mini]")).not.toBeNull());
  const row = host.querySelector<HTMLButtonElement>("[data-task-slot='card_1']");
  const rail = host.querySelector("[data-role-pipeline-mini]");
  expect(row).not.toBeNull();
  expect(row?.contains(rail!)).toBe(false);
  expect(row?.querySelector("button")).toBeNull();
  expect(host.querySelector("[data-role-pipeline-mini-swap]")).not.toBeNull();

  row!.focus();
  row!.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  row!.click();
  expect(openTask).toHaveBeenCalledWith("todo_1");
  expect(api).not.toHaveBeenCalled();
});
