// Shared constants, types, and pure helpers for the Interface Layout 1:1 preview canvas (#28869 Phase 10-5).
// Strictly side-effect-free and kept inside the lazy InterfaceLayoutPage module graph.
import type { MouseEvent, ReactNode } from "react";
import { t } from "../../../../i18n";
import type { UIPlacementFormFactor } from "../../../../lib/ui-placements-projection";
import { cx, type MenuItem } from "../../../../ui/atoms";
import type { ResolvedWorkbenchItem, ResolvedWorkbenchRegion } from "../../interface-layout-model";

export const DESKTOP_BASE_W = 1280;
export const DESKTOP_BASE_H = 760;
export const PHONE_BASE_W = 390;
export const PHONE_BASE_H = 844;
export const SIDEBAR_W = 284;
export const RAIL_W = 58;
export const FILE_SIDEPANEL_W = 444;

export const navPagePlacementId = (pageKey: string) => `nav:${pageKey}`;
export const parseNavPagePlacementId = (itemId: string): string | null =>
  itemId.startsWith("nav:") ? itemId.slice(4) : null;

export interface PreviewSceneCommonProps {
  formFactor: UIPlacementFormFactor;
  regionsById: ReadonlyMap<string, ResolvedWorkbenchRegion>;
  activeRegionId: string;
  focusedItemId: string | null;
  showHidden: boolean;
  onSelectZone: (regionId: string, anchor: HTMLElement | null) => void;
  onSelectItem: (regionId: string, itemId: string, anchor: HTMLElement | null) => void;
}

export function createPickItem(
  onSelectItem: (regionId: string, itemId: string, anchor: HTMLElement | null) => void,
) {
  return (regionId: string, itemId: string) => (e: MouseEvent<HTMLElement>) => {
    e.preventDefault();
    e.stopPropagation();
    onSelectItem(regionId, itemId, e.currentTarget);
  };
}

export function entryOf(region: ResolvedWorkbenchRegion, id: string): ResolvedWorkbenchItem | undefined {
  return region.items.find((entry) => entry.item.id === id);
}

export function isEntryShown(entry: ResolvedWorkbenchItem | undefined, showHidden: boolean): boolean {
  return Boolean(
    entry &&
      (entry.item.id === "core/message.background-activity" || entry.visibility !== "hidden" || showHidden),
  );
}

export function PreviewZone({
  regionId,
  activeRegionId,
  focusedItemId,
  className,
  onSelectZone,
  children,
}: {
  regionId: string;
  activeRegionId: string;
  focusedItemId: string | null;
  className?: string;
  onSelectZone: (regionId: string, anchor: HTMLElement | null) => void;
  children: ReactNode;
}) {
  const isActive = activeRegionId === regionId;
  const hasFocus = isActive && focusedItemId !== null;
  return (
    <div
      className={cx("uil-governed-zone", className)}
      data-uil-slot={regionId}
      data-zone-active={isActive ? "true" : undefined}
      data-zone-highlighted={isActive ? "true" : undefined}
      data-zone-has-focus={hasFocus ? "true" : undefined}
      onClick={(e) => {
        if ((e.target as HTMLElement | null)?.closest("[data-ui-placement]")) return;
        e.stopPropagation();
        onSelectZone(regionId, e.currentTarget);
      }}
    >
      {children}
    </div>
  );
}

export function visibleForBar(
  items: readonly ResolvedWorkbenchItem[],
  showHidden: boolean,
  limit?: number,
  exemptFromLimit?: ReadonlySet<string>,
): { exposed: ResolvedWorkbenchItem[]; overflow: ResolvedWorkbenchItem[] } {
  const effectiveLimit = limit !== undefined && limit >= 0 ? limit : undefined;
  const exposed: ResolvedWorkbenchItem[] = [];
  const spilled: ResolvedWorkbenchItem[] = [];
  const more: ResolvedWorkbenchItem[] = [];
  let pinnedSeen = 0;
  for (const entry of items) {
    if (entry.item.id === "protected/header.more" || entry.item.id === "protected/header.back") continue;
    if (entry.visibility === "pinned") {
      // Exempt tail controls keep their own visibility and do not spend the budget, matching
      // runtime projections such as the FileView header's independent download/filter actions.
      if (exemptFromLimit?.has(entry.item.id)) {
        exposed.push(entry);
        continue;
      }
      if (effectiveLimit === undefined || pinnedSeen < effectiveLimit) {
        exposed.push(entry);
      } else {
        spilled.push(entry);
      }
      pinnedSeen += 1;
    } else if (entry.visibility === "more") {
      more.push(entry);
    } else if (showHidden) {
      exposed.push(entry);
    }
  }
  return { exposed, overflow: [...spilled, ...more] };
}

export function makeMenuItems(
  regionId: string,
  entries: readonly ResolvedWorkbenchItem[],
  onSelectItem: (regionId: string, itemId: string, anchor: HTMLElement | null) => void,
  triggerAnchor: HTMLElement | null,
): MenuItem[] {
  return entries.map((entry) => ({
    key: entry.item.id,
    label: t(entry.item.titleKey),
    icon: entry.item.icon,
    danger:
      entry.item.id === "core/conversation.archive" ||
      entry.item.id === "core/conversation.delete" ||
      entry.item.id === "core/message.rewind-code" ||
      entry.item.id === "core/message.delete" ||
      entry.item.id === "core/tasks.delete",
    onSelect: () => onSelectItem(regionId, entry.item.id, triggerAnchor),
  }));
}

/** Exact production Button class builder matching ui/atoms.tsx Button tokens (primary / secondary / quiet / danger, sm). */
export function realButtonClass(
  tone: "primary" | "secondary" | "quiet" | "danger" = "secondary",
  className?: string,
): string {
  const tones = {
    primary: "bg-ink text-surface enabled:hover:opacity-90",
    secondary: "bg-surface text-ink shadow-btn enabled:hover:bg-hover",
    quiet: "text-ink-2 enabled:hover:bg-hover enabled:hover:text-ink",
    danger: "bg-danger-fill text-white enabled:hover:brightness-105",
  };
  return cx(
    "button-press inline-flex shrink-0 items-center justify-center gap-1.5 whitespace-nowrap rounded-control px-2.5 py-1 min-h-7 text-tree-row font-medium enabled:active:scale-[0.96] disabled:opacity-45",
    tones[tone],
    className,
  );
}
