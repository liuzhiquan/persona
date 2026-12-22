// The direction question outline (#38708): one component for every entry. The Overview reads every direction grouped
// by direction (or as a daily feed), a direction's detail page and its conversation read that direction as a daily
// feed, and the main conversation reads its own outline with "Show all" for every direction. The manager decides
// which rows each tab holds and counts them; this draws the tree in the flat outline look of the graph view (a 12 px
// guide per level, a 6 px status dot, quiet group eyebrows) and asks for each change.
import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { t } from "../../i18n";
import { clickIntent, type ClickIntent } from "../../lib/click-intent";
import {
  OUTLINE_VIEWS,
  outlineClient,
  outlineStamp,
  outlineTarget,
  isOutlineLeaf,
  outlineRefusedBeforeCommit,
  patchOutlineNode,
  type OutlineAnswer,
  type OutlineClient,
  type OutlineGroupBy,
  type OutlineNode,
  type OutlineSection,
  type OutlineView,
} from "../../lib/overview-outline";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { onSegmentKey, SegmentedTrack } from "../../ui/Segmented";
import { OutlineRules } from "./OutlineRules";
import { useOutlineDrag, type OutlineDragState, type OutlineDragSubject } from "./outline-drag";
import {
  addOutlineGroup,
  canDropOutline,
  locateOutlineNode,
  outlineMergeTargets,
  planOutlineMerge,
  planOutlineMergeRest,
  planOutlineMove,
  planOutlineStep,
  withOutlineGroup,
  type OutlineMovePlan,
} from "./outline-move";

/** Where the outline is drawn; it picks the default grouping and which header controls show. */
export type OutlinePlace = "overview" | "direction-chat" | "direction-detail" | "main-chat";

export interface OutlineOpenTarget {
  conversation: string;
  at: string;
  node: OutlineNode;
}

export interface DirectionOutlineProps {
  place: OutlinePlace;
  /** The direction to read ("" the main conversation); left out on the Overview, which reads every direction. */
  direction?: string;
  onOpen: (target: OutlineOpenTarget) => void;
  /** Opens a direction's detail page (a direction header on the Overview). */
  onOpenDirection?: (direction: string) => void;
  /** Closes a pinned outline; left out where the outline cannot be closed. */
  onClose?: () => void;
  /** The manager whose outline this is (a `?manager=` page, another assistant's conversation); every read and change
   *  names it, and a new one reads afresh. Left out: the switcher's pick. */
  manager?: string;
  client?: OutlineClient;
  now?: () => Date;
}

/** How long the in-place Undo stays after a clear. */
export const OUTLINE_UNDO_MS = 5000;

const STATUS_MARK: Record<OutlineNode["status"], string> = {
  concluded: "bg-ink-3",
  in_progress: "bg-accent",
  blocked: "bg-orange",
  interrupted: "",
};

interface Undo {
  node: OutlineNode;
  /** It was cleared by a double press on ✓, which also marked it read. */
  acked: boolean;
}

/** The identity of one read of the outline: its scope, grouping, view and manager. */
function outlineQueryKey(scope: string | undefined, groupBy: OutlineGroupBy, view: OutlineView, manager: string | undefined): string {
  return JSON.stringify([scope ?? null, groupBy, view, manager ?? null]);
}

function defaultGroupBy(place: OutlinePlace): OutlineGroupBy {
  return place === "overview" || place === "main-chat" ? "direction" : "day";
}

/** The queue every change of the tree's shape (a move, a new group, a merge) goes through: one after another, each
 *  sent once the one before it has landed. */
const STRUCTURE = "\u0000structure";
/** The id a new group is drawn under until the hub has made it; nothing is dropped on it or sent for it. */
const DRAFT_PREFIX = "outline-draft:";
const isDraft = (id: string) => id.startsWith(DRAFT_PREFIX);

function draftGroup(id: string, directionId: string, title: string): OutlineNode {
  return { id, directionId, parentId: "", sortOrder: Number.MAX_SAFE_INTEGER, activityDate: "", kind: "group", sourceKind: "chat", title, summary: "",
    status: "in_progress", sourceConversationId: "", sourceMessageAnchor: "", sourceTodoId: "", revision: 1, read: false, ackedAt: null, clearedAt: null,
    userAdded: true, userLocked: true, updatedAt: null, children: [] };
}

export function DirectionOutline({ place, direction, onOpen, onOpenDirection, onClose, manager, client = outlineClient, now = () => new Date() }: DirectionOutlineProps) {
  const [view, setView] = useState<OutlineView>("all");
  const [groupBy, setGroupBy] = useState<OutlineGroupBy>(defaultGroupBy(place));
  const [showAll, setShowAll] = useState(false);
  // The answer, the manager it was read from and the query it answers: another manager's rows are never drawn while
  // this one's are read, and a refused change puts back a tree only over the query it was drawn for.
  const [read, setRead] = useState<{ manager?: string; query: string; answer: OutlineAnswer } | null>(null);
  const [failed, setFailed] = useState(false);
  const [changeFailed, setChangeFailed] = useState(false);
  const [rules, setRules] = useState(false);
  const [creating, setCreating] = useState(false);
  const [undos, setUndos] = useState<ReadonlyMap<string, Undo>>(new Map());
  const timers = useRef(new Map<string, ReturnType<typeof setTimeout>>());
  // Each node's changes run one after another: an Undo waits for the clear it undoes to land.
  const queue = useRef(new Map<string, Promise<unknown>>());
  const seq = useRef(0);
  // The manager generation: a change begun under one manager never puts anything back, says it failed or reads again
  // once another manager's outline is on screen (docs/lessons/web.md, "Profile selections do not follow the catalog
  // revision").
  const managerGen = useRef(0);
  // The latest change of each node's read mark or title: only it may put back what it drew (an older refused rename
  // never draws its title over a newer one), and only the latest change of the tree's shape puts its tree back.
  const nodeOps = useRef(new Map<string, number>());
  const opSeq = useRef(0);
  const structureOp = useRef(0);
  const draftSeq = useRef(0);
  const alive = useRef(true);
  const sectionRef = useRef<HTMLElement>(null);
  const focusHandle = useRef<string | null>(null);
  const answer = read && read.manager === manager ? read.answer : null;
  const setAnswer = (f: (a: OutlineAnswer | null) => OutlineAnswer | null) =>
    setRead((r) => {
      const next = f(r?.answer ?? null);
      return next && r ? { ...r, answer: next } : null;
    });
  const setSections = (f: (s: OutlineSection[]) => OutlineSection[]) => setAnswer((a) => (a ? { ...a, sections: f(a.sections) } : a));

  // The main conversation reads its own outline until "Show all" widens it to every direction.
  const scope = place === "main-chat" ? (showAll ? undefined : (direction ?? "")) : direction;
  const effectiveGroupBy: OutlineGroupBy = place === "main-chat" ? (showAll ? "direction" : "day") : groupBy;
  // The identity of the query on screen: a tree drawn for another query is never put back over this one.
  const queryKey = outlineQueryKey(scope, effectiveGroupBy, view, manager);
  const queryKeyRef = useRef(queryKey);
  queryKeyRef.current = queryKey;

  const reload = useCallback(async () => {
    const mine = ++seq.current;
    try {
      const next = await client.list({ direction: scope, groupBy: effectiveGroupBy, view }, manager);
      if (mine !== seq.current) return;
      setRead({ manager, query: outlineQueryKey(scope, effectiveGroupBy, view, manager), answer: next });
      setFailed(false);
    } catch {
      if (mine === seq.current) setFailed(true);
    }
  }, [client, scope, effectiveGroupBy, view, manager]);
  // Work that finishes later (a change, an Undo's end) reads with the query on screen then, never the one it began on.
  const latestReload = useRef(reload);
  latestReload.current = reload;
  const refresh = () => latestReload.current();

  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  useEffect(() => {
    managerGen.current++;
  }, [manager]);

  useEffect(() => {
    void reload();
  }, [reload]);

  // Another view, scope, grouping or manager: the Undo offers of the last one go, with their timers, so none of them
  // reads the outline again over this one. A change still on its way began on the last query, and the new list may
  // be answered before it lands: once every such change has landed, the outline is read again with the query on
  // screen then, unless the manager changed meanwhile (that outline is not this one).
  useEffect(() => {
    const pending = timers.current;
    const inFlight = queue.current;
    return () => {
      for (const h of pending.values()) clearTimeout(h);
      pending.clear();
      setUndos((m) => (m.size ? new Map() : m));
      const writes = [...inFlight.values()];
      if (!writes.length) return;
      const gen = managerGen.current;
      void Promise.allSettled(writes).then(() => {
        if (alive.current && managerGen.current === gen) void latestReload.current();
      });
    };
  }, [scope, effectiveGroupBy, view, manager]);

  // An arrow key moved a row: its handle keeps the focus, wherever the row is drawn now.
  useEffect(() => {
    const id = focusHandle.current;
    if (!id) return;
    focusHandle.current = null;
    const handles = sectionRef.current?.querySelectorAll<HTMLElement>("[data-outline-handle]") ?? [];
    [...handles].find((h) => h.dataset.outlineHandle === id)?.focus();
  }, [read]);

  const patch = (id: string, p: Partial<OutlineNode>) => setSections((sections) => sections.map((s) => ({ ...s, nodes: patchOutlineNode(s.nodes, id, p) })));

  /** Marks the latest change of a node; the returned check says whether it still is. */
  const claim = (id: string) => {
    const op = ++opSeq.current;
    nodeOps.current.set(id, op);
    return () => nodeOps.current.get(id) === op;
  };

  const dropUndo = useCallback((id: string) => {
    const h = timers.current.get(id);
    if (h) clearTimeout(h);
    timers.current.delete(id);
    setUndos((m) => {
      if (!m.has(id)) return m;
      const next = new Map(m);
      next.delete(id);
      return next;
    });
  }, []);

  /** Runs a node's change after the ones already sent for it. */
  const serial = (id: string, work: () => Promise<unknown>): Promise<unknown> => {
    const next = (queue.current.get(id) ?? Promise.resolve()).catch(() => {}).then(work);
    queue.current.set(id, next);
    void next.catch(() => {}).finally(() => {
      if (queue.current.get(id) === next) queue.current.delete(id);
    });
    return next;
  };

  const offerUndo = (node: OutlineNode, acked: boolean) => {
    setUndos((m) => new Map(m).set(node.id, { node, acked }));
    const prev = timers.current.get(node.id);
    if (prev) clearTimeout(prev);
    timers.current.set(node.id, setTimeout(() => {
      dropUndo(node.id);
      // read once the clear has landed, so a slow one is not drawn back as still there
      void serial(node.id, refresh);
    }, OUTLINE_UNDO_MS));
  };

  // A change the manager refused: put back what was drawn ahead of it, say so, and read what the manager holds once
  // the changes queued with it have landed. Not when another manager's outline is on screen by then: nothing of it is.
  const run = async (work: () => Promise<unknown>, undoLocal?: () => void, key = STRUCTURE) => {
    const gen = managerGen.current;
    setChangeFailed(false);
    try {
      await work();
    } catch {
      if (!alive.current || gen !== managerGen.current) return;
      undoLocal?.();
      setChangeFailed(true);
      void serial(key, refresh);
    }
  };

  const toggleRead = (node: OutlineNode) => {
    const latest = claim(node.id);
    patch(node.id, { read: !node.read });
    return run(() => serial(node.id, async () => {
      await client.ack(node.id, !node.read, manager);
      await refresh();
    }), () => latest() && patch(node.id, { read: node.read }), node.id);
  };

  const readAndClear = (node: OutlineNode) => {
    offerUndo(node, !node.read);
    return run(() => serial(node.id, async () => {
      if (!node.read) await client.ack(node.id, true, manager);
      await client.clear(node.id, manager);
    }), () => dropUndo(node.id), node.id);
  };

  const clearOne = (node: OutlineNode) => {
    offerUndo(node, false);
    return run(() => serial(node.id, () => client.clear(node.id, manager)), () => dropUndo(node.id), node.id);
  };

  const undo = (u: Undo) => {
    dropUndo(u.node.id);
    // after the clear (and its read) it undoes: put back first, then unread
    return run(() => serial(u.node.id, async () => {
      await client.restore(u.node.id, manager);
      if (u.acked) await client.ack(u.node.id, false, manager);
      await refresh();
    }), undefined, u.node.id);
  };

  const restore = (node: OutlineNode) =>
    run(() => serial(node.id, async () => {
      await client.restore(node.id, manager);
      await refresh();
    }), undefined, node.id);

  const rename = (node: OutlineNode, title: string) => {
    const next = title.trim();
    if (!next || next === node.title || isDraft(node.id)) return Promise.resolve();
    const latest = claim(node.id);
    patch(node.id, { title: next });
    return run(() => serial(node.id, () => client.edit(node.id, { title: next }, manager)), () => latest() && patch(node.id, { title: node.title }), node.id);
  };

  const clearRead = () =>
    run(async () => {
      await client.clearRead(scope, manager);
      await refresh();
    });

  /** A change of the tree's shape: drawn at once, sent after the ones before it, and the outline read again once it is
   *  the last one. Refused, the tree drawn before it comes back unless a later one has drawn over it since. */
  const structural = (draw: (s: OutlineSection[]) => OutlineSection[], work: (latest: () => boolean) => Promise<unknown>) => {
    const op = ++structureOp.current;
    const latest = () => structureOp.current === op;
    const before = answer?.sections;
    // the query the tree on screen answers (New group may be switching to All: then not the one on screen any more)
    const startedQuery = read?.query;
    setSections(draw);
    return run(() => serial(STRUCTURE, () => work(latest)), () => {
      // another view, scope or grouping since: its own read is drawn, and only the authoritative read corrects it
      if (latest() && queryKeyRef.current === startedQuery && before) setSections(() => before);
    });
  };

  const sendPlan = (plan: OutlineMovePlan) =>
    structural(() => plan.sections, async (latest) => {
      for (const step of plan.steps) await client.edit(step.id, step.edit, manager);
      if (latest()) await refresh();
    });

  // "+ New outline": the row moves into a new group of its own direction, named after it (renamed in place later).
  // The group is made first; when the move is refused, the group goes again (to Cleared) and the outline is read.
  const splitOut = (id: string) => {
    const from = answer && locateOutlineNode(answer.sections, id);
    if (!from || !isOutlineLeaf(from.node)) return;
    const draft = `${DRAFT_PREFIX}${++draftSeq.current}`;
    const { directionId, title } = from.node;
    return structural((s) => {
      const drawn = withOutlineGroup(s, id, draftGroup(draft, directionId, title));
      return planOutlineMove(drawn, id, { kind: "into", target: draft })?.sections ?? drawn;
    }, async (latest) => {
      const group = await client.add({ directionId, kind: "group", title }, manager);
      try {
        await client.edit(id, { parentId: group.id, sortOrder: 0 }, manager);
      } catch (e) {
        // A refusal the hub answered (4xx) moved nothing: the new group goes again. A lost answer or a 5xx may come
        // after the move was saved: the group is cleared only once a read shows it there, empty, without the row, and
        // a read that finds the row in it is a split that worked. All draws a group with nothing stored under it only,
        // so an empty group there has no cleared rows either.
        if (!outlineRefusedBeforeCommit(e)) {
          const now = await client.list({ direction: directionId, view: "all", groupBy: "direction" }, manager).catch(() => null);
          const made = now && locateOutlineNode(now.sections, group.id);
          if (now && locateOutlineNode(now.sections, id)?.parent?.id === group.id) {
            if (latest()) await refresh();
            return;
          }
          if (!made || made.node.children.length > 0) throw e;
        }
        await client.clear(group.id, manager).catch(() => {});
        throw e;
      }
      if (latest()) await refresh();
    });
  };

  const createGroup = (directionId: string, title: string) => {
    const name = title.trim();
    if (!name) return;
    setCreating(false);
    // an empty group shows in All (and Cleared) only
    if (view !== "all") setView("all");
    const draft = `${DRAFT_PREFIX}${++draftSeq.current}`;
    return structural((s) => addOutlineGroup(s, draftGroup(draft, directionId, name)), async (latest) => {
      await client.add({ directionId, kind: "group", title: name }, manager);
      if (latest()) await refresh();
    });
  };

  // Merging is offered in All by direction only: there every child of a group is drawn, so none is left behind in
  // the group that is cleared once empty.
  const mergeOn = view === "all" && answer?.groupBy === "direction";
  const mergeTargets = (id: string) => (answer && mergeOn ? outlineMergeTargets(answer.sections, id).filter((n) => !isDraft(n.id)) : []);
  const merge = (source: string, target: string) => {
    const plan = answer && planOutlineMerge(answer.sections, source, target);
    if (!plan) return;
    return structural(() => plan.sections, async (latest) => {
      // All leaves out a child holding only cleared rows and a cleared row itself: they move too before source is
      // cleared, or clearing it would take them along. Cleared is read before any edit, so a failed read changes
      // nothing; a failed move leaves source in place, and the outline is read.
      const directionId = locateOutlineNode(plan.sections, target)?.node.directionId;
      const cleared = await client.list({ direction: directionId, view: "cleared", groupBy: "direction" }, manager);
      const rest = planOutlineMergeRest(plan, cleared.sections, source, target);
      for (const step of plan.steps) await client.edit(step.id, step.edit, manager);
      for (const step of rest) await client.edit(step.id, step.edit, manager);
      await client.clear(source, manager);
      if (latest()) await refresh();
    });
  };

  // Dragging: in every view but Cleared (nothing there has a place to keep).
  const dragOn = view !== "cleared" && answer !== null;
  const dragging = useOutlineDrag({
    canDrop: (subject, at) => !!answer && !isDraft(subject.id) && (at.kind === "new-group" || !isDraft(at.target)) && canDropOutline(answer.sections, subject.id, at),
    onDrop: (subject, at) => {
      if (!answer) return;
      if (at.kind === "new-group") return void splitOut(subject.id);
      const plan = planOutlineMove(answer.sections, subject.id, at);
      if (plan) void sendPlan(plan);
    },
    onStep: (subject, delta) => {
      const plan = answer && planOutlineStep(answer.sections, subject.id, delta);
      if (!plan) return;
      focusHandle.current = subject.id;
      void sendPlan(plan);
    },
  });
  const drag = dragOn ? dragging.drag : null;
  // The daily feed draws a group once for every day it has rows in, so there only rows are dragged.
  const dragUi: DragUi = { enabled: dragOn, groups: answer?.groupBy === "direction", drag, handleDown: dragging.handleDown, handleKey: dragging.handleKey };
  const dragsItem = !!drag && !!answer && isOutlineLeaf(locateOutlineNode(answer.sections, drag.id)?.node ?? { kind: "group" });

  const counts = answer?.counts;
  const directions = useMemo(() => (answer?.groupBy === "direction" ? answer.sections.map((s) => ({ id: s.key, label: sectionLabel(s, "direction") })) : []), [answer]);
  const canCreate = view !== "cleared" && (scope !== undefined || directions.length > 0);
  const empty = answer !== null && answer.sections.every((s) => s.nodes.length === 0);
  const rowProps: RowActions = { view, now, undos, onOpen, toggleRead, readAndClear, clearOne, undo, restore, rename, drag: dragUi, mergeTargets, merge };

  return (
    <section ref={sectionRef} data-direction-outline={place} aria-label={t("direction-outline.title")}
      className={cx("flex min-w-0 flex-col gap-1.5", drag && "select-none")}>
      <header className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <h2 className="text-meta font-medium text-ink">{t("direction-outline.title")}</h2>
        <div className="ms-auto flex items-center gap-1">
          {place === "overview" && (
            <div role="group" aria-label={t("direction-outline.group_by")} className="flex items-center gap-0.5">
              {(["direction", "day"] as const).map((g) => (
                <button key={g} type="button" aria-pressed={groupBy === g} onClick={() => setGroupBy(g)}
                  className={`rounded-control px-1.5 py-0.5 text-submeta transition-colors hover:bg-hover ${groupBy === g ? "text-ink" : "text-ink-3"}`}>
                  {t(g === "direction" ? "direction-outline.by_direction" : "direction-outline.by_day")}
                </button>
              ))}
            </div>
          )}
          {place === "main-chat" && (
            <button type="button" aria-pressed={showAll} onClick={() => setShowAll((v) => !v)}
              className="rounded-control px-1.5 py-0.5 text-submeta text-ink-3 transition-colors hover:bg-hover hover:text-ink">
              {t(showAll ? "direction-outline.show_mine" : "direction-outline.show_all")}
            </button>
          )}
          {canCreate && (
            <button type="button" aria-expanded={creating} onClick={() => setCreating((v) => !v)} data-outline-new-group=""
              className="flex items-center gap-1 rounded-control px-1.5 py-0.5 text-submeta text-ink-3 transition-colors hover:bg-hover hover:text-ink">
              <Icon name="plus" size={13} aria-hidden />
              {t("direction-outline.new_group")}
            </button>
          )}
          <button type="button" disabled={!counts?.read} onClick={() => void clearRead()}
            className="rounded-control px-1.5 py-0.5 text-submeta text-accent transition-colors hover:bg-hover disabled:text-ink-3 disabled:opacity-60 disabled:hover:bg-transparent">
            {t("direction-outline.clear_read")}
          </button>
          <button type="button" aria-expanded={rules} onClick={() => setRules((v) => !v)}
            className="flex items-center gap-1 rounded-control px-1.5 py-0.5 text-submeta text-ink-3 transition-colors hover:bg-hover hover:text-ink">
            <Icon name="gear" size={13} aria-hidden />
            {t("direction-outline.rules")}
          </button>
          {onClose && (
            <button type="button" onClick={onClose} aria-label={t("direction-outline.close")} title={t("direction-outline.close")}
              className="flex size-6 items-center justify-center rounded-control text-ink-3 transition-colors hover:bg-hover hover:text-ink">
              <Icon name="x" size={13} aria-hidden />
            </button>
          )}
        </div>
      </header>

      {rules && <OutlineRules client={client} manager={manager} direction={place === "overview" || (place === "main-chat" && showAll) ? undefined : (direction ?? "")} directions={directions} onDone={() => setRules(false)} />}

      {creating && canCreate && (
        <NewGroupForm direction={scope} directions={directions} onCreate={(d, title) => void createGroup(d, title)} onCancel={() => setCreating(false)} />
      )}

      <ViewPicker view={view} counts={counts} onChange={setView} />

      {failed && <p role="alert" className="text-submeta text-red">{t("direction-outline.load_failed")}</p>}
      {changeFailed && !failed && <p role="alert" className="text-submeta text-red">{t("direction-outline.change_failed")}</p>}
      {answer === null && !failed && <p className="py-2 text-submeta text-ink-3">{t("direction-outline.loading")}</p>}
      {empty && <p className="py-2 text-submeta text-ink-3">{t(`direction-outline.empty_${view}`)}</p>}

      {answer && !empty && (
        <div className="flex flex-col">
          {answer.sections.map((s) => (
            <div key={s.key || "main"} data-outline-section={s.key} className="flex flex-col">
              <SectionHead section={s} groupBy={answer.groupBy} onOpenDirection={answer.groupBy === "direction" ? onOpenDirection : undefined} />
              {s.nodes.length === 0
                ? <p className="ps-3 pb-1 text-submeta text-ink-3">{t("direction-outline.empty_day")}</p>
                : <Tree nodes={s.nodes} {...rowProps} />}
            </div>
          ))}
        </div>
      )}

      {drag && (
        <div className="flex flex-col gap-1 pt-1">
          {dragsItem && (
            <div data-outline-drop="new" data-outline-drop-active={drag.drop?.kind === "new-group" || undefined}
              className={cx("flex items-center justify-center gap-1 rounded-control py-1.5 text-submeta transition-colors",
                drag.drop?.kind === "new-group" ? "bg-accent/10 text-accent" : "bg-inset text-ink-3")}>
              <Icon name="plus" size={13} aria-hidden />
              {t("direction-outline.new_outline_drop")}
            </div>
          )}
          {effectiveGroupBy === "day" && <p data-outline-drag-hint="" className="text-submeta text-ink-3">{t("direction-outline.drag_day_hint")}</p>}
        </div>
      )}
      {drag && <DragPreview drag={drag} />}

      <footer className="flex items-center gap-3 pt-0.5 text-submeta text-ink-3">
        <span className="flex items-center gap-1"><SourceIcon kind="task" />{t("direction-outline.source_task")}</span>
        <span className="flex items-center gap-1"><SourceIcon kind="chat" />{t("direction-outline.source_chat")}</span>
      </footer>
    </section>
  );
}

/** The row under the pointer while it is dragged, a step below and after it. */
function DragPreview({ drag }: { drag: OutlineDragState }) {
  return (
    <div aria-hidden data-outline-drag-preview="" style={{ left: drag.x, top: drag.y }}
      className="pointer-events-none fixed z-50 max-w-64 translate-x-3 translate-y-2 truncate rounded-control bg-surface px-2 py-1 text-submeta text-ink shadow-raised">
      {drag.title}
    </div>
  );
}

/** "+ New group": a name (and, where the outline shows every direction, which direction), made empty and ready to
 *  take rows. */
function NewGroupForm({ direction, directions, onCreate, onCancel }: {
  direction?: string;
  directions: readonly { id: string; label: string }[];
  onCreate: (direction: string, title: string) => void;
  onCancel: () => void;
}) {
  const [title, setTitle] = useState("");
  const [into, setInto] = useState(direction ?? directions[0]?.id ?? "");
  const submit = () => {
    if (title.trim()) onCreate(direction ?? into, title);
  };
  return (
    <form data-outline-new-group-form="" className="flex flex-wrap items-center gap-1.5"
      onSubmit={(e) => {
        e.preventDefault();
        submit();
      }}>
      {direction === undefined && directions.length > 1 && (
        <select value={into} onChange={(e) => setInto(e.target.value)} aria-label={t("direction-outline.new_group_direction")}
          className="rounded-control bg-field px-1.5 py-0.5 text-submeta text-ink">
          {directions.map((d) => <option key={d.id} value={d.id}>{d.label}</option>)}
        </select>
      )}
      <input autoFocus value={title} onChange={(e) => setTitle(e.target.value)} aria-label={t("direction-outline.new_group_name")}
        placeholder={t("direction-outline.new_group_name")} onKeyDown={(e) => e.key === "Escape" && onCancel()}
        className="min-w-0 flex-1 rounded-control bg-field px-1.5 py-0.5 text-submeta text-ink outline-none" />
      <button type="submit" disabled={!title.trim()} className="rounded-control px-1.5 py-0.5 text-submeta text-accent hover:bg-hover disabled:text-ink-3 disabled:opacity-60">
        {t("direction-outline.new_group_create")}
      </button>
      <button type="button" onClick={onCancel} className="rounded-control px-1.5 py-0.5 text-submeta text-ink-3 hover:bg-hover">{t("direction-outline.add_cancel")}</button>
    </form>
  );
}

/** The five views: which rows the manager is asked for (a filter of one list, so a radio group, not tabs), each with
 *  its count, on one line that scrolls sideways when narrow. */
function ViewPicker({ view, counts, onChange }: { view: OutlineView; counts?: OutlineAnswer["counts"]; onChange: (v: OutlineView) => void }) {
  return (
    <SegmentedTrack role="radiogroup" label={t("direction-outline.tabs")}
      className="flex w-fit max-w-full gap-0.5 overflow-x-auto rounded-control bg-inset p-0.5 shadow-hairline"
      thumbClassName="rounded-chip bg-surface shadow-btn">
      {OUTLINE_VIEWS.map((v, i) => {
        const selected = view === v;
        const count = counts?.[v] ?? 0;
        return (
          <button key={v} type="button" role="radio" aria-checked={selected} tabIndex={selected ? 0 : -1}
            data-selected={selected ? "true" : "false"} data-outline-view={v}
            onClick={() => onChange(v)}
            onKeyDown={(e) => onSegmentKey(e, i, OUTLINE_VIEWS.length, (j) => onChange(OUTLINE_VIEWS[j]!))}
            className={cx("relative z-[1] flex shrink-0 items-center gap-1 whitespace-nowrap rounded-chip px-2 py-0.5 text-submeta transition-colors",
              selected ? "font-medium text-ink" : "text-ink-3 hover:text-ink-2")}>
            {t(`direction-outline.tab_${v}`)}
            {count > 0 && <span className="tabular-nums text-ink-3">{count}</span>}
          </button>
        );
      })}
    </SegmentedTrack>
  );
}

function sectionLabel(s: OutlineSection, groupBy: OutlineGroupBy): string {
  if (groupBy === "day") return t(`direction-outline.day_${s.key === "yesterday" || s.key === "earlier" ? s.key : "today"}`);
  return s.label || (s.key === "" ? t("direction-outline.main_conversation") : s.key);
}

function SectionHead({ section, groupBy, onOpenDirection }: { section: OutlineSection; groupBy: OutlineGroupBy; onOpenDirection?: (direction: string) => void }) {
  const label = sectionLabel(section, groupBy);
  if (!onOpenDirection) return <div className="pt-2 pb-0.5 text-label font-medium text-ink-2">{label}</div>;
  return (
    <button type="button" onClick={() => onOpenDirection(section.key)} title={t("direction-outline.open_direction")}
      className="group flex items-center gap-1 self-start pt-2 pb-0.5 text-start text-label font-medium text-ink-2 hover:text-ink">
      {label}
      <Icon name="chevronRight" size={12} aria-hidden className="text-ink-3 opacity-0 transition-opacity group-hover:opacity-100" />
    </button>
  );
}

interface DragUi {
  enabled: boolean;
  /** Whether groups and subgroups move too. */
  groups: boolean;
  drag: OutlineDragState | null;
  handleDown: ReturnType<typeof useOutlineDrag>["handleDown"];
  handleKey: ReturnType<typeof useOutlineDrag>["handleKey"];
}

interface RowActions {
  view: OutlineView;
  now: () => Date;
  undos: ReadonlyMap<string, Undo>;
  onOpen: (target: OutlineOpenTarget) => void;
  toggleRead: (n: OutlineNode) => unknown;
  readAndClear: (n: OutlineNode) => unknown;
  clearOne: (n: OutlineNode) => unknown;
  undo: (u: Undo) => unknown;
  restore: (n: OutlineNode) => unknown;
  rename: (n: OutlineNode, title: string) => unknown;
  drag: DragUi;
  mergeTargets: (id: string) => OutlineNode[];
  merge: (source: string, target: string) => unknown;
}

function Tree({ nodes, ...actions }: { nodes: readonly OutlineNode[] } & RowActions) {
  return (
    <ul className="flex flex-col">
      {nodes.map((n) => (
        <li key={n.id} className="flex flex-col">
          {isOutlineLeaf(n) ? <LeafRow node={n} {...actions} /> : (
            <>
              <GroupRow node={n} {...actions} />
              {n.children.length > 0 && (
                <div data-outline-guide className="ms-3 border-s border-line ps-1.5">
                  <Tree nodes={n.children} {...actions} />
                </div>
              )}
            </>
          )}
        </li>
      ))}
    </ul>
  );
}

/** Editable title: double press or ✎ edits in place; Enter, ✎ again or leaving the field saves what is typed (an
 *  emptied field keeps the title), Esc gives up. */
export function useTitleEdit(node: OutlineNode, rename: (n: OutlineNode, title: string) => unknown) {
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(node.title);
  // what the field holds right now, for a blur that comes while the field is being taken away
  const live = useRef({ editing: false, draft: node.title });
  const start = () => {
    if (live.current.editing) return; // a double press inside the field selects a word, it does not start over
    live.current = { editing: true, draft: node.title };
    setDraft(node.title);
    setEditing(true);
  };
  const stop = () => {
    live.current = { ...live.current, editing: false };
    setEditing(false);
  };
  const save = () => {
    if (!live.current.editing) return;
    const text = live.current.draft;
    stop();
    rename(node, text);
  };
  const key = (e: KeyboardEvent<HTMLInputElement>) => {
    e.stopPropagation();
    if (e.key === "Enter") save();
    if (e.key === "Escape") stop();
  };
  const field: ReactNode = editing ? (
    <input autoFocus value={draft} aria-label={t("direction-outline.rename")} data-outline-title-field=""
      onChange={(e) => {
        live.current = { ...live.current, draft: e.target.value };
        setDraft(e.target.value);
      }}
      onBlur={save} onKeyDown={key} onClick={(e) => e.stopPropagation()} onDoubleClick={(e) => e.stopPropagation()} onPointerDown={(e) => e.stopPropagation()}
      className="min-w-0 flex-1 rounded-control bg-field px-1 text-submeta text-ink outline-none" />
  ) : null;
  /** The ✎: starts editing, or saves; pressing it keeps the focus in the field, so the press saves once, not a blur
   *  and then a new edit. */
  const pencil = {
    onMouseDown: (e: { preventDefault: () => void }) => {
      if (live.current.editing) e.preventDefault();
    },
    onClick: () => (live.current.editing ? save() : start()),
  };
  return { editing, start, save, field, pencil };
}

// 24 px to look at; touch-hit gives each a 44 × 44 target on touch screens (DESIGN_SYSTEM.md 6.3).
const ACTION = "touch-hit flex size-6 shrink-0 items-center justify-center rounded-control text-ink-3 transition-colors hover:bg-hover hover:text-ink";
// The ⋮⋮ handle: narrow to look at, 44 × 44 on touch screens, where it always shows (there is no hover to find it).
const HANDLE = "touch-hit flex h-6 w-3.5 shrink-0 cursor-grab touch-none items-center justify-center rounded-control text-ink-3 opacity-0 transition-opacity hover:text-ink group-hover:opacity-100 focus-visible:opacity-100 pointer-coarse:opacity-100";

/** The ⋮⋮ a row is dragged by (or moved with the arrow keys); none where nothing moves. */
function DragHandle({ node, ui }: { node: OutlineNode; ui: DragUi }) {
  if (!ui.enabled || isDraft(node.id) || (!ui.groups && !isOutlineLeaf(node))) return null;
  const subject: OutlineDragSubject = { id: node.id, title: node.title, group: !isOutlineLeaf(node) };
  return (
    <button type="button" data-outline-handle={node.id} aria-label={t("direction-outline.move", { title: node.title })} title={t("direction-outline.move_hint")}
      onPointerDown={ui.handleDown(subject)} onKeyDown={ui.handleKey(subject)}
      onClick={(e) => e.stopPropagation()} onDoubleClick={(e) => e.stopPropagation()} className={HANDLE}>
      <Icon name="grip-vertical" size={13} aria-hidden />
    </button>
  );
}

/** The insertion line above or below the row a drag would land beside. */
function DropLine({ id, drag }: { id: string; drag: OutlineDragState | null }) {
  const at = drag?.drop;
  if (!at || at.kind === "new-group" || at.kind === "into" || at.target !== id) return null;
  return (
    <span aria-hidden data-outline-drop-line={at.kind}
      className={cx("pointer-events-none absolute inset-x-0 z-[1] h-0.5 rounded-full bg-accent", at.kind === "before" ? "top-0 -translate-y-1/2" : "bottom-0 translate-y-1/2")} />
  );
}

/** A group's title: a double press or its ✎ (a keyboard stop, shown on hover or focus) renames it in place; its ⋮⋮
 *  moves it, a drag held over it lands inside it, and "Merge into" moves its rows into another group. */
function GroupRow({ node, rename, drag, mergeTargets, merge }: { node: OutlineNode } & RowActions) {
  const edit = useTitleEdit(node, rename);
  const [merging, setMerging] = useState(false);
  const targets = merging ? mergeTargets(node.id) : [];
  const [target, setTarget] = useState("");
  const into = drag.drag?.drop?.kind === "into" && drag.drag.drop.target === node.id;
  const draft = isDraft(node.id);
  const canMerge = !draft && mergeTargets(node.id).length > 0;
  const chosen = targets.some((n) => n.id === target) ? target : (targets[0]?.id ?? "");
  return (
    <>
      <div data-outline-group={node.kind} data-outline-drop={draft ? undefined : "group"} data-outline-drop-id={node.id} data-outline-drop-into={into || undefined}
        onDoubleClick={draft ? undefined : edit.start}
        className={cx("group relative flex min-w-0 items-center gap-1.5 rounded-control pt-1.5 pb-0.5 ps-1 transition-colors",
          into && "bg-accent/10", drag.drag?.id === node.id && "opacity-40")}>
        <DropLine id={node.id} drag={drag.drag} />
        <DragHandle node={node} ui={drag} />
        {edit.field ?? <span className={cx("min-w-0 truncate text-submeta font-medium", into ? "text-accent" : "text-ink-3")}>{node.title}</span>}
        {!draft && (
          <button type="button" {...edit.pencil} data-outline-group-rename=""
            aria-label={t("direction-outline.rename_group", { title: node.title })} title={t("direction-outline.rename_group", { title: node.title })}
            className={`${ACTION} opacity-0 group-hover:opacity-100 focus-visible:opacity-100`}>
            <Icon name="pencil" size={13} aria-hidden />
          </button>
        )}
        {canMerge && (
          <button type="button" aria-expanded={merging} onClick={() => setMerging((v) => !v)} data-outline-group-merge=""
            aria-label={t("direction-outline.merge_group", { title: node.title })} title={t("direction-outline.merge_group", { title: node.title })}
            className={`${ACTION} opacity-0 group-hover:opacity-100 focus-visible:opacity-100 ${merging ? "opacity-100" : ""}`}>
            <Icon name="git-merge" size={13} aria-hidden />
          </button>
        )}
      </div>
      {merging && targets.length > 0 && (
        <div data-outline-merge-form="" className="flex flex-wrap items-center gap-1.5 ps-5 pb-1">
          <select value={chosen} onChange={(e) => setTarget(e.target.value)} aria-label={t("direction-outline.merge_into")}
            className="rounded-control bg-field px-1.5 py-0.5 text-submeta text-ink">
            {targets.map((n) => <option key={n.id} value={n.id}>{n.title}</option>)}
          </select>
          <button type="button" onClick={() => {
            setMerging(false);
            if (chosen) merge(node.id, chosen);
          }} className="rounded-control px-1.5 py-0.5 text-submeta text-accent hover:bg-hover">
            {t("direction-outline.merge_confirm")}
          </button>
          <button type="button" onClick={() => setMerging(false)} className="rounded-control px-1.5 py-0.5 text-submeta text-ink-3 hover:bg-hover">
            {t("direction-outline.add_cancel")}
          </button>
        </div>
      )}
    </>
  );
}

function LeafRow({ node, view, now, undos, onOpen, toggleRead, readAndClear, clearOne, undo, restore, rename, drag }: { node: OutlineNode } & RowActions) {
  const edit = useTitleEdit(node, rename);
  const pending = undos.get(node.id);
  // The row body: one press opens the source conversation, two edit the title. The ✓: one press reads, two clear.
  const latest = useRef({ node, onOpen, toggleRead, readAndClear, start: edit.start });
  latest.current = { node, onOpen, toggleRead, readAndClear, start: edit.start };
  const body = useRef<ClickIntent | null>(null);
  const check = useRef<ClickIntent | null>(null);
  body.current ??= clickIntent(() => {
    const { node: n, onOpen: open } = latest.current;
    open({ ...outlineTarget(n), node: n });
  }, () => latest.current.start());
  check.current ??= clickIntent(() => latest.current.toggleRead(latest.current.node), () => latest.current.readAndClear(latest.current.node));
  useEffect(() => () => {
    body.current?.cancel();
    check.current?.cancel();
  }, []);

  if (pending) {
    return (
      <div data-outline-undo={node.id} role="status" className="flex items-center gap-2 py-0.5 ps-1 text-submeta text-ink-3">
        <span className="min-w-0 flex-1 truncate">{t("direction-outline.cleared_item", { title: node.title })}</span>
        <button type="button" onClick={() => undo(pending)} className="rounded-control px-1.5 py-0.5 text-accent hover:bg-hover">{t("direction-outline.undo")}</button>
      </div>
    );
  }

  const cleared = view === "cleared" || node.clearedAt !== null;
  const greyed = node.read || cleared;
  const open = () => body.current?.press();
  return (
    <div data-outline-node={node.id} data-outline-read={node.read || undefined} data-outline-drop={cleared ? undefined : "row"} data-outline-drop-id={node.id}
      // a double press anywhere on the row (its marks, its stamp) edits the title too; its buttons keep their own
      onDoubleClick={(e) => {
        if (!cleared && !(e.target as Element).closest("button, input")) edit.start();
      }}
      className={cx("group relative flex min-w-0 items-center gap-1.5 rounded-control ps-1 transition-colors hover:bg-hover", greyed && "opacity-55",
        drag.drag?.id === node.id && "opacity-40")}>
      <DropLine id={node.id} drag={drag.drag} />
      {!cleared && <DragHandle node={node} ui={drag} />}
      <StatusMark status={node.status} />
      <SourceIcon kind={node.sourceKind} />
      {edit.field ?? (
        <button type="button" onClick={open} title={node.summary || node.title} data-outline-open=""
          className={`min-w-0 flex-1 truncate py-1 text-start text-submeta ${greyed ? "text-ink-3" : "text-ink"}`}>
          {node.title}
          {node.summary && <span className="ms-1.5 text-ink-3">{node.summary}</span>}
        </button>
      )}
      <span className="shrink-0 text-submeta tabular-nums text-ink-3">{outlineStamp(node, now())}</span>
      {cleared ? (
        <button type="button" onClick={() => restore(node)} aria-label={t("direction-outline.restore")} title={t("direction-outline.restore")} className={ACTION}>
          <Icon name="undo" size={13} aria-hidden />
        </button>
      ) : (
        <>
          <button type="button" onClick={() => check.current?.press()} data-outline-check={node.read ? "read" : "unread"}
            aria-label={t(node.read ? "direction-outline.mark_unread" : "direction-outline.mark_read")}
            title={t(node.read ? "direction-outline.mark_unread" : "direction-outline.mark_read")}
            className={`${ACTION} ${node.read ? "text-accent" : ""}`}>
            {node.read ? <DoubleCheck /> : <Icon name="check" size={13} aria-hidden />}
          </button>
          <button type="button" {...edit.pencil} aria-label={t("direction-outline.rename")} title={t("direction-outline.rename")}
            className={`${ACTION} opacity-0 group-hover:opacity-100 focus-visible:opacity-100`}>
            <Icon name="pencil" size={13} aria-hidden />
          </button>
          <button type="button" onClick={() => clearOne(node)} aria-label={t("direction-outline.clear_item")} title={t("direction-outline.clear_item")} className={ACTION}>
            <Icon name="x" size={13} aria-hidden />
          </button>
        </>
      )}
    </div>
  );
}

function SourceIcon({ kind }: { kind: OutlineNode["sourceKind"] }) {
  const task = kind === "task";
  return (
    <span title={t(task ? "direction-outline.source_task" : "direction-outline.source_chat")} data-outline-source={kind}
      className={`flex size-3.25 shrink-0 items-center justify-center ${task ? "text-accent opacity-80" : "text-ink-3"}`}>
      <Icon name={task ? "clipboard" : "message-circle"} size={13} aria-hidden />
    </span>
  );
}

function StatusMark({ status }: { status: OutlineNode["status"] }) {
  if (status === "interrupted") {
    return (
      <span data-outline-status="interrupted" title={t("direction-outline.status_interrupted")} className="flex size-3 shrink-0 items-center justify-center text-red">
        <Icon name="x" size={11} aria-hidden />
      </span>
    );
  }
  return (
    <span data-outline-status={status} title={t(`direction-outline.status_${status}`)} className="flex size-3 shrink-0 items-center justify-center">
      <span aria-hidden className={`size-1.5 rounded-full ${STATUS_MARK[status]}`} />
    </span>
  );
}

function DoubleCheck() {
  return (
    <span aria-hidden className="flex items-center">
      <Icon name="check" size={13} />
      <Icon name="check" size={13} className="-ms-2" />
    </span>
  );
}
