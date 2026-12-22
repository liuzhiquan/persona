// Shared pure presentational Overview atoms & classes consumed by Home, MorningParts, ExtensionPlaces, and OverviewScene (#28869).
// Zero network, router, storage, or store side effects.
import type { ReactNode } from "react";
import { cx } from "../ui/atoms";
import { Icon, type IconName } from "../ui/icons";

export const OVERVIEW_HEADER_CLASS = "flex h-14 shrink-0 items-center gap-2 px-3 sm:px-4";
export const OVERVIEW_ARRANGE_CLASS =
  "inline-flex min-h-11 shrink-0 cursor-pointer items-center rounded-control bg-field pr-2.5 text-label font-medium text-ink hover:bg-hover";
export const OVERVIEW_SECTION_CARD_CLASS =
  "flex flex-col gap-1.5 rounded-card border border-line bg-surface px-3.5 py-3 text-left shadow-card transition-colors hover:bg-hover";

/** Section heading rule: title, optional tabular count, horizontal hairline, and optional trailing slot. */
export function OverviewSectionRule({
  title,
  count,
  tone,
  trailing,
}: {
  title: string;
  count?: number | string;
  tone?: string;
  trailing?: ReactNode;
}) {
  return (
    <div className="mb-3 flex items-center gap-2.5 text-tree-row">
      <h2 className="shrink-0 font-semibold text-ink-2">{title}</h2>
      {count !== undefined && (
        <span title={`${title}: ${count}`} className={cx("font-semibold tabular-nums", tone ?? "text-ink-3")}>
          <span aria-hidden>{count}</span>
          <span className="sr-only">{title}: {count}</span>
        </span>
      )}
      <span aria-hidden className="h-px min-w-4 flex-1 bg-line" />
      {trailing}
    </div>
  );
}

/** Morning headline block: greeting + date line, primary summary heading, and optional secondary line. */
export function OverviewHeadlineAtom({
  eyebrow,
  headline,
  footnote,
  className,
}: {
  eyebrow: ReactNode;
  headline: ReactNode;
  footnote?: ReactNode;
  className?: string;
}) {
  return (
    <div className={className ?? "mb-10"}>
      <p className="text-meta text-ink-3">{eyebrow}</p>
      <h1 className="mt-1.5 text-2xl leading-snug font-semibold tracking-tight text-ink">{headline}</h1>
      {footnote}
    </div>
  );
}

/** Two-line label face inside the real Overview Arrange control (shared by OverviewArrangeButton and OverviewScene). */
export function OverviewArrangeLabel({ title, subtitle }: { title: string; subtitle: string }) {
  return (
    <span className="flex flex-col text-left">
      {title}
      <span className="text-submeta font-normal text-ink-2">{subtitle}</span>
    </span>
  );
}

/** Pure presentational face of an Overview section summary card. */
export function OverviewSectionCardBody({
  icon,
  title,
  metric,
  description,
}: {
  icon: IconName;
  title: string;
  metric: string;
  description: string;
}) {
  return (
    <>
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <Icon name={icon} size={14} className="shrink-0 text-ink-2" />
          <span className="truncate text-meta font-semibold text-ink">{title}</span>
        </div>
        <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
      </div>
      <div className="text-label font-medium text-ink-2 tabular-nums">{metric}</div>
      <div className="text-submeta text-ink-3">{description}</div>
    </>
  );
}
