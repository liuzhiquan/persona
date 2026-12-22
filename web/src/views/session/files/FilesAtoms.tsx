// Pure presentational Files browser & preview atoms & classes shared by FilesPanel and FilesScene (#28869).
// Zero network, router, storage, or store side effects.
import type { ReactNode } from "react";
import { cx } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";

export function filesPathBarClass(stacked: boolean): string {
  return cx("flex shrink-0 border-b border-line px-2", stacked ? "flex-col pb-2" : "h-10 items-center gap-1.5");
}

export function filesBreadcrumbChipClass(current: boolean): string {
  return cx(
    "flex h-6 min-w-0 items-center gap-1 rounded-full px-2 text-xs whitespace-nowrap transition-colors",
    current ? "bg-field font-semibold text-ink" : "text-ink-2 hover:bg-hover hover:text-ink",
  );
}

/** Pure presentational breadcrumb segment face shared by FilesPanel PathBar and FilesScene. */
export function FilesBreadcrumbSegmentFace({
  title,
  home = false,
  isSession = false,
  sessionBadgeLabel,
}: {
  title: string;
  home?: boolean;
  isSession?: boolean;
  sessionBadgeLabel?: string;
}) {
  return (
    <>
      {home ? <Icon name="home" size={13} /> : <span className="truncate">{title}</span>}
      {isSession && sessionBadgeLabel && (
        <span className="shrink-0 rounded-full bg-accent/15 px-1.5 text-xs font-medium text-accent">
          {sessionBadgeLabel}
        </span>
      )}
    </>
  );
}

/** Pure presentational Files list row aligned with FilesPanel EntryRow styling. */
export function FilesEntryRowAtom({
  name,
  dir = false,
  meta,
  gitMark,
  active = false,
  trailing,
}: {
  name: string;
  dir?: boolean;
  meta?: ReactNode;
  gitMark?: string | null;
  active?: boolean;
  trailing?: ReactNode;
}) {
  return (
    <div
      className={cx(
        "flex items-center gap-2.5 rounded-control px-2.5 py-1.5 transition-colors",
        active ? "bg-hover text-ink" : "text-ink-2 hover:bg-hover",
      )}
    >
      <Icon name={dir ? "folder" : "file"} size={14} className="shrink-0 text-ink-3" />
      <span className="min-w-0 flex-1">
        <span className="block truncate text-xs font-medium text-ink">{name}</span>
        {meta && <span className="block truncate text-submeta text-ink-3 tabular-nums">{meta}</span>}
      </span>
      {gitMark && (
        <span className="shrink-0 font-mono text-submeta font-semibold text-accent-ink">{gitMark}</span>
      )}
      {dir && <Icon name="chevronRight" size={13} stroke={2.2} className="shrink-0 text-ink-3" />}
      {trailing}
    </div>
  );
}
