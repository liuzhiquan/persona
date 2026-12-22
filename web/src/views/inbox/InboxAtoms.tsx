// Pure presentational Inbox primitives shared by InboxDetail / InboxList and InboxScene (#28869).
// Zero network, router, storage, or store side effects.
import type { ReactNode } from "react";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";

/** Pure presentational AI spark glyph matching InboxParts Spark. */
export function InboxSparkAtom({ size = 11, ai = false }: { size?: number; ai?: boolean }) {
  return <Icon name="spark" size={size} className={cx("mr-1 inline-block shrink-0 align-[-1px]", ai ? "text-ai" : "text-accent")} />;
}

/** Pure presentational source/status tag pill matching InboxParts Tag. */
export function InboxTagAtom({ children, urgent }: { children: ReactNode; urgent?: boolean }) {
  return (
    <span className={cx("inline-flex h-[18px] shrink-0 items-center rounded-chip px-1.5 text-submeta font-medium whitespace-nowrap", urgent ? "bg-field text-attention" : "bg-field text-ink-2")}>
      {children}
    </span>
  );
}

/** Pure presentational unread count badge matching InboxParts Count. */
export function InboxCountAtom({ n }: { n: number }) {
  return (
    <span className="inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-full bg-field px-1.5 text-submeta font-semibold tabular-nums text-ink-2">
      {n > 99 ? "99+" : n}
    </span>
  );
}

/** Pure presentational Inbox list row card aligned with InboxList ItemRow styling. */
export function InboxListRowAtom({
  avatar,
  title,
  tag,
  urgentTag = false,
  summary,
  meta,
  time,
  unread = false,
  selected = false,
}: {
  avatar: ReactNode;
  title: string;
  tag?: string;
  urgentTag?: boolean;
  summary: string;
  meta?: string;
  time?: string;
  unread?: boolean;
  selected?: boolean;
}) {
  return (
    <div
      className={cx(
        "relative flex items-start gap-2.5 rounded-card border border-line px-3 py-2.5 transition-colors",
        selected ? "bg-accent/10" : "bg-surface hover:bg-hover",
      )}
    >
      <span className="relative mt-px shrink-0">
        {unread && <span aria-hidden className="absolute top-1/2 -left-2 size-1.5 -translate-y-1/2 rounded-full bg-accent" />}
        {avatar}
      </span>
      <span className="min-w-0 flex-1">
        <span className="flex min-w-0 items-center gap-1.5">
          <span className={cx("truncate text-meta", unread ? "font-semibold text-ink" : "font-medium text-ink")}>{title}</span>
          {tag && <InboxTagAtom urgent={urgentTag}>{tag}</InboxTagAtom>}
          <span className="flex-1" />
          {time && <span className="shrink-0 text-submeta text-ink-3 tabular-nums">{time}</span>}
        </span>
        <span className="mt-0.5 flex min-w-0 items-center gap-2">
          <span className="min-w-0 flex-1 truncate text-tree-row text-ink">
            <InboxSparkAtom size={10} ai />
            {summary}
          </span>
        </span>
        {meta && <span className="mt-px block truncate text-submeta text-ink-3">{meta}</span>}
      </span>
    </div>
  );
}

/** Real Inbox detail header shell shared by InboxDetail and InboxScene. */
export function InboxDetailHeaderShell({
  avatar,
  title,
  meta,
  actions,
  children,
  className,
}: {
  avatar?: ReactNode;
  title: ReactNode;
  meta?: ReactNode;
  actions?: ReactNode;
  children?: ReactNode;
  className?: string;
}) {
  return (
    <div className={cx("@container/detail-head shrink-0 border-b border-line", className ?? "px-4 pt-4 pb-3 sm:px-6")}>
      <div className="mx-auto max-w-[760px]">
        <div className="flex flex-wrap items-start gap-x-3 gap-y-2">
          {avatar}
          <div className="min-w-0 flex-1 basis-44">
            {title}
            {meta}
          </div>
          {actions}
        </div>
        {children}
      </div>
    </div>
  );
}

/** Pure presentational Inbox reply/hand-off composer bar shell aligned with InboxHandOffBar. */
export function InboxReplyComposerStrip({
  placeholder,
  trailing,
}: {
  placeholder: string;
  trailing?: ReactNode;
}) {
  return (
    <div className="mt-auto flex items-center justify-between gap-2 rounded-control border border-line bg-inset px-2.5 py-1.5">
      <span className="truncate text-label text-ink-3">{placeholder}</span>
      {trailing}
    </div>
  );
}
