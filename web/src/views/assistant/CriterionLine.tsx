// One acceptance criterion on one line (#38647, docs/assistant/unified-entry.md "Task details"): its mark, its words cut
// to the line and its state; a click shows the whole of it with its evidence. Shared by the side panel's checklist and
// the Tasks page, in the order the Agent reports them by.
import { useId, useState } from "react";
import { t } from "../../i18n";
import type { CheckMark } from "../../lib/supervision";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import "./task-glance.css";

const MARK: Record<CheckMark | "dropped", { icon: "check" | "x" | "clock" | "minus"; className: string }> = {
  met: { icon: "check", className: "text-green" },
  missing: { icon: "x", className: "text-red" },
  stale: { icon: "clock", className: "text-orange" },
  open: { icon: "clock", className: "text-ink-3" },
  unchecked: { icon: "minus", className: "text-ink-3" },
  dropped: { icon: "minus", className: "text-ink-3" },
};

/** The line itself: the whole of the criterion once open. */
export function CriterionHead({ text, mark, state, open, toggleExpanded, bodyId }: {
  text: string;
  mark: CheckMark | "dropped";
  /** The mark in the surface's own words. */
  state: string;
  open: boolean;
  toggleExpanded: () => void;
  bodyId: string;
}) {
  const m = MARK[mark];
  return (
    // shows the whole criterion with its evidence, or folds it to one line
    <button type="button" aria-expanded={open} aria-controls={bodyId} onClick={toggleExpanded}
      className="criterion-head flex min-h-8 w-full min-w-0 items-start gap-2 rounded-control py-1.5 text-left text-meta hover:bg-hover pointer-coarse:min-h-11">
      <span aria-hidden className={cx("flex h-5 shrink-0 items-center", m.className)}><Icon name={m.icon} size={14} stroke={2.2} /></span>
      <span className={cx("min-w-0 flex-1 leading-5", mark === "met" || mark === "dropped" ? "text-ink-2" : "text-ink", open ? "[overflow-wrap:anywhere]" : "truncate")}>{text}</span>
      <span className="flex h-5 shrink-0 items-center gap-1 text-label whitespace-nowrap text-ink-3">
        {state}
        <Icon name="chevronRight" size={12} className={cx("transition-transform motion-reduce:transition-none", open && "rotate-90")} />
      </span>
    </button>
  );
}

/** The box its evidence opens in. */
export const CRITERION_BODY = "mb-1.5 ml-6 rounded-control bg-inset px-3 py-2 text-meta text-ink-2 select-text [overflow-wrap:anywhere]";

export function CriterionLine({ text, mark, state, evidence }: { text: string; mark: CheckMark | "dropped"; state: string; evidence?: string }) {
  const [open, setOpen] = useState(false);
  const bodyId = useId();
  return (
    <li className="min-w-0" data-mark={mark}>
      <CriterionHead text={text} mark={mark} state={state} open={open} toggleExpanded={() => setOpen(!open)} bodyId={bodyId} />
      <div id={bodyId} hidden={!open} className={CRITERION_BODY}>{open && (evidence || t("task-glance.no_evidence"))}</div>
    </li>
  );
}
