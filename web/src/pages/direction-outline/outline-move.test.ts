import { describe, expect, it } from "vitest";
import { parseOutlineAnswer, type OutlineSection } from "../../lib/overview-outline";
import {
  canDropOutline,
  locateOutlineNode,
  OUTLINE_SORT_STEP,
  outlineMergeTargets,
  planOutlineMerge,
  planOutlineMergeRest,
  planOutlineMove,
  planOutlineStep,
  withOutlineGroup,
} from "./outline-move";

const leaf = (id: string, sort: number, extra: Record<string, unknown> = {}) => ({ id, direction_id: "d1", kind: "question", title: `Item ${id}`, sort_order: sort, ...extra });
const group = (id: string, sort: number, children: unknown[], extra: Record<string, unknown> = {}) => ({ id, direction_id: "d1", kind: "group", title: `Group ${id}`, sort_order: sort, children, ...extra });

function sections(...secs: { key: string; nodes: unknown[] }[]): OutlineSection[] {
  return parseOutlineAnswer({ sections: secs }).sections;
}

// d1: g1 (a 0, b 1, c 2, sub s1 (x 0)), g2 (d 10), a top-level item r 5
const tree = () => sections({ key: "d1", nodes: [
  group("g1", 0, [leaf("a", 0), leaf("b", 1), leaf("c", 2), group("s1", 3, [leaf("x", 0)], { kind: "subgroup" })]),
  group("g2", 1, [leaf("d", 10)]),
  leaf("r", 5),
] });

const ids = (s: OutlineSection[], parent: string) => (parent ? locateOutlineNode(s, parent)!.node.children : s[0]!.nodes).map((n) => n.id);

describe("planOutlineMove", () => {
  it("renumbers neighbours that leave no room, OUTLINE_SORT_STEP apart, and changes only those that move", () => {
    const plan = planOutlineMove(tree(), "c", { kind: "before", target: "b" })!;
    expect(ids(plan.sections, "g1")).toEqual(["a", "c", "b", "s1"]);
    expect(plan.steps).toEqual([
      { id: "c", edit: { sortOrder: OUTLINE_SORT_STEP } },
      { id: "b", edit: { sortOrder: 2 * OUTLINE_SORT_STEP } },
      { id: "s1", edit: { sortOrder: 3 * OUTLINE_SORT_STEP } },
    ]);
    expect(locateOutlineNode(plan.sections, "c")!.node.userLocked).toBe(true);
  });

  it("takes the gap between neighbours when there is one, a single edit", () => {
    const s = sections({ key: "d1", nodes: [group("g1", 0, [leaf("a", 0), leaf("b", 1024), leaf("c", 2048)])] });
    const plan = planOutlineMove(s, "c", { kind: "after", target: "a" })!;
    expect(plan.steps).toEqual([{ id: "c", edit: { sortOrder: 512 } }]);
    expect(ids(plan.sections, "g1")).toEqual(["a", "c", "b"]);
  });

  it("goes below the first sibling or past the last without touching the others", () => {
    expect(planOutlineMove(tree(), "b", { kind: "before", target: "a" })!.steps).toEqual([{ id: "b", edit: { sortOrder: -OUTLINE_SORT_STEP } }]);
    expect(planOutlineMove(tree(), "a", { kind: "after", target: "s1" })!.steps).toEqual([{ id: "a", edit: { sortOrder: 3 + OUTLINE_SORT_STEP } }]);
  });

  it("moves into another group as its last child, naming the new parent", () => {
    const plan = planOutlineMove(tree(), "a", { kind: "into", target: "g2" })!;
    expect(plan.steps).toEqual([{ id: "a", edit: { sortOrder: 10 + OUTLINE_SORT_STEP, parentId: "g2" } }]);
    expect(ids(plan.sections, "g2")).toEqual(["d", "a"]);
    expect(ids(plan.sections, "g1")).toEqual(["b", "c", "s1"]);
    expect(locateOutlineNode(plan.sections, "a")!.node.parentId).toBe("g2");
  });

  it("moves into a subgroup, and beside a row of another group", () => {
    expect(planOutlineMove(tree(), "d", { kind: "into", target: "s1" })!.steps[0]).toEqual({ id: "d", edit: { sortOrder: OUTLINE_SORT_STEP, parentId: "s1" } });
    const beside = planOutlineMove(tree(), "d", { kind: "after", target: "x" })!;
    expect(beside.steps[0]!.edit.parentId).toBe("s1");
    expect(ids(beside.sections, "s1")).toEqual(["x", "d"]);
  });

  it("moves an item to the top level with move_to_root", () => {
    const plan = planOutlineMove(tree(), "a", { kind: "after", target: "r" })!;
    expect(plan.steps[0]).toEqual({ id: "a", edit: { sortOrder: 5 + OUTLINE_SORT_STEP, moveToRoot: true } });
    expect(ids(plan.sections, "")).toEqual(["g1", "g2", "r", "a"]);
  });

  it("turns a group moved under another into a subgroup, and a subgroup moved to the top into a group", () => {
    const under = planOutlineMove(tree(), "g2", { kind: "into", target: "g1" })!;
    expect(under.steps[0]!.edit).toMatchObject({ parentId: "g1", kind: "subgroup" });
    const top = planOutlineMove(tree(), "s1", { kind: "before", target: "g2" })!;
    expect(top.steps[0]!.edit).toMatchObject({ moveToRoot: true, kind: "group" });
    expect(locateOutlineNode(top.sections, "s1")!.node.kind).toBe("group");
  });

  it("refuses a drop on itself, under itself, into an item, or where it already is", () => {
    expect(planOutlineMove(tree(), "a", { kind: "before", target: "a" })).toBeNull();
    expect(planOutlineMove(tree(), "g1", { kind: "into", target: "s1" })).toBeNull();
    expect(planOutlineMove(tree(), "g1", { kind: "after", target: "x" })).toBeNull();
    expect(planOutlineMove(tree(), "a", { kind: "into", target: "b" })).toBeNull();
    expect(planOutlineMove(tree(), "b", { kind: "after", target: "a" })).toBeNull();
    expect(planOutlineMove(tree(), "b", { kind: "before", target: "c" })).toBeNull();
  });

  it("never moves a row to another direction or another day of the feed", () => {
    const two = sections({ key: "d1", nodes: [group("g1", 0, [leaf("a", 0)])] }, { key: "d2", nodes: [group("h1", 0, [leaf("z", 0, { direction_id: "d2" })], { direction_id: "d2" })] });
    expect(planOutlineMove(two, "a", { kind: "into", target: "h1" })).toBeNull();
    const days = sections({ key: "today", nodes: [group("g1", 0, [leaf("a", 0)])] }, { key: "yesterday", nodes: [group("g1", 0, [leaf("b", 1)])] });
    expect(planOutlineMove(days, "a", { kind: "after", target: "b" })).toBeNull();
    const mixed = sections({ key: "today", nodes: [group("g1", 0, [leaf("a", 0)]), group("h1", 0, [leaf("z", 0, { direction_id: "d2" })], { direction_id: "d2" })] });
    expect(planOutlineMove(mixed, "a", { kind: "into", target: "h1" })).toBeNull();
  });

  it("moves into the copy of a group drawn in the row's own day", () => {
    const days = sections({ key: "today", nodes: [group("g1", 0, [leaf("a", 0)])] }, { key: "yesterday", nodes: [group("g1", 0, [leaf("b", 1)]), group("g2", 1, [leaf("c", 0)])] });
    const plan = planOutlineMove(days, "c", { kind: "into", target: "g1" })!;
    expect(plan.steps[0]).toEqual({ id: "c", edit: { sortOrder: 1 + OUTLINE_SORT_STEP, parentId: "g1" } });
    expect(ids([plan.sections[1]!], "g1")).toEqual(["b", "c"]);
    expect(ids([plan.sections[0]!], "g1")).toEqual(["a"]);
  });

  it("orders among its own direction's top level only, in a day that shows several directions", () => {
    const mixed = sections({ key: "today", nodes: [group("g1", 0, []), group("h1", 0, [], { direction_id: "d2" }), group("g2", 1, [])] });
    const plan = planOutlineMove(mixed, "g2", { kind: "before", target: "g1" })!;
    expect(plan.steps).toEqual([{ id: "g2", edit: { sortOrder: -OUTLINE_SORT_STEP } }]);
  });
});

describe("planOutlineStep (arrow keys)", () => {
  it("moves one place up or down among its siblings, and not past either end", () => {
    expect(ids(planOutlineStep(tree(), "b", -1)!.sections, "g1")).toEqual(["b", "a", "c", "s1"]);
    expect(ids(planOutlineStep(tree(), "b", 1)!.sections, "g1")).toEqual(["a", "c", "b", "s1"]);
    expect(planOutlineStep(tree(), "a", -1)).toBeNull();
    expect(planOutlineStep(tree(), "x", 1)).toBeNull();
  });
});

describe("canDropOutline", () => {
  it("takes items, not groups, on the New outline zone", () => {
    expect(canDropOutline(tree(), "a", { kind: "new-group" })).toBe(true);
    expect(canDropOutline(tree(), "g1", { kind: "new-group" })).toBe(false);
    expect(canDropOutline(tree(), "a", { kind: "into", target: "g2" })).toBe(true);
  });

  it("plans the move into a new group drawn at the top level of the row's section", () => {
    const g = parseOutlineAnswer({ sections: [{ key: "d1", nodes: [group("new", 9, [])] }] }).sections[0]!.nodes[0]!;
    const drawn = withOutlineGroup(tree(), "a", g);
    const plan = planOutlineMove(drawn, "a", { kind: "into", target: "new" })!;
    expect(ids(plan.sections, "new")).toEqual(["a"]);
    expect(plan.steps[0]!.edit.parentId).toBe("new");
  });
});

describe("merging groups", () => {
  it("offers the other groups and subgroups of the direction, never the group itself or what is inside it", () => {
    expect(outlineMergeTargets(tree(), "g1").map((n) => n.id)).toEqual(["g2"]);
    expect(outlineMergeTargets(tree(), "g2").map((n) => n.id)).toEqual(["g1", "s1"]);
    expect(outlineMergeTargets(tree(), "a")).toEqual([]);
  });

  it("moves every child, in order, to the end of the target and draws the source gone", () => {
    const plan = planOutlineMerge(tree(), "g1", "g2")!;
    expect(plan.steps).toEqual([
      { id: "a", edit: { parentId: "g2", sortOrder: 10 + OUTLINE_SORT_STEP } },
      { id: "b", edit: { parentId: "g2", sortOrder: 10 + 2 * OUTLINE_SORT_STEP } },
      { id: "c", edit: { parentId: "g2", sortOrder: 10 + 3 * OUTLINE_SORT_STEP } },
      { id: "s1", edit: { parentId: "g2", sortOrder: 10 + 4 * OUTLINE_SORT_STEP } },
    ]);
    expect(ids(plan.sections, "g2")).toEqual(["d", "a", "b", "c", "s1"]);
    expect(locateOutlineNode(plan.sections, "g1")).toBeNull();
  });

  it("refuses a target inside the source", () => {
    expect(planOutlineMerge(tree(), "g1", "s1")).toBeNull();
  });
});

describe("planOutlineMergeRest", () => {
  const all = () => sections({ key: "d1", nodes: [group("g1", 0, [leaf("a", 0)]), group("g2", 1, [leaf("d", 10)])] });
  const cleared = () => sections({ key: "d1", nodes: [group("g1", 0, [
    leaf("a", 0, { cleared_at: "2026-12-21T10:00:00Z" }),
    group("s1", 3, [leaf("x", 0, { cleared_at: "2026-12-21T10:00:00Z" })], { kind: "subgroup" }),
    group("h", 4, [leaf("y", 0, { cleared_at: "2026-12-21T10:00:00Z" })]),
    leaf("z", 5, { cleared_at: "2026-12-21T10:00:00Z" }),
  ])] });

  it("moves every child of source the plan does not, after the moved ones, a group among them as a subgroup", () => {
    const plan = planOutlineMerge(all(), "g1", "g2")!;
    expect(plan.steps).toEqual([{ id: "a", edit: { parentId: "g2", sortOrder: 10 + OUTLINE_SORT_STEP } }]);
    expect(planOutlineMergeRest(plan, cleared(), "g1", "g2")).toEqual([
      { id: "s1", edit: { parentId: "g2", sortOrder: 10 + 2 * OUTLINE_SORT_STEP } },
      { id: "h", edit: { parentId: "g2", sortOrder: 10 + 3 * OUTLINE_SORT_STEP, kind: "subgroup" } },
      { id: "z", edit: { parentId: "g2", sortOrder: 10 + 4 * OUTLINE_SORT_STEP } },
    ]);
  });

  it("moves nothing when Cleared does not hold source", () => {
    const plan = planOutlineMerge(all(), "g1", "g2")!;
    expect(planOutlineMergeRest(plan, sections({ key: "d1", nodes: [] }), "g1", "g2")).toEqual([]);
  });
});
