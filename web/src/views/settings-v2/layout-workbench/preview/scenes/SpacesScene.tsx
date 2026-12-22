// Pure Spaces preview scene (`core/projects.spaces-actions`; lazy-loaded).
// Composes real presentational Space atoms (SpaceHeroAtom, SpaceNotesSectionAtom, SpaceLinkedRowAtom)
// + real SectionTitle, Button/IconButton/Menu styling with zero network side effects.
import { t } from "../../../../../i18n";
import { IconButton, Menu, cx, useMenu } from "../../../../../ui/atoms";
import { Icon } from "../../../../../ui/icons";
import { SectionTitle } from "../../../../assistant/parts";
import {
  SPACE_HEADER_CLASS,
  SPACE_NOTES_CARD_CLASS,
  SpaceHeroAtom,
  SpaceLinkedRowAtom,
} from "../../../../spaces/SpaceAtoms";
import {
  createPickItem,
  makeMenuItems,
  PreviewZone,
  realButtonClass,
  visibleForBar,
  type PreviewSceneCommonProps,
} from "../previewShared";

const REGION_ID = "core/projects.spaces-actions";
const HEADER_IDS = new Set([
  "core/projects.space-history",
  "core/projects.space-new-chat",
  "core/projects.space-refresh",
  "core/projects.space-pin",
  "core/projects.space-mute",
  "core/projects.space-archive",
]);
const TODO_IDS = new Set([
  "core/projects.space-link-todo",
  "core/projects.space-unlink-todo",
]);
const EDIT_README_ID = "core/projects.space-edit-readme";

export function SpacesScene({
  formFactor,
  regionsById,
  activeRegionId,
  focusedItemId,
  showHidden,
  onSelectZone,
  onSelectItem,
}: PreviewSceneCommonProps) {
  const moreMenu = useMenu();
  const region = regionsById.get(REGION_ID)!;
  const pickItem = createPickItem(onSelectItem);

  const fullSplit = visibleForBar(region.items, showHidden, region.limit);
  const headerExposed = fullSplit.exposed.filter((e) => HEADER_IDS.has(e.item.id));
  const todoExposed = fullSplit.exposed.filter((e) => TODO_IDS.has(e.item.id));
  const editReadmeEntry = fullSplit.exposed.find((e) => e.item.id === EDIT_README_ID);
  const moreItems = makeMenuItems(REGION_ID, fullSplit.overflow, onSelectItem, moreMenu.anchor).map((item) =>
    item.key === "core/projects.space-archive" ? { ...item, danger: true } : item,
  );

  const isCompact = formFactor === "compact";

  return (
    <div
      className="flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-page text-ink"
      data-testid="uil-preview-spaces"
      data-compact={isCompact ? "true" : undefined}
    >
      <PreviewZone
        regionId={REGION_ID}
        activeRegionId={activeRegionId}
        focusedItemId={focusedItemId}
        onSelectZone={onSelectZone}
        className="flex h-full min-h-0 min-w-0 flex-1 flex-col"
      >
        <header className={cx(SPACE_HEADER_CLASS, isCompact && "h-12 px-3")}>
          <span className="flex size-7 shrink-0 items-center justify-center rounded-control bg-field text-accent-ink">
            <Icon name="layers" size={14} />
          </span>
          <h3 className="m-0 min-w-0 flex-1 truncate text-card-title font-semibold text-ink">
            {t("settings-ui-layout.sample_spaces_title")}
          </h3>

          <div className="inline-flex shrink-0 items-center gap-1" data-testid="uil-spaces-header-actions">
            {headerExposed.map((entry) => (
              <div
                key={entry.item.id}
                className="inline-flex items-center justify-center"
                data-ui-placement={entry.item.id}
                data-ui-focused={focusedItemId === entry.item.id ? "true" : undefined}
                data-ui-ghost={showHidden && entry.visibility === "hidden" ? "true" : undefined}
                onClick={pickItem(REGION_ID, entry.item.id)}
              >
                <IconButton
                  icon={entry.item.icon}
                  label={t(entry.item.titleKey)}
                  size={28}
                  iconSize={14}
                  onClick={() => {}}
                />
              </div>
            ))}
            {moreItems.length > 0 && (
              <>
                <IconButton
                  icon="more"
                  label={t("settings-ui-layout.item_header_more")}
                  size={28}
                  iconSize={14}
                  active={Boolean(moreMenu.anchor)}
                  onClick={(e) => {
                    e.stopPropagation();
                    onSelectZone(REGION_ID, null);
                    moreMenu.open(e);
                  }}
                />
                {moreMenu.anchor && (
                  <Menu
                    anchor={moreMenu.anchor}
                    onClose={moreMenu.close}
                    align="right"
                    width={212}
                    items={moreItems}
                  />
                )}
              </>
            )}
          </div>
        </header>

        <div className={cx("min-h-0 flex-1 overflow-y-auto", isCompact ? "p-3" : "px-5 py-4")}>
          <div className="mx-auto flex max-w-[760px] flex-col gap-4">
            <SpaceHeroAtom
              icon="layers"
              title={t("settings-ui-layout.sample_spaces_title")}
              description={t("settings-ui-layout.sample_spaces_desc")}
              compact
            />

            <div className="flex items-center justify-between gap-2 rounded-card border border-line bg-surface px-3.5 py-2.5 text-label text-ink-3 shadow-card">
              <span className="truncate">{t("settings-ui-layout.sample_spaces_ask_placeholder")}</span>
              <Icon name="send" size={13} className="shrink-0" />
            </div>

            <section>
              <SectionTitle
                center
                right={
                  todoExposed.length > 0 ? (
                    <div className="flex flex-wrap items-center gap-1">
                      {todoExposed.map((entry) => (
                        <button
                          key={entry.item.id}
                          type="button"
                          className={realButtonClass("quiet")}
                          data-ui-placement={entry.item.id}
                          data-ui-focused={focusedItemId === entry.item.id ? "true" : undefined}
                          data-ui-ghost={showHidden && entry.visibility === "hidden" ? "true" : undefined}
                          onClick={pickItem(REGION_ID, entry.item.id)}
                        >
                          <Icon name={entry.item.icon} size={13} />
                          <span>{t(entry.item.titleKey)}</span>
                        </button>
                      ))}
                    </div>
                  ) : undefined
                }
              >
                {t("settings-ui-layout.sample_spaces_linked_tasks")}
              </SectionTitle>

              <div className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card">
                <SpaceLinkedRowAtom title={t("settings-ui-layout.sample_spaces_task_1")} />
                <SpaceLinkedRowAtom title={t("settings-ui-layout.sample_spaces_task_2")} />
              </div>
            </section>

            <section>
              <div className="mb-1.5 flex items-center gap-2 px-1">
                <h2 className="flex-1 text-label font-medium text-ink-3">
                  {t("settings-ui-layout.sample_spaces_readme_title")}
                </h2>
                {editReadmeEntry && (
                  <button
                    type="button"
                    className={realButtonClass("quiet")}
                    data-ui-placement={editReadmeEntry.item.id}
                    data-ui-focused={focusedItemId === editReadmeEntry.item.id ? "true" : undefined}
                    data-ui-ghost={showHidden && editReadmeEntry.visibility === "hidden" ? "true" : undefined}
                    onClick={pickItem(REGION_ID, editReadmeEntry.item.id)}
                  >
                    <Icon name={editReadmeEntry.item.icon} size={13} />
                    <span>{t(editReadmeEntry.item.titleKey)}</span>
                  </button>
                )}
              </div>
              <div className={SPACE_NOTES_CARD_CLASS}>
                <p className="m-0 text-meta leading-relaxed text-ink-2">
                  {t("settings-ui-layout.sample_spaces_readme_body")}
                </p>
              </div>
            </section>
          </div>
        </div>
      </PreviewZone>
    </div>
  );
}
