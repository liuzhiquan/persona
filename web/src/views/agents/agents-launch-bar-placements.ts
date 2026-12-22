// Pure runtime projection for `core/agents.launch-bar` (#38552).
// Aligns strictly with server/internal/assistant/uiplacements/uiplacementshttp/recommendation_agents.go.
// Keeps the 8 staged /agents/new pre-session controls partitioned into the primary strip (machine,
// workspace/folder, quick empty start, recent setups) and progressive-disclosure Options popover
// (worktree, compare runs, project document, engine host), falling back to bundled defaults when no
// Hub snapshot is loaded or the region is unadopted.
import type { PublicPlacements } from "../../lib/ui-placements-client";
import { effectiveUIPlacements, orderPlacementGroup } from "../../lib/ui-placements-effective";
import { webUIPlacementScope, type UIPlacementFormFactor } from "../../lib/ui-placements-projection";
import type { WebUIPlacementEntryID, WebUIPlacementRegionID } from "../../lib/ui-placements-registry";
import { uIPlacementRegionID, type UIPlacementVisibility } from "../../lib/ui-placements-wire";

export const AGENTS_LAUNCH_BAR_REGION = uIPlacementRegionID(
  "core/agents.launch-bar" satisfies WebUIPlacementRegionID,
);

export const AGENTS_LAUNCH_MACHINE = "core/agents.launch-machine" satisfies WebUIPlacementEntryID;
export const AGENTS_LAUNCH_WORKSPACE = "core/agents.launch-workspace" satisfies WebUIPlacementEntryID;
export const AGENTS_LAUNCH_EMPTY_START = "core/agents.launch-empty-start" satisfies WebUIPlacementEntryID;
export const AGENTS_LAUNCH_RECENT_SETUPS = "core/agents.launch-recent-setups" satisfies WebUIPlacementEntryID;
export const AGENTS_LAUNCH_WORKTREE = "core/agents.launch-worktree" satisfies WebUIPlacementEntryID;
export const AGENTS_LAUNCH_COMPARE_RUNS = "core/agents.launch-compare-runs" satisfies WebUIPlacementEntryID;
export const AGENTS_LAUNCH_PROJECT_DOCUMENT = "core/agents.launch-project-document" satisfies WebUIPlacementEntryID;
export const AGENTS_LAUNCH_ENGINE_HOST = "core/agents.launch-engine-host" satisfies WebUIPlacementEntryID;

export const AGENTS_LAUNCH_BAR_ENTRY_IDS = [
  AGENTS_LAUNCH_MACHINE,
  AGENTS_LAUNCH_WORKSPACE,
  AGENTS_LAUNCH_EMPTY_START,
  AGENTS_LAUNCH_RECENT_SETUPS,
  AGENTS_LAUNCH_WORKTREE,
  AGENTS_LAUNCH_COMPARE_RUNS,
  AGENTS_LAUNCH_PROJECT_DOCUMENT,
  AGENTS_LAUNCH_ENGINE_HOST,
] as const satisfies readonly WebUIPlacementEntryID[];

export type AgentsLaunchBarEntryID = (typeof AGENTS_LAUNCH_BAR_ENTRY_IDS)[number];
export type AgentsLaunchBarControlID = Exclude<AgentsLaunchBarEntryID, typeof AGENTS_LAUNCH_RECENT_SETUPS>;

export const AGENTS_LAUNCH_BAR_DEFAULTS: Readonly<Record<AgentsLaunchBarEntryID, UIPlacementVisibility>> = {
  [AGENTS_LAUNCH_MACHINE]: "pinned",
  [AGENTS_LAUNCH_WORKSPACE]: "pinned",
  [AGENTS_LAUNCH_EMPTY_START]: "pinned",
  [AGENTS_LAUNCH_RECENT_SETUPS]: "pinned",
  [AGENTS_LAUNCH_WORKTREE]: "more",
  [AGENTS_LAUNCH_COMPARE_RUNS]: "more",
  [AGENTS_LAUNCH_PROJECT_DOCUMENT]: "more",
  [AGENTS_LAUNCH_ENGINE_HOST]: "more",
};

export const agentsLaunchBarPlacementBinding = {
  region: "core/agents.launch-bar" satisfies WebUIPlacementRegionID,
  entries: AGENTS_LAUNCH_BAR_DEFAULTS,
} as const;

const KNOWN_IDS = new Set<string>(AGENTS_LAUNCH_BAR_ENTRY_IDS);

export interface StagedLaunchBarLayout {
  live: boolean;
  visibility: Readonly<Record<AgentsLaunchBarEntryID, UIPlacementVisibility>>;
  order: readonly AgentsLaunchBarEntryID[];
  pinnedBar: readonly AgentsLaunchBarControlID[];
  secondaryControls: readonly AgentsLaunchBarControlID[];
  showRecentSetups: boolean;
  limit?: number;
}

function buildLayout(
  live: boolean,
  order: readonly AgentsLaunchBarEntryID[],
  visibility: Readonly<Record<AgentsLaunchBarEntryID, UIPlacementVisibility>>,
  limit?: number,
): StagedLaunchBarLayout {
  const pinnedBar: AgentsLaunchBarControlID[] = [];
  const secondaryControls: AgentsLaunchBarControlID[] = [];
  for (const id of order) {
    if (id === AGENTS_LAUNCH_RECENT_SETUPS) continue;
    const vis = visibility[id];
    if (vis === "pinned") pinnedBar.push(id);
    else if (vis === "more") secondaryControls.push(id);
  }
  return {
    live,
    visibility,
    order,
    pinnedBar,
    secondaryControls,
    showRecentSetups: visibility[AGENTS_LAUNCH_RECENT_SETUPS] !== "hidden",
    limit,
  };
}

export const DEFAULT_LAUNCH_BAR_LAYOUT: StagedLaunchBarLayout = buildLayout(
  false,
  AGENTS_LAUNCH_BAR_ENTRY_IDS,
  AGENTS_LAUNCH_BAR_DEFAULTS,
);

export function projectAgentsLaunchBar(
  placements: PublicPlacements | undefined,
  formFactor: UIPlacementFormFactor,
): StagedLaunchBarLayout {
  if (!placements) return DEFAULT_LAUNCH_BAR_LAYOUT;
  const scope = webUIPlacementScope(formFactor);
  const bucket = effectiveUIPlacements(placements, scope)
    .find((item) => item.region_id === AGENTS_LAUNCH_BAR_REGION);
  if (!bucket?.entries?.length) return DEFAULT_LAUNCH_BAR_LAYOUT;

  const liveById = new Map<AgentsLaunchBarEntryID, UIPlacementVisibility>();
  for (const entry of bucket.entries) {
    if (!entry.binding?.hosts.includes("web") || !entry.visibility) continue;
    if (!KNOWN_IDS.has(entry.id)) continue;
    liveById.set(entry.id as AgentsLaunchBarEntryID, entry.visibility);
  }
  if (!liveById.size) return DEFAULT_LAUNCH_BAR_LAYOUT;

  const order = orderPlacementGroup(AGENTS_LAUNCH_BAR_ENTRY_IDS, liveById);
  const visibility: Record<AgentsLaunchBarEntryID, UIPlacementVisibility> = { ...AGENTS_LAUNCH_BAR_DEFAULTS };
  for (const [id, vis] of liveById) visibility[id] = vis;

  const limit = bucket.limit !== undefined && bucket.limit >= 0 ? bucket.limit : undefined;
  if (limit !== undefined) {
    let kept = 0;
    for (const id of order) {
      if (visibility[id] !== "pinned") continue;
      if (kept < limit) kept++;
      else visibility[id] = "more";
    }
  }

  return buildLayout(true, order, visibility, limit);
}
