// Compact Inspector Card portal for single-control canvas explanation and quick-edit.
import { useCallback, useEffect, useMemo, useRef } from "react";
import { createPortal } from "react-dom";
import { t } from "../../../i18n";
import { isProtectedNavPage } from "../../../lib/sidebar-display";
import { uIPlacementID } from "../../../lib/ui-placements-wire";
import { Icon } from "../../../ui/icons";
import { MESSAGE_BACKGROUND_ACTIVITY } from "../../chat/message-process-blocks-placements";
import { MORE_GROUP } from "../../SidebarPageList";
import { getWorkbenchItem, SIDEBAR_PAGE_MANAGEMENT } from "../interface-layout-catalog";
import {
  activeDestinationOf,
  EntryDestinationPicker,
  EntryVariantPicker,
  EntryVisibilityPicker,
  hasEntryPresentationChoices,
} from "./EntryPresentationControls";
import { parseNavPagePlacementId } from "./preview/previewShared";
import { reorderableOrderOf } from "./projection";
import { useFloatBarPosition } from "./useAnchorPosition";
import type { WorkbenchController } from "./useWorkbenchController";
import {
  formatManagementLinkText,
  formatManagementLinkTitle,
  navPageDescriptionFor,
  visibilityLabelFor,
  visibilityModesFor,
} from "./workbenchFormatters";

export interface ControlFloatBarProps {
  controller: WorkbenchController;
  effectiveScale: number;
}

function escapeAttrValue(value: string): string {
  return value.replace(/\\/g, "\\\\").replace(/"/g, '\\"');
}

function findMorePulseTarget(
  workbenchRoot: HTMLElement | null | undefined,
  regionId: string,
  kind: "nav" | "composer_plus" | "region_more",
): HTMLElement | null {
  if (!workbenchRoot) return null;
  if (kind === "nav") {
    return workbenchRoot.querySelector<HTMLElement>('[data-preview-more-toggle="true"]');
  }
  if (kind === "composer_plus") {
    return workbenchRoot.querySelector<HTMLElement>('[data-ui-placement="core/composer.open-attachments"]');
  }
  const escapedRegion = escapeAttrValue(regionId);
  const slot = workbenchRoot.querySelector<HTMLElement>(`[data-uil-slot="${escapedRegion}"]`);
  if (!slot) return null;
  return (
    slot.querySelector<HTMLElement>('[data-ui-placement="protected/header.more"]') ??
    slot.querySelector<HTMLElement>('[aria-haspopup="menu"]')
  );
}

export function ControlFloatBar({ controller, effectiveScale }: ControlFloatBarProps) {
  const { navigation, layout, sidebar, status, edits } = controller;
  const { fullscreen, inspectorOpen, floatBar, setFloatBar, floatBarRef, workbenchRef, jumpToManagement } = navigation;
  const { assistantName, regionsById } = layout;
  const { purePages, navGroupOptions, navPageGroupOf, handlePlaceNavPage } = sidebar;
  const { canWritePlacements, canResetEntry } = status;
  const {
    handleVisibilityChange,
    handleEntryDestinationChange,
    handleEntryVariantChange,
    handleResetEntry,
    handleReorder,
    handleComposerStepOrder,
    handleOverviewVisibilityChange,
  } = edits;

  const dismiss = useCallback(() => setFloatBar(null), [setFloatBar]);

  const pulseCleanupRef = useRef<(() => void) | null>(null);
  useEffect(() => () => pulseCleanupRef.current?.(), []);

  const triggerMorePulse = useCallback(
    (regionId: string, kind: "nav" | "composer_plus" | "region_more") => {
      pulseCleanupRef.current?.();
      pulseCleanupRef.current = null;
      if (typeof window === "undefined") return;
      let timerId: number | null = null;
      let pulsedEl: HTMLElement | null = null;
      const rafId = window.requestAnimationFrame(() => {
        const el = findMorePulseTarget(workbenchRef.current, regionId, kind);
        if (!el || !el.isConnected) return;
        pulsedEl = el;
        el.setAttribute("data-locate-pulse", "true");
        timerId = window.setTimeout(() => {
          el.removeAttribute("data-locate-pulse");
          timerId = null;
        }, 1400);
      });
      pulseCleanupRef.current = () => {
        window.cancelAnimationFrame(rafId);
        if (timerId !== null) window.clearTimeout(timerId);
        pulsedEl?.removeAttribute("data-locate-pulse");
      };
    },
    [workbenchRef],
  );

  const floatNavKey = floatBar ? parseNavPagePlacementId(floatBar.itemId) : null;
  const floatNavPage = useMemo(
    () => (floatNavKey ? purePages.find((p) => p.k === floatNavKey) : undefined),
    [floatNavKey, purePages],
  );
  const floatCatalogItem = floatBar ? getWorkbenchItem(floatBar.itemId) : undefined;
  const floatResolvedRegion = floatBar ? regionsById.get(floatBar.regionId) : undefined;
  const floatResolvedItem = floatResolvedRegion?.items.find((e) => e.item.id === floatBar?.itemId);
  const floatLabel = floatNavPage?.label ?? (floatCatalogItem ? t(floatCatalogItem.item.titleKey) : "");
  const floatIcon = floatNavPage?.icon ?? floatResolvedItem?.item.icon ?? floatCatalogItem?.item.icon ?? "layers";
  const floatRegionTitle = floatResolvedRegion
    ? t(floatResolvedRegion.region.titleKey)
    : floatNavKey
      ? t("settings-ui-layout.slot_sidebar_nav")
      : "";
  const floatDescription = floatNavKey
    ? navPageDescriptionFor(floatNavKey)
    : floatResolvedItem
      ? t(floatResolvedItem.item.descKey)
      : floatCatalogItem
        ? t(floatCatalogItem.item.descKey)
        : "";
  const floatManagement = floatNavKey ? SIDEBAR_PAGE_MANAGEMENT[floatNavKey] : floatCatalogItem?.item.management;
  const reanchorKey = floatResolvedItem
    ? `${floatResolvedItem.visibility}:${floatResolvedItem.slot ?? ""}:${floatResolvedItem.variant ?? ""}`
    : floatNavKey
      ? `nav:${navPageGroupOf(floatNavKey)}`
      : "";

  const floatCoords = useFloatBarPosition({
    floatBar,
    floatBarRef,
    workbenchRef,
    reanchorKey,
    onDismiss: dismiss,
    effectiveScale,
    fullscreen,
    inspectorOpen,
  });

  if (!floatBar || (!floatResolvedItem && !floatNavPage) || typeof document === "undefined") {
    return null;
  }

  const isRichEntry = Boolean(
    !floatNavKey &&
    floatResolvedRegion &&
    floatResolvedItem &&
    floatResolvedItem.source !== "protected" &&
    !floatResolvedItem.item.visibilityLocked &&
    hasEntryPresentationChoices(floatResolvedItem),
  );
  const entryWritable = Boolean(
    canWritePlacements &&
    floatResolvedItem &&
    (floatResolvedItem.source === "live" || floatResolvedItem.source === "adoptable"),
  );
  const entryResettable = Boolean(
    floatResolvedRegion && floatResolvedItem && canResetEntry(floatResolvedRegion.region, floatResolvedItem),
  );

  const hasEntrySlots = Boolean(isRichEntry && (floatResolvedItem?.entryChoices?.slots?.length ?? 0) > 0);
  const hasVariants = Boolean(isRichEntry && (floatResolvedItem?.entryChoices?.variants?.length ?? 0) > 1);

  const whereHint = (() => {
    if (floatNavKey) {
      if (navPageGroupOf(floatNavKey) === MORE_GROUP) {
        return { tone: "more" as const, text: t("settings-ui-layout.float_where_nav_more") };
      }
      if (isProtectedNavPage(floatNavKey)) {
        return { tone: "protected" as const, text: t("settings-ui-layout.nav_protected_settings_hint") };
      }
      return null;
    }
    if (!floatResolvedItem || floatResolvedItem.source === "protected" || floatResolvedItem.item.visibilityLocked) {
      return null;
    }
    if (floatResolvedItem.visibility === "more") {
      return {
        tone: "more" as const,
        text: t(hasEntrySlots ? "settings-ui-layout.float_where_plus" : "settings-ui-layout.float_where_more"),
      };
    }
    if (floatResolvedItem.visibility === "hidden") {
      if (floatResolvedItem.item.id === MESSAGE_BACKGROUND_ACTIVITY) {
        return { tone: "more" as const, text: t("settings-ui-layout.float_where_folded") };
      }
      return { tone: "hidden" as const, text: t("settings-ui-layout.float_where_hidden") };
    }
    return null;
  })();

  const cardStyle = floatCoords
    ? { left: floatCoords.left, top: floatCoords.top }
    : { left: 12, top: 12, visibility: "hidden" as const };

  if (isRichEntry && floatResolvedItem && floatResolvedRegion) {
    const activeDest = activeDestinationOf(floatResolvedItem);
    const activeTargetRegion = floatResolvedItem.item.targetRegionId ?? floatResolvedRegion.region.id;
    const basePeers = hasEntrySlots
      ? floatResolvedRegion.items.filter(
          (row) =>
            !row.item.hostProtected &&
            (row.source === "live" || row.source === "adoptable") &&
            row.item.id !== "core/composer.open-attachments" &&
            row.visibility === floatResolvedItem.visibility &&
            (row.visibility !== "pinned" || row.slot === floatResolvedItem.slot),
        )
      : [];
    const slotPeers = hasEntrySlots
      ? floatResolvedRegion.items
          .filter(
            (row) =>
              !row.item.hostProtected &&
              (row.source === "live" || row.source === "adoptable") &&
              (row.item.targetRegionId ?? floatResolvedRegion.region.id) === activeTargetRegion &&
              (row.item.id !== "core/composer.open-attachments" || Boolean(row.entryChoices?.slots?.length)) &&
              row.visibility === floatResolvedItem.visibility &&
              (row.visibility !== "pinned" || activeDestinationOf(row) === activeDest),
          )
      : basePeers;
    const peerIdx = slotPeers.findIndex((row) => row.item.id === floatResolvedItem.item.id);
    const showSlotStep = hasEntrySlots && floatResolvedItem.visibility === "pinned" && slotPeers.length > 1 && peerIdx >= 0;
    return createPortal(
      <div
        ref={floatBarRef}
        className="uil-float-bar uil-float-bar-rich"
        data-uil-float-bar="true"
        data-uil-float-rich="true"
        data-selected-item={floatResolvedItem.item.id}
        role="dialog"
        aria-label={floatLabel}
        data-testid="uil-quick-popover"
        style={cardStyle}
      >
        <div className="uil-float-card-head">
          <div className="uil-float-card-identity">
            <span className="uil-float-card-icon" aria-hidden="true">
              <Icon name={floatIcon} size={13} stroke={1.9} />
            </span>
            <div className="uil-float-card-title-group">
              <span className="uil-float-card-title" data-testid="uil-float-title" title={floatLabel}>
                {floatLabel}
              </span>
              {floatRegionTitle && (
                <span className="uil-float-card-region" data-testid="uil-float-region">
                  {floatRegionTitle}
                </span>
              )}
            </div>
          </div>
          <div className="uil-float-rich-actions">
            {showSlotStep && (
              <div className="uil-rpop-move-group" role="group" aria-label={t("settings-ui-layout.drag_reorder_hint")}>
                <button
                  type="button"
                  className="uil-rpop-move-btn"
                  data-popover-step="prev"
                  aria-label={t("settings-ui-layout.move_earlier")}
                  title={t("settings-ui-layout.move_earlier")}
                  disabled={!entryWritable || peerIdx <= 0}
                  onClick={() => handleComposerStepOrder(floatResolvedItem.item.id, -1)}
                >
                  <Icon name="chevronLeft" size={11} stroke={2.1} />
                </button>
                <button
                  type="button"
                  className="uil-rpop-move-btn"
                  data-popover-step="next"
                  aria-label={t("settings-ui-layout.move_later")}
                  title={t("settings-ui-layout.move_later")}
                  disabled={!entryWritable || peerIdx >= slotPeers.length - 1}
                  onClick={() => handleComposerStepOrder(floatResolvedItem.item.id, 1)}
                >
                  <Icon name="chevronRight" size={11} stroke={2.1} />
                </button>
              </div>
            )}
            {entryResettable && (
              <button
                type="button"
                className="uil-float-reset"
                data-popover-reset-entry={floatResolvedItem.item.id}
                onClick={() => handleResetEntry(floatResolvedRegion.region, floatResolvedItem)}
              >
                {t("settings-ui-layout.reset_entry")}
              </button>
            )}
            <button
              type="button"
              className="uil-float-close"
              aria-label={t("settings-ui-layout.popover_close")}
              onClick={dismiss}
            >
              <Icon name="x" size={12} stroke={2.1} />
            </button>
          </div>
        </div>

        {floatDescription && (
          <p className="uil-float-card-desc" data-testid="uil-float-desc">
            {floatDescription}
          </p>
        )}

        <div className="uil-float-card-controls">
          {hasEntrySlots ? (
            <div className="uil-float-rich-row">
              <span className="uil-float-rich-label">{t("settings-ui-layout.entry_dest_label")}</span>
              <EntryDestinationPicker
                entry={floatResolvedItem}
                disabled={!entryWritable}
                surface="float"
                onSelect={(dest) => {
                  handleEntryDestinationChange(floatResolvedRegion.region, floatResolvedItem, dest);
                  if (dest === "more") {
                    triggerMorePulse(floatResolvedRegion.region.id, "composer_plus");
                  }
                }}
              />
            </div>
          ) : (
            <div className="uil-float-rich-row">
              <span className="uil-float-rich-label">{t("settings-ui-layout.inspector_placement")}</span>
              <EntryVisibilityPicker
                region={floatResolvedRegion.region}
                entry={floatResolvedItem}
                disabled={!entryWritable}
                surface="float"
                onSelect={(mode) => {
                  handleVisibilityChange(floatResolvedRegion.region, floatResolvedItem, mode);
                  if (mode === "more") {
                    triggerMorePulse(floatResolvedRegion.region.id, "region_more");
                  }
                }}
              />
            </div>
          )}

          {hasVariants && (
            <div className="uil-float-rich-row">
              <span className="uil-float-rich-label">{t("settings-ui-layout.entry_variant_label")}</span>
              <EntryVariantPicker
                entry={floatResolvedItem}
                disabled={!entryWritable}
                surface="float"
                onSelect={(variantId) => handleEntryVariantChange(floatResolvedRegion.region, floatResolvedItem, variantId)}
              />
            </div>
          )}
        </div>

        {whereHint && (
          <div className="uil-float-where-hint" data-testid="uil-float-where-hint" data-tone={whereHint.tone}>
            <Icon name={whereHint.tone === "hidden" ? "eyeOff" : "info"} size={12} className="mt-0.5 shrink-0" />
            <span>{whereHint.text}</span>
          </div>
        )}

        {floatManagement && (
          <div className="uil-float-card-foot">
            <button
              type="button"
              className="uil-float-jump"
              data-testid="uil-popover-jump"
              title={formatManagementLinkTitle(floatManagement, assistantName)}
              onClick={() => jumpToManagement(floatManagement, floatLabel)}
            >
              <span>{formatManagementLinkText(floatManagement, assistantName, true)}</span>
              <Icon name="arrowUpRight" size={11} stroke={2} />
            </button>
          </div>
        )}
      </div>,
      document.body,
    );
  }

  return createPortal(
    <div
      ref={floatBarRef}
      className="uil-float-bar"
      data-uil-float-bar="true"
      data-selected-item={floatBar.itemId}
      role="dialog"
      aria-label={floatLabel}
      data-testid="uil-quick-popover"
      style={cardStyle}
    >
      <div className="uil-float-card-head">
        <div className="uil-float-card-identity">
          <span className="uil-float-card-icon" aria-hidden="true">
            <Icon name={floatIcon} size={13} stroke={1.9} />
          </span>
          <div className="uil-float-card-title-group">
            <span className="uil-float-card-title" data-testid="uil-float-title" title={floatLabel}>
              {floatLabel}
            </span>
            {floatRegionTitle && (
              <span className="uil-float-card-region" data-testid="uil-float-region">
                {floatRegionTitle}
              </span>
            )}
          </div>
        </div>
        <div className="uil-float-rich-actions">
          <button
            type="button"
            className="uil-float-close"
            aria-label={t("settings-ui-layout.popover_close")}
            onClick={dismiss}
          >
            <Icon name="x" size={12} stroke={2.1} />
          </button>
        </div>
      </div>

      {floatDescription && (
        <p className="uil-float-card-desc" data-testid="uil-float-desc">
          {floatDescription}
        </p>
      )}

      <div className="uil-float-card-controls">
        {floatNavKey ? (
          <div className="uil-float-rich-row">
            <span className="uil-float-rich-label">{t("settings-ui-layout.nav_move_group_aria")}</span>
            <select
              className="uil-float-group-select"
              data-testid="uil-float-group-select"
              aria-label={t("settings-ui-layout.nav_move_group_aria")}
              value={navPageGroupOf(floatNavKey)}
              onChange={(e) => {
                const nextGroup = e.target.value;
                handlePlaceNavPage(floatNavKey, { to: nextGroup });
                if (nextGroup === MORE_GROUP) {
                  triggerMorePulse(floatBar.regionId, "nav");
                }
              }}
            >
              {navGroupOptions.map((opt) => (
                <option key={opt.id || "__top__"} value={opt.id}>
                  {opt.label}
                </option>
              ))}
            </select>
          </div>
        ) : floatResolvedItem?.source === "protected" ? (
          <div className="uil-float-protected-box" data-testid="uil-float-protected-box">
            <span className="uil-float-protected">
              <Icon name="lock" size={12} className="shrink-0" />
              <span>{t("settings-ui-layout.protected_float_hint")}</span>
            </span>
            {floatResolvedItem.item.protectedReasonKey && (
              <p className="uil-float-protected-reason" data-testid="uil-float-protected-reason">
                {t(floatResolvedItem.item.protectedReasonKey)}
              </p>
            )}
          </div>
        ) : floatResolvedItem?.item.visibilityLocked && floatResolvedRegion ? (
          (() => {
            const { order } = reorderableOrderOf(floatResolvedRegion);
            const idx = order.indexOf(uIPlacementID(floatResolvedItem.item.id));
            const canStep = canWritePlacements && order.length > 1 && idx >= 0;
            return (
              <div className="uil-float-protected-reorder">
                <span className="uil-float-protected">
                  <Icon name="lock" size={12} className="shrink-0" />
                  <span>{t("settings-ui-layout.protected_reorder_only_hint")}</span>
                </span>
                <div className="uil-rpop-move-group">
                  <button
                    type="button"
                    className="uil-rpop-move-btn"
                    data-popover-move="up"
                    aria-label={t("settings-ui-layout.move_up")}
                    disabled={!canStep || idx <= 0}
                    onClick={() => handleReorder(floatResolvedRegion, floatResolvedItem.item.id, -1)}
                  >
                    <Icon name="arrowUp" size={11} stroke={2.1} />
                  </button>
                  <button
                    type="button"
                    className="uil-rpop-move-btn"
                    data-popover-move="down"
                    aria-label={t("settings-ui-layout.move_down")}
                    disabled={!canStep || idx >= order.length - 1}
                    onClick={() => handleReorder(floatResolvedRegion, floatResolvedItem.item.id, 1)}
                  >
                    <Icon name="arrowDown" size={11} stroke={2.1} />
                  </button>
                </div>
              </div>
            );
          })()
        ) : floatResolvedItem && floatResolvedRegion ? (
          <div className="uil-float-rich-row">
            <span className="uil-float-rich-label">{t("settings-ui-layout.inspector_placement")}</span>
            <div className="uil-float-seg" role="group" aria-label={t("settings-ui-layout.inspector_placement")}>
              {visibilityModesFor(floatResolvedRegion.region, floatResolvedItem.item).map((mode) => {
                const isOverviewFloat = floatResolvedRegion.region.id === "core/overview.cards-and-sections";
                const enabled = isOverviewFloat
                  ? true
                  : canWritePlacements &&
                    (floatResolvedItem.source === "live" || floatResolvedItem.source === "adoptable");
                return (
                  <button
                    key={mode}
                    type="button"
                    className="uil-float-seg-btn"
                    disabled={!enabled}
                    data-popover-vis={mode}
                    aria-pressed={floatResolvedItem.visibility === mode}
                    onClick={() => {
                      if (isOverviewFloat) {
                        handleOverviewVisibilityChange(floatResolvedItem.item.id, mode);
                      } else {
                        handleVisibilityChange(floatResolvedRegion.region, floatResolvedItem, mode);
                        if (mode === "more") {
                          triggerMorePulse(floatResolvedRegion.region.id, "region_more");
                        }
                      }
                    }}
                  >
                    {visibilityLabelFor(floatResolvedRegion.region, mode, floatResolvedItem.item.id)}
                  </button>
                );
              })}
            </div>
          </div>
        ) : null}
      </div>

      {whereHint && (
        <div className="uil-float-where-hint" data-testid="uil-float-where-hint" data-tone={whereHint.tone}>
          <Icon name={whereHint.tone === "hidden" ? "eyeOff" : "info"} size={12} className="mt-0.5 shrink-0" />
          <span>{whereHint.text}</span>
        </div>
      )}

      {floatManagement && (
        <div className="uil-float-card-foot">
          <button
            type="button"
            className="uil-float-jump"
            data-testid="uil-popover-jump"
            title={formatManagementLinkTitle(floatManagement, assistantName)}
            onClick={() => jumpToManagement(floatManagement, floatLabel)}
          >
            <span>{formatManagementLinkText(floatManagement, assistantName, false)}</span>
            <Icon name="arrowUpRight" size={11} stroke={2} />
          </button>
        </div>
      )}
    </div>,
    document.body,
  );
}
