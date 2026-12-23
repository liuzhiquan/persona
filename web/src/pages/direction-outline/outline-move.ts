// Moving outline nodes (#38708 Phase 3): where a dragged row lands, the edits that put it there and the tree drawn
// ahead of the hub's answer. Pure, so the drag, the arrow keys and the group merge share one set of rules.
//
// The hub keeps each node's parent and sort_order (lower first; ties fall back to creation order) and checks nothing
// else about a move, so the rules live here: a node only moves within its own direction and the section it is drawn
// in (a day of the daily feed holds other days' groups too), never under itself or an item, and a group that moves
// under another becomes a subgroup (a subgroup moved to the top level a group again).
import { isOutlineLeaf, type OutlineKind, type OutlineNode, type OutlineNodeEdit, type OutlineSection } from "../../lib/overview-outline";

/** Where a drag ends: beside a row (above or below it), into a group or subgroup (as its last child), or on the
 *  "+ New outline" zone (a new group made for the row). */
export type OutlineDrop = { kind: "before" | "after" | "into"; target: string } | { kind: "new-group" };

export interface OutlineEditStep {
  id: string;
  edit: OutlineNodeEdit;
}

/** The edits a move sends (in order) and the sections to draw until the hub answers. */
export interface OutlineMovePlan {
  steps: OutlineEditStep[];
  sections: OutlineSection[];
}

/** The gap left between siblings renumbered by a move, so the next moves among them change one row only. */
export const OUTLINE_SORT_STEP = 1024;

interface Place {
  section: number;
  node: OutlineNode;
  /** The group or subgroup holding it; null at the top level. */
  parent: OutlineNode | null;
  /** Every group above it, nearest first. */
  ancestors: string[];
}

/** Finds a node in the sections drawn (only in section `only` when given: the daily feed draws a group once a day). */
export function locateOutlineNode(sections: readonly OutlineSection[], id: string, only?: number): Place | null {
  const walk = (nodes: readonly OutlineNode[], section: number, parent: OutlineNode | null, ancestors: string[]): Place | null => {
    for (const node of nodes) {
      if (node.id === id) return { section, node, parent, ancestors };
      if (node.children.length) {
        const hit = walk(node.children, section, node, [node.id, ...ancestors]);
        if (hit) return hit;
      }
    }
    return null;
  };
  for (let i = 0; i < sections.length; i++) {
    if (only !== undefined && i !== only) continue;
    const hit = walk(sections[i]!.nodes, i, null, []);
    if (hit) return hit;
  }
  return null;
}

const kindAt = (node: OutlineNode, parent: string): OutlineKind => (isOutlineLeaf(node) ? node.kind : parent ? "subgroup" : "group");

/** Sort orders for siblings (the moved one among them, at its new place) that keep every other sibling where it is
 *  when there is room, and otherwise renumber them OUTLINE_SORT_STEP apart. */
function orders(siblings: readonly OutlineNode[], moved: OutlineNode, at: number): Map<string, number> {
  const out = new Map<string, number>();
  const prev = siblings[at - 1]?.sortOrder;
  const next = siblings[at]?.sortOrder;
  if (prev === undefined && next === undefined) out.set(moved.id, moved.sortOrder);
  else if (prev === undefined) out.set(moved.id, next! - OUTLINE_SORT_STEP);
  else if (next === undefined) out.set(moved.id, prev + OUTLINE_SORT_STEP);
  else if (next - prev > 1) out.set(moved.id, prev + Math.floor((next - prev) / 2));
  else {
    const line = [...siblings.slice(0, at), moved, ...siblings.slice(at)];
    const base = siblings[0]!.sortOrder;
    line.forEach((n, i) => {
      const order = base + i * OUTLINE_SORT_STEP;
      if (n.id === moved.id || n.sortOrder !== order) out.set(n.id, order);
    });
  }
  return out;
}

const mapNodes = (nodes: readonly OutlineNode[], f: (n: OutlineNode) => OutlineNode): OutlineNode[] =>
  nodes.map((n) => {
    const m = f(n);
    return m.children.length ? { ...m, children: mapNodes(m.children, f) } : m;
  });

const removeNode = (nodes: readonly OutlineNode[], id: string): OutlineNode[] =>
  nodes.filter((n) => n.id !== id).map((n) => (n.children.length ? { ...n, children: removeNode(n.children, id) } : n));

/** Puts node into the children of parent ("" the section's top level) at index, the rest of the list unchanged. */
function insertNode(nodes: readonly OutlineNode[], parent: string, node: OutlineNode, index: (list: readonly OutlineNode[]) => number): OutlineNode[] {
  const into = (list: readonly OutlineNode[]) => {
    const at = Math.max(0, Math.min(index(list), list.length));
    return [...list.slice(0, at), node, ...list.slice(at)];
  };
  if (!parent) return into(nodes);
  return mapNodes(nodes, (n) => (n.id === parent ? { ...n, children: into(n.children) } : n));
}

/** Whether a drag of drag may end at drop (the "+ New outline" zone takes items only). */
export function canDropOutline(sections: readonly OutlineSection[], drag: string, drop: OutlineDrop): boolean {
  if (drop.kind === "new-group") {
    const from = locateOutlineNode(sections, drag);
    return !!from && isOutlineLeaf(from.node);
  }
  return planOutlineMove(sections, drag, drop) !== null;
}

/** The edits that move drag to drop and the tree drawn meanwhile; null when the drop is not allowed or moves nothing.
 *  The "+ New outline" zone is planned once its group exists (planOutlineMove with "into" the new group). */
export function planOutlineMove(sections: readonly OutlineSection[], drag: string, drop: OutlineDrop): OutlineMovePlan | null {
  if (drop.kind === "new-group" || drop.target === drag) return null;
  const from = locateOutlineNode(sections, drag);
  const to = from && locateOutlineNode(sections, drop.target, from.section);
  if (!from || !to || from.section !== to.section || from.node.directionId !== to.node.directionId) return null;
  if (to.ancestors.includes(drag)) return null; // never under itself
  if (drop.kind === "into" && isOutlineLeaf(to.node)) return null;
  const container = drop.kind === "into" ? to.node : to.parent;
  const parent = container?.id ?? "";
  const list = container ? container.children : sections[from.section]!.nodes;
  // Only the moved node's direction orders among itself (a day of the feed can show several directions' top levels).
  const siblings = list.filter((n) => n.id !== drag && n.directionId === from.node.directionId);
  const at = drop.kind === "into" ? siblings.length : siblings.findIndex((n) => n.id === to.node.id) + (drop.kind === "after" ? 1 : 0);
  const sameParent = (from.parent?.id ?? "") === parent;
  if (sameParent) {
    const now = list.filter((n) => n.directionId === from.node.directionId).findIndex((n) => n.id === drag);
    if (now === at) return null; // already there
  }
  const order = orders(siblings, from.node, at);
  const kind = kindAt(from.node, parent);
  const moveEdit: OutlineNodeEdit = { sortOrder: order.get(drag)! };
  if (!sameParent) {
    if (parent) moveEdit.parentId = parent;
    else moveEdit.moveToRoot = true;
  }
  if (kind !== from.node.kind) moveEdit.kind = kind;
  const steps: OutlineEditStep[] = [{ id: drag, edit: moveEdit }];
  for (const [id, sortOrder] of order) if (id !== drag) steps.push({ id, edit: { sortOrder } });

  const moved: OutlineNode = { ...from.node, parentId: parent, kind, sortOrder: order.get(drag)!, userLocked: true };
  const nodes = insertNode(removeNode(sections[from.section]!.nodes, drag), parent, moved, (rest) => {
    if (drop.kind === "into") return rest.length;
    const i = rest.findIndex((n) => n.id === to.node.id);
    return drop.kind === "after" ? i + 1 : i;
  });
  const renumbered = mapNodes(nodes, (n) => (n.id !== drag && order.has(n.id) ? { ...n, sortOrder: order.get(n.id)!, userLocked: true } : n));
  return { steps, sections: sections.map((s, i) => (i === from.section ? { ...s, nodes: renumbered } : s)) };
}

/** The arrow keys' move: one place up (-1) or down (1) among the node's siblings of its direction. */
export function planOutlineStep(sections: readonly OutlineSection[], id: string, delta: -1 | 1): OutlineMovePlan | null {
  const from = locateOutlineNode(sections, id);
  if (!from) return null;
  const list = (from.parent ? from.parent.children : sections[from.section]!.nodes).filter((n) => n.directionId === from.node.directionId);
  const i = list.findIndex((n) => n.id === id);
  const next = list[i + delta];
  return next ? planOutlineMove(sections, id, { kind: delta < 0 ? "before" : "after", target: next.id }) : null;
}

/** Draws a new group (the hub's answer to POST /nodes) at the top level of the section showing drag, so the drag can
 *  then move into it. */
export function withOutlineGroup(sections: readonly OutlineSection[], drag: string, group: OutlineNode): OutlineSection[] {
  const from = locateOutlineNode(sections, drag);
  const at = from ? from.section : 0;
  return sections.map((s, i) => (i === at ? { ...s, nodes: [...s.nodes, { ...group, children: [] }] } : s));
}

/** Draws a new empty group at the end of its direction's section (or the first section, the one-direction feed). */
export function addOutlineGroup(sections: readonly OutlineSection[], group: OutlineNode): OutlineSection[] {
  const at = Math.max(0, sections.findIndex((s) => s.key === group.directionId));
  return sections.map((s, i) => (i === at ? { ...s, nodes: [...s.nodes, { ...group, children: [] }] } : s));
}

/** The groups and subgroups source can be merged into: the others of its direction in its section, not inside it. */
export function outlineMergeTargets(sections: readonly OutlineSection[], source: string): OutlineNode[] {
  const from = locateOutlineNode(sections, source);
  if (!from || isOutlineLeaf(from.node)) return [];
  // every group and subgroup of the section, with whether it is source or inside it
  const groups = (nodes: readonly OutlineNode[], inside: boolean): { node: OutlineNode; mine: boolean }[] =>
    nodes.filter((n) => !isOutlineLeaf(n)).flatMap((n) => {
      const mine = inside || n.id === source;
      return [{ node: n, mine }, ...groups(n.children, mine)];
    });
  return groups(sections[from.section]!.nodes, false).filter((g) => !g.mine && g.node.directionId === from.node.directionId).map((g) => g.node);
}

/** Merging source into target: every child of source moves, in order, to the end of target; source, left empty, is
 *  then cleared by the caller. null when target is not one of outlineMergeTargets. */
export function planOutlineMerge(sections: readonly OutlineSection[], source: string, target: string): OutlineMovePlan | null {
  if (!outlineMergeTargets(sections, source).some((n) => n.id === target)) return null;
  const from = locateOutlineNode(sections, source)!;
  const to = locateOutlineNode(sections, target)!;
  const last = to.node.children.reduce((m, n) => Math.max(m, n.sortOrder), to.node.children.length ? -Infinity : -OUTLINE_SORT_STEP);
  const moved = from.node.children.map((n, i): OutlineNode => ({ ...n, parentId: target, kind: kindAt(n, target), sortOrder: last + (i + 1) * OUTLINE_SORT_STEP, userLocked: true }));
  const steps = moved.map((n, i): OutlineEditStep => {
    const edit: OutlineNodeEdit = { parentId: target, sortOrder: n.sortOrder };
    if (n.kind !== from.node.children[i]!.kind) edit.kind = n.kind;
    return { id: n.id, edit };
  });
  const nodes = mapNodes(removeNode(sections[from.section]!.nodes, source), (n) => (n.id === target ? { ...n, children: [...n.children, ...moved] } : n));
  return { steps, sections: sections.map((s, i) => (i === from.section ? { ...s, nodes } : s)) };
}

/** The rest of a merge: the children of source that All does not draw (a subgroup whose rows are all cleared, a row
 *  cleared itself), read from the Cleared view of source's direction, each moved to the end of target after the
 *  ones plan moves, so clearing source afterwards takes none of them along. */
export function planOutlineMergeRest(plan: OutlineMovePlan, cleared: readonly OutlineSection[], source: string, target: string): OutlineEditStep[] {
  const from = locateOutlineNode(cleared, source);
  if (!from) return [];
  const moved = new Set(plan.steps.map((s) => s.id));
  const to = locateOutlineNode(plan.sections, target);
  let last = to?.node.children.reduce((m, n) => Math.max(m, n.sortOrder), -OUTLINE_SORT_STEP) ?? -OUTLINE_SORT_STEP;
  for (const s of plan.steps) if (s.edit.sortOrder !== undefined) last = Math.max(last, s.edit.sortOrder);
  return from.node.children.filter((n) => !moved.has(n.id)).map((n): OutlineEditStep => {
    last += OUTLINE_SORT_STEP;
    const edit: OutlineNodeEdit = { parentId: target, sortOrder: last };
    const kind = kindAt(n, target);
    if (kind !== n.kind) edit.kind = kind;
    return { id: n.id, edit };
  });
}
