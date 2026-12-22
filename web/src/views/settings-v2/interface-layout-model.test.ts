import { describe, expect, it } from "vitest";
import type { PublicPlacements } from "../../lib/ui-placements-client";
import {
  uIPlacementID, uIPlacementManagerID, uIPlacementRegionID, uIPlacementRevision, uIPlacementScope,
  type UIPlacementBucket,
} from "../../lib/ui-placements-wire";
import {
  NAV_CONVERSATION_CREATE, NAV_CONVERSATION_DISPLAY, NAV_CONVERSATION_PINNED_SECTION,
  NAV_CONVERSATION_RECENT_SECTION, NAV_CONVERSATION_WAITING_SECTION, NAV_FULLSCREEN, NAV_OPEN_SPLIT,
  sidebarAgentsPlacementBinding, NAV_SEARCH_CHATS, NAV_THEME, SIDEBAR_CONVERSATIONS_REGION, SIDEBAR_HEADER_REGION,
} from "../sidebar-placements";
import { messageMorePlacementBinding } from "../chat/message-footer-placements";
import { tasksDetailToolbarPlacementBinding } from "../tasks/tasks-detail-toolbar-placements";
import { agentsLaunchBarPlacementBinding } from "../agents/agents-launch-bar-placements";
import { WORKBENCH_REGIONS } from "./interface-layout-catalog";
import { buildAdoptAndReorderOps, buildLimitOps, resolveWorkbenchRegion } from "./interface-layout-model";
import { reorderableOrderOf } from "./layout-workbench/projection";

function resolve(regionId: string, live: string[]) {
  const region = WORKBENCH_REGIONS.find(({ id }) => id === regionId)!;
  const region_id = uIPlacementRegionID(regionId);
  const scope = uIPlacementScope("web:regular");
  const bucket = (ids: string[]): UIPlacementBucket => ({
    region_id, scope, entries: ids.map((id) => ({ id: uIPlacementID(id), visibility: "pinned", binding: { hosts: ["web"] } })),
  });
  const snapshot: PublicPlacements = {
    layout: {
      owner: { kind: "hub_public", hub_scope: "test", manager_id: uIPlacementManagerID("owner") },
      revision: uIPlacementRevision("first"), baseline: [bucket(live)], overrides: [],
    },
    recommendation: { digest: "catalog", baseline: [bucket(region.items.filter((item) => !item.hostProtected).map(({ id }) => id))] },
    effective: [bucket(live)],
  };
  const resolved = resolveWorkbenchRegion(region, snapshot, scope, "regular");
  return { snapshot, resolved, ids: resolved.items.map(({ item }) => item.id) };
}

describe("limit writes", () => {
  it("bootstraps an untouched new region once, but keeps existing regions and clear-to-unlimited single-leaf", () => {
    const regionId = "core/message.footer";
    const { snapshot, resolved } = resolve(regionId, []);
    const ops = buildLimitOps(snapshot, resolved, 2, uIPlacementScope("web:regular"));
    expect(ops[0]).toMatchObject({ op: "adopt_recommendation" });
    // The test recommendation already matches the displayed visibility, so no redundant writes.
    expect(ops.filter((op) => op.op === "set_visibility")).toHaveLength(0);
    expect(ops.at(-1)).toEqual({
      op: "set_limit", target: { region_id: uIPlacementRegionID(regionId) }, limit: 2,
    });

    // A second write on the now-live region never re-adopts.
    const live = resolveWorkbenchRegion(
      WORKBENCH_REGIONS.find(({ id }) => id === regionId)!,
      snapshot, uIPlacementScope("web:regular"), "regular",
    );
    const afterFirst = { ...live, limit: 2, items: live.items.map((row) => ({ ...row, source: "live" as const })) };
    expect(buildLimitOps(snapshot, afterFirst, 3, uIPlacementScope("web:regular"))).toEqual([
      { op: "set_limit", target: { region_id: uIPlacementRegionID(regionId) }, limit: 3 },
    ]);
    expect(buildLimitOps(snapshot, afterFirst, "unlimited", uIPlacementScope("web:regular"))).toEqual([
      { op: "clear_override", target: { region_id: uIPlacementRegionID(regionId) }, leaf: "limit" },
    ]);

    const existing = resolve(SIDEBAR_CONVERSATIONS_REGION, []);
    expect(buildLimitOps(existing.snapshot, existing.resolved, 3, uIPlacementScope("web:regular"))).toEqual([
      { op: "set_limit", target: { region_id: uIPlacementRegionID(SIDEBAR_CONVERSATIONS_REGION) }, limit: 3 },
    ]);
  });
});

describe("workbench catalog order", () => {
  it("anchors ordinary unadopted and protected entries through a local move", () => {
    for (const pair of [[NAV_THEME, NAV_FULLSCREEN], [NAV_FULLSCREEN, NAV_THEME]]) {
      const { ids, resolved } = resolve(SIDEBAR_HEADER_REGION, [NAV_SEARCH_CHATS, ...pair]);
      expect(ids).toEqual(["core/navigation.switch-assistant", NAV_SEARCH_CHATS, NAV_OPEN_SPLIT, ...pair, "protected/sidebar.collapse"]);
      expect(resolved.items[2].source).toBe("adoptable");
    }
  });

  it("keeps the actual hub anchors and adopts only Pinned when dragging Recent before it", () => {
    const live = [NAV_CONVERSATION_RECENT_SECTION, NAV_CONVERSATION_WAITING_SECTION, NAV_CONVERSATION_CREATE, NAV_CONVERSATION_DISPLAY];
    const { snapshot, resolved } = resolve(SIDEBAR_CONVERSATIONS_REGION, live);
    expect(resolved.liveEntryIds).toEqual(live);
    const { order, adoptable } = reorderableOrderOf(resolved);
    expect(order.filter((id) => !adoptable.includes(id))).toEqual([
      NAV_CONVERSATION_CREATE, NAV_CONVERSATION_DISPLAY, NAV_CONVERSATION_RECENT_SECTION, NAV_CONVERSATION_WAITING_SECTION,
    ]);
    const recent = uIPlacementID(NAV_CONVERSATION_RECENT_SECTION);
    const pinned = uIPlacementID(NAV_CONVERSATION_PINNED_SECTION);
    const edits = buildAdoptAndReorderOps(snapshot, uIPlacementRegionID(SIDEBAR_CONVERSATIONS_REGION), order, adoptable, recent, pinned);
    expect(edits).toMatchObject([
      { op: "adopt_recommendation", confirmed: [{ target: { id: pinned } }] },
      { op: "move_before", target: { id: pinned }, before_id: NAV_CONVERSATION_WAITING_SECTION },
    ]);
  });

  it.each([
    ["core/navigation.sidebar-hover-card", "core/navigation.hover-preview", "core/navigation.hover-activity", "core/navigation.hover-todo"],
    ["core/usage.popover", "core/usage.pinned-bar", "core/usage.refresh", "core/usage.scale-toggle"],
    ["core/conversation.task-tray", "core/conversation.task-tray-bar", "core/conversation.task-tray-needs", "core/conversation.task-tray-review"],
    ["core/message.process-blocks", "core/message.background-activity", "core/message.thinking-block", "core/message.turn-changes"],
  ])("only permutes the independently ordered controls of %s", (region, fixed, first, last) => {
    const { ids, resolved } = resolve(region, [last, fixed, first]);
    expect(ids).toEqual(resolved.region.items.map(({ id }) => id === first ? last : id === last ? first : id));
    if (region === "core/message.process-blocks") {
      expect(reorderableOrderOf(resolved).order).not.toContain(fixed);
    }
  });
});

describe("released action bindings in Interface layout", () => {
  it.each([messageMorePlacementBinding, sidebarAgentsPlacementBinding, tasksDetailToolbarPlacementBinding])(
    "covers every runtime binding and keeps its recommended default in $region",
    ({ region, entries }) => {
      const { resolved, snapshot } = resolve(region, []);
      const items = resolved.region.items.filter(item => !item.hostProtected);
      expect(Object.fromEntries(items.map(item => [item.id, item.defaultVisibility]))).toEqual(
        Object.fromEntries(Object.entries(entries).map(([id, binding]) => [
          id, typeof binding === "string" ? binding : binding.defaultVisibility,
        ])),
      );
      const scope = uIPlacementScope("web:regular");
      const released = items.filter(item => item.releasedVisibility);
      const bucket: UIPlacementBucket = {
        region_id: uIPlacementRegionID(region), scope,
        entries: released.map(item => ({ id: uIPlacementID(item.id), visibility: "hidden", binding: { hosts: ["web"] } })),
      };
      snapshot.recommendation.baseline = [bucket];
      for (const state of [undefined, snapshot]) {
        const rows = resolveWorkbenchRegion(resolved.region, state, scope, "regular").items;
        for (const item of released) {
          expect(rows.find(row => row.item.id === item.id)).toMatchObject({
            source: state ? "adoptable" : "bundled", visibility: item.releasedVisibility,
          });
        }
      }
      snapshot.effective = [bucket];
      const rows = resolveWorkbenchRegion(resolved.region, snapshot, scope, "regular").items;
      for (const item of released) {
        expect(rows.find(row => row.item.id === item.id)).toMatchObject({ source: "live", visibility: "hidden" });
      }
    },
  );

  it("keeps a released tool in More when its first edit is a reorder", () => {
    const region = uIPlacementRegionID("core/tasks.detail-toolbar");
    const tool = uIPlacementID("core/tasks.split");
    const refresh = uIPlacementID("core/tasks.refresh");
    const { snapshot } = resolve(region, [refresh]);
    const ops = buildAdoptAndReorderOps(snapshot, region, [tool, refresh], [tool], tool, refresh, "after");
    expect(ops.slice(0, 2)).toMatchObject([
      { op: "adopt_recommendation", confirmed: [{ target: { id: tool } }] },
      { op: "set_visibility", target: { id: tool }, visibility: "more" },
    ]);
  });

  it("exposes core/agents.launch-bar in WORKBENCH_REGIONS aligned with agentsLaunchBarPlacementBinding", () => {
    const region = WORKBENCH_REGIONS.find((r) => r.id === agentsLaunchBarPlacementBinding.region);
    expect(region).toBeDefined();
    expect(region?.scene).toBe("agents");
    expect(region?.clients).toEqual(["web"]);
    const catalogDefaults = Object.fromEntries(region!.items.map((item) => [item.id, item.defaultVisibility]));
    expect(catalogDefaults).toEqual(agentsLaunchBarPlacementBinding.entries);
  });
});
