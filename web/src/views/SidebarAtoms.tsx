// Minimal shell-boundary sidebar atoms shared between `views/shell/navigation/*` and the Layout Workbench preview.
// Non-shell sidebar views export their own co-located class tokens directly so first-screen JS stays compact.
import { createContext } from "react";
import type { UIColor } from "../lib/extension-ui-v6";
import type { AgentState } from "../lib/types";
import { AgentMark } from "../ui/AgentMark";
import { cx, EASE } from "../ui/atoms";
import { type IconName } from "../ui/icons";
import { StatusMark } from "../ui/StatusMark";
import { NavPageIcon } from "./extensions/NavPageIcon";
import { BADGE_CLASS, pageIconStyle } from "./SidebarParts";

export const SIDEBAR_CONTROL = "touch-hit relative z-10 flex shrink-0 items-center justify-center rounded-control text-ink-3 transition-[background-color,color,transform] duration-150 hover:bg-hover hover:text-ink active:scale-[0.94]";

export const NAV_ROW_CLASS = "relative z-10 flex w-full items-center gap-2 rounded-row px-2 sidebar-row text-left [@media(pointer:coarse)]:min-h-11";

export const CONVERSATION_TODO_TAG_CLASS = "flex shrink-0 items-center justify-center rounded bg-hover px-1 py-0.5 text-ink-3";
export const CONVERSATION_DIRECTION_BADGE_CLASS = "inline-flex shrink-0 items-center text-ink-3";
export const CONVERSATION_MACHINE_BADGE_CLASS = "max-w-24 shrink-0 truncate rounded-full bg-field px-1.5 py-0.5 text-label text-ink-3";
export const SIDEBAR_FOOTER_ROW_BASE = "relative z-10 flex sidebar-row items-center gap-1 rounded-row text-label font-medium transition-colors focus-visible:outline-2 focus-visible:outline-accent motion-reduce:transition-none [@media(pointer:coarse)]:min-h-11";
export const SIDEBAR_HEADER_BTN_BASE = "touch-hit flex shrink-0 items-center justify-center rounded-control transition-[background-color,transform] duration-150 hover:bg-hover hover:text-ink active:scale-[0.96]";
export const SIDEBAR_HEADER_LABELED_BASE = "h-7 gap-1 px-1.5 text-label font-medium whitespace-nowrap";

export const InGroupFill = createContext(false);

export function NavRowInner({ icon, navIconUrl, manager, agent, label, active = false, color, dot, hint, badge, badgeTone, badgeLabel }: {
  icon: IconName;
  navIconUrl?: string;
  manager?: string;
  agent?: string;
  label: string;
  active?: boolean;
  color?: UIColor;
  dot?: AgentState;
  hint?: string;
  badge?: number | string;
  badgeTone?: keyof typeof BADGE_CLASS;
  badgeLabel?: string;
}) {
  return (
    <>
      <span className={active ? "text-ink" : "text-ink-3"} style={pageIconStyle(color, active)}>
        {agent ? <AgentMark agent={agent} size={14} decorative />
          : <NavPageIcon icon={icon} navIconUrl={navIconUrl} manager={manager} size={14} templateSize={15} stroke={1.8} />}
      </span>
      <span className={cx("min-w-0 flex-1 truncate text-meta", active ? "font-medium text-ink" : "text-ink-2")}>{label}</span>
      {dot && <StatusMark state={dot} size="sm" />}
      {hint && <span className="text-submeta text-ink-3 tabular-nums">{hint}</span>}
      {badge !== undefined && (
        <span className={cx("flex h-4.5 min-w-4.5 shrink-0 items-center justify-center whitespace-nowrap rounded-full px-1 text-submeta font-semibold tabular-nums", BADGE_CLASS[badgeTone ?? "accent"])} style={{ animation: `pop-in 140ms ${EASE} both` }} key={badge}>
          {badgeLabel ? <><span aria-hidden>{badge}</span><span className="sr-only">{badgeLabel}</span></> : badge}
        </span>
      )}
    </>
  );
}
