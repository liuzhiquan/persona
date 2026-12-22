// Strict domain adapters for the Web's task backbone (#34745 / #34278, PR-W1).
//
// The legacy `GET /api/v1/todos` merged one wide row projection with the board and metadata in a single envelope. The
// strict domain split reads the same product truth from three bounded sources:
//   - `GET /api/v1/tasks`                         Core Task rows (narrow TaskSummary wire),
//   - `GET /api/v1/modules/personal-todos/items` personal to-do items (the personal domain),
//   - `GET /api/v1/modules/task-workspace/board`  the workspace board projection.
//
// This file holds only pure, side-effect-free adapters and the capability predicate so the mapping is unit-testable
// without a DOM or a network. Transport orchestration lives in store.ts (which owns the credential/numbering fences).
import type { TaskDetailRow, TaskSummary } from "../features/tasks/types";
import type { CoreTaskWait } from "./task-wait-wire";
import type { TodoWait, TodoWaitKind } from "./todo-wait-wire";
import { sameManager } from "./manager-choice";
import type { Todo, TodoAgent } from "./todos";
import type { Session } from "./types";

/** The hub hello feature that advertises the Core Task contract for the merged read. */
export const TASK_CONTRACTS_FEATURE = "tasks_contracts_v1";
/** The hub hello feature that advertises the Personal To-dos module. */
export const PERSONAL_TODOS_MODULE_FEATURE = "module.personal-todos";
/** The hub hello feature that advertises the Task Workspace module. */
export const TASK_WORKSPACE_MODULE_FEATURE = "module.task-workspace";
/**
 * Closed value of the `include` query parameter that adds standalone concern and expired-ask owner rows. It must match
 * the server's `assistantwire.TaskIncludeOwnerRows`; a cursor minted with it only replays with the same value.
 */
export const TASK_INCLUDE_OWNER_ROWS = "owner_rows";
/**
 * Response header the server sets to `1` when a `/tasks` answer honored `include=owner_rows`. The hub's merged read
 * sets it only while every aggregated manager honored it; an N-1 peer answers without it and the backbone falls back
 * to the full legacy `/todos` ledger. Matches `assistantwire.TaskOwnerRowsHeader`.
 */
export const TASK_OWNER_ROWS_HEADER = "X-Persona-Tasks-Owner-Rows";

/** Structural roster shape the closed-window fan-out needs (kept structural to avoid a type cycle). */
export interface StrictClosedRoster {
  default?: string;
  managers: readonly { id: string; installing?: string }[];
}

/**
 * Manager ids the strict backbone seeds per-manager closed cursors for, in stable order: the roster's default first,
 * then every installed roster manager, then managers stamped on the merged active rows (covers a roster read that has
 * not landed yet), and finally the local default. Duplicates are removed.
 */
export function strictClosedManagerIds(
  roster: StrictClosedRoster | null | undefined,
  rowManagers: readonly (string | undefined)[],
  fallbackDefault: string,
): string[] {
  const ids: string[] = [];
  const add = (id?: string | null) => {
    if (id && !ids.includes(id)) ids.push(id);
  };
  add(roster?.default);
  for (const manager of roster?.managers ?? []) {
    if (!manager.installing) add(manager.id);
  }
  for (const manager of rowManagers) add(manager);
  add(fallbackDefault);
  return ids;
}

/**
 * Whether the merged backbone may use the strict `/tasks` domain. The hub publishes `tasks_contracts_v1` only when
 * every manager in the merged roster offers the contract; the assistant profile's `tasks_kernel` is the same signal on
 * the default-manager path. Unit tests and N-1 hubs that advertise neither stay on the legacy `/todos` transport.
 */
export function taskDomainBackboneEnabled(features: readonly string[] | undefined, tasksKernel: boolean | undefined): boolean {
  return Boolean(features?.includes(TASK_CONTRACTS_FEATURE) || tasksKernel === true);
}

/** Whether a module is advertised in the merged hello feature list. */
export function moduleFeatureEnabled(features: readonly string[] | undefined, feature: string): boolean {
  return Boolean(features?.includes(feature));
}

/** Fold the Core Task phase into the legacy lifecycle clocks when the wire did not carry them explicitly. */
function phaseLifecycle(summary: TaskSummary): Pick<Todo, "done_at" | "cancelled_at"> {
  const closed = summary.phase === "done" || summary.phase === "cancelled";
  return {
    // The generated summary already carries authoritative clocks; only fill a missing closed clock from the phase so
    // the row is classified closed by `isClosedForHistory`. An explicit null/undefined is respected.
    done_at: summary.done_at ?? (closed && summary.phase === "done" ? summary.updated_at : undefined),
    cancelled_at: summary.cancelled_at ?? (summary.phase === "cancelled" ? summary.updated_at : undefined),
  };
}

/** The Core wait kinds the To-dos wait names otherwise; the manager folds those into these (task/projection waitOf). */
const CORE_WAIT_AS_TODO: Readonly<Record<string, TodoWaitKind>> = { user: "person_reply", external: "external_event", dependency: "todo_handoff" };

/** A Core summary's wait in the To-dos wait's words, so every reader of `Todo.wait` reads one shape: its kind, its
 *  reason, its clocks, and the first task it waits for. A kind neither knows stays as it came (it then reads as a wait). */
export function coreWaitToTodoWait(wait: CoreTaskWait): TodoWait {
  const first = wait.blocked_by?.find((p) => p?.title?.trim());
  return {
    kind: CORE_WAIT_AS_TODO[wait.kind] ?? (wait.kind as TodoWaitKind),
    ...(wait.reason ? { reason: wait.reason } : {}),
    ...(wait.wake_at ? { wake_at: wait.wake_at } : {}),
    ...(wait.until ? { until: wait.until } : {}),
    ...(first ? { waiting_on: first.title.trim(), handoff_todo_id: first.id as unknown as TodoWait["handoff_todo_id"] } : {}),
  };
}

/**
 * Adapt one narrow Core Task summary to the wide legacy `Todo` row the store/UI cache consumes. TaskSummary overlaps
 * Todo's scalar fields by wire construction (id/manager/title/clocks/due/project/priority/direction/…), so the
 * overlap is spread rather than re-listed; only the required created_at default, phase-derived closed clocks and the
 * wait's words are normalized. Rich projections (notes, view, agents, blockers) are absent from the list summary: the
 * session lists' own task links supply the Agents (`withLinkedAgents`), waiting rows get a detail read, and what the
 * summary already says stands in for the rest. Its home is its resolved direction until a detail names one
 * (`directionOriginFallback`), and a working task its supervisor is reviewing reads as that review, as its supervision says.
 */
export function taskSummaryToTodo(summary: TaskSummary): Todo {
  if (!summary || typeof summary.id !== "string" || !summary.id) {
    throw new Error("taskSummaryToTodo requires a TaskSummary with an id");
  }
  const priority = summary.priority === "normal" ? "" : (summary.priority ?? undefined);
  const direction = summary.effective_direction_id?.trim() || "";
  return {
    ...(summary as unknown as Todo),
    id: summary.id,
    title: summary.title,
    manager: summary.manager,
    created_at: summary.created_at ?? summary.updated_at,
    updated_at: summary.updated_at,
    ...phaseLifecycle(summary),
    ...(priority !== undefined ? { priority } : {}),
    ...(summary.wait ? { wait: coreWaitToTodoWait(summary.wait) } : {}),
    ...(direction ? { origin: direction } : {}),
    ...(summary.phase === "working" && summary.working?.reason === "reviewing" ? { supervision: { supervisor: direction, state: "pending_review" } } : {}),
  };
}

/** Agents lists withLinkedAgents made, so the next session list redoes them and Agents a manager sent (a detail read)
 *  are never touched. A row copied with a spread keeps the same list, and stays this module's to redo. */
const linkedAgents = new WeakSet<readonly TodoAgent[]>();

type LinkSession = Pick<Session, "machine_id" | "session_id" | "manager" | "todo" | "deleted" | "started_at" | "title" | "cwd" | "agent">;

/** A linked session as the Agent of the task its own link names. */
function linkedAgent(s: LinkSession): TodoAgent {
  return {
    machine_id: s.machine_id, session_id: s.session_id, linked_at: s.started_at ?? "",
    ...(s.title ? { title: s.title } : {}), ...(s.cwd ? { cwd: s.cwd } : {}), ...(s.agent ? { agent: s.agent } : {}),
  };
}

function sameAgents(a: readonly TodoAgent[] | undefined, b: readonly TodoAgent[] | undefined): boolean {
  if (!a || !b) return a === b;
  return a.length === b.length && a.every((x, i) => x.machine_id === b[i].machine_id && x.session_id === b[i].session_id &&
    x.linked_at === b[i].linked_at && x.title === b[i].title && x.cwd === b[i].cwd && x.agent === b[i].agent);
}

/**
 * The Agents of each Core summary row, from the session lists' own task links (`Session.todo`, which the hub sets on
 * every session an open task holds now; a released Agent has none): the summary names none, and a detail read only
 * comes for the rows waiting on the owner. A session of another manager, or a deleted one, is never linked. Rows with
 * the Agents a manager sent, a view, or no Core phase stay as they are. Pure, and the list and each row keep their
 * identity while the links stay the same, however often the session lists are pushed; returns `todos` itself then.
 */
export function withLinkedAgents(todos: readonly Todo[], sessions: Iterable<LinkSession>): Todo[] {
  let byTodo: Map<string, Map<string, LinkSession>> | undefined;
  let out: Todo[] | undefined;
  todos.forEach((todo, i) => {
    const ours = todo.agents !== undefined && linkedAgents.has(todo.agents);
    if (!ours && (todo.agents !== undefined || todo.view !== undefined || todo.phase === undefined)) return;
    if (!byTodo) {
      byTodo = new Map();
      for (const s of sessions) {
        const id = s.todo?.id;
        if (!id || s.deleted) continue;
        const rows = byTodo.get(id) ?? new Map<string, LinkSession>();
        byTodo.set(id, rows);
        const key = `${s.machine_id}/${s.session_id}`;
        if (!rows.has(key)) rows.set(key, s);
      }
    }
    const found = [...(byTodo.get(todo.id)?.entries() ?? [])]
      .filter(([, s]) => sameManager(s.manager, todo.manager))
      .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
      .map(([, s]) => linkedAgent(s));
    const next = found.length ? found : undefined;
    if (sameAgents(todo.agents, next)) return;
    let row: Todo;
    if (next) {
      linkedAgents.add(next);
      row = { ...todo, agents: next };
    } else {
      row = { ...todo };
      delete row.agents;
    }
    (out ??= todos.slice())[i] = row;
  });
  return out ?? (todos as Todo[]);
}

/**
 * Whether a narrow Core summary is one of the few rows whose tray/overview classification needs rich projections the
 * list summary omits (`ask`/`supervision`/`view`/`agents`/`origin`/`delivery`). These are exactly the rows waiting on
 * the owner or on owner verification: `phase === "needs_you"`, an open ask (`ask_pending`), or the Core
 * `pending_review` phase. The server maps `supervision.state === "user_check"` to Core `pending_review` (while the
 * supervisor's own `pending_review` maps to `working`), so this phase selects the To-verify rows too. Ordinary
 * working/idle rows keep their narrow shape and never trigger a detail read, which keeps the enrichment bounded.
 */
export function taskDetailEnrichmentNeeded(summary: Pick<TaskSummary, "phase" | "ask_pending">): boolean {
  return summary.phase === "needs_you" || summary.phase === "pending_review" || summary.ask_pending === true;
}

/**
 * Adapt one canonical `GET /tasks/{id}` detail row onto the wide legacy `Todo` cache. The detail carries every rich
 * projection the decision/verify cards need (`ask`, `supervision`, `decision_review`, `decision_later`, `delivery`,
 * `origin`, `agents`) but, like the summary, no legacy board `view`. The summary overlap is spread first so the
 * detail's authoritative scalars win, then the same closed-clock normalization as {@link taskSummaryToTodo} applies.
 * Returns undefined for a malformed envelope.
 */
export function taskDetailToTodoRow(detail: TaskDetailRow | undefined | null): Todo | undefined {
  if (!detail || typeof detail.id !== "string" || !detail.id) return undefined;
  const priority = detail.priority === "normal" ? "" : (detail.priority ?? undefined);
  return {
    ...(detail as unknown as Todo),
    id: detail.id,
    title: detail.title,
    manager: detail.manager,
    created_at: detail.created_at ?? detail.updated_at,
    updated_at: detail.updated_at,
    ...phaseLifecycle(detail as unknown as TaskSummary),
    ...(priority !== undefined ? { priority } : {}),
    ...(detail.wait ? { wait: coreWaitToTodoWait(detail.wait) } : {}),
  };
}

/**
 * The conservative rich signal for a waiting row whose detail read failed or was skipped by the bounded cap. The
 * Core phase is itself an authoritative server projection (`projection.phaseOf`): `pending_review` is produced only
 * for `supervision.state === "user_check"` (the supervisor's own `pending_review` maps to `working`), and
 * `needs_you`/`ask_pending` rows wait on the owner. Reconstructing the minimal `supervision` state lets the existing
 * classifiers place the row in To verify / Needs you instead of dropping it into In progress and labelling it
 * "starting" from the empty agents list. The direction id homes it in the right direction conversation. This is only
 * a classification floor: the full card actions arrive with the detail read or when the row is opened.
 */
export function narrowWaitingFallback(summary: Pick<TaskSummary, "phase" | "effective_direction_id">): Pick<Todo, "supervision"> {
  const supervisor = summary.effective_direction_id?.trim() || "";
  if (summary.phase === "pending_review") {
    return { supervision: { supervisor, state: "user_check" } };
  }
  return { supervision: { supervisor, state: "needs_user" } };
}

/**
 * Last-resort conversation home for a merged detail row. The shared membership rule
 * (`todoBelongsToConversation`, #35045) homes a task by `origin` or `supervision.supervisor`; a Core detail can
 * carry the resolved `effective_direction_id` without either membership field (the narrow summary carries it too).
 * When neither home field is present, stamp the resolved direction onto `origin` so direction conversations and the
 * workspace roster attribute the row correctly without touching `task-cards.ts`. Returns undefined when no fallback
 * is needed (a real origin/supervisor exists, or no direction is known).
 */
export function directionOriginFallback(summary: Pick<TaskSummary, "effective_direction_id">, detail: Todo): Pick<Todo, "origin"> | undefined {
  const direction = detail.effective_direction_id?.trim() || summary.effective_direction_id?.trim();
  if (!direction) return undefined;
  if (detail.origin?.trim() || detail.supervision?.supervisor?.trim()) return undefined;
  return { origin: direction };
}

/**
 * Fold an enriched detail row back over its narrow summary row. The detail's rich fields win; a waiting row without a
 * detail (read failure or the bounded cap) keeps the summary scalars plus the conservative classification floor so
 * the Needs-you / To-verify surfaces still place it. Pure and id-keyed; returns a new array.
 */
export function enrichDomainTaskRows(
  summaries: readonly TaskSummary[],
  details: ReadonlyMap<string, Todo>,
): Todo[] {
  return summaries.map((summary) => {
    const base = taskSummaryToTodo(summary);
    const detail = details.get(summary.id);
    if (detail) {
      // the detail's own home wins; the summary's direction stands in only where the detail names neither
      return { ...base, ...detail, origin: detail.origin?.trim() ? detail.origin : directionOriginFallback(summary, detail)?.origin };
    }
    if (taskDetailEnrichmentNeeded(summary)) {
      return { ...base, ...narrowWaitingFallback(summary) };
    }
    return base;
  });
}

/** Structural subset of the Personal To-dos module item the backbone needs. Kept structural so this core file does
 *  not import a feature module's client (the no-module-reference guard). */
export interface PersonalItemLike {
  id: string;
  title: string;
  notes?: string;
  created_at: string;
  updated_at: string;
  done_at?: string | null;
  due_at?: string | null;
  due_date?: string | null;
  remind_at?: string | null;
  priority?: string;
  someday_until?: string | null;
  restored_at?: string | null;
  section?: string;
  schedule_only?: boolean;
}

/**
 * Adapt one Personal To-dos item to a legacy `Todo` row. Personal items are owned through the manager selector (the
 * module client sends the owner header), so no manager id is stamped here; the store's request context supplies it.
 * `item_type: "personal"` and `audience: "human"` make the domain explicit to classification code. The module-only
 * `section`/`checklist`/`schedule_only` projections are not part of the wide Todo cache; `schedule_only` items are
 * represented by their Core task row and are filtered before this adapter runs.
 */
export function personalItemToTodo(item: PersonalItemLike, manager?: string): Todo {
  if (!item || typeof item.id !== "string" || !item.id) {
    throw new Error("personalItemToTodo requires an item with an id");
  }
  return {
    id: item.id,
    title: item.title,
    notes: item.notes,
    created_at: item.created_at,
    updated_at: item.updated_at,
    done_at: item.done_at ?? null,
    due_at: item.due_at ?? null,
    due_date: item.due_date ?? null,
    remind_at: item.remind_at ?? null,
    priority: item.priority ?? "",
    someday_until: item.someday_until ?? null,
    restored_at: item.restored_at ?? null,
    ...(manager ? { manager } : {}),
    item_type: "personal",
    audience: "human",
  };
}

/** Merge domain rows into one de-duplicated Todo list. Core tasks win on an id collision; personal rows append. */
export function mergeDomainTodoRows(taskRows: readonly Todo[], personalRows: readonly Todo[]): Todo[] {
  const seen = new Set<string>();
  const merged: Todo[] = [];
  for (const row of [...taskRows, ...personalRows]) {
    if (!row?.id || seen.has(row.id)) continue;
    seen.add(row.id);
    merged.push(row);
  }
  return merged;
}

/**
 * Personal scheduling fields that belong to the Personal To-dos module and must never be forwarded as-is to the Core
 * `PATCH /tasks/{id}` wire. Core owns the instant `due_at` scalar; day-level `due_date` and `remind_at` are the
 * personal domain's schedule projection. The legacy merged `/todos/{id}` handler accepts both, which is why the
 * partition is applied only on the strict domain path.
 */
export const PERSONAL_SCHEDULE_PATCH_KEYS = ["due_date", "remind_at"] as const;

/** A patch shaped like the wide `TodoPatch` (structural to avoid importing the circular todos module). */
export type DomainTodoPatch = Record<string, unknown>;

/** Split a wide Todo patch into the Core-safe subset and the personal-schedule subset. */
export function splitTodoPatchByDomain(patch: DomainTodoPatch): { core: DomainTodoPatch; personal: DomainTodoPatch } {
  const core: DomainTodoPatch = {};
  const personal: DomainTodoPatch = {};
  for (const [key, value] of Object.entries(patch)) {
    if ((PERSONAL_SCHEDULE_PATCH_KEYS as readonly string[]).includes(key)) personal[key] = value;
    else core[key] = value;
  }
  return { core, personal };
}

/** Whether a loaded cache row belongs to the Personal domain (explicit classification or human audience). */
export function isPersonalDomainRow(row: Pick<Todo, "item_type" | "audience"> | undefined): boolean {
  return row?.item_type === "personal" || row?.audience === "human";
}
