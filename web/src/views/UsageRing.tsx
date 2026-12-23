// Pure presentational circular quota ring & tone tokens shared between lazy `UsageBars.tsx`,
// `UsageMeter.tsx`, `UsagePopover.tsx`, and `PreviewSidebar.tsx`. Kept off the first-screen bundle.
import type { RemainingTone } from "../lib/usage-windows";
import { AgentMark } from "../ui/AgentMark";
import { cx } from "../ui/atoms";

const RING_MASK = "radial-gradient(farthest-side, transparent calc(100% - 2.3px), black calc(100% - 1.9px))";
export const USAGE_TONE_BG: Record<RemainingTone, string> = { green: "bg-green", orange: "bg-orange", red: "bg-red" };
export const USAGE_TONE_TEXT: Record<RemainingTone, string> = { green: "text-green", orange: "text-orange", red: "text-red" };

/** Shared circular quota ring (`UsageBars.tsx` `StripRing` & preview). */
export function UsageStripRingVisual({ value, tone, stale, label, agent, markLabel, compact }: {
  value?: number;
  tone?: RemainingTone;
  stale?: boolean;
  label?: string;
  agent?: string;
  markLabel?: string;
  compact?: boolean;
}) {
  if (value === undefined || !tone) {
    return <span className="inline-block h-4 w-4 shrink-0 rounded-full border border-dashed border-ink-3" aria-hidden="true" />;
  }
  const v = Math.min(100, Math.max(0, value));
  const size = compact ? 18 : 22;
  const track = v === 0 && tone === "red" && !stale ? "color-mix(in srgb, var(--red) 35%, transparent)" : "var(--line-strong)";
  return (
    <span
      role="progressbar"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(v)}
      data-usage-ring
      data-tone={tone}
      className={cx("relative inline-flex shrink-0 items-center justify-center", stale && "opacity-60")}
      style={{ width: size, height: size }}
    >
      <span
        aria-hidden="true"
        className={cx("pointer-events-none absolute inset-0 rounded-full", stale ? "text-ink-3" : USAGE_TONE_TEXT[tone])}
        style={{ background: `conic-gradient(currentColor ${v}%, ${track} 0)`, WebkitMaskImage: RING_MASK, maskImage: RING_MASK }}
      />
      <AgentMark agent={agent} label={markLabel} size={compact ? 9 : 11} decorative className="text-ink" />
    </span>
  );
}
