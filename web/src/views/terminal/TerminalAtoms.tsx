// Pure presentational Terminal primitives shared by ShellTabs / TerminalPanel and TerminalScene (#28869).
// Zero network, router, storage, or store side effects.
import type { ReactNode } from "react";
import { cx, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";

/** Real terminal tab pill styling shared by ShellTabs and TerminalScene. */
export function shellTabPillClass({ active, big, closing, menuOpen }: {
  active: boolean;
  big?: boolean;
  closing?: boolean;
  menuOpen?: boolean;
}): string {
  return cx(
    "group/tab flex shrink-0 items-center rounded-chip transition-[background-color,color,opacity] duration-150",
    big ? "h-11" : "h-7",
    active ? "bg-surface font-medium text-ink shadow-btn" : "text-ink-2 hover:bg-hover hover:text-ink",
    closing && "opacity-50",
    menuOpen && !active && "bg-hover text-ink",
  );
}

/** Pure presentational Shell tab pill for static/preview tab strips using the exact ShellTabs styling. */
export function ShellTabPillAtom({
  number,
  label,
  active = false,
  big = false,
  closing = false,
  trailing,
}: {
  number?: number;
  label: string;
  active?: boolean;
  big?: boolean;
  closing?: boolean;
  trailing?: ReactNode;
}) {
  return (
    <div className={shellTabPillClass({ active, big, closing })}>
      <span
        className={cx(
          "flex h-full items-center gap-1.5 whitespace-nowrap select-none",
          big ? "px-3 text-meta" : "px-2 text-label",
          Boolean(trailing) && "pr-1",
        )}
      >
        {number !== undefined && <span className="font-mono text-ink-3 tabular-nums">{number}</span>}
        <span className="max-w-40 truncate">{label}</span>
        {closing && <Spinner size={11} />}
      </span>
      {trailing}
    </div>
  );
}

/** Real terminal pane header bar shared by TerminalScene and terminal panels. */
export function TerminalPaneHeaderBar({
  compact = false,
  leading,
  trailing,
}: {
  compact?: boolean;
  leading: ReactNode;
  trailing?: ReactNode;
}) {
  return (
    <div
      className={cx(
        "flex shrink-0 items-center justify-between gap-2 border-b border-line bg-page px-4",
        compact ? "h-10" : "h-12",
      )}
    >
      <div className="flex min-w-0 items-center gap-2">
        <Icon name="terminal" size={14} className="shrink-0 text-ink-3" />
        {leading}
      </div>
      {trailing}
    </div>
  );
}
