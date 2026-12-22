// One conversation's tasks as a page (#32798): what a conversation tray's All tasks opens, and where an old saved
// To-dos link with ?conversation= lands. The rows are the trays' own row (#24888), so the page matches the tray it was
// opened from; the Active / Needs you / Done filters are the Tasks page's. Loaded only with this page.
//
// The page body lives under web/src/pages/ (docs/architecture/core-ui-governance.md, "Directory-level roots"): its
// filters, rows and header links are this page's own controls. Its file name avoids the protected shell words, so the
// directory root covers it.
import { useEffect, useMemo, useRef, useState } from "react";
import { isNeedsYouTaskPhase, isTerminalTaskPhase } from "../../features/tasks/cache";
import { t } from "../../i18n";
import { conversationTitle } from "../../lib/conversations";
import { useFeed } from "../../lib/feed";
import { ago } from "../../lib/format";
import { sameManager } from "../../lib/manager-choice";
import { href, navigate, onLinkClick, type Route } from "../../lib/router";
import { useStore } from "../../lib/store";
import { reportText } from "../../lib/supervision-more";
import type { TaskSummary } from "../../lib/task-core-wire";
import { isClosedForHistory, mostUrgentAgent, todoRank, type Todo, type TodoStatus } from "../../lib/todos";
import { TODO_LIST_SECTIONS } from "../../lib/todo-view-wire";
import { Button, cx, IconButton } from "../../ui/atoms";
import { Empty } from "../../ui/Empty";
import { Icon } from "../../ui/icons";
import { useRpgRoleIcons } from "../../ui/RpgRoleIcon";
import { onSegmentKey, SegmentedTrack } from "../../ui/Segmented";
import { progressOf, statusOf, TaskMark, useTaskLookup } from "../../views/assistant/Tasks";
import { taskStateLook } from "../../views/assistant/TaskRows";
import { TaskRowFrame, TaskRowLine } from "../../views/assistant/TaskRowFrame";
import "../../views/tasks/tasks-core.css";

/** The Tasks address, or the old To-dos one a Manager without Core Tasks keeps (read only). */
type ScopedRoute = Extract<Route, { name: "tasks" | "todos" }> & { conversation: string };
type Filter = "active" | "needs_you" | "done";
const FILTERS: readonly Filter[] = ["active", "needs_you", "done"];

/** Where the hub files a task among its sections (Needs you, Working, … Just finished): a task without the hub's view
 *  goes after them. */
function place(todo: Todo): number {
  const at = todo.view ? TODO_LIST_SECTIONS.indexOf(todo.view.section) : -1;
  return at < 0 ? TODO_LIST_SECTIONS.length : at;
}

/** The conversation's name as the sidebar shows it, from whatever list already holds the row; undefined when none does. */
function useConversationName(sid: string, manager: string): string | undefined {
  return useStore((s) => {
    const main = s.assistant?.main === sid;
    const fromProfile = s.assistant?.conversations?.find((row) => row.session_id === sid && !row.deleted);
    if (fromProfile) return conversationTitle(fromProfile, main);
    const listed = s.sessionSummaries.find((row) => row.assistant && row.session_id === sid && !row.deleted && sameManager(row.manager, manager));
    if (listed) return conversationTitle(listed, main);
    for (const rows of Object.values(s.sessions)) {
      const row = rows.find((r) => r.assistant && r.session_id === sid && !r.deleted && sameManager(r.manager, manager));
      if (row) return conversationTitle(row, main);
    }
    return undefined;
  });
}

/** The Core phase a store row carries when the store built it from a Core summary (`taskSummaryToTodo`); undefined on
 *  a To-dos row (a Manager without Core Tasks, or the related read's own row). */
function corePhase(todo: Todo): string | undefined {
  const phase = (todo as Partial<Pick<TaskSummary, "phase">>).phase;
  return typeof phase === "string" ? phase : undefined;
}

/** What a live copy built from a Core summary may change on the related read's row, field by field: true takes the
 *  summary's value whenever the summary carries the field. A Record over every summary field, so a new one has to be
 *  decided here. The rich fields a summary does not carry (view, agents, supervision, origin) always keep the read's. */
const FROM_SUMMARY: Record<Exclude<keyof TaskSummary, "id" | "manager">, boolean> = {
  title: true, phase: true, updated_at: true, created_at: true, done_at: true, cancelled_at: true, due_at: true,
  priority: true, quiet: true, project: true, effective_direction_id: true, effective_direction_name: true,
  ask_pending: true, idle: true, working: true, needs: true, role_pipeline: true, failed_start_superseded: true,
  // the summary's wait is the narrower Core wait (no waiting_on, no wake condition): handled in withLive
  wait: false,
};

/** The read row brought up to date by the store's copy. A To-dos copy (a Manager without Core Tasks) is the read's own
 *  projection, newer, so it stands in whole. A Core summary copy only updates the fields it carries: its title, phase,
 *  clocks and the rest of FROM_SUMMARY (the closed clocks always, so a finished or reopened task shows at once); the
 *  read's wait stays while the task still waits and goes once the summary neither waits nor carries a wait. */
function withLive(read: Todo, live: Todo): Todo {
  const phase = corePhase(live);
  if (phase === undefined) return live;
  const next: Record<string, unknown> = { ...read };
  const from = live as unknown as Record<string, unknown>;
  for (const [key, take] of Object.entries(FROM_SUMMARY)) if (take && key in from) next[key] = from[key];
  if (live.wait != null) next.wait = read.wait ?? live.wait;
  else if (phase !== "waiting") next.wait = undefined;
  return next as unknown as Todo;
}

/** Whether a row is closed, by its Core phase when it has one. */
function rowClosed(todo: Todo): boolean {
  const phase = corePhase(todo);
  return phase !== undefined ? isTerminalTaskPhase(phase) : isClosedForHistory(todo) || Boolean(todo.done_at);
}

/** The read rows, each brought up to date by the store's live copy when it has one (withLive), plus the tasks the store
 *  has seen this conversation start or supervise since the read (in the address's direction, when it names one): the
 *  page keeps up while it is open. A row leaves when the hub says it is gone (404), or when the store stops listing it
 *  while it was open: closing a task keeps it among the store's closed rows, so only a deletion drops an open one. A
 *  closed row the store stops listing has only left the closed window and stays as last seen. */
function useLiveRows(read: readonly Todo[], conversation: string, direction: string | undefined, manager: string): Todo[] {
  const todos = useStore((s) => s.todos);
  const gone = useStore((s) => s.todoGone);
  // each id's last live copy while the page is open, kept after the store drops it
  const lastLive = useRef(new Map<string, Todo>());
  const rows = useMemo(() => {
    const live = new Map<string, Todo>();
    for (const todo of todos) if (sameManager(todo.manager, manager)) live.set(todo.id, todo);
    const rows: Todo[] = [];
    for (const row of read) {
      if (gone[row.id]) continue;
      const copy = live.get(row.id);
      if (copy) {
        rows.push(withLive(row, copy));
        continue;
      }
      const last = lastLive.current.get(row.id);
      if (!last) rows.push(row);
      else if (rowClosed(last)) rows.push(withLive(row, last));
    }
    const seen = new Set(read.map((row) => row.id));
    for (const todo of live.values()) {
      if (seen.has(todo.id) || gone[todo.id]) continue;
      if (direction && (todo.effective_direction_id || todo.direction_id) !== direction) continue;
      // the same ties TodoLinkList keeps for a hub without the related read
      if (todo.origin === conversation || todo.conversation_id === conversation || todo.supervision?.supervisor === conversation) rows.push(todo);
    }
    return rows;
  }, [read, todos, gone, conversation, direction, manager]);
  useEffect(() => {
    for (const todo of todos) if (sameManager(todo.manager, manager)) lastLive.current.set(todo.id, todo);
  }, [todos, manager]);
  return rows;
}

interface Row { todo: Todo; status: TodoStatus; filter: Exclude<Filter, "active"> | "open" }

export function RelatedTasksPage({ route, manager, rows: read, onToggleSidebar }: {
  route: ScopedRoute;
  manager: string;
  rows: readonly Todo[];
  onToggleSidebar?: () => void;
}) {
  const { conversation, direction } = route;
  // A Manager without Core Tasks keeps the old To-dos address, its rows and its list read only.
  const legacy = route.name === "todos";
  const name = useConversationName(conversation, manager);
  const todos = useLiveRows(read, conversation, direction, manager);
  const lookup = useTaskLookup();
  const plans = useFeed((s) => s.plans);
  const rpgIcons = useRpgRoleIcons();
  const [chosen, setChosen] = useState<Filter>();

  const rows = useMemo<Row[]>(() => todos.map((todo) => {
    const status = statusOf(todo, lookup, plans);
    // A row with a Core phase is filed by the Tasks page's own predicates (features/tasks/cache.ts), so these filters
    // and counts are its Active / Needs you / Done: Needs you is needs_you or pending_review, quiet tasks included.
    const phase = corePhase(todo);
    if (phase !== undefined) {
      if (isTerminalTaskPhase(phase)) return { todo, status, filter: "done" as const };
      return { todo, status, filter: isNeedsYouTaskPhase(phase) ? "needs_you" as const : "open" as const };
    }
    // Without one (a Manager without Core Tasks, or a closed row outside the store's window) the hub's To-dos view
    // files it; a hub without the view leaves done_at and the task's own state.
    const view = todo.view;
    if (isClosedForHistory(todo) || (view ? view.phase === "done" : Boolean(todo.done_at))) return { todo, status, filter: "done" as const };
    const needs = view ? view.section === "needs_you" && !todo.quiet : status === "needs_you" || status === "interrupted";
    return { todo, status, filter: needs ? "needs_you" as const : "open" as const };
  }), [todos, lookup, plans]);

  const counts = useMemo(() => {
    const done = rows.filter((row) => row.filter === "done").length;
    return { active: rows.length - done, needs_you: rows.filter((row) => row.filter === "needs_you").length, done };
  }, [rows]);
  // Until one is chosen, the filter with something in it: a conversation whose work is all done opens on Done.
  const filter: Filter = chosen ?? (counts.active === 0 && counts.done > 0 ? "done" : "active");

  const visible = useMemo(() => {
    const at = (iso?: string) => (iso ? Date.parse(iso) || 0 : 0);
    const picked = rows.filter((row) => filter === "done" ? row.filter === "done" : filter === "needs_you" ? row.filter === "needs_you" : row.filter !== "done");
    return filter === "done"
      ? picked.sort((a, b) => at(b.todo.done_at ?? b.todo.updated_at) - at(a.todo.done_at ?? a.todo.updated_at))
      // what waits on the user first, as in the tray; then in the hub's own order (its sections, its rank in each),
      // and where it sends none in the tray's (working before finished), the latest moved first
      : picked.sort((a, b) => Number(b.filter === "needs_you") - Number(a.filter === "needs_you") ||
        place(a.todo) - place(b.todo) || (a.todo.view?.rank ?? 0) - (b.todo.view?.rank ?? 0) ||
        todoRank(a.todo, a.status) - todoRank(b.todo, b.status) || at(b.todo.updated_at) - at(a.todo.updated_at));
  }, [rows, filter]);

  const labels: Record<Filter, string> = {
    active: t("tasks-core.filter_active"),
    needs_you: t("tasks-core.filter_needs_you"),
    done: t("tasks-core.filter_done"),
  };
  const empty: Record<Filter, string> = {
    active: t("tasks-core.empty_active_title"),
    needs_you: t("tasks-core.empty_needs_you_title"),
    done: t("tasks-core.empty_done_title"),
  };
  const chat: Route = { name: "persona", sid: conversation, manager };
  const all: Route = legacy ? { name: "todos", manager } : { name: "tasks", manager };

  return (
    <div className="flex h-full min-h-0 flex-col" data-conversation-tasks-page={conversation}>
      <header className="flex h-14 shrink-0 items-center gap-2 border-b border-line px-3 sm:px-4">
        {onToggleSidebar && <IconButton icon="sidebar" label={t("app.sidebar")} onClick={onToggleSidebar} className="lg:hidden" />}
        <div className="min-w-0 flex-1">
          <h1 className="truncate text-base font-semibold text-ink">{t("sidepanel.conversation_tasks")}</h1>
          {/* where these tasks came from, and the way back to it */}
          {name && (
            <a href={href(chat)} onClick={(e) => onLinkClick(e, chat)} data-conversation-link
              className="block truncate text-meta text-ink-3 hover:text-ink hover:underline">{name}</a>
          )}
        </div>
        {/* the conversation tray's way on to every task, kept on the page it opens */}
        <Button tone="quiet" size="sm" testId="conversation-tasks-all" className="touch-hit shrink-0 pr-1 pl-2" onClick={() => navigate(all)}>
          {t("assistant-tasks.all_tasks")}
          <Icon name="chevronRight" size={12} />
        </Button>
      </header>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex w-full max-w-3xl flex-col gap-3 px-3 py-3 sm:px-4">
          <SegmentedTrack
            role="radiogroup"
            label={t("tasks-core.filter_label")}
            className="tasks-core-filter-track w-full max-w-sm rounded-control bg-inset p-0.5 shadow-hairline"
            thumbClassName="rounded-chip bg-surface shadow-btn"
          >
            {FILTERS.map((id, i) => {
              const selected = filter === id;
              return (
                // switches this conversation's tasks between Active, Needs you and Done
                <button key={id} type="button" role="radio" aria-checked={selected} tabIndex={selected ? 0 : -1}
                  data-selected={selected ? "true" : "false"} data-filter={id}
                  onClick={() => setChosen(id)}
                  onKeyDown={(e) => onSegmentKey(e, i, FILTERS.length, (j) => setChosen(FILTERS[j]))}
                  className={cx(
                    "relative z-[1] flex items-center justify-center gap-1.5 rounded-chip px-2 py-1.5 text-label font-medium transition-colors whitespace-nowrap",
                    selected ? "text-ink" : "text-ink-2 hover:text-ink",
                  )}
                >
                  <span className="tasks-core-filter-label">{labels[id]}</span>
                  <span className={cx("text-submeta tabular-nums",
                    id === "needs_you" && counts[id] > 0 ? "font-semibold text-attention" : selected ? "text-ink-2" : "text-ink-3")}>
                    {counts[id]}
                  </span>
                </button>
              );
            })}
          </SegmentedTrack>
          {legacy && <p className="text-meta text-ink-3">{t("todos-split.legacy_readonly")}</p>}
          {visible.length === 0 ? <Empty icon="target" title={empty[filter]} /> : (
            <ul className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card" data-testid="conversation-tasks-list">
              {visible.map(({ todo, status, filter: kind }) => {
                const session = mostUrgentAgent(todo, lookup)?.session;
                const doing = todo.wait != null ? todo.wait.reason : reportText(todo.supervision, false) || progressOf(session)?.text || todo.start_error;
                const summary = kind === "done" ? ago(todo.done_at ?? todo.updated_at) : doing;
                const look = taskStateLook(todo, status, lookup);
                const link: Route = { ...route, id: todo.id, manager };
                return (
                  <li key={todo.id}>
                    <TaskRowFrame
                      data-conversation-task={todo.id}
                      onClick={() => navigate(link)}
                      markAttrs={{ "data-task-mark": status }}
                      mark={rpgIcons && (session || todo.agents?.length)
                        ? <rpgIcons.RpgRoleIcon role={rpgIcons.taskRpgRole(session, todo.agents, todos.some((child) => child.part_of === todo.id))} size={20} />
                        : <TaskMark status={status} />}
                      title={todo.title}
                      titleTooltip={todo.title}
                      line={summary ? <TaskRowLine title={summary}>{summary}</TaskRowLine> : undefined}
                      stateAttrs={{ "data-task-status": status }}
                      stateClass={look.tone}
                      state={look.label}
                    />
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      </div>
    </div>
  );
}
