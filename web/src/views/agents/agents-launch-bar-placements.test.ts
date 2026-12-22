import { describe, expect, it } from "vitest";
import type { PublicPlacements } from "../../lib/ui-placements-client";
import {
  uIPlacementID,
  uIPlacementManagerID,
  uIPlacementRegionID,
  uIPlacementRevision,
  uIPlacementScope,
  type UIPlacementBucket,
  type UIPlacementVisibility,
} from "../../lib/ui-placements-wire";
import {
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
  projectAgentsLaunchBar,
} from "./agents-launch-bar-placements";

function makeSnapshot(buckets: UIPlacementBucket[]): PublicPlacements {
  return {
    layout: {
      owner: { kind: "hub_public", hub_scope: "test", manager_id: uIPlacementManagerID("mgr") },
      revision: uIPlacementRevision("rev-1"),
      baseline: buckets,
      overrides: [],
    },
    recommendation: { digest: "digest-1", baseline: buckets },
    effective: buckets,
  };
}

function makeBucket(
  entries: [string, UIPlacementVisibility][],
  opts?: { scope?: string; limit?: number; hosts?: ("web" | "ios" | "android")[] },
): UIPlacementBucket {
  return {
    region_id: uIPlacementRegionID(AGENTS_LAUNCH_BAR_REGION),
    scope: uIPlacementScope(opts?.scope ?? "web:regular"),
    limit: opts?.limit,
    entries: entries.map(([id, visibility]) => ({
      id: uIPlacementID(id),
      visibility,
      binding: { hosts: opts?.hosts ?? ["web"] },
    })),
  };
}

describe("projectAgentsLaunchBar (core/agents.launch-bar)", () => {
  it("falls back to DEFAULT_LAUNCH_BAR_LAYOUT when snapshot or region is absent", () => {
    expect(projectAgentsLaunchBar(undefined, "regular")).toEqual(DEFAULT_LAUNCH_BAR_LAYOUT);
    expect(projectAgentsLaunchBar(undefined, "compact")).toEqual(DEFAULT_LAUNCH_BAR_LAYOUT);
    expect(projectAgentsLaunchBar(makeSnapshot([]), "regular")).toEqual(DEFAULT_LAUNCH_BAR_LAYOUT);
    expect(projectAgentsLaunchBar(makeSnapshot([makeBucket([[AGENTS_LAUNCH_MACHINE, "hidden"]], { hosts: ["ios"] })]), "regular"))
      .toEqual(DEFAULT_LAUNCH_BAR_LAYOUT);
  });

  it("projects live visibility, custom ordering, and recent-setups toggle per scope", () => {
    const snapshot = makeSnapshot([
      makeBucket([
        [AGENTS_LAUNCH_WORKSPACE, "pinned"],
        [AGENTS_LAUNCH_WORKTREE, "pinned"],
        [AGENTS_LAUNCH_MACHINE, "more"],
        [AGENTS_LAUNCH_EMPTY_START, "more"],
        [AGENTS_LAUNCH_RECENT_SETUPS, "hidden"],
        [AGENTS_LAUNCH_COMPARE_RUNS, "hidden"],
        [AGENTS_LAUNCH_PROJECT_DOCUMENT, "pinned"],
        [AGENTS_LAUNCH_ENGINE_HOST, "more"],
      ], { scope: "web:compact" }),
    ]);

    const compact = projectAgentsLaunchBar(snapshot, "compact");
    expect(compact.live).toBe(true);
    expect(compact.pinnedBar).toEqual([
      AGENTS_LAUNCH_WORKSPACE,
      AGENTS_LAUNCH_WORKTREE,
      AGENTS_LAUNCH_PROJECT_DOCUMENT,
    ]);
    expect(compact.secondaryControls).toEqual([
      AGENTS_LAUNCH_MACHINE,
      AGENTS_LAUNCH_EMPTY_START,
      AGENTS_LAUNCH_ENGINE_HOST,
    ]);
    expect(compact.showRecentSetups).toBe(false);

    // Unconfigured web:regular scope gracefully falls back to bundled defaults.
    expect(projectAgentsLaunchBar(snapshot, "regular")).toEqual(DEFAULT_LAUNCH_BAR_LAYOUT);
  });

  it("enforces bucket pinned limit by demoting overflow controls to secondaryControls", () => {
    const snapshot = makeSnapshot([
      makeBucket([
        [AGENTS_LAUNCH_MACHINE, "pinned"],
        [AGENTS_LAUNCH_WORKSPACE, "pinned"],
        [AGENTS_LAUNCH_EMPTY_START, "pinned"],
        [AGENTS_LAUNCH_RECENT_SETUPS, "pinned"],
        [AGENTS_LAUNCH_WORKTREE, "more"],
        [AGENTS_LAUNCH_COMPARE_RUNS, "more"],
        [AGENTS_LAUNCH_PROJECT_DOCUMENT, "more"],
        [AGENTS_LAUNCH_ENGINE_HOST, "more"],
      ], { limit: 2 }),
    ]);

    const projected = projectAgentsLaunchBar(snapshot, "regular");
    expect(projected.limit).toBe(2);
    expect(projected.pinnedBar).toEqual([AGENTS_LAUNCH_MACHINE, AGENTS_LAUNCH_WORKSPACE]);
    expect(projected.secondaryControls).toEqual([
      AGENTS_LAUNCH_EMPTY_START,
      AGENTS_LAUNCH_WORKTREE,
      AGENTS_LAUNCH_COMPARE_RUNS,
      AGENTS_LAUNCH_PROJECT_DOCUMENT,
      AGENTS_LAUNCH_ENGINE_HOST,
    ]);
    // Recent setups was demoted from pinned -> more, so it still renders (not hidden).
    expect(projected.showRecentSetups).toBe(true);
  });
});
