// Fullscreen right 340px Inspector panel for the Interface Layout workbench.
import { useState } from "react";
import { t } from "../../../i18n";
import { Icon } from "../../../ui/icons";
import { COMPOSER_SAVED_PROMPTS_REGION } from "../../chat/composer-saved-prompt-placements";
import { getWorkbenchItem } from "../interface-layout-catalog";
import { PrivateSavedPromptsEditor } from "./PrivateSavedPromptsEditor";
import { RegionEditorBody } from "./RegionEditorBody";
import { isRegionSelected } from "./selection";
import type { WorkbenchController } from "./useWorkbenchController";
import { formatClients } from "./workbenchFormatters";

const EMPTY_RETAINED_IDS: ReadonlySet<string> = new Set();

export interface WorkbenchInspectorProps {
  controller: WorkbenchController;
}

export function WorkbenchInspector({ controller }: WorkbenchInspectorProps) {
  const { navigation, layout, status, edits } = controller;
  const {
    selection,
    deckTab,
    setDeckTab,
    deckFilter,
    openInfoRegionId,
    setOpenInfoRegionId,
    activeRegionId,
    focusRegion,
    selectControl,
  } = navigation;
  const { assistantName, effectiveScope, visibleRegions, activeResolved, activeRegion, privateResolved } = layout;
  const { canResetRegion, canResetPrivate } = status;
  const {
    handleResetRegion: commitResetRegion,
    handleResetPrivateSavedPrompts: commitResetPrivateSavedPrompts,
  } = edits;

  const isPrivateActive = isRegionSelected(selection, COMPOSER_SAVED_PROMPTS_REGION);
  const resetSessionKey = `${deckFilter}\0${activeRegionId}\0${effectiveScope}`;
  const [resetRetained, setResetRetained] = useState<{ key: string; ids: ReadonlySet<string> }>({
    key: resetSessionKey,
    ids: EMPTY_RETAINED_IDS,
  });
  if (resetRetained.key !== resetSessionKey) {
    setResetRetained({ key: resetSessionKey, ids: EMPTY_RETAINED_IDS });
  }
  const externalRetainedItemIds = resetRetained.key === resetSessionKey ? resetRetained.ids : undefined;

  const retainHiddenBeforeReset = (hiddenIds: readonly string[]) => {
    if (deckFilter !== "hidden" || hiddenIds.length === 0) return;
    setResetRetained((prev) => {
      const base = prev.key === resetSessionKey ? prev.ids : EMPTY_RETAINED_IDS;
      const next = new Set(base);
      for (const id of hiddenIds) next.add(id);
      return { key: resetSessionKey, ids: next };
    });
  };

  const handleResetRegion: typeof commitResetRegion = (resolved) => {
    retainHiddenBeforeReset(resolved.items.filter((entry) => entry.visibility === "hidden").map((entry) => entry.item.id));
    commitResetRegion(resolved);
  };

  const handleResetPrivateSavedPrompts: typeof commitResetPrivateSavedPrompts = () => {
    retainHiddenBeforeReset(privateResolved.items.filter((entry) => entry.visibility === "hidden").map((entry) => entry.id));
    commitResetPrivateSavedPrompts();
  };
  const selectedItemDef = selection.itemId ? getWorkbenchItem(selection.itemId) : undefined;
  const activePlatformHint = isPrivateActive
    ? t("settings-ui-layout.slot_composer_saved_prompts_hint", { assistant: assistantName })
    : t("settings-ui-layout.platforms_hint", {
        platforms: formatClients(activeRegion.clients),
      });
  const canResetActive = isPrivateActive ? canResetPrivate : canResetRegion(activeResolved);

  return (
    <section
      className="uil-inspector uil-inspector-side"
      data-testid="uil-control-deck"
      aria-label={t(isPrivateActive ? "settings-ui-layout.slot_composer_saved_prompts" : activeRegion.titleKey)}
    >
      <div className="uil-inspector-head" data-private-head={isPrivateActive ? "true" : undefined}>
        <div className="uil-inspector-title-wrap">
          <Icon name={isPrivateActive ? "spark" : activeRegion.icon} size={15} stroke={1.9} />
          <h2 className="uil-inspector-title">
            {t(isPrivateActive ? "settings-ui-layout.slot_composer_saved_prompts" : activeRegion.titleKey)}
          </h2>
          {isPrivateActive && (
            <span className="uil-private-badge" data-testid="uil-private-owner-badge">
              {t("settings-ui-layout.private_owner_badge", { assistant: assistantName })}
            </span>
          )}
          <div className="uil-info-wrap">
            <button
              type="button"
              className="uil-info-btn"
              data-testid="uil-platform-info"
              aria-label={activePlatformHint}
              title={activePlatformHint}
              aria-expanded={openInfoRegionId === activeRegionId}
              onClick={() => setOpenInfoRegionId((cur) => (cur === activeRegionId ? null : activeRegionId))}
            >
              <Icon name="info" size={13} />
            </button>
            {openInfoRegionId === activeRegionId && (
              <div className="uil-info-pop" role="tooltip">
                {activePlatformHint}
              </div>
            )}
          </div>
        </div>

        <div className="uil-inspector-head-actions">
          <button
            type="button"
            className="uil-subtle-btn"
            onClick={() => setDeckTab((tab) => (tab === "all" ? "current" : "all"))}
          >
            {t(deckTab === "all" ? "settings-ui-layout.deck_back_area" : "settings-ui-layout.deck_all_areas")}
          </button>
          <button
            type="button"
            className="uil-subtle-btn"
            data-testid="uil-reset-slot"
            disabled={!canResetActive}
            onClick={() => (isPrivateActive ? handleResetPrivateSavedPrompts() : handleResetRegion(activeResolved))}
          >
            {t("settings-ui-layout.reset_slot")}
          </button>
        </div>
      </div>

      <div
        className="uil-inspector-body"
        data-selected-region={selection.regionId}
        data-selected-item={selection.itemId ?? undefined}
        onClick={(e) => {
          const row = (e.target as HTMLElement | null)?.closest<HTMLElement>("[data-deck-row]");
          const rowId = row?.getAttribute("data-deck-row");
          if (rowId && selection.itemId !== rowId) {
            selectControl(activeRegionId, rowId, { surface: "inspector" });
          }
        }}
      >
        {deckTab === "current" && selection.itemId && selectedItemDef && (
          <div
            className="uil-inspector-selected-bar"
            data-testid="uil-inspector-selected-item"
            data-selected-item={selection.itemId}
          >
            <Icon name={selectedItemDef.item.icon} size={13} stroke={1.9} className="mt-0.5 shrink-0 text-accent-ink" />
            <div className="uil-inspector-selected-copy">
              <span className="uil-inspector-selected-name">{t(selectedItemDef.item.titleKey)}</span>
              <span className="uil-inspector-selected-desc">{t(selectedItemDef.item.descKey)}</span>
            </div>
            <button
              type="button"
              className="uil-float-close shrink-0"
              aria-label={t("settings-ui-layout.selection_clear_item")}
              onClick={() => selectControl(activeRegionId, null, { surface: "inspector" })}
            >
              <Icon name="x" size={11} stroke={2.1} />
            </button>
          </div>
        )}
        {deckTab === "current" ? (
          isPrivateActive ? (
            <PrivateSavedPromptsEditor
              compact
              controller={controller}
              externalRetainedItemIds={externalRetainedItemIds}
            />
          ) : (
            <RegionEditorBody
              resolved={activeResolved}
              compact
              controller={controller}
              externalRetainedItemIds={externalRetainedItemIds}
            />
          )
        ) : (
          <div className="uil-all-list" data-testid="uil-all-regions-grid">
            {visibleRegions.map(({ region }) => (
              <button
                key={region.id}
                type="button"
                className="uil-all-row"
                data-active={region.id === activeRegionId ? "true" : undefined}
                onClick={() => focusRegion(region.id)}
              >
                <Icon name={region.icon} size={14} />
                <span className="uil-all-row-name">{t(region.titleKey)}</span>
                <span className="uil-all-row-desc">{t(region.descKey)}</span>
                {region.id === activeRegionId && <Icon name="check" size={13} />}
              </button>
            ))}
            <button
              type="button"
              className="uil-all-row"
              data-active={isPrivateActive ? "true" : undefined}
              onClick={() => focusRegion(COMPOSER_SAVED_PROMPTS_REGION)}
            >
              <Icon name="spark" size={14} />
              <span className="uil-all-row-name">{t("settings-ui-layout.slot_composer_saved_prompts")}</span>
              <span className="uil-all-row-desc">
                {t("settings-ui-layout.private_owner_badge", { assistant: assistantName })}
              </span>
              {isPrivateActive && <Icon name="check" size={13} />}
            </button>
          </div>
        )}
      </div>
    </section>
  );
}
