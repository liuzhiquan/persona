// Pure Tasks preview scene (`core/tasks.board-toolbar` + `core/tasks.detail-toolbar`; lazy-loaded).
// Composes real presentational Tasks atoms shared with TasksBasicPage and TaskDetailView.
import "../../../../tasks/tasks-core.css";
import { t } from "../../../../../i18n";
import { IconButton, Menu, Pill, useMenu } from "../../../../../ui/atoms";
import { Icon } from "../../../../../ui/icons";
import {
  TASKS_FILTER_TRACK_CLASS,
  TaskDetailBarShell,
  TaskListRowContent,
  TasksFilterOptionFace,
  tasksFilterOptionClass,
} from "../../../../tasks/TasksAtoms";
import {
  createPickItem,
  makeMenuItems,
  PreviewZone,
  realButtonClass,
  visibleForBar,
  type PreviewSceneCommonProps,
} from "../previewShared";

export function TasksScene({
  formFactor,
  regionsById,
  activeRegionId,
  focusedItemId,
  showHidden,
  onSelectZone,
  onSelectItem,
}: PreviewSceneCommonProps) {
  const tasksDetailMoreMenu = useMenu();
  const tasksBoardRegion = regionsById.get("core/tasks.board-toolbar")!;
  const tasksDetailRegion = regionsById.get("core/tasks.detail-toolbar")!;
  const pickItem = createPickItem(onSelectItem);

  const allBoardVisible = tasksBoardRegion.items.filter(
    (e) => e.visibility !== "hidden" || showHidden,
  );
  const boardLimit = tasksBoardRegion.limit !== undefined && tasksBoardRegion.limit > 0
    ? tasksBoardRegion.limit
    : undefined;
  const boardVisible = allBoardVisible.slice(0, boardLimit ?? allBoardVisible.length);
  const boardOverflowCount = boardLimit !== undefined ? Math.max(0, allBoardVisible.length - boardLimit) : 0;

  const tasksDetailHeaderCandidates = tasksDetailRegion.items.filter(
    (e) =>
      !e.item.hostProtected &&
      e.item.id !== "core/tasks.open-deliverables" &&
      e.item.id !== "core/tasks.watch-info",
  );
  const tasksDetailSplit = visibleForBar(tasksDetailHeaderCandidates, showHidden, tasksDetailRegion.limit);
  const tasksDetailMoreItems = makeMenuItems(
    "core/tasks.detail-toolbar",
    tasksDetailSplit.overflow,
    onSelectItem,
    tasksDetailMoreMenu.anchor,
  );
  const tasksDeliverablesEntry = tasksDetailRegion.items.find((e) => e.item.id === "core/tasks.open-deliverables");
  const tasksWatchInfoEntry = tasksDetailRegion.items.find((e) => e.item.id === "core/tasks.watch-info");
  const tasksDoneProtected = tasksDetailRegion.items.find((e) => e.item.id === "protected/tasks.toggle-done");

  const tasksBoardCard = (
    <div className="flex min-w-0 flex-1 flex-col gap-3">
      <PreviewZone
        regionId="core/tasks.board-toolbar"
        activeRegionId={activeRegionId}
        focusedItemId={focusedItemId}
        onSelectZone={onSelectZone}
        className="flex flex-col gap-2.5 rounded-card border border-line bg-surface p-3 shadow-card"
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-card-title font-semibold text-ink">{t("settings-ui-layout.scene_tasks")}</span>
          <div className="flex flex-wrap items-center gap-1.5">
            {boardVisible.map((entry) => (
              <button
                key={entry.item.id}
                type="button"
                className={realButtonClass("secondary")}
                data-ui-placement={entry.item.id}
                data-ui-focused={focusedItemId === entry.item.id ? "true" : undefined}
                data-ui-ghost={showHidden && entry.visibility === "hidden" ? "true" : undefined}
                onClick={pickItem("core/tasks.board-toolbar", entry.item.id)}
              >
                <Icon name={entry.item.icon} size={13} />
                <span>{t(entry.item.titleKey)}</span>
              </button>
            ))}
            {boardOverflowCount > 0 && <Pill size="sm">+{boardOverflowCount}</Pill>}
          </div>
        </div>

        <div className={TASKS_FILTER_TRACK_CLASS} aria-hidden="true">
          <span className={`${tasksFilterOptionClass(true)} bg-surface shadow-btn`}>
            <TasksFilterOptionFace label={t("tasks-core.filter_active")} count={3} selected />
          </span>
          <span className={tasksFilterOptionClass(false)}>
            <TasksFilterOptionFace label={t("tasks-core.filter_needs_you")} count={1} selected={false} highlight />
          </span>
          <span className={tasksFilterOptionClass(false)}>
            <TasksFilterOptionFace label={t("tasks-core.filter_done")} count={8} selected={false} />
          </span>
        </div>
      </PreviewZone>

      <div className="rounded-card border border-line bg-surface p-1.5 shadow-card">
        <div className="tasks-core-row" data-selected="true">
          <TaskListRowContent
            title={t("settings-ui-layout.sample_header_title")}
            timeText="2m"
            statusText={t("tasks-core.filter_active")}
            statusTone="accent"
            waitText={t("settings-ui-layout.sample_assistant_bullet_1")}
          />
        </div>
      </div>
    </div>
  );

  const tasksDetailCard = (
    <PreviewZone
      regionId="core/tasks.detail-toolbar"
      activeRegionId={activeRegionId}
      focusedItemId={focusedItemId}
      onSelectZone={onSelectZone}
      className="flex min-w-0 flex-1 flex-col gap-3 rounded-card border border-line bg-surface p-3 shadow-card"
    >
      <TaskDetailBarShell
        className="border-b border-line pb-2"
        leading={
          <span className="truncate text-meta font-semibold text-ink">{t("settings-ui-layout.sample_header_title")}</span>
        }
        actions={
          <>
            {tasksDoneProtected && (
              <button
                type="button"
                className={realButtonClass("secondary")}
                data-ui-placement={tasksDoneProtected.item.id}
                data-ui-protected="true"
                data-ui-focused={focusedItemId === tasksDoneProtected.item.id ? "true" : undefined}
                onClick={pickItem("core/tasks.detail-toolbar", tasksDoneProtected.item.id)}
              >
                <Icon name={tasksDoneProtected.item.icon} size={13} />
                <span>{t(tasksDoneProtected.item.titleKey)}</span>
              </button>
            )}
            {tasksDetailSplit.exposed.map((entry) => {
              const tone = entry.item.id === "core/tasks.delete"
                ? "danger"
                : entry.item.id === "core/tasks.done-check" || entry.item.id === "core/tasks.quiet"
                  ? "quiet"
                  : "secondary";
              return (
                <button
                  key={entry.item.id}
                  type="button"
                  className={realButtonClass(tone)}
                  data-ui-placement={entry.item.id}
                  data-ui-focused={focusedItemId === entry.item.id ? "true" : undefined}
                  data-ui-ghost={showHidden && entry.visibility === "hidden" ? "true" : undefined}
                  onClick={pickItem("core/tasks.detail-toolbar", entry.item.id)}
                >
                  <Icon name={entry.item.icon} size={13} />
                  <span>{t(entry.item.titleKey)}</span>
                </button>
              );
            })}
            {tasksDetailMoreItems.length > 0 && (
              <>
                <IconButton
                  icon="more"
                  label={t("settings-ui-layout.item_header_more")}
                  size={24}
                  iconSize={13}
                  active={Boolean(tasksDetailMoreMenu.anchor)}
                  onClick={(e) => {
                    e.stopPropagation();
                    onSelectZone("core/tasks.detail-toolbar", null);
                    tasksDetailMoreMenu.open(e);
                  }}
                />
                {tasksDetailMoreMenu.anchor && (
                  <Menu
                    anchor={tasksDetailMoreMenu.anchor}
                    onClose={tasksDetailMoreMenu.close}
                    align="right"
                    width={196}
                    items={tasksDetailMoreItems}
                  />
                )}
              </>
            )}
          </>
        }
      />

      <div className="flex flex-wrap items-center gap-1.5">
        {tasksDeliverablesEntry && (tasksDeliverablesEntry.visibility !== "hidden" || showHidden) && (
          <button
            type="button"
            className={realButtonClass("secondary")}
            data-ui-placement={tasksDeliverablesEntry.item.id}
            data-ui-focused={focusedItemId === tasksDeliverablesEntry.item.id ? "true" : undefined}
            data-ui-ghost={showHidden && tasksDeliverablesEntry.visibility === "hidden" ? "true" : undefined}
            onClick={pickItem("core/tasks.detail-toolbar", tasksDeliverablesEntry.item.id)}
          >
            <Icon name={tasksDeliverablesEntry.item.icon} size={13} />
            <span>{t(tasksDeliverablesEntry.item.titleKey)}</span>
          </button>
        )}
        {tasksWatchInfoEntry && (tasksWatchInfoEntry.visibility !== "hidden" || showHidden) && (
          <button
            type="button"
            className={realButtonClass("quiet")}
            data-ui-placement={tasksWatchInfoEntry.item.id}
            data-ui-focused={focusedItemId === tasksWatchInfoEntry.item.id ? "true" : undefined}
            data-ui-ghost={showHidden && tasksWatchInfoEntry.visibility === "hidden" ? "true" : undefined}
            onClick={pickItem("core/tasks.detail-toolbar", tasksWatchInfoEntry.item.id)}
          >
            <Icon name={tasksWatchInfoEntry.item.icon} size={13} />
            <span>{t(tasksWatchInfoEntry.item.titleKey)}</span>
          </button>
        )}
      </div>
    </PreviewZone>
  );

  return (
    <div className="uil-real-inbox-pane" data-testid="uil-preview-tasks">
      {formFactor === "regular" ? (
        <div className="grid min-h-0 flex-1 grid-cols-2 gap-3">
          {tasksBoardCard}
          {tasksDetailCard}
        </div>
      ) : activeRegionId === "core/tasks.detail-toolbar" ? (
        tasksDetailCard
      ) : (
        tasksBoardCard
      )}
    </div>
  );
}
