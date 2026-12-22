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
  seen_at: true, part_of: true,
  // the summary's wait is the narrower Core wait (no waiting_on, no wake condition): handled in withLive
  wait: false,
};

/** The read row brought up to date by the store's copy. A To-dos copy (a Manager without Core Tasks) is the read's own
 *  projection, newer, so it stands in whole. A Core summary copy only updates the fields it carries: its title, phase,
 *  clocks and the rest of FROM_SUMMARY (the closed clocks always, so a finished or reopened task shows at once); the
 *  read's wait stays while the task still waits and goes once the summary neither waits nor carries a wait. What a
 *  summary does not carry (a start error, an ask, Agents, progress) stays as read until the page's re-read brings the
 *  row again (useFreshRead, at most REREAD_WITHIN_MS after a change): the read row is the hub's own word for it. */
export function withLive(read: Todo, live: Todo): Todo {
  const phase = corePhase(live);
  if (phase === undefined) return live;
  const next: Record<string, unknown> = { ...read };
  const from = live as unknown as Record<string, unknown>;
  for (const [key, take] of Object.entries(FROM_SUMMARY)) if (take && key in from) next[key] = from[key];
  if (live.wait != null) next.wait = read.wait ?? live.wait;
  else if (phase !== "waiting") next.wait = undefined;
  return next as unknown as Todo;
}

/** How long the store's task list has to stay still before the page reads its own list again. */
export const REREAD_AFTER_MS = 800;
/** The longest the page waits after the first change it has not read: a store that keeps changing cannot hold it off. */
export const REREAD_WITHIN_MS = 5_000;
/** How long after a failed read the page tries once more; a second failure in a row waits for the store's next change
 *  or for the page to show again. */
export const REREAD_RETRY_MS = 5_000;

/** The related read kept current (#38994). A narrow Core summary in the store carries no origin, conversation or
 *  supervision, so the store alone cannot tell the page that the conversation started a task, nor that one was
 *  deleted: a store list missing a row may only have failed to read a page or a manager's closed window. So whenever
 *  the store's task list changes the page reads its own list again, silently. One read at a time: a change while a
 *  read is out does not cancel it (its rows are used) but asks for one more read after it; only a new list (another
 *  conversation) or leaving the page cancels one. Changes are batched: a read starts once the store has been still for
 *  REREAD_AFTER_MS, and at most REREAD_WITHIN_MS after the first change it has not read. Never while the page is
 *  hidden (once when it shows again). The rows shown stay until the new ones arrive, and a failed read keeps them; it
 *  is tried once more REREAD_RETRY_MS later, and after a second failure in a row the page waits for the store's next
 *  change or for showing again. `readFrom` is the store's list when the read that opened the page began: a change
 *  while that read was out is read again as soon as the page mounts. */
function useFreshRead(read: readonly Todo[], reread: ((signal: AbortSignal) => Promise<Todo[]>) | undefined,
  readFrom: readonly Todo[] | undefined): readonly Todo[] {
  const todos = useStore((s) => s.todos);
  // the store's list the read that opened the page already reflects
  const opened = useRef(readFrom ?? todos);
  // how a store change reaches the reader of the current list; unset while there is no reader
  const changed = useRef<() => void>(undefined);
  const [fresh, setFresh] = useState<{ base: readonly Todo[]; rows: readonly Todo[] }>();
  useEffect(() => {
    if (!reread) return;
    const controller = new AbortController();
    let still: ReturnType<typeof setTimeout> | undefined;
    let latest: ReturnType<typeof setTimeout> | undefined;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let out = false;
    let again = false;
    let failures = 0;
    const start = () => {
      clearTimeout(still);
      clearTimeout(latest);
      clearTimeout(retry);
      still = latest = retry = undefined;
      if (document.visibilityState === "hidden") {
        document.addEventListener("visibilitychange", onShow);
        return;
      }
      document.removeEventListener("visibilitychange", onShow);
      // one read at a time, whichever way this one was asked for (a timer, or the page showing again)
      if (out) {
        again = true;
        return;
      }
      out = true;
      reread(controller.signal)
        .then((rows) => {
          failures = 0;
          if (!controller.signal.aborted) setFresh({ base: read, rows });
        }, () => {
          // the rows shown stay; once more a little later, then wait for a change or the page showing again
          if (controller.signal.aborted) return;
          failures += 1;
          if (failures === 1) retry = setTimeout(start, REREAD_RETRY_MS);
          else document.addEventListener("visibilitychange", onShow);
        })
        .finally(() => {
          out = false;
          if (controller.signal.aborted || !again) return;
          again = false;
          schedule();
        });
    };
    const schedule = () => {
      clearTimeout(still);
      still = setTimeout(start, REREAD_AFTER_MS);
      latest ??= setTimeout(start, REREAD_WITHIN_MS);
    };
    const onShow = () => {
      if (document.visibilityState === "hidden") return;
      document.removeEventListener("visibilitychange", onShow);
      start();
    };
    changed.current = () => {
      failures = 0; // a new change gets its own retry
      if (out) again = true;
      else schedule();
    };
    return () => {
      changed.current = undefined;
      clearTimeout(still);
      clearTimeout(latest);
      clearTimeout(retry);
      controller.abort();
      document.removeEventListener("visibilitychange", onShow);
    };
  }, [read, reread]);
  useEffect(() => {
    if (todos !== opened.current) changed.current?.();
  }, [todos]);
  return fresh && fresh.base === read ? fresh.rows : read;
}

/** The read rows, each brought up to date by the store's live copy when it has one (withLive), plus the To-dos rows the
 *  store has seen this conversation start or supervise since the read (in the address's direction, when it names one;
 *  never a Core summary, whose origin only names its direction): the page keeps up while it is open. A row leaves when the page's re-read leaves it out, or at once when the hub says it
 *  is gone (404); a row the store stops listing stays, since the store may only have failed to read it. */
function useLiveRows(read: readonly Todo[], conversation: string, direction: string | undefined, manager: string): Todo[] {
  const todos = useStore((s) => s.todos);
  const gone = useStore((s) => s.todoGone);
  return useMemo(() => {
    const live = new Map<string, Todo>();
    for (const todo of todos) if (sameManager(todo.manager, manager)) live.set(todo.id, todo);
    const rows: Todo[] = [];
    for (const row of read) {
      if (gone[row.id]) continue;
      const copy = live.get(row.id);
      rows.push(copy ? withLive(row, copy) : row);
    }
    const seen = new Set(read.map((row) => row.id));
    for (const todo of live.values()) {
      if (seen.has(todo.id) || gone[todo.id]) continue;
      // a Core summary's origin is its resolved direction (taskSummaryToTodo), no tie to this conversation: the page's
      // own re-read brings in the tasks the conversation starts
      if (corePhase(todo) !== undefined) continue;
      if (direction && (todo.effective_direction_id || todo.direction_id) !== direction) continue;
      // the same ties TodoLinkList keeps for a hub without the related read
      if (todo.origin === conversation || todo.conversation_id === conversation || todo.supervision?.supervisor === conversation) rows.push(todo);
    }
    return rows;
  }, [read, todos, gone, conversation, direction, manager]);
}

interface Row { todo: Todo; status: TodoStatus; filter: Exclude<Filter, "active"> | "open" }

export function RelatedTasksPage({ route, manager, rows: opened, reread, readFrom, onToggleSidebar }: {
  route: ScopedRoute;
  manager: string;
  /** The related read the page opened with. */
  rows: readonly Todo[];
  /** The same read again, for the page's silent re-reads (useFreshRead). */
  reread?: (signal: AbortSignal) => Promise<Todo[]>;
  /** The store's task list when the read the page opened with began. */
  readFrom?: readonly Todo[];
  onToggleSidebar?: () => void;
}) {
  const { conversation, direction } = route;
  // A Manager without Core Tasks keeps the old To-dos address, its rows and its list read only.
  const legacy = route.name === "todos";
  const name = useConversationName(conversation, manager);
  const read = useFreshRead(opened, reread, readFrom);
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
    // files it, and the shared closed rule (isClosedForHistory): a failed start keeps its done_at but is still open.
    const view = todo.view;
    if (isClosedForHistory(todo) || view?.phase === "done") return { todo, status, filter: "done" as const };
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
