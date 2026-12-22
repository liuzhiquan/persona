// Re-exports the governed `core/agents.launch-bar` runtime binding and projection (#38552)
// so staged /agents/new components share one single source of truth with the UI Console.
export {
  AGENTS_LAUNCH_BAR_DEFAULTS,
  AGENTS_LAUNCH_BAR_ENTRY_IDS,
  AGENTS_LAUNCH_BAR_REGION,
  AGENTS_LAUNCH_COMPARE_RUNS,
  AGENTS_LAUNCH_EMPTY_START,
  AGENTS_LAUNCH_ENGINE_HOST,
  AGENTS_LAUNCH_MACHINE,
  AGENTS_LAUNCH_PROJECT_DOCUMENT,
  AGENTS_LAUNCH_RECENT_SETUPS,
  AGENTS_LAUNCH_WORKSPACE,
  AGENTS_LAUNCH_WORKTREE,
  DEFAULT_LAUNCH_BAR_LAYOUT,
  agentsLaunchBarPlacementBinding,
  projectAgentsLaunchBar,
  type AgentsLaunchBarControlID,
  type AgentsLaunchBarEntryID,
  type StagedLaunchBarLayout,
} from "../../views/agents/agents-launch-bar-placements";
