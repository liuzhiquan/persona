// Pure presentational Messages & Collaboration Thread atoms & classes shared by Messages, CollabThread, and MessagesScene (#28869).
// Zero network, router, storage, or store side effects.
import type { ReactNode } from "react";
import { cx, Pill } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { InboxCountAtom } from "../inbox/InboxAtoms";

export const MESSAGES_HEADER_CLASS = "flex h-14 shrink-0 items-center gap-2 border-b border-line px-3 sm:px-4";
export const COLLAB_QUARANTINE_TRAY_CLASS = "rounded-card bg-inset px-3 py-2";
export const COLLAB_QUARANTINE_BTN_CLASS = "flex w-full items-center gap-1.5 text-left text-submeta text-ink-3";

/** Shared Messages conversation row Tailwind class from Messages.tsx. */
export function messagesRowClass(selected: boolean): string {
  return cx(
    "flex scroll-my-3 items-center gap-3 rounded-control px-2.5 py-2.5 -outline-offset-2 transition-colors",
    selected ? "bg-accent/10" : "hover:bg-hover",
  );
}

/** Shared Collaboration quick-mention chip Tailwind class from CollabThread.tsx. */
export function collabMentionChipClass(current: boolean): string {
  return cx(
    "inline-flex min-w-0 max-w-full items-center gap-1.5 rounded-full px-2 py-1 text-submeta hover:bg-accent-tint",
    current ? "bg-accent-tint" : "bg-field",
  );
}

/** Pure presentational Messages conversation list row aligned with Messages.tsx MessagingRow / ChatRow. */
export function MessagesConversationRowAtom({
  avatar,
  name,
  time,
  preview,
  unreadCount,
  selected = false,
  badge,
}: {
  avatar: ReactNode;
  name: string;
  time?: string;
  preview: string;
  unreadCount?: number;
  selected?: boolean;
  badge?: string;
}) {
  const hasUnread = Boolean(unreadCount && unreadCount > 0);
  return (
    <div className={messagesRowClass(selected)} data-active={selected ? "true" : undefined}>
      {avatar}
      <span className="min-w-0 flex-1">
        <span className="flex min-w-0 items-center gap-1.5">
          <span className={cx("truncate text-meta", hasUnread ? "font-semibold text-ink" : "font-medium text-ink")}>{name}</span>
          {badge && (
            <span className="shrink-0 rounded-full bg-field px-1.5 text-submeta font-medium whitespace-nowrap text-ink-3">{badge}</span>
          )}
          <span className="flex-1" />
          {time && <span className="shrink-0 text-submeta text-ink-3 tabular-nums">{time}</span>}
        </span>
        <span className="mt-0.5 flex items-center gap-2">
          <span className="min-w-0 flex-1 truncate text-tree-row text-ink-2">{preview}</span>
          {hasUnread && unreadCount !== undefined && <InboxCountAtom n={unreadCount} />}
        </span>
      </span>
    </div>
  );
}

/** Real Collaboration message bubble shared by CollabThread and MessagesScene. */
export function CollabBubbleAtom({
  senderName,
  roleLabel,
  time,
  text,
  mine = false,
  draft = false,
  testId,
  metaExtra,
  footer,
}: {
  senderName?: string;
  roleLabel?: string;
  time?: string;
  text: string;
  mine?: boolean;
  draft?: boolean;
  testId?: string;
  metaExtra?: ReactNode;
  footer?: ReactNode;
}) {
  return (
    <div data-testid={testId} data-mine={mine ? "true" : undefined} className={cx("flex flex-col gap-1", mine && "items-end")}>
      {(senderName || roleLabel || time || metaExtra) && (
        <div className="flex flex-wrap items-center gap-1.5 text-submeta text-ink-3">
          {senderName && <span className="font-medium text-ink-2">{senderName}</span>}
          {roleLabel && <Pill size="sm">{roleLabel}</Pill>}
          {metaExtra}
          {time && <span>{time}</span>}
        </div>
      )}
      <div
        className={cx(
          "max-w-full whitespace-pre-wrap break-words rounded-card px-3 py-2 text-tree-row",
          mine ? "bg-accent-tint text-ink" : draft ? "bg-inset text-ink-2" : "bg-field text-ink",
        )}
      >
        {text}
      </div>
      {footer}
    </div>
  );
}

/** Pure presentational face inside Collaboration late-replies quarantine tray toggle. */
export function CollabQuarantineLabelAtom({ label, open = false }: { label: string; open?: boolean }) {
  return (
    <>
      <Icon name={open ? "chevron" : "chevronRight"} size={12} />
      <span className="truncate">{label}</span>
    </>
  );
}

/** Pure presentational face inside a Collaboration quick-mention chip. */
export function CollabMentionChipFace({
  name,
  handle,
  turnLabel,
  current = false,
}: {
  name: string;
  handle: string;
  turnLabel?: string;
  current?: boolean;
}) {
  return (
    <>
      <span className="truncate font-medium text-ink">{name}</span>
      <span className="max-w-32 truncate text-ink-2">@{handle}</span>
      {turnLabel && <Pill size="sm" className="shrink-0" tone={current ? "accent" : undefined}>{turnLabel}</Pill>}
    </>
  );
}
