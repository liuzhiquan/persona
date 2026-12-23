// Assistant-Private Saved Prompts body shared between the Feed card and Fullscreen Inspector.
import { useState } from "react";
import { t } from "../../../i18n";
import type { UIPlacementVisibility } from "../../../lib/ui-placements-wire";
import { Icon } from "../../../ui/icons";
import { COMPOSER_SAVED_PROMPTS_REGION } from "../../chat/composer-saved-prompt-placements";
import type { ResolvedSavedPromptPlacement } from "../interface-layout-model";
import type { WorkbenchController } from "./useWorkbenchController";
import {
  formatManagementLinkText,
  SAVED_PROMPTS_MANAGEMENT_LINK,
} from "./workbenchFormatters";

const PRIVATE_MODES: readonly UIPlacementVisibility[] = ["pinned", "more", "hidden"];
const EMPTY_RETAINED_IDS: ReadonlySet<string> = new Set();

export interface PrivateSavedPromptsEditorProps {
  compact: boolean;
  onlyHidden?: boolean;
  controller: WorkbenchController;
  externalRetainedItemIds?: ReadonlySet<string>;
  onFilterInteraction?: (regionId: string) => void;
}

export function PrivateSavedPromptsEditor({
  compact,
  onlyHidden = false,
  controller,
  externalRetainedItemIds,
  onFilterInteraction,
}: PrivateSavedPromptsEditorProps) {
  const { navigation, layout, status, edits } = controller;
  const { deckFilter, jumpToManagement } = navigation;
  const { assistantName, privateReadOnlyReason, privateResolved } = layout;
  const { canWritePrivate, privateConflictNotice, dismissPrivateConflict } = status;
  const {
    handlePrivateVisibilityChange: commitPrivateVisibilityChange,
    handlePrivateReorder,
    handlePrivateMoveItem,
  } = edits;

  const [dragId, setDragId] = useState<string | null>(null);
  const [dropTarget, setDropTarget] = useState<{ id: string; pos: "before" | "after" } | null>(null);

  const showOnlyHidden = onlyHidden || (compact && deckFilter === "hidden");
  const filterSessionKey = `${showOnlyHidden ? "hidden" : "all"}\0${layout.effectiveScope ?? ""}`;
  const [retainedState, setRetainedState] = useState<{ key: string; ids: ReadonlySet<string> }>({
    key: filterSessionKey,
    ids: EMPTY_RETAINED_IDS,
  });
  if (retainedState.key !== filterSessionKey) {
    setRetainedState({ key: filterSessionKey, ids: EMPTY_RETAINED_IDS });
  }
  const retainedInFilterIds = retainedState.key === filterSessionKey ? retainedState.ids : EMPTY_RETAINED_IDS;

  const recordPromptInteraction = (entryId: string) => {
    onFilterInteraction?.(COMPOSER_SAVED_PROMPTS_REGION);
    if (!showOnlyHidden) return;
    setRetainedState((prev) => {
      const base = prev.key === filterSessionKey ? prev.ids : EMPTY_RETAINED_IDS;
      if (base.has(entryId)) return prev.key === filterSessionKey ? prev : { key: filterSessionKey, ids: base };
      const next = new Set(base);
      next.add(entryId);
      return { key: filterSessionKey, ids: next };
    });
  };

  const handlePrivateVisibilityChange: typeof commitPrivateVisibilityChange = (entry, mode) => {
    recordPromptInteraction(entry.id);
    commitPrivateVisibilityChange(entry, mode);
  };

  const visibleItems = showOnlyHidden
    ? privateResolved.items.filter(
        (entry) =>
          entry.visibility === "hidden" ||
          retainedInFilterIds.has(entry.id) ||
          Boolean(externalRetainedItemIds?.has(entry.id)),
      )
    : privateResolved.items;

  const renderPromptRow = (entry: ResolvedSavedPromptPlacement) => {
    const isLive = entry.source === "live";
    const isDraggable = isLive && canWritePrivate && privateResolved.liveEntryIds.length > 1;
    const isDragging = dragId === entry.id;
    const dropPos = dropTarget?.id === entry.id ? dropTarget.pos : undefined;
    const displayLabel = entry.name ? `/${entry.name}` : t("settings-ui-layout.private_loading_prompt");

    return (
      <div
        key={entry.id}
        role="listitem"
        draggable={isDraggable}
        className="uil-linear-row"
        data-deck-row={entry.id}
        data-private-prompt-row={entry.promptId}
        data-entry-source={entry.source}
        data-dragging={isDragging ? "true" : undefined}
        data-drop-pos={dropPos}
        onDragStart={(e) => {
          if (!isDraggable) return;
          setDragId(entry.id);
          e.dataTransfer.effectAllowed = "move";
          e.dataTransfer.setData("text/plain", entry.id);
        }}
        onDragOver={(e) => {
          if (!isDraggable || !dragId || dragId === entry.id) return;
          e.preventDefault();
          e.dataTransfer.dropEffect = "move";
          const rect = e.currentTarget.getBoundingClientRect();
          const pos: "before" | "after" = e.clientY < rect.top + rect.height / 2 ? "before" : "after";
          setDropTarget((prev) => (prev && prev.id === entry.id && prev.pos === pos ? prev : { id: entry.id, pos }));
        }}
        onDrop={(e) => {
          if (!isDraggable) return;
          e.preventDefault();
          const sourceId = dragId || e.dataTransfer.getData("text/plain");
          if (sourceId && sourceId !== entry.id) {
            handlePrivateMoveItem(sourceId, entry.id, dropPos ?? "before");
          }
          setDragId(null);
          setDropTarget(null);
        }}
        onDragEnd={() => {
          setDragId(null);
          setDropTarget(null);
        }}
      >
        <div className="uil-linear-main">
          <button
            type="button"
            className="uil-drag-handle"
            disabled={!isDraggable}
            aria-label={t("settings-ui-layout.drag_reorder_hint")}
            title={t("settings-ui-layout.drag_reorder_hint")}
            onKeyDown={(e) => {
              if (!isDraggable) return;
              if (e.key === "ArrowUp") {
                e.preventDefault();
                handlePrivateReorder(entry.id, -1);
              } else if (e.key === "ArrowDown") {
                e.preventDefault();
                handlePrivateReorder(entry.id, 1);
              }
            }}
          >
            <Icon name="grip" size={12} />
          </button>
          <span className="uil-linear-icon">
            <Icon name="spark" size={14} stroke={1.85} />
          </span>
          <div className="uil-linear-copy">
            <div className="uil-linear-title-line">
              <span className="uil-linear-name">{displayLabel}</span>
            </div>
            {entry.text && (
              <span className="uil-linear-sub" data-deck-desc={entry.id}>
                {entry.text}
              </span>
            )}
          </div>
        </div>

        <div className="uil-linear-state">
          <div
            className="uil-seg uil-seg-compact"
            data-disabled={!canWritePrivate ? "true" : undefined}
            role="group"
            aria-label={displayLabel}
          >
            {PRIVATE_MODES.map((mode) => (
              <button
                key={mode}
                type="button"
                className="uil-seg-btn"
                disabled={!canWritePrivate}
                data-vis-btn={`${entry.id}:${mode}`}
                aria-pressed={entry.visibility === mode}
                onClick={() => handlePrivateVisibilityChange(entry, mode)}
              >
                {t(`settings-ui-layout.vis_${mode}`)}
              </button>
            ))}
          </div>
        </div>
      </div>
    );
  };

  return (
    <>
      <p className="uil-private-desc">
        {t("settings-ui-layout.private_saved_prompts_desc", { assistant: assistantName })}
      </p>

      {privateReadOnlyReason === "unsupported" && (
        <div className="uil-private-banner" role="status" data-testid="uil-private-readonly-banner" data-reason="unsupported">
          <Icon name="info" size={13} className="shrink-0 text-ink-2" />
          <span>{t("settings-ui-layout.private_readonly_unsupported", { assistant: assistantName })}</span>
        </div>
      )}
      {privateReadOnlyReason === "owner_unavailable" && (
        <div className="uil-private-banner" role="status" data-testid="uil-private-readonly-banner" data-reason="owner_unavailable">
          <Icon name="warning" size={13} className="shrink-0 text-orange" />
          <span>{t("settings-ui-layout.private_readonly_offline", { assistant: assistantName })}</span>
        </div>
      )}
      {privateConflictNotice && (
        <div className="uil-private-banner" role="status" data-testid="uil-private-conflict-banner">
          <Icon name="info" size={13} className="shrink-0 text-accent-ink" />
          <span>{privateConflictNotice}</span>
          <button type="button" className="uil-subtle-btn ml-auto" onClick={dismissPrivateConflict}>
            {t("settings-ui-layout.popover_close")}
          </button>
        </div>
      )}

      <div className="uil-list-section" data-testid="uil-private-saved-prompts-list">
        {visibleItems.length === 0 ? (
          <div className="uil-private-empty" data-testid="uil-private-saved-prompts-empty">
            <span>
              {showOnlyHidden
                ? t("settings-ui-layout.filter_empty")
                : t("settings-ui-layout.private_empty", { assistant: assistantName })}
            </span>
            {!showOnlyHidden && (
              <button
                type="button"
                className="uil-setting-link"
                data-jump-setting="skills"
                onClick={() =>
                  jumpToManagement(SAVED_PROMPTS_MANAGEMENT_LINK, t("settings-ui-layout.slot_composer_saved_prompts"))
                }
              >
                <span>{formatManagementLinkText(SAVED_PROMPTS_MANAGEMENT_LINK, assistantName, false)}</span>
                <Icon name="arrowUpRight" size={11} stroke={2} />
              </button>
            )}
          </div>
        ) : (
          <div className="uil-linear-list" role="list">
            {visibleItems.map(renderPromptRow)}
          </div>
        )}
      </div>
    </>
  );
}
