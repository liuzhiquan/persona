import { t } from "../../i18n";
import { ago } from "../../lib/format";
import type { ReviewTone } from "../../lib/supervision";
import { checkCount, reportText, reviewBadge } from "../../lib/supervision-more";
import type { Todo } from "../../lib/todos";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Markdown } from "../../ui/Markdown";

// How a supervised task's review stands (#3124, docs/assistant/unified-entry.md "Supervision"): a chip and the count of criteria met
// on its card (a review is no line in the conversation since #8237: its task's row says how it went). The existing
// checklist stays with the lazy to-do detail.

const TONE: Record<ReviewTone, string> = {
  accent: "bg-field text-accent-ink",
  red: "bg-field text-red",
  orange: "bg-field text-orange",
  green: "bg-green-tint text-green",
  muted: "bg-field text-ink-2",
};

/** The review's chip, with the criteria met; nothing for a task that is not supervised. */
export function ReviewBadge({ todo, className }: { todo: Todo; className?: string }) {
  const badge = reviewBadge(todo);
  if (!badge) return null;
  const count = checkCount(todo.supervision);
  return (
    <span data-testid="review-badge" className={cx("inline-flex h-5 shrink-0 items-center gap-1 whitespace-nowrap rounded-md px-1.5 text-[11.5px] font-semibold", TONE[badge.tone], className)}>
      <Icon name="target" size={11} stroke={2.2} />
      {badge.label}
      {count && <span className="font-medium tabular-nums opacity-80">· {t("todos.acceptance_progress", { count })}</span>}
    </span>
  );
}

/** What the task's agent last reported to Persona, as it wrote it (#3181): the card says the step in the hub's words,
 *  this is the original, Markdown rendered. Nothing before its first report (or on an older hub). */
export function LatestReport({ todo }: { todo: Todo }) {
  const text = reportText(todo.supervision);
  if (!text) return null;
  const when = ago(todo.supervision?.progress?.at);
  return (
    <section data-testid="latest-report" className="rounded-control bg-inset p-3.5 shadow-hairline">
      <div className="flex items-center gap-2 text-[12.5px] text-ink-2">
        <Icon name="chat" size={12} className="shrink-0" />
        <h3 className="min-w-0 flex-1 truncate font-semibold">{t("assistant-tasks.report_latest")}</h3>
        {when && <span className="shrink-0 text-[12px] text-ink-3">{when}</span>}
      </div>
      <div className="mt-2 min-w-0 select-text text-ink [overflow-wrap:anywhere]">
        <Markdown text={text} small />
      </div>
    </section>
  );
}
