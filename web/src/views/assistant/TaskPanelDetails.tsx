import { useMemo, useSyncExternalStore, type ReactNode } from "react";
import { ExternalSourcesEntry } from "../../features/external-sources/ExternalSourcesEntry";
import { useTodoCompletion } from "../../features/tasks/todo-actions";
import { useReachableTask } from "../../features/tasks/todo-reads";
import { t } from "../../i18n";
import { credentialOwner, subscribeCredentialOwner } from "../../lib/api";
import { useSidebarDerivedNav } from "../../lib/labs";
import { defaultManager } from "../../lib/manager-choice";
import { href, onLinkClick } from "../../lib/router";
import { resolveTodoOriginConversation, sessionRelationRoute } from "../../lib/session-relations";
import { useStore } from "../../lib/store";
import { openMergePRs, triage, checksAsOpen } from "../../lib/todo-triage";
import type { Todo } from "../../lib/todos";
import { Button } from "../../ui/atoms";
import { DisclosureSection } from "../../ui/DisclosureSection";
import { Icon } from "../../ui/icons";
import { Markdown } from "../../ui/Markdown";
import { TodoRepositoryBindings } from "../../ui/TaskRepositoryBindingsEditor";
import { prLink } from "../TodoStageBar";
import { ReviewChecklist } from "./ReviewChecklist";
import { TaskBriefPanel } from "./TaskBrief";
import { TaskDescription } from "./TaskGlance";
import { TaskWaitInfo } from "./TaskWaitInfo";
import { useTaskLookup } from "./Tasks";

/** What the task is, then its at-a-glance card with what waits on the user (`children`), its criteria, what else is known
 *  of its wait and its brief folded, its links and what can be done with it. */
export default function TaskPanelDetails({ todo, verification = false, hideOrigin = false, children }: { todo: Todo; verification?: boolean; hideOrigin?: boolean; children?: ReactNode }) {
  const derivedNav = useSidebarDerivedNav();
  const allTodos = useStore((s) => s.todos);
  const assistant = useStore((s) => s.assistant);
  const sessionMap = useStore((s) => s.sessions);
  const sessionSummaries = useStore((s) => s.sessionSummaries);
  const originConversation = useMemo(
    () =>
      derivedNav && !hideOrigin
        ? resolveTodoOriginConversation({
            todo,
            todos: allTodos,
            conversations: assistant?.conversations ?? [],
            sessions: [...Object.values(sessionMap).flat(), ...sessionSummaries],
            main: assistant?.main
              ? { sid: assistant.main, mid: assistant.main_machine_id || assistant.machine_id, manager: assistant.manager }
              : undefined,
          })
        : null,
    [derivedNav, hideOrigin, todo, allTodos, assistant, sessionMap, sessionSummaries],
  );
  const originRoute = sessionRelationRoute(originConversation);
  const owner = useSyncExternalStore(subscribeCredentialOwner, credentialOwner, credentialOwner);
  const manager = todo.manager ?? defaultManager();
  const lookup = useTaskLookup();
  const placed = triage(todo, lookup, Date.now());
  const open = checksAsOpen(todo, placed.section);
  const toggleDone = useTodoCompletion(owner);
  const recorded = todo.primary_wait ?? todo.wait;
  // the task it waits for is a link once it was read: it may be gone
  const reachable = useReachableTask(recorded?.handoff_todo_id, todo.manager);
  const wait = recorded?.handoff_todo_id && !reachable ? { ...recorded, handoff_todo_id: undefined } : recorded;
  const legacyWait = wait == null && placed.section === "parked";
  const waits = wait || legacyWait;
  const legacyPR = prLink(todo.pr_url);
  const notes = todo.notes ?? todo.notes_preview;

  return (
    <div className="min-w-0 space-y-3 p-4" data-testid="task-panel-details">
      {originConversation && originRoute && (
        <a
          href={href(originRoute)}
          data-testid="task-panel-origin-link"
          onClick={(e) => onLinkClick(e, originRoute)}
          title={t("todos.detail_origin_label", { title: originConversation.label })}
          className="inline-flex min-w-0 max-w-full items-center gap-1.5 text-xs font-medium text-accent-ink hover:underline"
        >
          <Icon name="chat" size={12} stroke={2} className="shrink-0" />
          <span className="truncate">{t("todos.detail_origin_label", { title: originConversation.label })}</span>
          <Icon name="arrowUpRight" size={11} stroke={2.2} className="shrink-0 opacity-75" />
        </a>
      )}
      {notes && (
        <TaskDescription text={notes}>
          <Markdown text={notes} small readOnly />
        </TaskDescription>
      )}
      {children}
      {todo.covered_by && (
        <CoveredByLine todo={todo} allTodos={allTodos} />
      )}
      {!verification && <ReviewChecklist todo={todo} lookup={lookup} compact hideWaitInfo />}
      {(waits || todo.brief) && (
        <div className="divide-y divide-line border-y border-line">
          {/* the card says what it waits for; the task it waits for, who was asked, when it looks again and the links are here */}
          {waits && (
            <DisclosureSection testId="task-panel-wait" lazy headerClassName={FOLD} header={t("task-wait.details")} bodyClassName="pb-2 pl-5">
              <TaskWaitInfo todo={wait ? { ...todo, wait } : todo} merges={legacyWait ? openMergePRs(todo, Date.now()) : undefined} expanded />
            </DisclosureSection>
          )}
          {todo.brief && (
            <DisclosureSection testId="task-panel-brief" lazy headerClassName={FOLD} header={t("assistant-taskbrief.title")} bodyClassName="pb-2">
              <TaskBriefPanel todo={todo} />
            </DisclosureSection>
          )}
        </div>
      )}
      <ExternalSourcesEntry manager={manager} kind="todo" id={todo.id} title={todo.title} hideWhenEmpty>
        <TodoRepositoryBindings manager={manager} owner={owner} todoId={todo.id}
          prStatus={todo.pr_status} otherPRs={todo.other_prs} legacyPRs={legacyPR ? [legacyPR] : []}
          version={todo.updated_at} hideWhenEmpty compactEmpty />
      </ExternalSourcesEntry>
      <div className="flex flex-wrap gap-2">
        {!verification && (!open || todo.kind !== "concern") && (
          <Button size="sm" className="touch-hit" icon={open ? "check" : "undo"} onClick={() => void toggleDone(todo, open)}>
            {t(open ? "todos.complete" : "todos.reopen")}
          </Button>
        )}
        <Button size="sm" className="touch-hit" tone="quiet" icon="external" href={href({ name: "todos", id: todo.id, manager: todo.manager })}>
          {t("assistant-taskpanel.open_todo")}
        </Button>
      </div>
    </div>
  );
}

/** A folded section's one line: its name, with room for a finger. */
const FOLD = "flex min-h-9 w-full min-w-0 items-center gap-2 text-meta font-medium text-ink pointer-coarse:min-h-11";

// CoveredByLine renders the #31238 forward relation "carried by another running task", with a link to that task.
function CoveredByLine({ todo, allTodos }: { todo: Todo; allTodos: Todo[] }) {
  const targetId = todo.covered_by;
  const target = allTodos.find((item) => item.id === targetId);
  const title = todo.covered_by_title || target?.title || "";
  return (
    <p data-testid="task-panel-covered-by" className="flex min-w-0 items-center gap-1.5 text-xs font-medium text-accent-ink">
      <Icon name="link" size={12} stroke={2.2} className="shrink-0" />
      <span className="min-w-0 truncate">
        {title ? t("todos.covered_by_task_line", { title }) : t("todos.covered_by_other")}
      </span>
      <a
        href={href({ name: "todos", id: targetId, manager: todo.manager })}
        onClick={(e) => onLinkClick(e, { name: "todos", id: targetId, manager: todo.manager })}
        className="shrink-0 underline-offset-2 hover:underline"
      >
        {t("todos.open_covering_todo")}
      </a>
    </p>
  );
}
