// Pure presentational Spaces atoms & classes shared by Space / SpacePage and SpacesScene (#28869).
// Zero network, router, storage, or store side effects.
import type { ReactNode } from "react";
import { cx } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { SectionTitle } from "../assistant/parts";

export const SPACE_HEADER_CLASS = "flex h-14 shrink-0 items-center gap-2 border-b border-line px-3 sm:px-4";
export const SPACE_NOTES_CARD_CLASS = "rounded-card bg-surface p-4 shadow-card";

/** Real Space hero block shared by SpaceHome and SpacesScene. */
export function SpaceHeroAtom({
  icon,
  title,
  description,
  compact = false,
}: {
  icon: IconName;
  title: string;
  description?: string;
  compact?: boolean;
}) {
  return (
    <div className={cx("flex flex-col items-center text-center", compact ? "mb-3" : "mb-5")}>
      <span className={cx("flex items-center justify-center rounded-full bg-inset text-accent-ink shadow-raised", compact ? "mb-2 size-10" : "mb-3 size-12")}>
        <Icon name={icon} size={compact ? 18 : 22} />
      </span>
      <h2 className="text-2xl font-semibold tracking-tight text-ink">{title}</h2>
      {description && <p className="mt-1.5 max-w-[520px] text-meta leading-relaxed text-ink-2">{description}</p>}
    </div>
  );
}

/** Real SPACE.md notes section shared by SpaceMdCard and SpacesScene. */
export function SpaceNotesSectionAtom({
  title,
  right,
  children,
  className,
}: {
  title: string;
  right?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section className={className}>
      <SectionTitle center right={right}>{title}</SectionTitle>
      <div className={SPACE_NOTES_CARD_CLASS}>
        {children}
      </div>
    </section>
  );
}

/** Pure presentational linked task row inside a Space card. */
export function SpaceLinkedRowAtom({
  icon = "todo",
  title,
}: {
  icon?: IconName;
  title: string;
}) {
  return (
    <div className="flex min-w-0 items-center gap-3 px-4 py-2.5 text-meta text-ink">
      <Icon name={icon} size={13} className="shrink-0 text-ink-3" />
      <span className="min-w-0 flex-1 truncate font-medium">{title}</span>
    </div>
  );
}
