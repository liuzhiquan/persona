import { api, credentialOwner, errorText } from "../../lib/api";
import { noteItemManager, sameManager, stampedHeaders } from "../../lib/manager-choice";
import { currentRoster } from "../../lib/managers";
import { getState, setClosedHistoryLoading, updateTodoCache, type State } from "../../lib/store";
import { isClosedForHistory, type Todo } from "../../lib/todos";
import {
  taskDomainBackboneEnabled,
  taskSummaryToTodo,
} from "../../lib/todo-domain-wire";
import { isPreHandlerRouteAbsent } from "../../lib/task-twin";
import { taskConversationFilterEnabled } from "./conversation-filter";
import { isTaskConversationUnavailableError } from "./errors";
import type { TaskSummary } from "./types";

import type { TodoClosedCursor, TodoPageMetadata } from "../../lib/todo-board-wire";

export const TODO_RELATED_CONVERSATION_FEATURE = "todo_related_conversation";

type TodoPageAnswer = TodoPageMetadata & { todos: Todo[] };
/** The strict Core closed page envelope (`GET /tasks?filter=closed`). */
type TaskClosedPageAnswer = { tasks?: TaskSummary[]; next_cursor?: string };
type ClosedHistoryState = Pick<State, "closedCursors" | "closedErrors" | "closedLoading">;

/** The target manager's roster entry, whose own capability is precise in a mixed-version fleet. */
function managerTaskCaps(manager: string | undefined) {
  const id = manager?.trim();
  return id ? currentRoster()?.managers.find((entry) => sameManager(entry.id, id)) : undefined;
}

/**
 * Whether this conversation's history may read the Core `/tasks` domain. The target must have the Core contract and
 * the conversation filter; an unknown roster row falls back to the aggregate hello flags. A manager known to lack
 * either keeps the legacy `/todos` scoped read directly.
 */
export function conversationTasksEnabled(manager: string | undefined): boolean {
  const entry = managerTaskCaps(manager);
  const state = getState();
  if (entry?.tasks_contracts_v1 === false) return false;
  if (entry?.tasks_contracts_v1 !== true &&
      !taskDomainBackboneEnabled(state.features, state.assistant?.tasks_kernel)) return false;
  return taskConversationFilterEnabled(state.features, entry?.online, entry?.tasks_conversation_filter_v1);
}

/** A scoped Core read refused by a manager that ignores `related_conversation_id` (the hub's 409 pre-dispatch gate). */
function isConversationFilterUnavailable(error: unknown): boolean {
  return isTaskConversationUnavailableError(error);
}

/**
 * Preserve the membership the server's conversation filter matched. The narrow summary omits the original
 * `origin`/`conversation_id`/`supervision` fields and only carries the resolved direction as `origin`; when that
 * direction is empty or belongs to another conversation, relation panels would otherwise drop a row the server just
 * returned for this conversation. Record the queried conversation through the additive cross-direction field without
 * replacing the direction or any existing home field.
 */
function scopeConversationMembership(todo: Todo, conversationId: string): Todo {
  if (todo.origin === conversationId || todo.conversation_id === conversationId ||
      todo.supervision?.supervisor === conversationId) return todo;
  return { ...todo, conversation_id: conversationId };
}

export function closedHistoryError({ closedCursors, closedErrors, closedLoading }: ClosedHistoryState, manager: string): string | null {
  const cursor = closedCursors[manager];
  const error = closedErrors[manager];
  return !closedLoading && cursor?.has_more && error && error.cursor === cursor.next_cursor ? error.message : null;
}

/**
 * A Core `/tasks` cursor is base64 JSON of `{updated_at, manager, id, owner?}` while the legacy `/todos` cursor is
 * `{created_at, id}`. The dialect is therefore self-describing, which lets a refresh that fell back to the legacy
 * ledger still page its own cursors even when the capability gate advertises the strict domain. A cursor that cannot
 * be decoded keeps the capability-gated transport.
 */
function cursorTransport(cursor: string, domainGate: boolean): "tasks" | "legacy" {
  try {
    const raw = JSON.parse(atob(cursor.replace(/-/g, "+").replace(/_/g, "/"))) as { manager?: unknown; updated_at?: unknown; created_at?: unknown };
    if (typeof raw?.manager === "string" && typeof raw.updated_at === "string") return "tasks";
    if (typeof raw?.created_at === "string") return "legacy";
  } catch {
    // Opaque/non-base64 cursor: fall through to the advertised gate.
  }
  return domainGate ? "tasks" : "legacy";
}

/** Walk a bounded number of pages per manager. A page with only duplicates may lead to an older one. Each cursor
 *  chooses its own transport (strict Core `/tasks?filter=closed` or legacy `/todos`); the conversation-scoped page
 *  below always uses `related_conversation_id`. */
async function readOlderClosed(
  starts: [string, TodoClosedCursor][],
  previousErrors: State["closedErrors"],
  currentIds: () => ReadonlySet<string> | undefined,
) {
  const cursors: Record<string, TodoClosedCursor> = {};
  const added = new Map<string, Todo>();
  const errors = { ...previousErrors };
  const domainGate = taskDomainBackboneEnabled(getState().features, getState().assistant?.tasks_kernel);
  for (const [manager, start] of starts) {
    delete errors[manager];
    let cursor = start.next_cursor;
    for (let page = 0; cursor && page < 3; page++) {
      try {
        const domain = cursorTransport(cursor, domainGate) === "tasks";
        if (domain) {
          // The backbone seeds these cursors from an include=owner_rows closed window; the server binds the cursor to
          // that projection and rejects a replay without the same include.
          const query = new URLSearchParams({ filter: "closed", limit: "50", cursor, include: "owner_rows" });
          const answer = await api<TaskClosedPageAnswer>(`/tasks?${query}`, { headers: stampedHeaders(manager) });
          const known = currentIds();
          if (!known) return;
          const before = added.size;
          for (const summary of answer.tasks ?? []) {
            const todo = taskSummaryToTodo(summary);
            if (isClosedForHistory(todo) && !known.has(todo.id) && !added.has(todo.id)) added.set(todo.id, todo);
          }
          cursor = answer.next_cursor || "";
          if (added.size > before) break;
        } else {
          const query = new URLSearchParams({ limit: "50", cursor, fields: "list" });
          const answer = await api<TodoPageAnswer>(`/todos?${query}`, { headers: stampedHeaders(manager) });
          const known = currentIds();
          if (!known) return;
          const before = added.size;
          for (const todo of answer.todos ?? []) {
            if (isClosedForHistory(todo) && !known.has(todo.id) && !added.has(todo.id)) added.set(todo.id, todo);
          }
          cursor = answer.has_more ? answer.next_cursor || "" : "";
          if (added.size > before) break;
        }
      } catch (reason) {
        if (!currentIds()) return;
        errors[manager] = { cursor, message: errorText(reason) };
        break;
      }
    }
    // Keep the last successful cursor after a failure and still attempt the other managers.
    cursors[manager] = { next_cursor: cursor, has_more: Boolean(cursor) };
  }
  return { rows: [...added.values()], cursors, errors };
}

/** Extends the bounded list without replacing the hub's board. */
export async function loadOlderClosed(manager?: string) {
  const { closedCursors, closedErrors, closedLoading } = getState();
  if (closedLoading) return;
  const starts = Object.entries(closedCursors).filter(([id, cursor]) =>
    (!manager || id === manager) && cursor.has_more && cursor.next_cursor);
  if (!starts.length) return;
  const owner = credentialOwner();
  // A full list refresh or login reset replaces the cursor table, invalidating all older replies.
  const current = () => getState().closedCursors === closedCursors && credentialOwner() === owner;
  setClosedHistoryLoading(true);
  try {
    const history = await readOlderClosed(starts, closedErrors, () => current() ? new Set(getState().todos.map((todo) => todo.id)) : undefined);
    if (!history || !current()) return;
    for (const todo of history.rows) {
      if (todo.manager) noteItemManager(`/todos/${encodeURIComponent(todo.id)}`, todo.manager);
    }
    updateTodoCache(({ todos, olderClosedTodos }) => ({
      todos: [...todos, ...history.rows],
      olderClosedTodos: [...olderClosedTodos, ...history.rows],
      closedCursors: { ...closedCursors, ...history.cursors },
      closedLoading: false,
      closedErrors: history.errors,
    }));
  } catch (reason) {
    if (!current()) return;
    const message = errorText(reason);
    const errors = { ...closedErrors };
    for (const [m, cursor] of starts) errors[m] = { cursor: cursor.next_cursor, message };
    updateTodoCache(() => ({ closedLoading: false, closedErrors: errors }));
  }
}

/**
 * Loads one page of to-dos scoped to a single conversation without scanning unrelated workspace history.
 *
 * On a hub/manager that advertises `tasks_conversation_filter_v1` the read is the Core
 * `GET /tasks?related_conversation_id=…&filter=closed` page; its cursor already binds the conversation scope. Without
 * the flag the exact legacy `GET /todos?related_conversation_id=…&fields=list` read is used. A capability signal that
 * was stale (a manager reconnects as an older build, or the hub refuses the aggregate filter) permits one identical
 * legacy retry, and only for the first page: a Core cursor cannot be replayed against the legacy ledger. Business
 * refusals and transport failures are never replayed.
 */
export async function loadConversationHistoryPage({
  conversationId,
  manager,
  cursor,
  transport,
  signal,
}: {
  conversationId: string;
  manager?: string;
  cursor?: string;
  /** The transport the previous page used; its cursor cannot be replayed against the other domain. */
  transport?: "tasks" | "legacy";
  signal?: AbortSignal;
}): Promise<{ nextCursor: string; hasMore: boolean; rows: Todo[]; transport: "tasks" | "legacy" }> {
  const owner = credentialOwner();
  const headers = manager ? stampedHeaders(manager) : undefined;
  const readLegacy = async () => {
    const query = new URLSearchParams({
      related_conversation_id: conversationId,
      limit: "50",
      fields: "list",
    });
    if (cursor) query.set("cursor", cursor);
    return api<TodoPageAnswer>(`/todos?${query}`, { ...(headers ? { headers } : {}), signal });
  };

  let fetched: Todo[];
  let nextCursor: string;
  // A cursor is self-describing (Core keyset JSON has manager+updated_at; legacy has created_at). Once the stale
  // capability fallback returned a legacy cursor the caller carries `transport`, so following pages stay on /todos
  // even though the roster still advertises the filter.
  const useTasks = transport
    ? transport === "tasks"
    : cursorTransport(cursor ?? "", conversationTasksEnabled(manager)) === "tasks";
  if (useTasks) {
    const query = new URLSearchParams({
      related_conversation_id: conversationId,
      filter: "closed",
      limit: "50",
      // The default projection drops independent follows and expired ask rows before the conversation filter, and
      // the server binds the page cursor to this projection. Every page must ask for the same owner rows.
      include: "owner_rows",
    });
    if (cursor) query.set("cursor", cursor);
    try {
      const answer = await api<TaskClosedPageAnswer>(`/tasks?${query}`, { ...(headers ? { headers } : {}), signal });
      fetched = (answer.tasks ?? []).map((summary) =>
        scopeConversationMembership(taskSummaryToTodo(summary), conversationId));
      nextCursor = answer.next_cursor || "";
    } catch (error) {
      const staleCapability = !cursor && (isPreHandlerRouteAbsent(error) || isConversationFilterUnavailable(error));
      if (!staleCapability) throw error;
      const answer = await readLegacy();
      fetched = answer.todos ?? [];
      nextCursor = answer.has_more ? answer.next_cursor || "" : "";
      if (credentialOwner() !== owner) return { nextCursor: "", hasMore: false, rows: [], transport: "legacy" };
      noteFetchedRows(fetched);
      mergeFetchedRows(fetched);
      return { nextCursor, hasMore: Boolean(nextCursor), rows: fetched, transport: "legacy" };
    }
  } else {
    const answer = await readLegacy();
    fetched = answer.todos ?? [];
    nextCursor = answer.has_more ? answer.next_cursor || "" : "";
  }

  if (credentialOwner() !== owner) return { nextCursor: "", hasMore: false, rows: [], transport: useTasks ? "tasks" : "legacy" };
  noteFetchedRows(fetched);
  mergeFetchedRows(fetched);
  return { nextCursor, hasMore: Boolean(nextCursor), rows: fetched, transport: useTasks ? "tasks" : "legacy" };
}

/** Remember each row's owner for later item-scoped writes/reads, which resolve by the legacy path stamp. */
function noteFetchedRows(fetched: readonly Todo[]) {
  for (const todo of fetched) {
    if (todo.manager) noteItemManager(`/todos/${encodeURIComponent(todo.id)}`, todo.manager);
  }
}

/**
 * Add a history page's rows to the store once; an id already held (or repeated on the page) is not appended. A row
 * already in the cache from the global task list may lack the conversation membership the scoped read just proved;
 * fill only that missing field in place, preserving its other fields and position.
 */
function mergeFetchedRows(fetched: readonly Todo[]) {
  if (fetched.length === 0) return;
  updateTodoCache(({ todos, olderClosedTodos }) => {
    const conversations = new Map<string, string>();
    for (const todo of fetched) {
      if (todo.conversation_id) conversations.set(todo.id, todo.conversation_id);
    }
    let filled = false;
    const fillConversation = (todo: Todo): Todo => {
      const conversationId = conversations.get(todo.id);
      if (!conversationId || todo.conversation_id ||
          todo.origin === conversationId || todo.supervision?.supervisor === conversationId) return todo;
      filled = true;
      return { ...todo, conversation_id: conversationId };
    };
    const nextTodos = todos.map(fillConversation);
    const nextOlder = olderClosedTodos.map(fillConversation);

    const known = new Set(todos.map((t) => t.id));
    const added = new Map<string, Todo>();
    for (const todo of fetched) {
      if (!known.has(todo.id) && !added.has(todo.id)) added.set(todo.id, todo);
    }
    if (added.size === 0 && !filled) return {};
    const nextRows = [...added.values()];
    const nextClosed = nextRows.filter(isClosedForHistory);
    return {
      todos: [...nextTodos, ...nextRows],
      ...(filled || nextClosed.length > 0
        ? { olderClosedTodos: [...nextOlder, ...nextClosed] }
        : {}),
    };
  });
}
