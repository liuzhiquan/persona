// Pure Sidebar floating preview overlays (Hover Card, Usage Popover, Conversation Context Menu).
// Lazy-loaded only when the user focuses one of these overlay regions on the Chat canvas; mounts real atoms.
import { t } from "../../../../i18n";
import type { UIPlacementFormFactor } from "../../../../lib/ui-placements-projection";
import { IconButton, cx } from "../../../../ui/atoms";
import { Icon } from "../../../../ui/icons";
import { StatusMark } from "../../../../ui/StatusMark";
import {
  HOVER_CARD_SURFACE_CLASS,
  HoverCardChipVisual,
  HoverCardDetailVisual,
  MenuRowFace,
  UsageSegmentedVisual,
  menuRowClass,
} from "../../../SidebarLazyAtoms";
import { Meter } from "../../../UsageMeter";
import type { ResolvedWorkbenchRegion } from "../../interface-layout-model";
import { createPickItem, entryOf, isEntryShown, PreviewZone } from "./previewShared";

export interface PreviewSidebarOverlaysProps {
  formFactor: UIPlacementFormFactor;
  sidebarAsRail: boolean;
  regionsById: ReadonlyMap<string, ResolvedWorkbenchRegion>;
  activeRegionId: string;
  focusedItemId: string | null;
  showHidden: boolean;
  onSelectZone: (regionId: string, anchor: HTMLElement | null) => void;
  onSelectItem: (regionId: string, itemId: string, anchor: HTMLElement | null) => void;
}

function hoverDetailSampleText(id: string): string {
  switch (id) {
    case "core/navigation.hover-activity":
      return t("settings-ui-layout.sample_hover_activity");
    case "core/navigation.hover-machine":
      return t("settings-ui-layout.sample_row_machine");
    case "core/navigation.hover-workspace":
      return "~/workspace/persona";
    case "core/navigation.hover-branch":
      return "feat/ui-placements";
    case "core/navigation.hover-source":
      return t("settings-ui-layout.sample_hover_source");
    case "core/navigation.hover-todo":
      return t("settings-ui-layout.sample_direction_todo");
    default:
      return "";
  }
}

export function PreviewSidebarOverlays({
  formFactor,
  sidebarAsRail,
  regionsById,
  activeRegionId,
  focusedItemId,
  showHidden,
  onSelectZone,
  onSelectItem,
}: PreviewSidebarOverlaysProps) {
  const pickItem = createPickItem(onSelectItem);
  const shown = (entry: ReturnType<typeof entryOf>) => isEntryShown(entry, showHidden);

  if (activeRegionId === "core/navigation.sidebar-hover-card") {
    const sidebarHoverCardRegion = regionsById.get("core/navigation.sidebar-hover-card")!;
    const hoverPreviewEntry = entryOf(sidebarHoverCardRegion, "core/navigation.hover-preview");
    const hoverChipsEntry = entryOf(sidebarHoverCardRegion, "core/navigation.hover-chips");
    const hoverDetailEntries = sidebarHoverCardRegion.items.filter(
      (e) =>
        (e.item.id === "core/navigation.hover-activity" ||
          e.item.id === "core/navigation.hover-machine" ||
          e.item.id === "core/navigation.hover-workspace" ||
          e.item.id === "core/navigation.hover-branch" ||
          e.item.id === "core/navigation.hover-source" ||
          e.item.id === "core/navigation.hover-todo") &&
        shown(e),
    );
    return (
      <PreviewZone
        regionId="core/navigation.sidebar-hover-card"
        activeRegionId={activeRegionId}
        focusedItemId={focusedItemId}
        onSelectZone={onSelectZone}
        className={cx(
          "uil-hover-card-preview",
          formFactor === "compact" && "uil-hover-card-preview-phone",
          sidebarAsRail && formFactor === "regular" && "uil-hover-card-preview-rail",
        )}
      >
        <div className={HOVER_CARD_SURFACE_CLASS} data-sidebar-row-hover-card="" data-testid="uil-preview-hover-card">
          <button
            type="button"
            className="block w-full wrap-anywhere rounded-chip text-left text-sm font-semibold leading-snug text-ink hover:bg-hover"
            data-ui-placement="protected/hover-card.title"
            data-ui-protected="true"
            data-ui-focused={focusedItemId === "protected/hover-card.title" ? "true" : undefined}
            onClick={pickItem("core/navigation.sidebar-hover-card", "protected/hover-card.title")}
          >
            {t("settings-ui-layout.sample_header_title")}
          </button>
          {shown(hoverPreviewEntry) && (
            <button
              type="button"
              className="mt-2 block w-full line-clamp-3 wrap-anywhere rounded-chip text-left text-meta leading-snug text-ink-2 hover:bg-hover"
              data-sidebar-hover-preview=""
              data-ui-placement="core/navigation.hover-preview"
              data-ui-focused={focusedItemId === "core/navigation.hover-preview" ? "true" : undefined}
              data-ui-ghost={showHidden && hoverPreviewEntry?.visibility === "hidden" ? "true" : undefined}
              onClick={pickItem("core/navigation.sidebar-hover-card", "core/navigation.hover-preview")}
            >
              {t("settings-ui-layout.sample_hover_preview")}
            </button>
          )}
          {shown(hoverChipsEntry) && (
            <button
              type="button"
              className="mt-3 flex w-full flex-wrap gap-1.5 rounded-control text-left text-submeta hover:bg-hover"
              data-sidebar-hover-chips=""
              data-ui-placement="core/navigation.hover-chips"
              data-ui-focused={focusedItemId === "core/navigation.hover-chips" ? "true" : undefined}
              data-ui-ghost={showHidden && hoverChipsEntry?.visibility === "hidden" ? "true" : undefined}
              onClick={pickItem("core/navigation.sidebar-hover-card", "core/navigation.hover-chips")}
            >
              <span className="flex items-center gap-1.5 rounded-full bg-hover px-2 py-0.5 text-ink-2">
                <StatusMark state="working" size="sm" label={false} />
                <span>{t("settings-ui-layout.sample_hover_status")}</span>
              </span>
              <HoverCardChipVisual label={t("sidebar-row-hover.tool")} icon="tool">Claude Code</HoverCardChipVisual>
              <HoverCardChipVisual label={t("sidebar-row-hover.model")} icon="sparkles">Sonnet 4.5</HoverCardChipVisual>
            </button>
          )}
          {hoverDetailEntries.length > 0 && (
            <dl
              className="mt-3 flex flex-col gap-1.5 border-t border-line pt-3 text-submeta leading-snug"
              data-testid="uil-preview-hover-details"
            >
              {hoverDetailEntries.map((entry) => (
                <button
                  key={entry.item.id}
                  type="button"
                  className="w-full rounded-chip text-left hover:bg-hover"
                  data-ui-placement={entry.item.id}
                  data-ui-focused={focusedItemId === entry.item.id ? "true" : undefined}
                  data-ui-ghost={showHidden && entry.visibility === "hidden" ? "true" : undefined}
                  onClick={pickItem("core/navigation.sidebar-hover-card", entry.item.id)}
                >
                  <HoverCardDetailVisual label={t(entry.item.titleKey)} icon={entry.item.icon}>
                    {hoverDetailSampleText(entry.item.id)}
                  </HoverCardDetailVisual>
                </button>
              ))}
            </dl>
          )}
        </div>
      </PreviewZone>
    );
  }

  if (activeRegionId === "core/usage.popover") {
    const usagePopoverRegion = regionsById.get("core/usage.popover")!;
    const usageHeaderEntries = usagePopoverRegion.items.filter(
      (e) =>
        (e.item.id === "core/usage.refresh" ||
          e.item.id === "core/usage.scale-toggle" ||
          e.item.id === "core/usage.view-toggle") &&
        shown(e),
    );
    const usagePinnedBarEntry = entryOf(usagePopoverRegion, "core/usage.pinned-bar");
    const usageTimelineEntry = entryOf(usagePopoverRegion, "core/usage.reset-timeline");
    const usageUnconnectedEntry = entryOf(usagePopoverRegion, "core/usage.unconnected");

    return (
      <PreviewZone
        regionId="core/usage.popover"
        activeRegionId={activeRegionId}
        focusedItemId={focusedItemId}
        onSelectZone={onSelectZone}
        className={cx(
          "uil-usage-popover-preview",
          formFactor === "compact" && "uil-usage-popover-preview-phone",
          sidebarAsRail && formFactor === "regular" && "uil-usage-popover-preview-rail",
        )}
      >
        <div
          className="flex flex-col gap-2 rounded-card border border-line bg-surface p-3 shadow-overlay"
          data-testid="uil-preview-usage-popover"
        >
          <div className="flex items-center justify-between gap-2 border-b border-line pb-2">
            <h2 className="truncate text-meta font-semibold text-ink">{t("usage.title")}</h2>
            <div className="flex shrink-0 items-center gap-1">
              {usageHeaderEntries.map((entry) => {
                const ghost = showHidden && entry.visibility === "hidden";
                const focused = focusedItemId === entry.item.id;
                if (entry.item.id === "core/usage.refresh") {
                  return (
                    <div
                      key={entry.item.id}
                      data-usage-refresh=""
                      data-ui-placement={entry.item.id}
                      data-ui-focused={focused ? "true" : undefined}
                      data-ui-ghost={ghost ? "true" : undefined}
                      className="shrink-0"
                      onClick={pickItem("core/usage.popover", entry.item.id)}
                    >
                      <IconButton icon="retry" size={24} iconSize={13} label={t("usage.refresh_now")} onClick={() => {}} />
                    </div>
                  );
                }
                if (entry.item.id === "core/usage.scale-toggle") {
                  return (
                    <button
                      key={entry.item.id}
                      type="button"
                      data-usage-scale-toggle=""
                      data-ui-placement={entry.item.id}
                      data-ui-focused={focused ? "true" : undefined}
                      data-ui-ghost={ghost ? "true" : undefined}
                      onClick={pickItem("core/usage.popover", entry.item.id)}
                    >
                      <UsageSegmentedVisual
                        segments={[
                          { label: t("usage.scale_remaining"), active: true },
                          { label: t("usage.scale_used"), active: false },
                        ]}
                      />
                    </button>
                  );
                }
                if (entry.item.id === "core/usage.view-toggle") {
                  return (
                    <button
                      key={entry.item.id}
                      type="button"
                      data-usage-view-toggle=""
                      data-ui-placement={entry.item.id}
                      data-ui-focused={focused ? "true" : undefined}
                      data-ui-ghost={ghost ? "true" : undefined}
                      onClick={pickItem("core/usage.popover", entry.item.id)}
                    >
                      <UsageSegmentedVisual
                        segments={[
                          { label: t("usage.view_cards"), active: true },
                          { label: t("usage.view_table"), active: false },
                        ]}
                      />
                    </button>
                  );
                }
                return null;
              })}
            </div>
          </div>

          {shown(usagePinnedBarEntry) && (
            <button
              type="button"
              className="flex w-full items-center justify-between gap-2 border-b border-line pb-2 text-left text-submeta hover:bg-hover/60"
              data-usage-pinned-bar=""
              data-ui-placement="core/usage.pinned-bar"
              data-ui-focused={focusedItemId === "core/usage.pinned-bar" ? "true" : undefined}
              data-ui-ghost={showHidden && usagePinnedBarEntry?.visibility === "hidden" ? "true" : undefined}
              onClick={pickItem("core/usage.popover", "core/usage.pinned-bar")}
            >
              <span className="min-w-0 truncate text-ink-3">{t("usage.pinned_summary", { count: 2 })}</span>
              <span className="shrink-0 font-medium whitespace-nowrap text-accent-ink">{t("usage.reset_pinned")}</span>
            </button>
          )}

          <div className="flex flex-col gap-1.5 rounded-control border border-line bg-inset px-2.5 py-2">
            <div className="flex items-center justify-between gap-2 text-label font-medium text-ink">
              <span>Codex</span>
              <span className="text-submeta tabular-nums text-green">50%</span>
            </div>
            <Meter remaining={50} label="Codex" />
          </div>

          {(shown(usageTimelineEntry) || shown(usageUnconnectedEntry)) && (
            <div className="flex flex-col gap-0.5 border-t border-line pt-1.5">
              {shown(usageTimelineEntry) && (
                <button
                  type="button"
                  className="flex w-full items-center gap-1.5 rounded-control px-1.5 py-1.5 text-left text-submeta transition-colors hover:bg-hover/60"
                  data-usage-timeline-toggle=""
                  data-ui-placement="core/usage.reset-timeline"
                  data-ui-focused={focusedItemId === "core/usage.reset-timeline" ? "true" : undefined}
                  data-ui-ghost={showHidden && usageTimelineEntry?.visibility === "hidden" ? "true" : undefined}
                  onClick={pickItem("core/usage.popover", "core/usage.reset-timeline")}
                >
                  <span className="inline-flex shrink-0 items-center gap-1 font-medium text-ink-2">
                    <Icon name="clock" size={12} className="shrink-0 text-ink-3" />
                    <span className="whitespace-nowrap">{t("usage.timeline_title")}</span>
                  </span>
                  <span className="ml-auto shrink-0 text-submeta text-ink-3 tabular-nums">5h · 2h</span>
                  <span aria-hidden className="inline-flex shrink-0 -rotate-90 items-center text-ink-3">
                    <Icon name="chevron" size={10} />
                  </span>
                </button>
              )}
              {shown(usageUnconnectedEntry) && (
                <button
                  type="button"
                  className="flex w-full items-center gap-2 rounded-control px-2 py-1.5 text-left text-submeta transition-colors hover:bg-hover/60"
                  data-usage-unconnected-toggle=""
                  data-ui-placement="core/usage.unconnected"
                  data-ui-focused={focusedItemId === "core/usage.unconnected" ? "true" : undefined}
                  data-ui-ghost={showHidden && usageUnconnectedEntry?.visibility === "hidden" ? "true" : undefined}
                  onClick={pickItem("core/usage.popover", "core/usage.unconnected")}
                >
                  <span className="inline-flex shrink-0 items-center gap-1.5 font-medium text-ink-2">
                    <Icon name="link" size={12} className="shrink-0 text-ink-3" />
                    <span className="whitespace-nowrap">{t("usage.unconnected_title")}</span>
                    <span className="rounded-chip bg-inset px-1.5 py-px text-submeta font-medium tabular-nums text-ink-3">2</span>
                  </span>
                  <span className="flex-1" />
                  <span aria-hidden className="inline-flex shrink-0 -rotate-90 items-center text-ink-3">
                    <Icon name="chevron" size={10} />
                  </span>
                </button>
              )}
            </div>
          )}
        </div>
      </PreviewZone>
    );
  }

  if (activeRegionId === "core/navigation.sidebar-conversation-menu") {
    const sidebarConvMenuRegion = regionsById.get("core/navigation.sidebar-conversation-menu")!;
    const convMenuPinned = sidebarConvMenuRegion.items.filter((e) => e.visibility === "pinned");
    const convMenuMore = sidebarConvMenuRegion.items.filter((e) => e.visibility === "more");
    const convMenuHidden = showHidden ? sidebarConvMenuRegion.items.filter((e) => e.visibility === "hidden") : [];
    const convMenuVisibleEntries = [...convMenuPinned, ...convMenuMore, ...convMenuHidden];

    return (
      <PreviewZone
        regionId="core/navigation.sidebar-conversation-menu"
        activeRegionId={activeRegionId}
        focusedItemId={focusedItemId}
        onSelectZone={onSelectZone}
        className={cx(
          "uil-conv-menu-preview",
          formFactor === "compact" && "uil-conv-menu-preview-phone",
          sidebarAsRail && formFactor === "regular" && "uil-conv-menu-preview-rail",
        )}
      >
        <div
          className="flex flex-col rounded-card border border-line bg-surface p-1.5 shadow-overlay"
          role="menu"
          data-testid="uil-preview-conv-menu"
        >
          {convMenuVisibleEntries.length === 0 ? (
            <div className="px-2 py-2.5 text-center text-submeta text-ink-3">
              {t("settings-ui-layout.conv_menu_preview_empty")}
            </div>
          ) : (
            convMenuVisibleEntries.map((entry, idx) => {
              const dividerBefore =
                (convMenuPinned.length > 0 && idx === convMenuPinned.length) ||
                (convMenuHidden.length > 0 && idx === convMenuPinned.length + convMenuMore.length) ||
                (idx > 0 && entry.item.id === "core/navigation.conversation-delete");
              const isDanger = entry.item.id === "core/navigation.conversation-delete";
              return (
                <div key={entry.item.id}>
                  {dividerBefore && <div className="mx-1 my-1 h-px bg-line" aria-hidden="true" />}
                  <button
                    type="button"
                    role="menuitem"
                    className={menuRowClass({ danger: isDanger })}
                    data-ui-placement={entry.item.id}
                    data-ui-focused={focusedItemId === entry.item.id ? "true" : undefined}
                    data-ui-ghost={showHidden && entry.visibility === "hidden" ? "true" : undefined}
                    onClick={pickItem("core/navigation.sidebar-conversation-menu", entry.item.id)}
                  >
                    <MenuRowFace icon={entry.item.icon} label={t(entry.item.titleKey)} danger={isDanger} />
                  </button>
                </div>
              );
            })
          )}
        </div>
      </PreviewZone>
    );
  }

  return null;
}
