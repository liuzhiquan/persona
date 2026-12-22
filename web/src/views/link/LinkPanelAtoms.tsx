// Pure presentational Web & Document Preview primitives shared by LinkPanel and WebDocumentPreviewScene (#28869).
// Zero network, router, storage, or store side effects.
import type { ReactNode } from "react";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { PANEL_TITLE_TEXT } from "../../ui/PanelHeader";

export const DOC_SUMMARY_CARD_CLASS = "mt-4 rounded-card bg-accent-tint/50 px-3.5 py-3 shadow-hairline";

/** Pure presentational header title + subtitle using PanelHeader's PANEL_TITLE_TEXT token. */
export function LinkPanelTitleAtom({
  title,
  subtitle,
}: {
  title: ReactNode;
  subtitle?: ReactNode;
}) {
  return (
    <div className="min-w-0 flex-1" data-header-title>
      <span className="flex max-w-full min-w-0 items-center gap-1">
        <span className={cx("min-w-0 truncate", PANEL_TITLE_TEXT)}>{title}</span>
      </span>
      {subtitle && <span className="block max-w-full truncate text-submeta leading-tight text-ink-3">{subtitle}</span>}
    </div>
  );
}

/** Real AI summary header title shared by LinkPanel SummaryCard and WebDocumentPreviewScene. */
export function DocSummaryCardTitleAtom({ title }: { title: string }) {
  return (
    <>
      <Icon name="sparkles" size={13} className="shrink-0 text-accent-ink" />
      <span className="flex-1 text-tree-row font-semibold text-ink">{title}</span>
    </>
  );
}

/** Real AI summary card shell for non-interactive preview rendering. */
export function DocSummaryCardAtom({
  title,
  children,
  className,
}: {
  title: string;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section aria-label={title} className={cx(DOC_SUMMARY_CARD_CLASS, className)}>
      <div className="flex items-center gap-1.5">
        <DocSummaryCardTitleAtom title={title} />
      </div>
      {children}
    </section>
  );
}
