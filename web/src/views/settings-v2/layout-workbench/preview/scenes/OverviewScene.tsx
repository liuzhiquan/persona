// Pure Overview preview scene (`core/overview.header` + live `core/overview.cards-and-sections`; lazy-loaded).
// Composes real presentational Overview atoms shared with Home, MorningParts, and ExtensionPlaces.
import { t } from "../../../../../i18n";
import { Pill } from "../../../../../ui/atoms";
import { Icon } from "../../../../../ui/icons";
import {
  OVERVIEW_ARRANGE_CLASS,
  OVERVIEW_HEADER_CLASS,
  OVERVIEW_SECTION_CARD_CLASS,
  OverviewArrangeLabel,
  OverviewHeadlineAtom,
  OverviewSectionCardBody,
  OverviewSectionRule,
} from "../../../../overview-atoms";
import {
  createPickItem,
  PreviewZone,
  realButtonClass,
  type PreviewSceneCommonProps,
} from "../previewShared";

function overviewMetricKeyFor(id: string): string {
  switch (id) {
    case "core/overview.computers":
      return "settings-ui-layout.sample_overview_computers_metric";
    case "core/overview.tokens":
      return "settings-ui-layout.sample_overview_tokens_metric";
    case "core/overview.knowledge":
      return "settings-ui-layout.sample_overview_knowledge_metric";
    default:
      return "settings-ui-layout.sample_overview_persona_metric";
  }
}

export function OverviewScene({
  regionsById,
  activeRegionId,
  focusedItemId,
  showHidden,
  onSelectZone,
  onSelectItem,
}: PreviewSceneCommonProps) {
  const overviewHeaderRegion = regionsById.get("core/overview.header")!;
  const overviewCardsRegion = regionsById.get("core/overview.cards-and-sections")!;
  const pickItem = createPickItem(onSelectItem);

  const allHeaderVisible = overviewHeaderRegion.items.filter(
    (e) => e.visibility !== "hidden" || showHidden,
  );
  const headerLimit = overviewHeaderRegion.limit !== undefined && overviewHeaderRegion.limit > 0
    ? overviewHeaderRegion.limit
    : undefined;
  const headerProtected = allHeaderVisible.filter((e) => e.item.hostProtected);
  const headerOptional = allHeaderVisible.filter((e) => !e.item.hostProtected);
  const headerItems = headerOptional.slice(0, headerLimit ?? headerOptional.length);
  headerItems.push(...headerProtected);
  const headerOverflowCount = headerLimit !== undefined ? Math.max(0, headerOptional.length - headerLimit) : 0;

  const visibleOverviewCards = overviewCardsRegion.items.filter(
    (entry) => entry.visibility !== "hidden" || showHidden,
  );

  return (
    <div className="uil-real-overview-pane" data-testid="uil-preview-overview">
      <PreviewZone
        regionId="core/overview.header"
        activeRegionId={activeRegionId}
        focusedItemId={focusedItemId}
        onSelectZone={onSelectZone}
        className="flex flex-col gap-3"
      >
        <div className={`${OVERVIEW_HEADER_CLASS} h-auto flex-wrap justify-between px-0`}>
          <OverviewHeadlineAtom
            className="min-w-0 flex-1"
            eyebrow={t("settings-ui-layout.overview_preview_greeting")}
            headline={t("settings-ui-layout.overview_preview_summary")}
          />
          <div className="flex flex-wrap items-center gap-1.5">
            {headerItems.map((entry) => {
              const isArrange = entry.item.id === "protected/overview.arrange";
              return (
                <button
                  key={entry.item.id}
                  type="button"
                  className={isArrange ? `${OVERVIEW_ARRANGE_CLASS} gap-2 pl-2.5` : realButtonClass("secondary")}
                  data-ui-placement={entry.item.id}
                  data-ui-protected={entry.item.hostProtected ? "true" : undefined}
                  data-ui-focused={focusedItemId === entry.item.id ? "true" : undefined}
                  data-ui-ghost={showHidden && entry.visibility === "hidden" ? "true" : undefined}
                  onClick={pickItem("core/overview.header", entry.item.id)}
                >
                  <Icon name={entry.item.icon} size={isArrange ? 14 : 13} />
                  {isArrange ? (
                    <OverviewArrangeLabel
                      title={t(entry.item.titleKey)}
                      subtitle={t("home.arrange_guide")}
                    />
                  ) : (
                    <span>{t(entry.item.titleKey)}</span>
                  )}
                </button>
              );
            })}
            {headerOverflowCount > 0 && <Pill size="sm">+{headerOverflowCount}</Pill>}
          </div>
        </div>
      </PreviewZone>
      <PreviewZone
        regionId="core/overview.cards-and-sections"
        activeRegionId={activeRegionId}
        focusedItemId={focusedItemId}
        onSelectZone={onSelectZone}
        className="flex flex-col gap-2.5 p-1"
      >
        <OverviewSectionRule
          title={t("settings-ui-layout.slot_overview_cards")}
          count={visibleOverviewCards.length}
        />
        <div className="uil-overview-cards-grid p-0">
          {visibleOverviewCards.length === 0 ? (
            <div className="uil-overview-preview-empty">{t("settings-ui-layout.overview_preview_empty")}</div>
          ) : (
            visibleOverviewCards.map((entry) => (
              <button
                key={entry.item.id}
                type="button"
                className={OVERVIEW_SECTION_CARD_CLASS}
                data-ui-placement={entry.item.id}
                data-overview-preview-card={entry.item.id}
                data-ui-focused={focusedItemId === entry.item.id ? "true" : undefined}
                data-ui-ghost={showHidden && entry.visibility === "hidden" ? "true" : undefined}
                onClick={pickItem("core/overview.cards-and-sections", entry.item.id)}
              >
                <OverviewSectionCardBody
                  icon={entry.item.icon}
                  title={t(entry.item.titleKey)}
                  metric={t(overviewMetricKeyFor(entry.item.id))}
                  description={t(entry.item.descKey)}
                />
              </button>
            ))
          )}
        </div>
      </PreviewZone>
    </div>
  );
}
