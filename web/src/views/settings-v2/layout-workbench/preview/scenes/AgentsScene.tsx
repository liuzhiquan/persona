// Pure Agents & Workspaces preview scene (lazy-loaded on scene selection).
// Composes real presentational AgentsDirectory & WorkspaceBoard atoms + real Button/FilterChip design-system styling.
import { t } from "../../../../../i18n";
import { Pill } from "../../../../../ui/atoms";
import { Icon } from "../../../../../ui/icons";
import {
  AGENT_FILTER_GROUP_CLASS,
  AgentDirectoryRowShell,
  AgentFilterChipFace,
  WorkspaceBoardCardAtom,
  agentFilterChipClass,
} from "../../../../agents/AgentsAtoms";
import type { ResolvedWorkbenchRegion } from "../../../interface-layout-model";
import {
  createPickItem,
  PreviewZone,
  realButtonClass,
  type PreviewSceneCommonProps,
} from "../previewShared";

const AGENT_SCENE_REGION_IDS = [
  "core/agents.directory-actions",
  "core/agents.launch-bar",
  "core/agents.row-menu",
  "core/agents.worktree-actions",
  "core/agents.history-actions",
  "core/agents.workspace-board-toolbar",
] as const;

const DANGER_AGENT_IDS = new Set([
  "protected/agents.row-stop",
  "core/agents.row-delete",
  "core/agents.worktree-delete",
  "core/agents.worktree-close",
  "core/agents.worktree-close-space",
]);

export function AgentsScene({
  regionsById,
  activeRegionId,
  focusedItemId,
  showHidden,
  onSelectZone,
  onSelectItem,
}: PreviewSceneCommonProps) {
  const pickItem = createPickItem(onSelectItem);

  const renderAgentsChipGroup = (region: ResolvedWorkbenchRegion | undefined) => {
    if (!region) return null;
    const allShown = region.items.filter((e) => e.visibility !== "hidden" || showHidden);
    const limit = region.limit;
    const protectedShown = allShown.filter((e) => e.item.hostProtected);
    const optionalShown = allShown.filter((e) => !e.item.hostProtected);
    // Only pinned actions spend the exposed-prefix budget, matching projectAgentsDirectory.
    // Entries explicitly in More keep their own visibility and never crowd out a pinned item;
    // an explicit zero (unlike an absent limit) spills the whole pinned prefix.
    let pinnedSeen = 0;
    const exposedOptional = optionalShown.filter((entry) => {
      if (entry.visibility !== "pinned") return true;
      return limit === undefined || pinnedSeen++ < limit;
    });
    const overflowCount = limit === undefined
      ? 0
      : optionalShown.filter((e) => e.visibility === "pinned").length
        - optionalShown.filter((e) => e.visibility === "pinned" && exposedOptional.includes(e)).length;
    const shown = [...protectedShown, ...exposedOptional];

    const controls = (
      <div className="flex flex-wrap items-center gap-1.5">
        {shown.map((entry) => {
          const id = entry.item.id;
          const isFilter = id === "core/agents.directory-filters";
          const tone = id === "core/agents.directory-new-agent"
            ? "primary"
            : DANGER_AGENT_IDS.has(id)
              ? "danger"
              : "secondary";
          return (
            <button
              key={entry.item.id}
              type="button"
              className={isFilter ? `${AGENT_FILTER_GROUP_CLASS} px-1 py-0.5` : realButtonClass(tone)}
              data-ui-placement={entry.item.id}
              data-ui-protected={entry.item.hostProtected ? "true" : undefined}
              data-ui-focused={focusedItemId === entry.item.id ? "true" : undefined}
              data-ui-ghost={showHidden && entry.visibility === "hidden" ? "true" : undefined}
              onClick={pickItem(region.region.id, entry.item.id)}
            >
              {isFilter ? (
                <>
                  <span className={agentFilterChipClass(true)}>
                    <AgentFilterChipFace label={t("agentspage.dir_filter_all")} />
                  </span>
                  <span className={agentFilterChipClass(false)}>
                    <AgentFilterChipFace label={t("lib-state-labels.needs_you")} count={1} urgent />
                  </span>
                </>
              ) : (
                <>
                  <Icon name={entry.item.icon} size={13} />
                  <span>{t(entry.item.titleKey)}</span>
                </>
              )}
            </button>
          );
        })}
        {overflowCount > 0 && <Pill size="sm">+{overflowCount}</Pill>}
      </div>
    );

    const isRowMenu = region.region.id === "core/agents.row-menu";
    const isBoardCard =
      region.region.id === "core/agents.worktree-actions" ||
      region.region.id === "core/agents.workspace-board-toolbar";

    return (
      <PreviewZone
        key={region.region.id}
        regionId={region.region.id}
        activeRegionId={activeRegionId}
        focusedItemId={focusedItemId}
        onSelectZone={onSelectZone}
        className={isRowMenu || isBoardCard ? "flex flex-col gap-1.5" : "flex flex-col gap-2 rounded-card border border-line bg-surface p-3 shadow-card"}
      >
        {isRowMenu ? (
          <AgentDirectoryRowShell
            active={activeRegionId === region.region.id}
            avatar={
              <span className="flex size-8 items-center justify-center rounded-full bg-field text-accent-ink">
                <Icon name="robot" size={15} />
              </span>
            }
            title={t(region.region.titleKey)}
            state="working"
            meta={
              <>
                <span className="inline-flex items-center gap-1">
                  <Icon name="machine" size={12} className="shrink-0 text-ink-3" />
                  <span>macbook-pro</span>
                </span>
                <span className="font-mono text-submeta text-ink-3">~/workspace/persona</span>
              </>
            }
            body={<div className="mt-2">{controls}</div>}
          />
        ) : isBoardCard ? (
          <WorkspaceBoardCardAtom
            title={t(region.region.titleKey)}
            cwd={region.region.id === "core/agents.worktree-actions" ? "git worktree · feat/ui-layout-atoms" : "persona/web · main"}
            pinned={region.region.id === "core/agents.worktree-actions"}
            selected={activeRegionId === region.region.id}
            footer={controls}
          />
        ) : (
          <>
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 text-label font-semibold text-ink">
                <Icon name={region.region.icon} size={13} className="shrink-0 text-ink-3" />
                <span>{t(region.region.titleKey)}</span>
              </div>
              <span className="text-submeta text-ink-3 tabular-nums">{shown.length}</span>
            </div>
            {controls}
          </>
        )}
      </PreviewZone>
    );
  };

  return (
    <div className="uil-real-inbox-pane" data-testid="uil-preview-agents">
      <div className="flex flex-col gap-2.5 overflow-y-auto">
        {AGENT_SCENE_REGION_IDS.map((regionId) => renderAgentsChipGroup(regionsById.get(regionId)))}
      </div>
    </div>
  );
}
