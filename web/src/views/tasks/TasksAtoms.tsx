// Pure presentational Tasks atoms & classes shared by TasksBasicPage, TaskDetailView, and TasksScene (#28869).
// Zero network, router, storage, or store side effects.
import type { ReactNode } from "react";
import { cx } from "../../ui/atoms";

export const TASKS_FILTER_TRACK_CLASS = "tasks-core-filter-track rounded-control bg-inset p-0.5 shadow-hairline";
export const TASKS_FILTER_THUMB_CLASS = "rounded-chip bg-surface shadow-btn";

export function tasksFilterOptionClass(selected: boolean): string {
  return cx(
    "relative z-[1] flex items-center justify-center gap-1.5 rounded-chip px-2 py-1.5 text-label font-medium transition-colors whitespace-nowrap",
    selected ? "text-ink" : "text-ink-2 hover:text-ink",
  );
}

/** Pure presentational face of a Tasks filter segment option shared by TasksBasicPage and TasksScene. */
export function TasksFilterOptionFace({
  label,
  count,
  selected,
  highlight = false,
}: {
  label: string;
  count: number;
  selected: boolean;
  highlight?: boolean;
}) {
  return (
    <>
      <span className="tasks-core-filter-label">{label}</span>
      <span
        className={cx(
          "text-submeta tabular-nums",
          highlight && count > 0
            ? "font-semibold text-attention"
            : selected
              ? "text-ink-2"
              : "text-ink-3",
        )}
      >
        {count}
      </span>
    </>
  );
}

/** Pure presentational interior of a Tasks flat list row shared by TasksBasicPage and TasksScene. */
export function TaskListRowContent({
  title,
  timeText,
  statusText,
  statusTone,
  phase = "active",
  waitText,
  agentCountText,
  managerLabel,
  terminal = false,
}: {
  title: string;
  timeText?: string;
  statusText: string;
  statusTone: string;
  phase?: string;
  waitText?: string;
  agentCountText?: string;
  managerLabel?: string;
  terminal?: boolean;
}) {
  return (
    <>
      <div className="tasks-core-row-head">
        <span
          className={cx(
            "tasks-core-row-title truncate text-meta",
            terminal ? "font-normal text-ink-2" : "font-medium text-ink",
          )}
        >
          {title}
        </span>
        {timeText && (
          <span className="tasks-core-row-time shrink-0 text-submeta text-ink-3 tabular-nums">
            {timeText}
          </span>
        )}
      </div>
      <div className="tasks-core-row-meta text-submeta text-ink-3">
        <span className="tasks-core-status" data-tone={statusTone} data-phase={phase}>
          <span className="tasks-core-status-dot" aria-hidden="true" />
          <span>{statusText}</span>
        </span>
        {waitText && (
          <>
            <span className="tasks-core-meta-sep" aria-hidden="true">·</span>
            <span className="min-w-0 truncate text-ink-2" title={waitText}>{waitText}</span>
          </>
        )}
        {agentCountText && (
          <>
            <span className="tasks-core-meta-sep" aria-hidden="true">·</span>
            <span className="shrink-0 tabular-nums text-ink-3">{agentCountText}</span>
          </>
        )}
        {managerLabel && (
          <>
            <span className="tasks-core-meta-sep" aria-hidden="true">·</span>
            <span className="shrink-0 text-ink-3" data-testid="task-row-manager">{managerLabel}</span>
          </>
        )}
      </div>
    </>
  );
}

/** Real Tasks detail sticky bar shell shared by TaskDetailView and TasksScene. */
export function TaskDetailBarShell({
  leading,
  actions,
  className,
}: {
  leading: ReactNode;
  actions: ReactNode;
  className?: string;
}) {
  return (
    <header className={cx("tasks-core-detail-bar", className)}>
      <div className="flex min-w-0 flex-1 items-center gap-x-2 overflow-hidden text-label text-ink-2">
        {leading}
      </div>
      <div className="flex shrink-0 flex-wrap items-center gap-1.5">
        {actions}
      </div>
    </header>
  );
}
