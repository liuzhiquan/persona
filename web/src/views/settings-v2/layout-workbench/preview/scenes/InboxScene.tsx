// Pure Inbox preview scene (real InboxBar + InboxAtoms + real Button/IconButton/Menu styling; lazy-loaded).
import { useState } from "react";
import { t } from "../../../../../i18n";
import type { BarChoice, BarEntry } from "../../../../../lib/inbox-bar";
import { IconButton, Menu, Pill, cx, useMenu } from "../../../../../ui/atoms";
import { Icon } from "../../../../../ui/icons";
import {
  InboxDetailHeaderShell,
  InboxListRowAtom,
  InboxReplyComposerStrip,
  InboxTagAtom,
} from "../../../../inbox/InboxAtoms";
import { InboxBar } from "../../../../inbox/InboxBar";
import {
  createPickItem,
  makeMenuItems,
  PreviewZone,
  realButtonClass,
  visibleForBar,
  type PreviewSceneCommonProps,
} from "../previewShared";

const SAMPLE_INBOX_ENTRIES: BarEntry[] = [
  { id: "action", count: 2, tone: "needs" },
  { id: "working", count: 3, tone: "neutral" },
  { id: "fyi", count: 5, tone: "neutral" },
  { id: "done", count: 0, tone: null },
  { id: "all", count: 10, tone: null },
];

export function InboxScene({
  formFactor,
  regionsById,
  activeRegionId,
  focusedItemId,
  showHidden,
  onSelectZone,
  onSelectItem,
}: PreviewSceneCommonProps) {
  const [inboxChoice, setInboxChoice] = useState<BarChoice>("action");
  const inboxDetailMoreMenu = useMenu();
  const inboxRegion = regionsById.get("core/inbox.list-toolbar")!;
  const inboxDetailRegion = regionsById.get("core/inbox.detail-toolbar")!;
  const pickItem = createPickItem(onSelectItem);

  const allInboxListVisible = inboxRegion.items.filter((e) => e.visibility !== "hidden" || showHidden);
  const inboxListLimit = inboxRegion.limit !== undefined && inboxRegion.limit > 0 ? inboxRegion.limit : undefined;
  const inboxListProtected = allInboxListVisible.filter((e) => e.item.hostProtected);
  const inboxListOptional = allInboxListVisible.filter((e) => !e.item.hostProtected);
  const inboxListShown = inboxListOptional.slice(0, inboxListLimit ?? inboxListOptional.length);
  inboxListShown.push(...inboxListProtected);
  const inboxListOverflowCount = inboxListLimit !== undefined ? Math.max(0, inboxListOptional.length - inboxListLimit) : 0;

  const inboxDetailHeaderCandidates = inboxDetailRegion.items.filter(
    (e) =>
      !e.item.hostProtected &&
      e.item.id !== "core/inbox.detail-status" &&
      e.item.id !== "core/inbox.reply-quote" &&
      e.item.id !== "core/inbox.handoff-images",
  );
  const inboxDetailSplit = visibleForBar(inboxDetailHeaderCandidates, showHidden, inboxDetailRegion.limit);
  const inboxDetailMoreItems = makeMenuItems(
    "core/inbox.detail-toolbar",
    inboxDetailSplit.overflow,
    onSelectItem,
    inboxDetailMoreMenu.anchor,
  );
  const inboxDetailStatusEntry = inboxDetailRegion.items.find((e) => e.item.id === "core/inbox.detail-status");
  const inboxDetailQuoteEntry = inboxDetailRegion.items.find((e) => e.item.id === "core/inbox.reply-quote");
  const inboxReplyProtected = inboxDetailRegion.items.find((e) => e.item.id === "protected/inbox.reply-delivery");

  const inboxListCard = (
    <div className="flex min-w-0 flex-1 flex-col gap-3">
      <PreviewZone
        regionId="core/inbox.list-toolbar"
        activeRegionId={activeRegionId}
        focusedItemId={focusedItemId}
        onSelectZone={onSelectZone}
        className={cx(inboxRegion.variant === "compact" && "py-0.5")}
      >
        <div className="flex flex-col gap-2">
          <InboxBar
            entries={SAMPLE_INBOX_ENTRIES}
            chosen={inboxChoice}
            onPick={setInboxChoice}
            grouping="source"
            groupable
            onGrouping={() => {}}
            channels
          />
          <div className="flex flex-wrap items-center gap-1.5">
            {inboxListShown.map((entry) => (
              <button
                key={entry.item.id}
                type="button"
                className={realButtonClass(entry.item.hostProtected ? "quiet" : "secondary")}
                data-ui-placement={entry.item.id}
                data-ui-protected={entry.item.hostProtected ? "true" : undefined}
                data-ui-focused={focusedItemId === entry.item.id ? "true" : undefined}
                data-ui-ghost={showHidden && entry.visibility === "hidden" ? "true" : undefined}
                onClick={pickItem("core/inbox.list-toolbar", entry.item.id)}
              >
                <Icon name={entry.item.icon} size={13} />
                <span>{t(entry.item.titleKey)}</span>
              </button>
            ))}
            {inboxListOverflowCount > 0 && <Pill size="sm">+{inboxListOverflowCount}</Pill>}
          </div>
        </div>
      </PreviewZone>

      <div className="uil-real-inbox-list">
        <InboxListRowAtom
          avatar={
            <span className="flex size-7 items-center justify-center rounded-full bg-accent-tint text-submeta font-semibold text-accent-ink">
              M
            </span>
          }
          title={t("settings-ui-layout.sample_inbox_title_1")}
          tag="Mail"
          urgentTag
          summary={t("settings-ui-layout.sample_user_msg")}
          time="09:42"
          unread
          selected
        />
        <InboxListRowAtom
          avatar={
            <span className="flex size-7 items-center justify-center rounded-full bg-field text-submeta font-semibold text-ink-2">
              L
            </span>
          }
          title={t("settings-ui-layout.sample_inbox_title_2")}
          tag="Lark"
          summary={t("settings-ui-layout.sample_selection_text")}
          time="08:15"
        />
      </div>
    </div>
  );

  const inboxDetailCard = (
    <PreviewZone
      regionId="core/inbox.detail-toolbar"
      activeRegionId={activeRegionId}
      focusedItemId={focusedItemId}
      onSelectZone={onSelectZone}
      className="flex min-w-0 flex-1 flex-col gap-3 rounded-card border border-line bg-surface p-3 shadow-card"
    >
      <InboxDetailHeaderShell
        className="px-0 pb-2"
        title={
          <div className="flex min-w-0 items-center gap-2">
            <span className="truncate text-meta font-semibold text-ink">{t("settings-ui-layout.sample_inbox_title_1")}</span>
            <InboxTagAtom urgent>Mail</InboxTagAtom>
          </div>
        }
        actions={
          <div className="ml-auto flex shrink-0 flex-wrap items-center gap-1.5">
            {inboxDetailSplit.exposed.map((entry) => (
              <button
                key={entry.item.id}
                type="button"
                className={realButtonClass("secondary")}
                data-ui-placement={entry.item.id}
                data-ui-focused={focusedItemId === entry.item.id ? "true" : undefined}
                data-ui-ghost={showHidden && entry.visibility === "hidden" ? "true" : undefined}
                onClick={pickItem("core/inbox.detail-toolbar", entry.item.id)}
              >
                <Icon name={entry.item.icon} size={13} />
                <span>{t(entry.item.titleKey)}</span>
              </button>
            ))}
            {inboxDetailMoreItems.length > 0 && (
              <>
                <IconButton
                  icon="more"
                  label={t("settings-ui-layout.item_header_more")}
                  size={24}
                  iconSize={13}
                  active={Boolean(inboxDetailMoreMenu.anchor)}
                  onClick={(e) => {
                    e.stopPropagation();
                    onSelectZone("core/inbox.detail-toolbar", null);
                    inboxDetailMoreMenu.open(e);
                  }}
                />
                {inboxDetailMoreMenu.anchor && (
                  <Menu
                    anchor={inboxDetailMoreMenu.anchor}
                    onClose={inboxDetailMoreMenu.close}
                    align="right"
                    width={196}
                    items={inboxDetailMoreItems}
                  />
                )}
              </>
            )}
          </div>
        }
      />

      <div className="flex flex-wrap items-center justify-between gap-2 text-label text-ink-2">
        <span className="min-w-0 flex-1">{t("settings-ui-layout.sample_assistant_lead")}</span>
        <div className="flex items-center gap-1">
          {inboxDetailStatusEntry && (inboxDetailStatusEntry.visibility !== "hidden" || showHidden) && (
            <button
              type="button"
              className={realButtonClass("quiet")}
              data-ui-placement={inboxDetailStatusEntry.item.id}
              data-ui-focused={focusedItemId === inboxDetailStatusEntry.item.id ? "true" : undefined}
              data-ui-ghost={showHidden && inboxDetailStatusEntry.visibility === "hidden" ? "true" : undefined}
              onClick={pickItem("core/inbox.detail-toolbar", inboxDetailStatusEntry.item.id)}
            >
              <Icon name={inboxDetailStatusEntry.item.icon} size={13} />
              <span>{t(inboxDetailStatusEntry.item.titleKey)}</span>
            </button>
          )}
          {inboxDetailQuoteEntry && (inboxDetailQuoteEntry.visibility !== "hidden" || showHidden) && (
            <button
              type="button"
              className={realButtonClass("quiet")}
              data-ui-placement={inboxDetailQuoteEntry.item.id}
              data-ui-focused={focusedItemId === inboxDetailQuoteEntry.item.id ? "true" : undefined}
              data-ui-ghost={showHidden && inboxDetailQuoteEntry.visibility === "hidden" ? "true" : undefined}
              onClick={pickItem("core/inbox.detail-toolbar", inboxDetailQuoteEntry.item.id)}
            >
              <Icon name={inboxDetailQuoteEntry.item.icon} size={13} />
              <span>{t(inboxDetailQuoteEntry.item.titleKey)}</span>
            </button>
          )}
        </div>
      </div>

      {inboxReplyProtected && (
        <InboxReplyComposerStrip
          placeholder={t("settings-ui-layout.sample_inbox_reply_placeholder")}
          trailing={
            <button
              type="button"
              className={realButtonClass("primary")}
              data-ui-placement={inboxReplyProtected.item.id}
              data-ui-protected="true"
              data-ui-focused={focusedItemId === inboxReplyProtected.item.id ? "true" : undefined}
              onClick={pickItem("core/inbox.detail-toolbar", inboxReplyProtected.item.id)}
            >
              <Icon name={inboxReplyProtected.item.icon} size={13} />
              <span>{t(inboxReplyProtected.item.titleKey)}</span>
            </button>
          }
        />
      )}
    </PreviewZone>
  );

  return (
    <div className="uil-real-inbox-pane" data-testid="uil-preview-inbox">
      {formFactor === "regular" ? (
        <div className="grid min-h-0 flex-1 grid-cols-2 gap-3">
          {inboxListCard}
          {inboxDetailCard}
        </div>
      ) : activeRegionId === "core/inbox.detail-toolbar" ? (
        inboxDetailCard
      ) : (
        inboxListCard
      )}
    </div>
  );
}
