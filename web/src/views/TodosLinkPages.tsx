import { Suspense, useCallback, useMemo, useRef, type ReactNode } from "react";
import { useExternalRead } from "../features/external-sources/useExternalRead";
import { resolveTargetTasksCapability, type TargetTasksCapability } from "../features/tasks/target-capability";
import { isTaskConversationUnavailableError, isTasksContractsUnavailableError } from "../features/tasks/errors";
import { taskConversationFilterEnabled } from "../features/tasks/conversation-filter";
import { readLegacyTaskDetail } from "../features/tasks/todo-reads";
import type { TaskSummary } from "../features/tasks/types";
import { t } from "../i18n";
import { api } from "../lib/api";
import { lazyPage } from "../lib/lazy-page";
import { stampedHeaders, useChosenManager } from "../lib/manager-choice";
import { useRoster } from "../lib/managers";
import { href, navigate, onLinkClick, type Route } from "../lib/router";
import { getState, hubHas, useStore } from "../lib/store";
import { isPreHandlerRouteAbsent } from "../lib/task-twin";
import { calendarRange, parseDayKey, weekStartDay } from "../lib/todo-calendar";
import { taskSummaryToTodo } from "../lib/todo-domain-wire";
import { todoDueDay, type Todo } from "../lib/todos";
import { todosLinkFailure, type TodosLinkStatus, type TodosRoute } from "../lib/todos-split";
import { Button, IconButton, PageLoading } from "../ui/atoms";
import { Empty } from "../ui/Empty";
import "./tasks/tasks-core.css";

type TasksRoute = Extract<Route, { name: "tasks" }>;
type LegacyTarget = Extract<TargetTasksCapability, { status: "confirmed_legacy" }>;
type SidebarProps = { onToggleSidebar?: () => void };

const DirectionDetail = lazyPage(() => import("../features/external-sources/DirectionDetail").then((m) => m.DirectionDetail), { listed: false });
const TaskDetailView = lazyPage(() => import("./tasks/TaskDetailView").then((m) => m.TaskDetailView), { listed: false });
const RelatedTasksPage = lazyPage(() => import("../pages/related-tasks/RelatedTasksPage").then((m) => m.RelatedTasksPage), { listed: false });

function LinkPage({ title, children, onToggleSidebar }: SidebarProps & { title: string; children: ReactNode }) {
  return (
    <div className="flex h-full min-h-0 flex-col">
      <header className="flex h-14 shrink-0 items-center gap-2 px-3 sm:px-4">
        {onToggleSidebar && <IconButton icon="sidebar" label={t("app.sidebar")} onClick={onToggleSidebar} className="lg:hidden" />}
        <h1 className="text-base font-semibold text-ink">{title}</h1>
      </header>
      {children}
    </div>
  );
}

export function TodosLinkNotice({ status, retry, onToggleSidebar }: SidebarProps & { status: TodosLinkStatus | "failed"; retry?: () => void }) {
  const copy = {
    unknown: t("todos-split.link_unknown"),
    offline: t("tasks-core.offline_title"),
    forbidden: t("todos-split.link_forbidden"),
    failed: t("tasks-core.list_error_title"),
  };
  return (
    <LinkPage title={t("sidebar.nav_tasks")} onToggleSidebar={onToggleSidebar}>
      <div className="flex flex-1 flex-col" role="status">
        <Empty icon="target" title={copy[status]}
          detail={status === "offline" ? t("tasks-core.offline_body") : undefined}
          action={retry && status !== "forbidden" ? <Button className="touch-hit" onClick={retry}>{t("tasks-core.retry")}</Button> : undefined}
        />
      </div>
    </LinkPage>
  );
}

export function LegacyTodosPage({ route, target, onToggleSidebar }: SidebarProps & { route: TodosRoute; target: LegacyTarget }) {
  const { manager } = target;
  const { id } = route;
  const read = useMemo(() => id ? (signal: AbortSignal) => readLegacyTaskDetail({ status: "confirmed_legacy", manager, canWrite: false }, id, signal)
    : null, [manager, id]);
  const item = useExternalRead(read);
  const roster = useRoster();
  if (!id) return <TodoLinkList route={route} manager={manager} onToggleSidebar={onToggleSidebar} />;
  if (item.loading) return <PageLoading />;
  if (item.error) {
    const failure = resolveTargetTasksCapability({ roster, linkManager: manager, readError: item.error }).status;
    return <TodosLinkNotice status={todosLinkFailure(failure)} retry={item.retry} onToggleSidebar={onToggleSidebar} />;
  }
  return (
    <LinkPage title={t("sidebar.nav_todos")} onToggleSidebar={onToggleSidebar}>
      <section className="w-full max-w-3xl self-center overflow-y-auto px-4 py-4">
        <p className="text-meta text-ink-3">{t("todos-split.legacy_readonly")}</p>
        {item.data && (
          <>
            <h2 className="mt-2 break-words text-card-title font-semibold text-ink">{item.data.title}</h2>
            {item.data.done_at && <p className="mt-1 text-meta text-ink-3">{t("tasks-core.filter_done")}</p>}
            {item.data.notes && <p className="mt-3 whitespace-pre-wrap break-words text-sm text-ink">{item.data.notes}</p>}
          </>
        )}
      </section>
    </LinkPage>
  );
}

export function ScopedTasksPage({ route, onToggleSidebar }: SidebarProps & { route: TasksRoute }) {
  const roster = useRoster();
  const selectedManager = useChosenManager();
  const target = resolveTargetTasksCapability({ roster, linkManager: route.manager, selectedManager });
  if (target.status !== "supported") {
    return <TodosLinkNotice status={todosLinkFailure(target.status)} onToggleSidebar={onToggleSidebar} />;
  }
  const { manager, canWrite } = target;
  if (route.id) {
    const back = { ...route, id: undefined };
    return (
      <TaskDetailView key={JSON.stringify([manager, route.id])} taskId={route.id} manager={manager} canWrite={canWrite}
        onToggleSidebar={onToggleSidebar} onBack={() => navigate(back)} onDeleted={() => navigate(back, true)}
      />
    );
  }
  if (route.direction && !route.conversation) {
    return <DirectionDetail key={JSON.stringify([manager, route.direction])} id={route.direction} manager={manager}
      onToggleSidebar={onToggleSidebar} backRoute={{ name: "tasks", manager }}
    />;
  }
  return <TodoLinkList route={route} manager={manager} onToggleSidebar={onToggleSidebar} />;
}

/** Core list envelope for a saved conversation/direction link (one bounded page, no cursor walk). */
type ScopedTasksAnswer = { tasks?: TaskSummary[] };

/**
 * The saved-link list read: Core `/tasks` when the target manager accepts the conversation filter, otherwise the
 * legacy `/todos` projection. A conversation read never merges Personal To-dos items: they carry no conversation
 * relation, so doing so would show unrelated personal work on the conversation's page. The direction filter stays
 * client-side as before; the conversation tie check is needed only when the legacy server did not apply it.
 */
function useTodoLinkRows({ route, manager, relatedRead }: { route: TasksRoute | TodosRoute; manager: string; relatedRead: boolean }) {
  const roster = useRoster();
  const entry = roster?.managers.find((item) => item.id === manager);
  const contracts = entry?.tasks_contracts_v1;
  const { conversation, direction } = route;
  return useCallback(async (signal: AbortSignal): Promise<Todo[]> => {
    const headers = stampedHeaders(manager);
    const core = conversation
      ? taskConversationFilterEnabled(getState().features, entry?.online, entry?.tasks_conversation_filter_v1) && contracts !== false
      : contracts === true;
    const filterRows = (rows: Todo[], serverConversationFilter: boolean) => rows.filter((row) => {
      if (conversation && !serverConversationFilter && row.origin !== conversation && row.conversation_id !== conversation &&
          row.supervision?.supervisor !== conversation) return false;
      return !direction || (row.effective_direction_id || row.direction_id) === direction;
    });
    if (core) {
      const rows: Todo[] = [];
      let cursor: string | undefined;
      try {
        // The legacy scoped read was unpaged; walk the Core keyset pages (200 at a time, bounded) so a busy
        // conversation does not silently lose older tasks. Every page repeats the scope and owner_rows projection
        // the cursor binds; owner_rows keeps standalone concerns and expired asks that the pure default omits.
        for (let page = 0; page < 10; page += 1) {
          const query: Record<string, string> = { limit: "200", include: "owner_rows" };
          if (conversation) query.related_conversation_id = conversation;
          if (cursor) query.cursor = cursor;
          const answer = await api<ScopedTasksAnswer & { next_cursor?: string }>("/tasks", { headers, query, signal });
          for (const summary of answer.tasks ?? []) rows.push(taskSummaryToTodo(summary));
          cursor = answer.next_cursor || undefined;
          if (!cursor) break;
        }
        return filterRows(rows, Boolean(conversation));
      } catch (error) {
        // Only a first-page capability refusal may replay the whole read at /todos. A later-page failure or any
        // business/transport error surfaces through the page's retry state rather than silently truncating the list.
        if (rows.length > 0 || !(isPreHandlerRouteAbsent(error) || isTasksContractsUnavailableError(error) ||
              isTaskConversationUnavailableError(error))) throw error;
      }
    }
    const query = { fields: "list", ...(conversation && { related_conversation_id: conversation }) };
    const { todos } = await api<{ todos: Todo[] }>("/todos", { headers, query, signal });
    return filterRows(todos ?? [], relatedRead);
  }, [manager, conversation, direction, relatedRead, contracts, entry?.online, entry?.tasks_conversation_filter_v1]);
}

/** Core's flat task list has no conversation filter on older Managers. On a capable one the saved conversation page
 *  reads it directly (#34745); otherwise the existing scoped Manager projection is used: a conversation's address
 *  draws it as a page of its own (#32798), on a Manager without Core Tasks too (read only), and the other saved links
 *  as a plain list. */
function TodoLinkList({ route, manager, onToggleSidebar }: SidebarProps & { route: TasksRoute | TodosRoute; manager: string }) {
  const roster = useRoster();
  const { conversation } = route;
  const relatedRead = useStore((s) => hubHas(s.features, "todo_related_conversation"));
  // the store's task list when the latest read began: the conversation's page re-reads a change made while it was out
  const readFrom = useRef<readonly Todo[]>(undefined);
  const readRows = useTodoLinkRows({ route, manager, relatedRead });
  const read = useCallback(async (signal: AbortSignal) => {
    readFrom.current = getState().todos;
    return readRows(signal);
  }, [readRows]);
  const list = useExternalRead(read);
  if (list.loading) return <PageLoading />;
  if (list.error) {
    const failure = resolveTargetTasksCapability({ roster, linkManager: manager, readError: list.error }).status;
    return <TodosLinkNotice status={todosLinkFailure(failure)} retry={list.retry} onToggleSidebar={onToggleSidebar} />;
  }
  const calendar = route.name === "todos" && route.view === "calendar";
  const rows = list.data ?? [];
  if (conversation && !calendar) {
    return (
      <Suspense fallback={<PageLoading />}>
        <RelatedTasksPage route={{ ...route, conversation }} manager={manager} rows={rows} reread={read} readFrom={readFrom.current} onToggleSidebar={onToggleSidebar} />
      </Suspense>
    );
  }
  const visible = calendar ? rowsInCalendar(rows, route) : rows;
  return (
    <LinkPage title={t(route.name === "todos" ? "sidebar.nav_todos" : "sidebar.nav_tasks")} onToggleSidebar={onToggleSidebar}>
      {route.name === "todos" && <p className="px-4 pb-2 text-meta text-ink-3">{t("todos-split.legacy_readonly")}</p>}
      {visible.length ? (
        <ul className="w-full max-w-3xl self-center overflow-y-auto px-4">
          {visible.map((row) => {
            const link = { ...route, id: row.id, manager };
            return (
              <li key={row.id} className="border-b border-line">
                <a href={href(link)} onClick={(e) => onLinkClick(e, link)}
                  className="touch-hit flex items-center gap-2 rounded-control px-2 text-sm text-ink hover:bg-hover">
                  <span className="min-w-0 break-words">{row.title}</span>
                  {row.done_at && <span className="shrink-0 text-meta text-ink-3">{t("tasks-core.filter_done")}</span>}
                </a>
              </li>
            );
          })}
        </ul>
      ) : <Empty icon="target" title={t("todos.empty_title")} />}
    </LinkPage>
  );
}

function rowsInCalendar(rows: Todo[], route: TodosRoute) {
  const [from, to] = calendarRange(route.mode ?? "week", parseDayKey(route.date) ?? Date.now(), weekStartDay());
  return rows.filter((row) => {
    const due = row.due_at ? Date.parse(row.due_at) : todoDueDay(row);
    return due !== undefined && due >= from && due < to;
  });
}
