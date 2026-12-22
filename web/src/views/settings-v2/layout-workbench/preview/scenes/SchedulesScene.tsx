// Pure Schedules & Automation preview scene (`core/schedules.automation-toolbar`; lazy-loaded).
// Composes real presentational Routines & assistant/parts atoms (RoutineRowAtom, UpcomingRunRowAtom, SectionTitle,
// IconTile, SwitchFaceAtom) + real Button/IconButton/Menu styling with zero network side effects.
import { t } from "../../../../../i18n";
import { IconButton, Menu, cx, useMenu } from "../../../../../ui/atoms";
import { Icon } from "../../../../../ui/icons";
import { IconTile, SectionTitle } from "../../../../assistant/parts";
import {
  ROUTINES_HEADER_CLASS,
  RoutineRowAtom,
  UpcomingRunRowAtom,
} from "../../../../assistant/RoutinesAtoms";
import {
  createPickItem,
  makeMenuItems,
  PreviewZone,
  realButtonClass,
  visibleForBar,
  type PreviewSceneCommonProps,
} from "../previewShared";

const REGION_ID = "core/schedules.automation-toolbar";
const NEW_ROUTINE_ID = "core/schedules.new-routine";
const ROUTINE_ROW_IDS = new Set([
  "core/schedules.run-routine",
  "core/schedules.skip-next",
  "core/schedules.edit-routine",
  "core/schedules.delete-routine",
]);
const WATCH_BAR_IDS = new Set([
  "core/schedules.filter-sources",
  "core/schedules.refresh-subscriptions",
  "core/schedules.usage-task-outcomes",
]);
const REMOVE_WATCH_ID = "core/schedules.remove-watch";

export function SchedulesScene({
  formFactor,
  regionsById,
  activeRegionId,
  focusedItemId,
  showHidden,
  onSelectZone,
  onSelectItem,
}: PreviewSceneCommonProps) {
  const headerMoreMenu = useMenu();
  const rowMoreMenu = useMenu();
  const region = regionsById.get(REGION_ID)!;
  const pickItem = createPickItem(onSelectItem);

  const fullSplit = visibleForBar(region.items, showHidden, region.limit);
  const exposedIds = new Set(fullSplit.exposed.map((e) => e.item.id));

  const newRoutineEntry = fullSplit.exposed.find((e) => e.item.id === NEW_ROUTINE_ID);
  const routineRowExposed = fullSplit.exposed.filter((e) => ROUTINE_ROW_IDS.has(e.item.id));
  const routineRowOverflow = fullSplit.overflow.filter((e) => ROUTINE_ROW_IDS.has(e.item.id));
  const headerOverflow = fullSplit.overflow.filter((e) => !ROUTINE_ROW_IDS.has(e.item.id));
  const watchBarExposed = fullSplit.exposed.filter((e) => WATCH_BAR_IDS.has(e.item.id));
  const removeWatchEntry = exposedIds.has(REMOVE_WATCH_ID)
    ? fullSplit.exposed.find((e) => e.item.id === REMOVE_WATCH_ID)
    : undefined;

  const headerMoreItems = makeMenuItems(REGION_ID, headerOverflow, onSelectItem, headerMoreMenu.anchor);
  const rowMoreItems = makeMenuItems(REGION_ID, routineRowOverflow, onSelectItem, rowMoreMenu.anchor).map((item) =>
    item.key === "core/schedules.delete-routine" ? { ...item, danger: true } : item,
  );

  const isCompact = formFactor === "compact";

  return (
    <div
      className="flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-page text-ink"
      data-testid="uil-preview-schedules"
      data-compact={isCompact ? "true" : undefined}
    >
      <PreviewZone
        regionId={REGION_ID}
        activeRegionId={activeRegionId}
        focusedItemId={focusedItemId}
        onSelectZone={onSelectZone}
        className="flex h-full min-h-0 min-w-0 flex-1 flex-col"
      >
        <header className={cx(ROUTINES_HEADER_CLASS, isCompact && "h-12 px-3")}>
          <span className="flex size-7 shrink-0 items-center justify-center rounded-control bg-field text-accent-ink">
            <Icon name="clock" size={14} />
          </span>
          <h3 className="m-0 min-w-0 flex-1 truncate text-card-title font-semibold text-ink">
            {t("settings-ui-layout.scene_schedules")}
          </h3>

          <div className="inline-flex shrink-0 items-center gap-1.5">
            {newRoutineEntry && (
              <button
                type="button"
                className={realButtonClass("primary")}
                data-ui-placement={newRoutineEntry.item.id}
                data-ui-focused={focusedItemId === newRoutineEntry.item.id ? "true" : undefined}
                data-ui-ghost={showHidden && newRoutineEntry.visibility === "hidden" ? "true" : undefined}
                onClick={pickItem(REGION_ID, newRoutineEntry.item.id)}
              >
                <Icon name={newRoutineEntry.item.icon} size={13} />
                <span>{t(newRoutineEntry.item.titleKey)}</span>
              </button>
            )}
            {headerMoreItems.length > 0 && (
              <>
                <IconButton
                  icon="more"
                  label={t("settings-ui-layout.item_header_more")}
                  size={28}
                  iconSize={14}
                  active={Boolean(headerMoreMenu.anchor)}
                  onClick={(e) => {
                    e.stopPropagation();
                    onSelectZone(REGION_ID, null);
                    headerMoreMenu.open(e);
                  }}
                />
                {headerMoreMenu.anchor && (
                  <Menu
                    anchor={headerMoreMenu.anchor}
                    onClose={headerMoreMenu.close}
                    align="right"
                    width={212}
                    items={headerMoreItems}
                  />
                )}
              </>
            )}
          </div>
        </header>

        <div className={cx("min-h-0 flex-1 overflow-y-auto", isCompact ? "p-3" : "px-5 py-4")}>
          <div className={cx("grid items-start gap-4", isCompact ? "grid-cols-1" : "grid-cols-3")}>
            <div className={cx("flex min-w-0 flex-col gap-4", !isCompact && "col-span-2")}>
              <section>
                <SectionTitle right={<span className="text-submeta text-ink-3 tabular-nums">2</span>}>
                  {t("settings-ui-layout.sample_schedules_section_routines")}
                </SectionTitle>
                <div className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card">
                  <RoutineRowAtom
                    icon="sun"
                    title={t("settings-ui-layout.sample_schedules_routine_1")}
                    rule={t("settings-ui-layout.sample_schedules_routine_1_rule")}
                    actions={
                      <>
                        {routineRowExposed.map((entry) => (
                          <button
                            key={entry.item.id}
                            type="button"
                            className={realButtonClass(entry.item.id === "core/schedules.delete-routine" ? "danger" : "quiet")}
                            data-ui-placement={entry.item.id}
                            data-ui-focused={focusedItemId === entry.item.id ? "true" : undefined}
                            data-ui-ghost={showHidden && entry.visibility === "hidden" ? "true" : undefined}
                            onClick={pickItem(REGION_ID, entry.item.id)}
                          >
                            <Icon name={entry.item.icon} size={13} />
                            <span>{t(entry.item.titleKey)}</span>
                          </button>
                        ))}
                        {rowMoreItems.length > 0 && (
                          <>
                            <IconButton
                              icon="more"
                              label={t("settings-ui-layout.item_header_more")}
                              size={26}
                              iconSize={13}
                              active={Boolean(rowMoreMenu.anchor)}
                              onClick={(e) => {
                                e.stopPropagation();
                                onSelectZone(REGION_ID, null);
                                rowMoreMenu.open(e);
                              }}
                            />
                            {rowMoreMenu.anchor && (
                              <Menu
                                anchor={rowMoreMenu.anchor}
                                onClose={rowMoreMenu.close}
                                align="right"
                                width={196}
                                items={rowMoreItems}
                              />
                            )}
                          </>
                        )}
                      </>
                    }
                  />

                  <RoutineRowAtom
                    icon="read"
                    title={t("settings-ui-layout.sample_schedules_routine_2")}
                    rule={t("settings-ui-layout.sample_schedules_routine_2_rule")}
                  />
                </div>
              </section>

              <section>
                <SectionTitle
                  center
                  right={
                    watchBarExposed.length > 0 ? (
                      <div className="flex flex-wrap items-center gap-1">
                        {watchBarExposed.map((entry) => (
                          <button
                            key={entry.item.id}
                            type="button"
                            className={realButtonClass("secondary")}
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
                  {t("settings-ui-layout.sample_schedules_section_watches")}
                </SectionTitle>

                <div className="overflow-hidden rounded-card bg-surface shadow-card">
                  <div className="flex items-center gap-3 px-4 py-3">
                    <IconTile icon="eye" tone="accent" />
                    <div className="min-w-0 flex-1">
                      <div className="truncate text-meta font-medium text-ink">
                        {t("settings-ui-layout.sample_schedules_watch_1")}
                      </div>
                      <div className="truncate text-submeta text-ink-3">
                        {t("settings-ui-layout.sample_schedules_watch_1_meta")}
                      </div>
                    </div>
                    {removeWatchEntry && (
                      <button
                        type="button"
                        className={realButtonClass("quiet")}
                        data-ui-placement={removeWatchEntry.item.id}
                        data-ui-focused={focusedItemId === removeWatchEntry.item.id ? "true" : undefined}
                        data-ui-ghost={showHidden && removeWatchEntry.visibility === "hidden" ? "true" : undefined}
                        onClick={pickItem(REGION_ID, removeWatchEntry.item.id)}
                      >
                        <Icon name={removeWatchEntry.item.icon} size={13} />
                        <span>{t(removeWatchEntry.item.titleKey)}</span>
                      </button>
                    )}
                  </div>
                </div>
              </section>
            </div>

            {!isCompact && (
              <aside className="flex min-w-0 flex-col gap-4">
                <section>
                  <SectionTitle>{t("settings-ui-layout.sample_schedules_section_upcoming")}</SectionTitle>
                  <div className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card">
                    <UpcomingRunRowAtom
                      time="08:30"
                      title={t("settings-ui-layout.sample_schedules_routine_1")}
                      detail={t("settings-ui-layout.sample_schedules_routine_1_rule")}
                    />
                  </div>
                </section>

                <section>
                  <SectionTitle>{t("settings-ui-layout.sample_schedules_section_runs")}</SectionTitle>
                  <div className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card">
                    <div className="flex items-center gap-2.5 px-3.5 py-2.5">
                      <span className="size-2 shrink-0 rounded-full bg-green" aria-hidden="true" />
                      <div className="min-w-0 flex-1">
                        <div className="truncate text-meta font-medium text-ink">
                          {t("settings-ui-layout.sample_schedules_routine_1")}
                        </div>
                        <div className="truncate text-submeta text-ink-3">
                          {t("settings-ui-layout.sample_schedules_run_ok")}
                        </div>
                      </div>
                    </div>
                  </div>
                </section>
              </aside>
            )}
          </div>
        </div>
      </PreviewZone>
    </div>
  );
}
