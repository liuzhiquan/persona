// A task at a glance (#38647, docs/assistant/unified-entry.md "Task details"): one card with whether it started and what
// holds it, who does it, and how far it is. lib/task-glance.ts words it; the side panel and the Tasks page draw the same
// card. Lines carry no labels: the icon, the tone and the place say what each is.
import { useId, useState, type ReactNode } from "react";
import { t } from "../../i18n";
import type { GlanceTone, GlanceWho, TaskGlance } from "../../lib/task-glance";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { useClamped } from "../../ui/use-clamped";
import "./task-glance.css";

const TONE: Record<GlanceTone, { mark: string; text: string }> = {
  working: { mark: "bg-orange-tint text-orange", text: "text-orange" },
  attention: { mark: "bg-accent-tint text-status-needs-ink", text: "text-status-needs-ink" },
  danger: { mark: "bg-red-tint text-red", text: "text-red" },
  success: { mark: "bg-green-tint text-green", text: "text-green" },
  idle: { mark: "bg-field text-ink-2", text: "text-ink" },
};

/** The site's `hand` draws a check on a line; the card's is the raised hand of a turn that is yours. */
const drawn = (icon: string) => (icon === "hand" ? "palm" : icon);

const Mark = ({ icon, className }: { icon: string; className?: string }) => (
  <span aria-hidden className={cx("flex size-6 shrink-0 items-center justify-center rounded-control", className)}><Icon name={drawn(icon)} size={14} /></span>
);

const engine = (who: GlanceWho) => [who.runtime, who.model].filter(Boolean).join(" · ");
const machine = (who: GlanceWho) => (who.machine && who.offline ? t("task-glance.machine_offline", { machine: who.machine }) : who.machine);

function WhoName({ who }: { who: GlanceWho }) {
  if (!who.planned) return <span className="text-ink">{engine(who)}</span>;
  const [before, after] = t(who.planned === "was" ? "task-glance.who_was" : "task-glance.who_will", { who: "\u0000" }).split("\u0000");
  return <span className="text-ink-3">{before}<span className="text-ink-2">{engine(who)}</span>{after}</span>;
}

function Checks({ checks, narrow }: { checks: NonNullable<TaskGlance["checks"]>; narrow?: boolean }) {
  const label = `${t("task-glance.checks")} ${checks.met} / ${checks.total}`;
  return <>
    <span className="shrink-0 whitespace-nowrap text-label text-ink-2">{t("task-glance.checks")} <b className="font-semibold tabular-nums text-ink">{checks.met} / {checks.total}</b></span>
    <span role="progressbar" aria-label={label} aria-valuemin={0} aria-valuemax={checks.total} aria-valuenow={checks.met}
      className={cx("task-count-meter min-w-0 overflow-hidden rounded-full bg-field", narrow ? "w-10 shrink-0" : "max-w-24 flex-1")}>
      <span className="block h-full rounded-full bg-green" style={{ width: `${(100 * checks.met) / checks.total}%` }} />
    </span>
  </>;
}

function Due({ due }: { due: NonNullable<TaskGlance["due"]> }) {
  return (
    <span data-over={due.over || undefined} className={cx("inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-0.5 text-submeta font-medium whitespace-nowrap", due.over ? "bg-orange-tint text-orange" : "bg-field text-ink-2")}>
      <Icon name={due.over ? "flag" : "calendar"} size={11} />{due.text}
    </span>
  );
}

/** The card: its state with the one step it offers (`action`, the page's own button), who does it, how far it is. Three
 *  lines in a column, side by side where there is room. */
export function TaskGlanceCard({ glance, action }: { glance: TaskGlance; action?: ReactNode }) {
  const { status, who, checks, due } = glance;
  const tone = TONE[status.tone];
  const cell = "flex min-h-11 min-w-0 items-center gap-2.5 px-3 py-2";
  return (
    <section aria-label={t("task-glance.label")} data-testid="task-glance" data-state={glance.state} className="@container">
      <div className="task-glance-cells rounded-card bg-inset shadow-hairline">
        <div className={cell}>
          <Mark icon={status.icon} className={tone.mark} />
          <div className="min-w-0 flex-1">
            <p data-testid="task-glance-status" className={cx("text-meta leading-snug font-semibold text-balance [overflow-wrap:anywhere]", tone.text)}>{status.text}</p>
            {status.detail && <p className="line-clamp-2 text-submeta text-ink-3 [overflow-wrap:anywhere]">{status.detail}</p>}
          </div>
          {action}
        </div>
        {who && (
          <div data-testid="task-glance-who" data-planned={who.planned} className={cell}>
            <Mark icon="agent" className="text-ink-2" />
            <div className="min-w-0 flex-1">
              <p className="line-clamp-2 text-meta leading-snug"><WhoName who={who} /></p>
              <p className="truncate text-submeta text-ink-3">{[machine(who), who.folder].filter(Boolean).join(" · ")}</p>
            </div>
            {who.more > 0 && <span title={t("task-glance.more_agents", { count: who.more })} className="shrink-0 rounded-md bg-field px-1.5 py-0.5 text-submeta tabular-nums text-ink-2">+{who.more}</span>}
          </div>
        )}
        {(checks || due) && (
          <div data-testid="task-glance-progress" className={cx(cell, "task-glance-progress")}>
            <Mark icon="list-checks" className="text-ink-2" />
            <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2.5 gap-y-1">
              {checks ? <Checks checks={checks} /> : <span className="text-label text-ink-3">{t("task-glance.no_checks")}</span>}
              {due && <span className="ml-auto"><Due due={due} /></span>}
            </div>
          </div>
        )}
      </div>
    </section>
  );
}

/** Over an Agent's chat: its state, then who does it and how far it is, in two lines. Details opens the card. */
export function TaskGlanceBand({ glance }: { glance: TaskGlance }) {
  const { status, who, checks, due } = glance;
  const tone = TONE[status.tone];
  return (
    <section aria-label={t("task-glance.label")} data-testid="task-glance-band" data-state={glance.state} className="flex flex-col gap-1.5 border-b border-line bg-inset px-4 py-2">
      <div className="flex min-w-0 items-center gap-2">
        <Mark icon={status.icon} className={tone.mark} />
        <p className="min-w-0 flex-1 truncate text-meta">
          <span data-testid="task-glance-status" className={cx("font-semibold", tone.text)}>{status.text}</span>
          {status.detail && <span className="text-ink-3"> · {status.detail}</span>}
        </p>
      </div>
      {(who || checks || due) && (
        <div className="flex min-w-0 items-center gap-2.5 pl-8">
          <p className="min-w-0 flex-1 truncate text-label text-ink-2">{who && [engine(who), machine(who)].filter(Boolean).join(" · ")}</p>
          {checks && <Checks checks={checks} narrow />}
          {due && <Due due={due} />}
        </div>
      )}
    </section>
  );
}

/** What the task is: the first two lines of its description (`children`), the whole of it on a click. */
export function TaskDescription({ children, text }: { children: ReactNode; text: string }) {
  const [open, setOpen] = useState(false);
  const toggleExpanded = () => setOpen(!open);
  const bodyId = useId();
  const clamp = useClamped<HTMLDivElement>(open, "y", text);
  return (
    <div data-testid="task-description" className="min-w-0">
      <div id={bodyId} ref={clamp.ref} className={cx("task-description select-text [overflow-wrap:anywhere]", !open && "line-clamp-2")}>{children}</div>
      {(open || clamp.cut) && (
        // folds the task's description to two lines, or shows the whole of it
        <button type="button" aria-expanded={open} aria-controls={bodyId} onClick={toggleExpanded} className="touch-hit mt-0.5 inline-flex items-center gap-0.5 text-label font-medium text-ink-3 hover:text-ink-2">
          {t(open ? "task-glance.show_less" : "task-glance.show_all")}
          <Icon name="chevron" size={11} className={cx("transition-transform motion-reduce:transition-none", open && "rotate-180")} />
        </button>
      )}
    </div>
  );
}
