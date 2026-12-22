// Lightweight viewport-aware anchored popover for the staged New Agent page.
// Renders in-tree with fixed viewport coordinates (no document.body portal) and reuses
// ui/overlay.ts placement and escape-stack primitives so popovers flip cleanly above/below
// their trigger, respect mobile visualViewport above soft keyboards, and close on Escape
// or outside pointerdown.
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { keyboardFrame } from "../../lib/viewport";
import { cx } from "../../ui/atoms";
import { NARROW_QUERY, placeMenu, useEscapeClose, useMedia } from "../../ui/overlay";

export interface AnchoredPopoverProps {
  open: boolean;
  anchor: HTMLElement | null;
  onClose: () => void;
  label: string;
  width?: number;
  side?: "top" | "bottom";
  align?: "left" | "right";
  testId?: string;
  className?: string;
  children: ReactNode;
}

export function AnchoredPopover({
  open,
  anchor,
  onClose,
  label,
  width = 360,
  side = "top",
  align = "left",
  testId,
  className,
  children,
}: AnchoredPopoverProps) {
  const panelRef = useRef<HTMLDivElement>(null);
  const narrow = useMedia(NARROW_QUERY);
  const [style, setStyle] = useState<CSSProperties>({ visibility: "hidden" });

  useEscapeClose(open, onClose);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (e: PointerEvent) => {
      const target = e.target as Node | null;
      if (!target) return;
      if (panelRef.current?.contains(target) || anchor?.contains(target)) return;
      // Ignore clicks inside nested portaled menus or dialogs (e.g. confirmations or submenus).
      if (target instanceof Element && target.closest('[role="menu"], [data-menu], [data-model-panel]')) return;
      onClose();
    };
    addEventListener("pointerdown", onPointerDown, true);
    return () => removeEventListener("pointerdown", onPointerDown, true);
  }, [open, anchor, onClose]);

  useLayoutEffect(() => {
    if (!open || !anchor || !panelRef.current) return;
    const reposition = () => {
      const el = panelRef.current;
      if (!el || !anchor) return;
      const view = narrow ? keyboardFrame(innerHeight, window.visualViewport) : undefined;
      const clampedW = Math.min(width, Math.max(240, innerWidth - 16));
      el.style.width = `${clampedW}px`;
      const prevMaxH = el.style.maxHeight;
      el.style.maxHeight = "none";
      const naturalH = el.offsetHeight;
      el.style.maxHeight = prevMaxH;
      const rect = anchor.getBoundingClientRect();
      const placed = placeMenu(rect, naturalH, {
        width: clampedW,
        align,
        side,
        screenW: innerWidth,
        screenH: innerHeight,
        view,
        gap: 8,
        beside: !narrow,
      });
      const above = placed.top + Math.min(naturalH, placed.maxHeight ?? naturalH) <= rect.top + 2;
      setStyle({
        left: placed.left,
        top: placed.top,
        width: placed.width,
        maxHeight: placed.maxHeight !== undefined ? `${placed.maxHeight}px` : undefined,
        transformOrigin: `${above ? "bottom" : "top"} ${align}`,
        ["--pop-dy" as string]: above ? "4px" : "-4px",
        animation: "pop-in 120ms var(--ease-out-strong) both",
      });
    };
    reposition();
    const vv = window.visualViewport;
    window.addEventListener("resize", reposition);
    vv?.addEventListener("resize", reposition);
    let ro: ResizeObserver | undefined;
    if (typeof ResizeObserver !== "undefined") {
      ro = new ResizeObserver(reposition);
      ro.observe(panelRef.current);
    }
    return () => {
      window.removeEventListener("resize", reposition);
      vv?.removeEventListener("resize", reposition);
      ro?.disconnect();
    };
  }, [open, anchor, width, side, align, narrow]);

  if (!open || !anchor) return null;

  return (
    <div
      ref={panelRef}
      role="dialog"
      aria-label={label}
      data-testid={testId}
      data-staged-popover
      style={style}
      className={cx(
        "fixed z-50 flex flex-col overflow-y-auto rounded-card border border-line/80 bg-surface p-3 shadow-overlay outline-none",
        className,
      )}
    >
      {children}
    </div>
  );
}
