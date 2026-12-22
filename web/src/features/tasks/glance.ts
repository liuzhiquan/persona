// The at-a-glance card of a Core task (the Tasks page): its phase and what the manager says of it (`idle`, `working`,
// `needs`, `wait`), read into the state lib/task-glance.ts words. An older manager sends the phase alone; the card then
// says that much.
import { t } from "../../i18n";
import type { BriefCriterion } from "../../lib/brief";
import { waitSummary } from "../../lib/state-label-more";
import { glanceProgress, glanceWho, taskGlance, todoGlance, type GlanceContext, type GlanceState, type TaskGlance, type TodoGlanceFacts } from "../../lib/task-glance";
import { parseCoreTaskIdleReason, parseCoreTaskPhase } from "../../lib/task-core-wire";
import { parseTaskWaitKind, type CoreTaskWait } from "../../lib/task-wait-wire";
import type { TodoWait } from "../../lib/todo-wait-wire";
import type { Todo } from "../../lib/todos";
import type { Session } from "../../lib/types";
import { taskWaitWords } from "./status";
import type { TaskDetailRow } from "./types";

export interface CoreGlanceFacts extends GlanceContext {
  lead?: Session;
  /** Why its Agent did not start, in plain words. */
  failure?: string;
}

type CoreGlanceTask = Partial<Pick<TaskDetailRow, "phase" | "idle" | "working" | "needs" | "done_at" | "cancelled_at" | "start_error" | "agents" | "supervision" | "plan_id" | "planned_run">> & {
  due_at?: string | null;
  /** As the task sends it, or in a To-dos wait's words (lib/todo-domain-wire.ts coreWaitToTodoWait). */
  wait?: CoreTaskWait | (TodoWait & Pick<CoreTaskWait, "blocked_by">) | null;
};

const waitWords = (wait: NonNullable<CoreGlanceTask["wait"]>, now: number) => wait.reason?.trim() ||
  (known(parseTaskWaitKind(wait.kind)) ? taskWaitWords(wait as CoreTaskWait) : waitSummary(wait as TodoWait, now)) || t("tasks-core.phase_waiting");

const known = <T extends string>(value: T | { unknown: string }): T | undefined => (typeof value === "string" ? value : undefined);

/** Where a Core task is now. */
export function coreGlanceState(task: CoreGlanceTask, facts: CoreGlanceFacts): GlanceState {
  const agents = (task.agents ?? []).filter((a) => !a.dismissed_at);
  const begun = agents.some((a) => !a.start_error);
  const phase = task.phase && known(parseCoreTaskPhase(task.phase));
  const failed: GlanceState = { kind: "start_failed", reason: facts.failure, at: task.done_at ?? task.idle?.since };
  switch (phase) {
    case "done":
      return { kind: "done", at: task.done_at ?? undefined };
    case "cancelled":
      return { kind: "cancelled", at: task.cancelled_at ?? task.done_at ?? undefined };
    case "pending_review":
      return { kind: "verify" };
    case "needs_you": {
      const ask = task.needs?.kind;
      if (task.start_error && (!ask || ask === "retry")) return failed;
      return ask === "verify" ? { kind: "verify" } : { kind: "needs_you", ask, since: task.needs?.since };
    }
    case "working":
      switch (task.working?.reason) {
        case "starting":
          return { kind: "starting", since: task.working?.since };
        case "background":
          return { kind: "background" };
        case "reviewing":
          return { kind: "reviewing" };
      }
      return { kind: "working" };
    case "waiting": {
      const by = (task.wait?.blocked_by ?? []).filter((p) => p.title.trim());
      if (by.length) return { kind: "prerequisite", begun, id: by[0].id, title: by[0].title.trim(), more: by.length - 1 };
      if (task.wait?.kind === "usage_limit") return { kind: "usage_limit", resets: task.wait.wake_at };
      return { kind: "waiting", begun, what: task.wait ? waitWords(task.wait, facts.now) : t("tasks-core.phase_waiting") };
    }
  }
  if (task.start_error) return failed;
  // a newer manager's phase: the words the task lists have for it, not a task nobody started
  if (task.phase && !phase) return { kind: "waiting", begun: true, what: t("tasks-core.phase_unknown") };
  switch (task.idle && known(parseCoreTaskIdleReason(task.idle.reason))) {
    case "queued":
      return { kind: "queued" };
    case "start_failed":
      return failed;
    case "finished":
      return { kind: "finished" };
    case "stopped":
      return { kind: "stopped" };
    case "computer_offline": {
      const agent = agents.find((a) => !a.released_at);
      const off = facts.machines.find((m) => m.id === agent?.machine_id);
      return off ? { kind: "offline", machine: off.name, since: off.last_seen ?? task.idle?.since } : { kind: "stopped" };
    }
  }
  return begun ? { kind: "stopped" } : { kind: "not_started", handed: !!task.plan_id || !!task.planned_run };
}

/** The card of a Core task's detail. */
export function coreTaskGlance(task: CoreGlanceTask, criteria: readonly BriefCriterion[], facts: CoreGlanceFacts): TaskGlance {
  const state = coreGlanceState(task, facts);
  const counted = criteria.filter((c) => c.state !== "dropped");
  const by = task.due_at ? Date.parse(task.due_at) : NaN;
  return taskGlance(state, {
    progress: glanceProgress(task.supervision ?? undefined, facts.lead), who: glanceWho(task.agents ?? [], facts.lead, undefined, state, facts, task.planned_run),
    met: counted.filter((c) => c.state === "met").length, total: counted.length, dueBy: Number.isFinite(by) ? by : undefined,
  }, facts.now);
}

/** The card of a side panel's row. One built from a Core task (it has a phase and no view) says where it is itself; a
 *  To-dos row's view does. */
export function rowGlance(todo: Todo, facts: TodoGlanceFacts): TaskGlance {
  if (!todo.phase || todo.view || facts.superseded) return todoGlance(todo, facts);
  const state = coreGlanceState(todo, facts);
  return todoGlance(todo, facts, state.kind === "not_started" && facts.starting ? { kind: "starting" } : state);
}
