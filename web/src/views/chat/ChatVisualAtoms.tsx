// Lazy-loaded pure presentational chat visual atoms shared between deferred chat views
// (`GoalBar`, `TurnSources`, `TurnChanges`) and the Layout Workbench preview (`ChatScene.tsx`).
// Kept strictly off the first-screen bundle; uses only existing Tailwind utilities (0 B CSS delta).
import type { ReactNode } from "react";
import { cx } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { StatusMark } from "../../ui/StatusMark";
import { TRAY_VISUAL_DOT, type AssistantTray } from "../assistant/Tasks";
import { GOAL_BAR_BASE } from "./GoalBar";
import { PERMISSION_CHIP_BASE } from "./PermissionPicker";
import { REPLY_MODEL_ROW_BASE } from "./ReplyModel";
import { TURN_CHANGES_CARD_CLASS, TURN_CHANGES_FILE_ROW_CLASS } from "./TurnChanges";
import { TURN_SOURCE_CHIP_CLASS } from "./TurnSources";
import { TURN_USAGE_COMPACT_CLASS, TURN_USAGE_TEXT_BASE } from "./TurnUsage";
import { WORK_GROUP_HEADER_BASE } from "./WorkGroup";
export { TURN_CHANGES_CARD_CLASS, TURN_CHANGES_FILE_ROW_CLASS, TURN_SOURCE_CHIP_CLASS };

export type TaskTrayVisualKey = AssistantTray;

export const SESSION_RELATION_CRUMB_CLASS = "inline-flex h-7 max-w-44 min-w-0 items-center gap-1 rounded-control px-2 text-label font-medium text-ink-2 transition-colors hover:bg-hover hover:text-ink";

export const DOCK_CAPSULE_CLASS = "touch-hit inline-flex h-8 shrink-0 items-center rounded-full px-3 text-label whitespace-nowrap transition-[background-color,color,box-shadow,transform] duration-150 active:scale-[0.98]";

export function replyModelRowClass(open?: boolean, className?: string): string {
  return cx(REPLY_MODEL_ROW_BASE, open && "bg-hover text-ink-2", className);
}

export function ReplyModelFace({ text, switched }: { text: string; switched?: boolean }) {
  return (
    <>
      <Icon name={switched ? "arrowLeftRight" : "spark"} size={12} className="shrink-0" />
      <span className="min-w-0 truncate">{text}</span>
    </>
  );
}

export function turnUsageTriggerClass({ compact, touch, className }: { compact?: boolean; touch?: boolean; className?: string } = {}): string {
  return cx(
    TURN_USAGE_TEXT_BASE,
    touch ? "touch-hit text-ink-3" : "ml-1.5 text-ink-3",
    compact && TURN_USAGE_COMPACT_CLASS,
    className,
  );
}

export function workGroupHeaderClass(opens = true, className?: string): string {
  return cx(WORK_GROUP_HEADER_BASE, opens ? "cursor-pointer transition-opacity hover:opacity-80" : "cursor-default", className);
}

export function WorkGroupHeaderFace({
  heading,
  icon,
  open = false,
  nested = false,
  opens = true,
  compactHeader = false,
  trailing,
}: {
  heading: ReactNode;
  icon?: ReactNode;
  open?: boolean;
  nested?: boolean;
  opens?: boolean;
  compactHeader?: boolean;
  trailing?: ReactNode;
}) {
  const disclosure = opens ? (
    <Icon
      name="chevronRight"
      size={14}
      stroke={2.2}
      className={cx("shrink-0 transition-transform duration-150 motion-reduce:transition-none", nested ? "text-ink-3" : "text-tool-ink")}
      style={{ transform: open ? "rotate(90deg)" : "none" }}
    />
  ) : null;
  return (
    <>
      {!compactHeader && icon && <span className="inline-flex h-[1lh] shrink-0 items-center text-tool-ink">{icon}</span>}
      <span className={cx("min-w-0 translate-y-[1px] truncate text-[length:var(--chat-secondary)]", nested ? "font-medium text-work-step-ink" : "text-tool-ink")}>
        {heading}
      </span>
      {compactHeader && disclosure}
      {!compactHeader && disclosure}
      {trailing}
    </>
  );
}

export function TurnSourcesVisual({ label, sources, moreLabel }: {
  label: string;
  sources: readonly { site: string }[];
  moreLabel?: string;
}) {
  return (
    <span className="flex min-w-0 flex-wrap items-center gap-1.5">
      <span className="mr-0.5 text-label text-ink-3">{label}</span>
      {sources.map((item) => (
        <span key={item.site} className={cx(TURN_SOURCE_CHIP_CLASS, "max-w-[220px]")}>
          <Icon name="web" size={12} className="shrink-0 text-ink-3" />
          <span className="min-w-0 truncate">{item.site}</span>
        </span>
      ))}
      {moreLabel && (
        <span className={cx(TURN_SOURCE_CHIP_CLASS, "whitespace-nowrap tabular-nums")}>{moreLabel}</span>
      )}
    </span>
  );
}

export function TurnChangesHeaderFace({ title, add, del, reviewLabel }: {
  title: string;
  add?: number;
  del?: number;
  reviewLabel?: string;
}) {
  return (
    <div className="flex min-h-16 items-center gap-3 px-4 py-3">
      <div className="flex size-9 shrink-0 items-center justify-center rounded-control bg-field text-ink-2">
        <Icon name="fileDiff" size={18} />
      </div>
      <div className="min-w-0 flex-1 text-left">
        <div className="truncate text-meta font-medium text-ink">{title}</div>
        {add !== undefined && del !== undefined && (
          <div className="mt-0.5 font-mono text-label tabular-nums">
            <span className="text-diff-add-fg">+{add}</span> <span className="text-diff-del-fg">-{del}</span>
          </div>
        )}
      </div>
      {reviewLabel && (
        <span className="inline-flex h-8 shrink-0 items-center justify-center rounded-control border border-line bg-field px-3 text-label font-medium text-ink">
          {reviewLabel}
        </span>
      )}
    </div>
  );
}

export function TurnChangesFileFace({ shown, add, del }: { shown: string; add?: number; del?: number }) {
  return (
    <>
      <Icon name="file" size={15} className="shrink-0 text-ink-2" />
      <span className="min-w-0 flex-1 truncate text-meta text-ink">{shown}</span>
      {((add ?? 0) > 0 || (del ?? 0) > 0) && (
        <span className="shrink-0 font-mono text-label whitespace-nowrap tabular-nums">
          {(add ?? 0) > 0 && <span className="text-diff-add-fg">+{add}</span>}
          {(add ?? 0) > 0 && (del ?? 0) > 0 && " "}
          {(del ?? 0) > 0 && <span className="text-diff-del-fg">-{del}</span>}
        </span>
      )}
    </>
  );
}

export function goalBarClass(held?: boolean, className?: string): string {
  return cx(GOAL_BAR_BASE, held ? "border-red/40" : "border-line", className);
}

export function GoalBarFace({ status, headline, usage, held }: {
  status: string;
  headline: string;
  usage?: string;
  held?: boolean;
}) {
  return (
    <>
      <Icon name="target" size={13} stroke={2} className={cx("shrink-0", held ? "text-red" : "text-ink-2")} />
      <span className={cx("shrink-0 font-medium whitespace-nowrap", held ? "text-red" : "text-ink-2")}>{status}</span>
      <span className="min-w-0 flex-1 truncate text-ink">{headline}</span>
      {usage && <span className="shrink-0 whitespace-nowrap text-ink-3 tabular-nums max-sm:hidden">{usage}</span>}
    </>
  );
}

export function PinnedAnchorRowFace({ excerpt, countLabel, jumpLabel }: {
  excerpt: string;
  countLabel?: string;
  jumpLabel?: string;
}) {
  return (
    <span className="flex w-full min-w-0 items-center gap-2">
      <Icon name="pin" size={13} className="shrink-0 fill-current text-accent-ink" />
      <span data-pinned-anchor-excerpt className="min-w-0 flex-1 truncate text-label font-medium text-ink">
        {excerpt}
      </span>
      {countLabel && (
        <span className="inline-flex h-6 shrink-0 items-center gap-0.5 rounded-control px-1.5 text-label font-medium whitespace-nowrap text-ink-2 tabular-nums">
          <span>{countLabel}</span>
          <Icon name="chevron" size={11} stroke={2.1} className="text-ink-3" />
        </span>
      )}
      {jumpLabel && (
        <span className="inline-flex h-6 shrink-0 items-center gap-1 rounded-control px-1.5 text-label font-medium whitespace-nowrap text-ink-2">
          <Icon name="arrowUp" size={12} />
          <span>{jumpLabel}</span>
        </span>
      )}
    </span>
  );
}

export function NavRailVisual({ ticks }: { ticks: readonly { active?: boolean; mark?: "needs" | "starred" }[] }) {
  return (
    <span className="flex flex-col items-center gap-1.5 py-2 px-1">
      {ticks.map((tick, idx) => (
        <span
          key={idx}
          className={cx(
            "block rounded-full transition-all",
            tick.active
              ? "h-1 w-4 bg-ink"
              : tick.mark === "needs"
                ? "h-1 w-3 bg-status-needs"
                : tick.mark === "starred"
                  ? "h-1 w-3 bg-orange"
                  : "h-0.5 w-2.5 bg-ink-3/50",
          )}
        />
      ))}
    </span>
  );
}

export function permissionChipClass({ tone, bypass, quiet, className }: {
  tone?: "danger" | "accent" | "neutral";
  bypass?: boolean;
  quiet?: boolean;
  className?: string;
} = {}): string {
  return cx(
    PERMISSION_CHIP_BASE,
    quiet && "px-2",
    tone === "danger"
      ? "text-red"
      : bypass
        ? "border-line/60 bg-field text-ink-2 hover:text-ink"
        : tone === "accent"
          ? "text-mode-acts"
          : "text-ink",
    className,
  );
}

export function PermissionChipFace({ icon, label, quiet, alwaysShowLabel = false }: {
  icon: IconName;
  label: string;
  quiet?: boolean;
  alwaysShowLabel?: boolean;
}) {
  return (
    <>
      <Icon name={icon} size={14} stroke={2} className="shrink-0" />
      {!quiet && <span className={cx("min-w-0 truncate", !alwaysShowLabel && "@max-[300px]/composer:hidden")}>{label}</span>}
      {!quiet && <Icon name="chevron" size={14} stroke={2} className="shrink-0 @max-[300px]/composer:hidden" />}
    </>
  );
}

export function taskTrayCapsuleClass({ base = DOCK_CAPSULE_CLASS, trayKey, open, quiet, fresh, className }: {
  base?: string;
  trayKey: TaskTrayVisualKey;
  open?: boolean;
  quiet?: boolean;
  fresh?: boolean;
  className?: string;
}): string {
  return cx(
    base,
    "gap-2 font-medium",
    open
      ? "bg-surface text-ink shadow-btn"
      : quiet
        ? "bg-inset/80 text-ink-3 shadow-hairline hover:bg-hover hover:text-ink-2"
        : cx("bg-field hover:bg-hover", trayKey === "needs" || trayKey === "running" || trayKey === "wrapup" ? "text-ink" : "text-ink-2"),
    fresh && !open && "shadow-ring-new",
    className,
  );
}

export function TaskTrayCapsuleFace({ trayKey, label, count, quiet, fresh, freshLabel }: {
  trayKey: TaskTrayVisualKey;
  label: string;
  count?: number;
  quiet?: boolean;
  fresh?: boolean;
  freshLabel?: string;
}) {
  return (
    <>
      {trayKey === "running" && !quiet ? (
        <StatusMark state="working" size="sm" label={false} />
      ) : (
        <span aria-hidden className={cx("size-2 shrink-0 rounded-full", quiet ? "bg-ink-3 opacity-40" : TRAY_VISUAL_DOT[trayKey])} />
      )}
      <span>{label}</span>
      {!!count && count > 0 && (
        <span data-tray-entry-count className={cx("tabular-nums", trayKey === "needs" ? "font-semibold text-status-needs-ink" : "text-ink-2")}>
          {count}
        </span>
      )}
      {fresh && (
        <span data-summary-new className="size-1.5 shrink-0 rounded-full bg-accent">
          {freshLabel && <span className="sr-only">{freshLabel}</span>}
        </span>
      )}
    </>
  );
}

export function approvalPillClass(tone: "primary" | "default" = "default"): string {
  return cx(
    "inline-flex h-8 shrink-0 items-center justify-center gap-1.5 rounded-control px-3 text-label font-medium whitespace-nowrap transition-colors",
    tone === "primary" ? "bg-ink text-surface" : "border border-line bg-surface text-ink shadow-btn",
  );
}
