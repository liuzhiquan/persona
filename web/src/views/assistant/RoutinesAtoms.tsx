// Pure presentational Routines & Schedules atoms & classes shared by Routines / ExternalWatches and SchedulesScene (#28869).
// Zero network, router, storage, or store side effects.
import type { ReactNode } from "react";
import { cx } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { IconTile } from "./parts";

export const ROUTINES_HEADER_CLASS = "flex h-14 shrink-0 items-center gap-2 border-b border-line px-3 sm:px-4";

/** Pure presentational Switch face matching ui/atoms Switch tokens with zero interactive side effects. */
export function SwitchFaceAtom({ on = true }: { on?: boolean }) {
  return (
    <span
      aria-hidden="true"
      className={cx(
        "relative inline-flex h-[22px] w-[38px] shrink-0 items-center rounded-full transition-colors duration-100",
        on ? "bg-switch-on" : "bg-switch-off",
      )}
    >
      <span
        className="absolute left-[2px] size-[18px] rounded-full bg-white shadow-knob transition-transform duration-100"
        style={{ transform: on ? "translateX(16px)" : "none" }}
      />
    </span>
  );
}

/** Pure presentational Routine list row aligned with Routines.tsx TaskRow using real IconTile and SwitchFaceAtom. */
export function RoutineRowAtom({
  icon,
  iconTone = "accent",
  title,
  rule,
  enabled = true,
  actions,
}: {
  icon: IconName;
  iconTone?: "accent" | "red" | "muted" | "green" | "orange";
  title: string;
  rule: string;
  enabled?: boolean;
  actions?: ReactNode;
}) {
  return (
    <div className="flex items-start gap-3 px-4 py-3 transition-colors hover:bg-hover">
      <span className={cx("mt-0.5", !enabled && "opacity-60")}>
        <IconTile icon={icon} tone={iconTone} />
      </span>
      <div className={cx("min-w-0 flex-1", !enabled && "opacity-75")}>
        <div className="flex min-w-0 items-center gap-2">
          <span className="truncate text-meta font-medium text-ink">{title}</span>
        </div>
        <div className="mt-0.5 truncate text-label text-ink-2">{rule}</div>
      </div>
      {actions && <span className="mt-0.5 flex shrink-0 flex-wrap items-center gap-1">{actions}</span>}
      <span className="mt-1.5">
        <SwitchFaceAtom on={enabled} />
      </span>
    </div>
  );
}

/** Real Upcoming scheduled run row shared by Routines and SchedulesScene. */
export function UpcomingRunRowAtom({
  time,
  day,
  title,
  detail,
  repeating = true,
}: {
  time: string;
  day?: string;
  title: string;
  detail: string;
  repeating?: boolean;
}) {
  return (
    <div className="flex items-center gap-3 px-3.5 py-2.5">
      <div className="w-12 shrink-0">
        <div className="text-card-title leading-tight font-semibold text-ink tabular-nums">{time}</div>
        {day && <div className="text-submeta text-ink-3">{day}</div>}
      </div>
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-1.5">
          <Icon name={repeating ? "loop" : "bell"} size={12} stroke={2.2} className="shrink-0 text-accent-ink" />
          <span className="truncate text-meta font-medium text-ink">{title}</span>
        </div>
        <div className="truncate text-submeta text-ink-3">{detail}</div>
      </div>
    </div>
  );
}
