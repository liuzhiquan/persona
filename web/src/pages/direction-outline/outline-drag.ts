// Dragging an outline row by its ⋮⋮ handle (#38708 Phase 3), with pointer events, so a mouse, a pen and a finger
// all drag the same way: press the handle and move past DRAG_THRESHOLD_PX, and the row follows the pointer as a small
// preview while the row under it shows where it would land (above or below it, into a group, or on the
// "+ New outline" zone). Letting go there moves it; Escape, a cancelled pointer or a spot where it may not land
// leaves it where it was. One press never moves anything, so a tap on the handle is not a move.
import { useCallback, useEffect, useRef, useState, type KeyboardEvent, type PointerEvent as ReactPointerEvent } from "react";
import type { OutlineDrop } from "./outline-move";

/** How far the pointer moves before a press on the handle becomes a drag (a shaky tap stays a tap). */
export const DRAG_THRESHOLD_PX = 4;

/** The part of a group's eyebrow, from its top, where a dragged group lands above it rather than inside it. */
const GROUP_BEFORE_SHARE = 0.3;

export interface OutlineDragState {
  id: string;
  title: string;
  x: number;
  y: number;
  /** Where letting go now would land; null where it may not. */
  drop: OutlineDrop | null;
}

export interface OutlineDragSubject {
  id: string;
  title: string;
  /** A group or subgroup, which lands above another's eyebrow near its top and inside it lower down. */
  group: boolean;
}

/** What is under (x, y): the drop marks rows carry (data-outline-drop = "row" | "group" | "new", with
 *  data-outline-drop-id), read by the pointer's place within the row. */
export function outlineDropAt(x: number, y: number, subject: OutlineDragSubject, doc: Document = document): OutlineDrop | null {
  const hit = doc.elementFromPoint(x, y)?.closest<HTMLElement>("[data-outline-drop]");
  if (!hit) return null;
  const kind = hit.dataset.outlineDrop;
  if (kind === "new") return { kind: "new-group" };
  const target = hit.dataset.outlineDropId;
  if (!target || target === subject.id) return null;
  const box = hit.getBoundingClientRect();
  const share = box.height > 0 ? (y - box.top) / box.height : 0.5;
  if (kind === "group") return subject.group && share < GROUP_BEFORE_SHARE ? { kind: "before", target } : { kind: "into", target };
  return { kind: share < 0.5 ? "before" : "after", target };
}

export interface OutlineDragOptions {
  /** Whether subject may land at drop (the planner's rule). */
  canDrop: (subject: OutlineDragSubject, drop: OutlineDrop) => boolean;
  onDrop: (subject: OutlineDragSubject, drop: OutlineDrop) => void;
  /** The arrow keys on a focused handle: one place up (-1) or down (1). */
  onStep: (subject: OutlineDragSubject, delta: -1 | 1) => void;
}

interface Live {
  subject: OutlineDragSubject;
  pointer: number;
  startX: number;
  startY: number;
  active: boolean;
  drop: OutlineDrop | null;
}

export function useOutlineDrag({ canDrop, onDrop, onStep }: OutlineDragOptions) {
  const [drag, setDrag] = useState<OutlineDragState | null>(null);
  const live = useRef<Live | null>(null);
  const detach = useRef<(() => void) | null>(null);
  const latest = useRef({ canDrop, onDrop, onStep });
  latest.current = { canDrop, onDrop, onStep };

  const stop = useCallback(() => {
    detach.current?.();
    detach.current = null;
    live.current = null;
    setDrag(null);
  }, []);
  useEffect(() => stop, [stop]);

  const handleDown = (subject: OutlineDragSubject) => (e: ReactPointerEvent<HTMLElement>) => {
    // the handle is not the row: pressing it never opens the conversation behind the row
    e.stopPropagation();
    if (e.button !== 0 || live.current) return;
    e.preventDefault(); // no text selection, no native image or link drag
    const handle = e.currentTarget;
    try {
      handle.setPointerCapture?.(e.pointerId);
    } catch {
      // a synthetic or already released pointer: the window listeners below still follow it
    }
    live.current = { subject, pointer: e.pointerId, startX: e.clientX, startY: e.clientY, active: false, drop: null };
    const move = (ev: PointerEvent) => {
      const l = live.current;
      if (!l || ev.pointerId !== l.pointer) return;
      if (!l.active && Math.hypot(ev.clientX - l.startX, ev.clientY - l.startY) < DRAG_THRESHOLD_PX) return;
      l.active = true;
      ev.preventDefault();
      const at = outlineDropAt(ev.clientX, ev.clientY, l.subject, handle.ownerDocument);
      l.drop = at && latest.current.canDrop(l.subject, at) ? at : null;
      setDrag({ id: l.subject.id, title: l.subject.title, x: ev.clientX, y: ev.clientY, drop: l.drop });
    };
    const up = (ev: PointerEvent) => {
      const l = live.current;
      if (!l || ev.pointerId !== l.pointer) return;
      const { active, drop } = l;
      stop();
      if (active && drop) latest.current.onDrop(l.subject, drop);
    };
    const cancel = (ev: PointerEvent) => {
      if (live.current && ev.pointerId === live.current.pointer) stop();
    };
    const key = (ev: globalThis.KeyboardEvent) => {
      if (ev.key === "Escape" && live.current) {
        ev.preventDefault();
        stop();
      }
    };
    const win = handle.ownerDocument.defaultView ?? window;
    win.addEventListener("pointermove", move, { passive: false });
    win.addEventListener("pointerup", up);
    win.addEventListener("pointercancel", cancel);
    win.addEventListener("keydown", key, true);
    detach.current = () => {
      win.removeEventListener("pointermove", move);
      win.removeEventListener("pointerup", up);
      win.removeEventListener("pointercancel", cancel);
      win.removeEventListener("keydown", key, true);
      try {
        if (handle.hasPointerCapture?.(e.pointerId)) handle.releasePointerCapture(e.pointerId);
      } catch {
        // released already
      }
    };
  };

  const handleKey = (subject: OutlineDragSubject) => (e: KeyboardEvent<HTMLElement>) => {
    if (e.key !== "ArrowUp" && e.key !== "ArrowDown") return;
    e.preventDefault();
    e.stopPropagation();
    latest.current.onStep(subject, e.key === "ArrowUp" ? -1 : 1);
  };

  return { drag, handleDown, handleKey };
}
