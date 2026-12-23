// Pure Web & Document Preview scene (`core/web-and-document-preview.toolbar`; lazy-loaded).
// Composes real PanelHeaderTitle, DocSummaryCardAtom, CollabBubbleAtom, IconButton, and Menu with zero network side effects.
import { t } from "../../../../../i18n";
import { IconButton, Menu, cx, useMenu } from "../../../../../ui/atoms";
import { Icon } from "../../../../../ui/icons";
import { DocSummaryCardAtom, LinkPanelTitleAtom } from "../../../../link/LinkPanelAtoms";
import { CollabBubbleAtom } from "../../../../messages/MessagesAtoms";
import {
  createPickItem,
  makeMenuItems,
  PreviewZone,
  visibleForBar,
  type PreviewSceneCommonProps,
} from "../previewShared";

const REGION_ID = "core/web-and-document-preview.toolbar";

export function WebDocumentPreviewScene({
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

  const split = visibleForBar(region.items, showHidden, region.limit);
  const moreItems = makeMenuItems(REGION_ID, split.overflow, onSelectItem, moreMenu.anchor);
  const isCompact = formFactor === "compact";

  return (
    <div
      className="flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-page text-ink"
      data-testid="uil-preview-web-preview"
      data-compact={isCompact ? "true" : undefined}
    >
      <div className="flex min-h-0 flex-1 overflow-hidden">
        {!isCompact && (
          <aside className="flex w-72 shrink-0 flex-col gap-3 border-r border-line bg-inset p-4" aria-hidden="true">
            <span className="text-submeta font-semibold text-ink-2">
              {t("settings-ui-layout.sample_web_preview_chat_link")}
            </span>
            <CollabBubbleAtom text={t("settings-ui-layout.sample_user_msg")} />
            <div className="flex items-center gap-2.5 rounded-card border border-line bg-surface px-3 py-2.5 shadow-card">
              <span className="flex size-7 shrink-0 items-center justify-center rounded-[8px] bg-field text-ink-2">
                <Icon name="read" size={14} />
              </span>
              <div className="min-w-0 flex-1">
                <div className="truncate text-label font-semibold text-ink">
                  {t("settings-ui-layout.sample_web_preview_doc_title")}
                </div>
                <div className="truncate text-submeta text-ink-3">
                  {t("settings-ui-layout.sample_web_preview_doc_subtitle")}
                </div>
              </div>
            </div>
          </aside>
        )}

        <div className="flex min-h-0 min-w-0 flex-1 flex-col bg-page">
          <PreviewZone
            regionId={REGION_ID}
            activeRegionId={activeRegionId}
            focusedItemId={focusedItemId}
            onSelectZone={onSelectZone}
            className="flex h-full min-h-0 min-w-0 flex-1 flex-col"
          >
            <header className={cx("flex shrink-0 items-center gap-2 border-b border-line px-3", isCompact ? "h-12" : "h-14")}>
              <span className="flex size-7 shrink-0 items-center justify-center rounded-[8px] bg-field text-ink-2">
                <Icon name="read" size={14} />
              </span>
              <LinkPanelTitleAtom
                title={t("settings-ui-layout.sample_web_preview_doc_title")}
                subtitle={t("settings-ui-layout.sample_web_preview_doc_subtitle")}
              />

              <div className="inline-flex shrink-0 items-center gap-1" data-testid="uil-web-preview-toolbar-actions">
                {split.exposed.map((entry) => (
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
                        width={200}
                        items={moreItems}
                      />
                    )}
                  </>
                )}
              </div>
            </header>

            <div className={cx("min-h-0 flex-1 overflow-y-auto", isCompact ? "p-3.5" : "px-6 py-5")}>
              <article className="mx-auto flex max-w-[600px] flex-col gap-3">
                <h1 className="m-0 text-xl leading-snug font-semibold text-ink">
                  {t("settings-ui-layout.sample_web_preview_doc_title")}
                </h1>
                <div className="text-submeta text-ink-3">{t("settings-ui-layout.sample_web_preview_doc_meta")}</div>

                <DocSummaryCardAtom
                  className="mt-0"
                  title={t("settings-ui-layout.sample_web_preview_summary_title")}
                >
                  <p className="mt-1.5 mb-0 text-tree-row leading-relaxed text-ink-2">
                    {t("settings-ui-layout.sample_web_preview_summary_body")}
                  </p>
                </DocSummaryCardAtom>

                <h2 className="mt-1 mb-0 text-meta font-semibold text-ink">
                  {t("settings-ui-layout.sample_web_preview_section_heading")}
                </h2>
                <p className="m-0 text-label leading-relaxed text-ink-2">
                  {t("settings-ui-layout.sample_web_preview_section_body")}
                </p>
              </article>
            </div>
          </PreviewZone>
        </div>
      </div>
    </div>
  );
}
