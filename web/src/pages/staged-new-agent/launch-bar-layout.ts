// Pre-session launch bar layout descriptors for the staged /agents/new page (#38552).
// Keeps the 8 controls cleanly partitioned into the primary pre-session strip (machine,
// workspace/folder, quick empty start, recent setups) and progressive-disclosure Options
// popover (worktree, compare runs, project document, engine host).
import type { UIPlacementVisibility } from "../../lib/ui-placements-wire";

export const AGENTS_LAUNCH_MACHINE = "core/agents.launch-machine";
export const AGENTS_LAUNCH_WORKSPACE = "core/agents.launch-workspace";
export const AGENTS_LAUNCH_EMPTY_START = "core/agents.launch-empty-start";
export const AGENTS_LAUNCH_RECENT_SETUPS = "core/agents.launch-recent-setups";
export const AGENTS_LAUNCH_WORKTREE = "core/agents.launch-worktree";
export const AGENTS_LAUNCH_COMPARE_RUNS = "core/agents.launch-compare-runs";
export const AGENTS_LAUNCH_PROJECT_DOCUMENT = "core/agents.launch-project-document";
export const AGENTS_LAUNCH_ENGINE_HOST = "core/agents.launch-engine-host";

export const AGENTS_LAUNCH_BAR_ENTRY_IDS = [
  AGENTS_LAUNCH_MACHINE,
  AGENTS_LAUNCH_WORKSPACE,
  AGENTS_LAUNCH_EMPTY_START,
  AGENTS_LAUNCH_RECENT_SETUPS,
  AGENTS_LAUNCH_WORKTREE,
  AGENTS_LAUNCH_COMPARE_RUNS,
  AGENTS_LAUNCH_PROJECT_DOCUMENT,
  AGENTS_LAUNCH_ENGINE_HOST,
] as const;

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

export interface StagedLaunchBarLayout {
  visibility: Readonly<Record<AgentsLaunchBarEntryID, UIPlacementVisibility>>;
  order: readonly AgentsLaunchBarEntryID[];
  pinnedBar: readonly AgentsLaunchBarControlID[];
  secondaryControls: readonly AgentsLaunchBarControlID[];
  showRecentSetups: boolean;
}

export const DEFAULT_LAUNCH_BAR_LAYOUT: StagedLaunchBarLayout = {
  visibility: AGENTS_LAUNCH_BAR_DEFAULTS,
  order: AGENTS_LAUNCH_BAR_ENTRY_IDS,
  pinnedBar: [
    AGENTS_LAUNCH_MACHINE,
    AGENTS_LAUNCH_WORKSPACE,
    AGENTS_LAUNCH_EMPTY_START,
  ],
  secondaryControls: [
    AGENTS_LAUNCH_WORKTREE,
    AGENTS_LAUNCH_COMPARE_RUNS,
    AGENTS_LAUNCH_PROJECT_DOCUMENT,
    AGENTS_LAUNCH_ENGINE_HOST,
  ],
  showRecentSetups: true,
};
