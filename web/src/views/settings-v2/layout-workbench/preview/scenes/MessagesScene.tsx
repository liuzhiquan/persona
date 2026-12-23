// Pure Messages workspace preview scene (`core/messages.workspace-toolbar`; lazy-loaded).
// Composes real presentational Messages & CollabThread atoms with zero network side effects.
import { t } from "../../../../../i18n";
import { IconButton, Menu, Pill, cx, useMenu } from "../../../../../ui/atoms";
import { Icon } from "../../../../../ui/icons";
import {
  COLLAB_QUARANTINE_BTN_CLASS,
  COLLAB_QUARANTINE_TRAY_CLASS,
  CollabBubbleAtom,
  CollabMentionChipFace,
  CollabQuarantineLabelAtom,
  MESSAGES_HEADER_CLASS,
  MessagesConversationRowAtom,
  collabMentionChipClass,
} from "../../../../messages/MessagesAtoms";
import {
  createPickItem,
  makeMenuItems,
  PreviewZone,
  visibleForBar,
  type PreviewSceneCommonProps,
} from "../previewShared";

const REGION_ID = "core/messages.workspace-toolbar";
const HEADER_IDS = new Set([
  "core/messages.pin",
  "core/messages.refresh",
  "core/messages.new-collaboration",
  "core/messages.settings",
]);
const COLLAB_MENTIONS_ID = "core/messages.collaboration-mentions";
const COLLAB_QUARANTINE_ID = "core/messages.collaboration-quarantine";

export function MessagesScene({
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

  // Split according to authoritative projection (order, pinned, more, limit, hidden X-Ray).
  const fullSplit = visibleForBar(region.items, showHidden, region.limit);
  const exposedHeader = fullSplit.exposed.filter((entry) => HEADER_IDS.has(entry.item.id));
  const moreItems = makeMenuItems(REGION_ID, fullSplit.overflow, onSelectItem, moreMenu.anchor);

  const mentionsEntry = fullSplit.exposed.find((e) => e.item.id === COLLAB_MENTIONS_ID);
  const quarantineEntry = fullSplit.exposed.find((e) => e.item.id === COLLAB_QUARANTINE_ID);

  const isCompact = formFactor === "compact";

  return (
    <div
      className="flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-page text-ink"
      data-testid="uil-preview-messages"
      data-compact={isCompact ? "true" : undefined}
    >
      <PreviewZone
        regionId={REGION_ID}
        activeRegionId={activeRegionId}
        focusedItemId={focusedItemId}
        onSelectZone={onSelectZone}
        className="flex h-full min-h-0 min-w-0 flex-1 flex-col"
      >
        <header className={cx(MESSAGES_HEADER_CLASS, isCompact && "h-12 px-3")}>
          <span className="flex size-7 shrink-0 items-center justify-center rounded-control bg-field text-accent-ink">
            <Icon name="chat" size={14} />
          </span>
          <h3 className="m-0 min-w-0 flex-1 truncate text-card-title font-semibold text-ink">
            {t("settings-ui-layout.scene_messages")}
          </h3>

          <div className="inline-flex shrink-0 items-center gap-1" data-testid="uil-messages-header-actions">
            {exposedHeader.map((entry) => (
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

        <div className="flex min-h-0 flex-1 overflow-hidden">
          {!isCompact && (
            <aside className="flex w-64 shrink-0 flex-col gap-0.5 overflow-y-auto border-r border-line bg-surface p-2">
              <MessagesConversationRowAtom
                avatar={
                  <span className="flex size-9 shrink-0 items-center justify-center rounded-full bg-field text-accent-ink">
                    <Icon name="users" size={14} />
                  </span>
                }
                name={t("settings-ui-layout.sample_messages_collab_group")}
                time="09:42"
                preview={t("settings-ui-layout.sample_messages_collab_preview")}
                unreadCount={2}
                selected
              />
              <MessagesConversationRowAtom
                avatar={
                  <span className="flex size-9 shrink-0 items-center justify-center rounded-full bg-field text-accent-ink">
                    <Icon name="spark" size={14} />
                  </span>
                }
                name={t("settings-ui-layout.sample_messages_assistant_dm")}
                time="08:30"
                preview={t("settings-ui-layout.sample_messages_assistant_preview")}
              />
            </aside>
          )}

          <div className="flex min-h-0 min-w-0 flex-1 flex-col bg-page">
            <div className="flex shrink-0 items-center justify-between gap-2 border-b border-line bg-surface px-4 py-2.5">
              <span className="truncate text-meta font-semibold text-ink">
                {t("settings-ui-layout.sample_messages_collab_group")}
              </span>
              <Pill size="sm">3</Pill>
            </div>

            <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-4 py-3.5">
              <CollabBubbleAtom
                senderName={t("settings-ui-layout.sample_messages_assistant_dm")}
                time="09:38"
                text={t("settings-ui-layout.sample_messages_thread_msg_1")}
              />
              <CollabBubbleAtom
                mine
                text={t("settings-ui-layout.sample_messages_thread_msg_2")}
              />

              {quarantineEntry && (
                <button
                  type="button"
                  className={cx(COLLAB_QUARANTINE_TRAY_CLASS, COLLAB_QUARANTINE_BTN_CLASS)}
                  data-ui-placement={quarantineEntry.item.id}
                  data-ui-focused={focusedItemId === quarantineEntry.item.id ? "true" : undefined}
                  data-ui-ghost={showHidden && quarantineEntry.visibility === "hidden" ? "true" : undefined}
                  onClick={pickItem(REGION_ID, quarantineEntry.item.id)}
                >
                  <CollabQuarantineLabelAtom label={t("settings-ui-layout.sample_messages_quarantine_label")} />
                </button>
              )}
            </div>

            <div className="flex shrink-0 flex-col gap-2 border-t border-line bg-surface px-4 py-2.5">
              {mentionsEntry && (
                <button
                  type="button"
                  className="inline-flex w-fit flex-wrap items-center gap-1.5 border-0 bg-transparent p-0.5 text-left"
                  data-ui-placement={mentionsEntry.item.id}
                  data-ui-focused={focusedItemId === mentionsEntry.item.id ? "true" : undefined}
                  data-ui-ghost={showHidden && mentionsEntry.visibility === "hidden" ? "true" : undefined}
                  onClick={pickItem(REGION_ID, mentionsEntry.item.id)}
                >
                  <span className={collabMentionChipClass(true)}>
                    <CollabMentionChipFace name={t(mentionsEntry.item.titleKey)} handle="collab" current />
                  </span>
                  <span className={collabMentionChipClass(false)}>
                    <CollabMentionChipFace name="Persona" handle="Persona" />
                  </span>
                </button>
              )}

              <div className="flex items-center justify-between gap-2 rounded-control bg-field px-3 py-2 text-tree-row text-ink-3">
                <span className="truncate">{t("settings-ui-layout.sample_messages_reply_placeholder")}</span>
                <Icon name="send" size={13} className="shrink-0" />
              </div>
            </div>
          </div>
        </div>
      </PreviewZone>
    </div>
  );
}
