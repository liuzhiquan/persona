// Pure presentational Agents & Workspace Board atoms & classes shared by AgentsDirectory, WorkspaceBoard, and AgentsScene (#28869).
// Zero network, router, storage, or store side effects.
import type { ReactNode } from "react";
import { cx, StatePill } from "../../ui/atoms";
import { Icon } from "../../ui/icons";

type StatusMarkState = Parameters<typeof StatePill>[0]["state"];

export const AGENT_FILTER_GROUP_CLASS = "inline-flex flex-wrap items-center gap-1 rounded-full bg-inset p-0.5 shadow-hairline";

export function agentFilterChipClass(selected: boolean): string {
  return cx(
    "inline-flex min-h-7 items-center gap-1.5 rounded-full px-2.5 py-1 text-label font-medium whitespace-nowrap transition-colors",
    selected ? "bg-surface text-ink shadow-btn" : "text-ink-2 hover:bg-hover hover:text-ink",
  );
}

/** Pure presentational Agents filter chip face shared by AgentsDirectory and AgentsScene. */
export function AgentFilterChipFace({
  label,
  count = 0,
  urgent = false,
}: {
  label: string;
  count?: number;
  urgent?: boolean;
}) {
  return (
    <>
      <span>{label}</span>
      {count > 0 && (
        <span className={cx("tabular-nums", urgent ? "font-semibold text-status-needs-ink" : "text-ink-3")}>
          {count}
        </span>
      )}
    </>
  );
}

/** Real Agents directory session row card shell shared by AgentsDirectory and AgentsScene. */
export function AgentDirectoryRowShell({
  active = false,
  avatar,
  title,
  state,
  awaiting = false,
  waiting = false,
  pendingLabel,
  todoTitle,
  meta,
  trailing,
  body,
}: {
  active?: boolean;
  avatar: ReactNode;
  title: string;
  state: StatusMarkState;
  awaiting?: boolean;
  waiting?: boolean;
  pendingLabel?: string;
  todoTitle?: string;
  meta?: ReactNode;
  trailing?: ReactNode;
  body?: ReactNode;
}) {
  return (
    <div
      className={cx(
        "group relative flex items-start gap-3 rounded-card bg-surface px-3.5 py-3 shadow-hairline transition-colors hover:bg-hover/60 sm:px-4",
        active && "ring-1 ring-accent",
      )}
    >
      <div className="mt-0.5 shrink-0">{avatar}</div>
      <div className="min-w-0 flex-1 text-left">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span className="min-w-0 truncate text-card-title font-medium text-ink">{title}</span>
          <StatePill state={state} awaiting={awaiting} waiting={waiting} />
          {pendingLabel && (
            <span className="inline-flex items-center gap-1 rounded-full bg-status-needs/12 px-2 py-0.5 text-submeta font-medium whitespace-nowrap text-status-needs-ink tabular-nums">
              <Icon name="warning" size={11} stroke={2} className="shrink-0" />
              {pendingLabel}
            </span>
          )}
          {todoTitle && (
            <span className="inline-block max-w-full sm:max-w-48 truncate align-middle rounded-full bg-field px-2 py-0.5 text-submeta text-ink-2">
              {todoTitle}
            </span>
          )}
        </div>
        {meta && (
          <div className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-label text-ink-2">
            {meta}
          </div>
        )}
        {body}
      </div>
      {trailing && <div className="flex shrink-0 flex-wrap items-center gap-1">{trailing}</div>}
    </div>
  );
}

/** Real Workspace Board card shell shared by WorkspaceBoard and AgentsScene. */
export function WorkspaceBoardCardAtom({
  title,
  cwd,
  pinned = false,
  selected = false,
  trailing,
  footer,
}: {
  title: string;
  cwd: string;
  pinned?: boolean;
  selected?: boolean;
  trailing?: ReactNode;
  footer?: ReactNode;
}) {
  return (
    <article className={cx("rounded-card bg-surface p-3 shadow-card", selected && "ring-2 ring-accent")}>
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1 text-left">
          <span className="flex items-center gap-1.5">
            {pinned && <Icon name="pin" size={12} className="shrink-0 text-accent" />}
            <span className="truncate text-sm font-semibold text-ink" title={title}>{title}</span>
          </span>
          <span className="mt-1 block truncate font-mono text-xs text-ink-3" title={cwd}>{cwd}</span>
        </div>
        {trailing}
      </div>
      {footer && <div className="mt-2.5 flex flex-wrap items-center gap-1.5">{footer}</div>}
    </article>
  );
}
