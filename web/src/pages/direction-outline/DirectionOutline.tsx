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

function defaultGroupBy(place: OutlinePlace): OutlineGroupBy {
  return place === "overview" || place === "main-chat" ? "direction" : "day";
}

export function DirectionOutline({ place, direction, onOpen, onOpenDirection, onClose, manager, client = outlineClient, now = () => new Date() }: DirectionOutlineProps) {
  const [view, setView] = useState<OutlineView>("all");
  const [groupBy, setGroupBy] = useState<OutlineGroupBy>(defaultGroupBy(place));
  const [showAll, setShowAll] = useState(false);
  // The answer and the manager it was read from: another manager's rows are never drawn while this one's are read.
  const [read, setRead] = useState<{ manager?: string; answer: OutlineAnswer } | null>(null);
  const [failed, setFailed] = useState(false);
  const [changeFailed, setChangeFailed] = useState(false);
  const [rules, setRules] = useState(false);
  const [undos, setUndos] = useState<ReadonlyMap<string, Undo>>(new Map());
  const timers = useRef(new Map<string, ReturnType<typeof setTimeout>>());
  // Each node's changes run one after another: an Undo waits for the clear it undoes to land.
  const queue = useRef(new Map<string, Promise<unknown>>());
  const seq = useRef(0);
  const answer = read && read.manager === manager ? read.answer : null;
  const setAnswer = (f: (a: OutlineAnswer | null) => OutlineAnswer | null) =>
    setRead((r) => {
      const next = f(r?.answer ?? null);
      return next ? { manager: r?.manager, answer: next } : null;
    });

  // The main conversation reads its own outline until "Show all" widens it to every direction.
  const scope = place === "main-chat" ? (showAll ? undefined : (direction ?? "")) : direction;
  const effectiveGroupBy: OutlineGroupBy = place === "main-chat" ? (showAll ? "direction" : "day") : groupBy;

  const reload = useCallback(async () => {
    const mine = ++seq.current;
    try {
      const next = await client.list({ direction: scope, groupBy: effectiveGroupBy, view }, manager);
      if (mine !== seq.current) return;
      setRead({ manager, answer: next });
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
    void reload();
  }, [reload]);

  // Another view, scope, grouping or manager: the Undo offers of the last one go, with their timers, so none of them
  // reads the outline again over this one.
  useEffect(() => {
    const pending = timers.current;
    return () => {
      for (const h of pending.values()) clearTimeout(h);
      pending.clear();
      setUndos((m) => (m.size ? new Map() : m));
    };
  }, [scope, effectiveGroupBy, view, manager]);

  const patch = (id: string, p: Partial<OutlineNode>) =>
    setAnswer((a) => (a ? { ...a, sections: a.sections.map((s) => ({ ...s, nodes: patchOutlineNode(s.nodes, id, p) })) } : a));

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

  // A change the manager refused: put back what was drawn ahead of it, say so, and read what the manager holds.
  const run = async (work: () => Promise<unknown>, undoLocal?: () => void) => {
    setChangeFailed(false);
    try {
      await work();
    } catch {
      undoLocal?.();
      setChangeFailed(true);
      void refresh();
    }
  };

  const toggleRead = (node: OutlineNode) => {
    patch(node.id, { read: !node.read });
    return run(() => serial(node.id, async () => {
      await client.ack(node.id, !node.read, manager);
      await refresh();
    }), () => patch(node.id, { read: node.read }));
  };

  const readAndClear = (node: OutlineNode) => {
    offerUndo(node, !node.read);
    return run(() => serial(node.id, async () => {
      if (!node.read) await client.ack(node.id, true, manager);
      await client.clear(node.id, manager);
    }), () => dropUndo(node.id));
  };

  const clearOne = (node: OutlineNode) => {
    offerUndo(node, false);
    return run(() => serial(node.id, () => client.clear(node.id, manager)), () => dropUndo(node.id));
  };

  const undo = (u: Undo) => {
    dropUndo(u.node.id);
    // after the clear (and its read) it undoes: put back first, then unread
    return run(() => serial(u.node.id, async () => {
      await client.restore(u.node.id, manager);
      if (u.acked) await client.ack(u.node.id, false, manager);
      await refresh();
    }));
  };

  const restore = (node: OutlineNode) =>
    run(() => serial(node.id, async () => {
      await client.restore(node.id, manager);
      await refresh();
    }));

  const rename = (node: OutlineNode, title: string) => {
    const next = title.trim();
    if (!next || next === node.title) return Promise.resolve();
    patch(node.id, { title: next });
    return run(() => serial(node.id, () => client.edit(node.id, { title: next }, manager)), () => patch(node.id, { title: node.title }));
  };

  const clearRead = () =>
    run(async () => {
      await client.clearRead(scope, manager);
      await refresh();
    });

  const counts = answer?.counts;
  const directions = useMemo(() => (answer?.groupBy === "direction" ? answer.sections.map((s) => ({ id: s.key, label: sectionLabel(s, "direction") })) : []), [answer]);
  const empty = answer !== null && answer.sections.every((s) => s.nodes.length === 0);
  const rowProps = { view, now, undos, onOpen, toggleRead, readAndClear, clearOne, undo, restore, rename };

  return (
    <section data-direction-outline={place} aria-label={t("direction-outline.title")} className="flex min-w-0 flex-col gap-1.5">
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

      <footer className="flex items-center gap-3 pt-0.5 text-submeta text-ink-3">
        <span className="flex items-center gap-1"><SourceIcon kind="task" />{t("direction-outline.source_task")}</span>
        <span className="flex items-center gap-1"><SourceIcon kind="chat" />{t("direction-outline.source_chat")}</span>
      </footer>
    </section>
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
}

function Tree({ nodes, ...actions }: { nodes: readonly OutlineNode[] } & RowActions) {
  return (
    <ul className="flex flex-col">
      {nodes.map((n) => (
        <li key={n.id} className="flex flex-col">
          {isOutlineLeaf(n) ? <LeafRow node={n} {...actions} /> : (
            <>
              <GroupRow node={n} rename={actions.rename} />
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

/** Editable title: double press or ✎ edits in place; Enter, ✎ again or leaving the field saves, Esc gives up. */
function useTitleEdit(node: OutlineNode, rename: (n: OutlineNode, title: string) => void) {
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(node.title);
  const start = () => {
    setDraft(node.title);
    setEditing(true);
  };
  const save = () => {
    if (!editing) return;
    setEditing(false);
    rename(node, draft);
  };
  const key = (e: KeyboardEvent<HTMLInputElement>) => {
    e.stopPropagation();
    if (e.key === "Enter") save();
    if (e.key === "Escape") setEditing(false);
  };
  const field: ReactNode = editing ? (
    <input autoFocus value={draft} aria-label={t("direction-outline.rename")} onChange={(e) => setDraft(e.target.value)} onBlur={save} onKeyDown={key}
      onClick={(e) => e.stopPropagation()} className="min-w-0 flex-1 rounded-control bg-field px-1 text-submeta text-ink outline-none" />
  ) : null;
  return { editing, start, save, field };
}

/** A group's title: a double press or its ✎ (a keyboard stop, shown on hover or focus) renames it in place. */
function GroupRow({ node, rename }: { node: OutlineNode; rename: (n: OutlineNode, title: string) => void }) {
  const edit = useTitleEdit(node, rename);
  return (
    <div data-outline-group={node.kind} onDoubleClick={edit.start} className="group flex min-w-0 items-center gap-1.5 pt-1.5 pb-0.5 ps-1">
      {edit.field ?? <span className="min-w-0 truncate text-submeta font-medium text-ink-3">{node.title}</span>}
      <button type="button" onClick={() => (edit.editing ? edit.save() : edit.start())} data-outline-group-rename=""
        aria-label={t("direction-outline.rename_group", { title: node.title })} title={t("direction-outline.rename_group", { title: node.title })}
        className={`${ACTION} opacity-0 group-hover:opacity-100 focus-visible:opacity-100`}>
        <Icon name="pencil" size={13} aria-hidden />
      </button>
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

// 24 px to look at; touch-hit gives each a 44 × 44 target on touch screens (DESIGN_SYSTEM.md 6.3).
const ACTION = "touch-hit flex size-6 shrink-0 items-center justify-center rounded-control text-ink-3 transition-colors hover:bg-hover hover:text-ink";

function LeafRow({ node, view, now, undos, onOpen, toggleRead, readAndClear, clearOne, undo, restore, rename }: { node: OutlineNode } & RowActions) {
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
    <div data-outline-node={node.id} data-outline-read={node.read || undefined}
      className={`group flex min-w-0 items-center gap-1.5 rounded-control ps-1 transition-colors hover:bg-hover ${greyed ? "opacity-55" : ""}`}>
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
          <button type="button" onClick={() => (edit.editing ? edit.save() : edit.start())} aria-label={t("direction-outline.rename")} title={t("direction-outline.rename")}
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

function DoubleCheck() {
  return (
    <span aria-hidden className="flex items-center">
      <Icon name="check" size={13} />
      <Icon name="check" size={13} className="-ms-2" />
    </span>
  );
}
