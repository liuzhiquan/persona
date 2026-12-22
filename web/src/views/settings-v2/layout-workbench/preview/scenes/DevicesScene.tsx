// Pure Devices & Resources preview scene (`core/devices.actions`; lazy-loaded).
// Composes real presentational Machines atoms (MachineCardAtom, DeviceKpiCardAtom, SegmentedFaceAtom),
// real SectionTitle, Button/IconButton/Menu styling with zero network side effects.
import { t } from "../../../../../i18n";
import { IconButton, Menu, cx, useMenu } from "../../../../../ui/atoms";
import { Icon } from "../../../../../ui/icons";
import {
  DEVICE_LOAD_FOOTNOTE_CLASS,
  DeviceKpiCardAtom,
  MACHINES_HEADER_CLASS,
  MachineCardAtom,
  SegmentedFaceAtom,
} from "../../../../machines-atoms";
import {
  createPickItem,
  makeMenuItems,
  PreviewZone,
  realButtonClass,
  visibleForBar,
  type PreviewSceneCommonProps,
} from "../previewShared";

const REGION_ID = "core/devices.actions";
const HEADER_IDS = new Set([
  "core/devices.connection-details",
  "core/devices.paired-devices",
  "core/devices.add-computer",
]);
const SETUP_IDS = new Set([
  "core/devices.copy-setup",
  "core/devices.share-setup",
]);
const VIEW_MODE_ID = "core/devices.view-mode";
const LOAD_DEF_ID = "core/devices.load-definition";

export function DevicesScene({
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
  const setupExposed = fullSplit.exposed.filter((e) => SETUP_IDS.has(e.item.id));
  const viewModeEntry = fullSplit.exposed.find((e) => e.item.id === VIEW_MODE_ID);
  const loadDefEntry = fullSplit.exposed.find((e) => e.item.id === LOAD_DEF_ID);
  const moreItems = makeMenuItems(REGION_ID, fullSplit.overflow, onSelectItem, moreMenu.anchor);

  const isCompact = formFactor === "compact";

  return (
    <div
      className="flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-page text-ink"
      data-testid="uil-preview-devices"
      data-compact={isCompact ? "true" : undefined}
    >
      <PreviewZone
        regionId={REGION_ID}
        activeRegionId={activeRegionId}
        focusedItemId={focusedItemId}
        onSelectZone={onSelectZone}
        className="flex h-full min-h-0 min-w-0 flex-1 flex-col"
      >
        <header className={cx(MACHINES_HEADER_CLASS, isCompact && "h-12 px-3")}>
          <span className="flex size-7 shrink-0 items-center justify-center rounded-control bg-field text-accent-ink">
            <Icon name="machine" size={14} />
          </span>
          <h3 className="m-0 min-w-0 flex-1 truncate text-card-title font-semibold text-ink">
            {t("settings-ui-layout.scene_devices")}
          </h3>

          <div className="inline-flex shrink-0 items-center gap-1.5">
            {headerExposed.map((entry) => {
              const isPrimary = entry.item.id === "core/devices.add-computer";
              if (isCompact && !isPrimary) {
                return (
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
                );
              }
              return (
                <button
                  key={entry.item.id}
                  type="button"
                  className={realButtonClass(isPrimary ? "primary" : "secondary")}
                  data-ui-placement={entry.item.id}
                  data-ui-focused={focusedItemId === entry.item.id ? "true" : undefined}
                  data-ui-ghost={showHidden && entry.visibility === "hidden" ? "true" : undefined}
                  onClick={pickItem(REGION_ID, entry.item.id)}
                >
                  <Icon name={entry.item.icon} size={13} />
                  <span>{t(entry.item.titleKey)}</span>
                </button>
              );
            })}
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
          <div className={cx("mb-4 grid gap-2.5", isCompact ? "grid-cols-2" : "grid-cols-3")}>
            <DeviceKpiCardAtom value="2 / 2" label={t("settings-ui-layout.sample_devices_kpi_online")} />
            <DeviceKpiCardAtom value="3" label={t("settings-ui-layout.sample_devices_kpi_tasks")} />
            {!isCompact && (
              <DeviceKpiCardAtom value="48.2K" label={t("settings-ui-layout.sample_devices_kpi_usage")} />
            )}
          </div>

          <div className="mb-1.5 flex items-center gap-2 px-1">
            <h2 className="flex-1 text-label font-medium text-ink-3">
              <span className="inline-flex items-center gap-2">
                <span>{t("settings-ui-layout.sample_devices_section_computers")}</span>
                <span className="font-normal text-ink-3 tabular-nums">
                  {t("settings-ui-layout.sample_devices_online_summary")}
                </span>
              </span>
            </h2>
            {viewModeEntry && (
              <button
                type="button"
                className="inline-flex border-0 bg-transparent p-0"
                data-ui-placement={viewModeEntry.item.id}
                data-ui-focused={focusedItemId === viewModeEntry.item.id ? "true" : undefined}
                data-ui-ghost={showHidden && viewModeEntry.visibility === "hidden" ? "true" : undefined}
                onClick={pickItem(REGION_ID, viewModeEntry.item.id)}
              >
                <SegmentedFaceAtom
                  activeValue="cards"
                  options={[
                    { v: "cards", label: t("settings-ui-layout.sample_devices_view_cards") },
                    { v: "capabilities", label: t("settings-ui-layout.sample_devices_view_matrix") },
                  ]}
                />
              </button>
            )}
          </div>

          <div className={cx("grid gap-3", isCompact ? "grid-cols-1" : "grid-cols-2")}>
            <MachineCardAtom
              name={t("settings-ui-layout.sample_devices_card_1")}
              meta={t("settings-ui-layout.sample_devices_card_1_meta")}
              online
              statusLabel={t("settings-ui-layout.sample_devices_kpi_online")}
              meters={[
                { label: "CPU", percent: 28, tone: "accent" },
                { label: "RAM", percent: 46, tone: "green" },
              ]}
            />
            <MachineCardAtom
              name={t("settings-ui-layout.sample_devices_card_2")}
              meta={t("settings-ui-layout.sample_devices_card_2_meta")}
              online
              statusLabel={t("settings-ui-layout.sample_devices_kpi_online")}
              meters={[
                { label: "CPU", percent: 14, tone: "accent" },
                { label: "RAM", percent: 34, tone: "green" },
              ]}
            />
          </div>

          {setupExposed.length > 0 && (
            <div className="mt-3 flex flex-wrap items-center justify-between gap-2 rounded-card border border-line bg-inset px-3 py-2.5">
              <span className="text-submeta text-ink-3">{t("settings-ui-layout.sample_devices_setup_title")}</span>
              <div className="flex flex-wrap items-center gap-1.5">
                {setupExposed.map((entry) => (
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
            </div>
          )}

          {loadDefEntry && (
            <button
              type="button"
              className={cx(DEVICE_LOAD_FOOTNOTE_CLASS, "mt-2.5 inline-flex items-center gap-1.5 rounded-control py-1 text-left transition-colors hover:bg-hover hover:text-ink-2")}
              data-ui-placement={loadDefEntry.item.id}
              data-ui-focused={focusedItemId === loadDefEntry.item.id ? "true" : undefined}
              data-ui-ghost={showHidden && loadDefEntry.visibility === "hidden" ? "true" : undefined}
              onClick={pickItem(REGION_ID, loadDefEntry.item.id)}
            >
              <Icon name={loadDefEntry.item.icon} size={12} />
              <span>{t("settings-ui-layout.sample_devices_load_note")}</span>
            </button>
          )}
        </div>
      </PreviewZone>
    </div>
  );
}
