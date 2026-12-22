// Pure presentational quota meter bar shared between `UsagePopover.tsx` and `PreviewSidebarOverlays.tsx`.
// Kept in its own lazy module so `usage.protect_flag` / `usage.protect_label` stay off the early i18n graph.
import { t as tr } from "../i18n";
import { remainingTone, type UsagePercentScale } from "../lib/usage-windows";
import { cx } from "../ui/atoms";
import { USAGE_TONE_BG } from "./UsageRing";

const meterPercent = (p: number) => Math.min(100, Math.max(0, p));
const meterRoundPct = (p: number) => Math.round(p * 1e6) / 1e6;

export function Meter({
  remaining,
  expectedRemaining,
  reserve,
  scale = "remaining",
  label,
  tall,
  barClass,
  reserveTop = true,
}: {
  remaining: number;
  expectedRemaining?: number;
  reserve?: number;
  scale?: UsagePercentScale;
  label: string;
  tall?: boolean;
  barClass?: string;
  reserveTop?: boolean;
}) {
  const hasReserve = typeof reserve === "number" && Number.isFinite(reserve) && reserve >= 0 && reserve <= 100;
  const r = meterPercent(remaining);
  const R = hasReserve ? meterPercent(reserve) : 0;
  const isUsed = scale === "used";
  const value = isUsed ? meterRoundPct(100 - r) : r;
  const protectPos = isUsed ? meterRoundPct(100 - R) : R;
  const flagAlign = protectPos <= 18 ? "left-0" : protectPos >= 82 ? "right-0" : "-translate-x-1/2";
  const flagStyle = protectPos <= 18 || protectPos >= 82 ? undefined : { left: `${protectPos}%` };
  const protectAria = isUsed ? tr("usage.protect_label_used", { percent: Math.round(protectPos) }) : tr("usage.protect_label", { percent: Math.round(R) });
  const protectFlag = isUsed ? tr("usage.protect_flag_used", { percent: Math.round(protectPos) }) : tr("usage.protect_flag", { percent: Math.round(R) });
  const paceTickPos = expectedRemaining !== undefined
    ? (isUsed ? meterRoundPct(100 - meterPercent(expectedRemaining)) : meterPercent(expectedRemaining))
    : undefined;
  return (
    <div
      role="progressbar"
      aria-label={hasReserve ? `${label}, ${protectAria}` : label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(value)}
      className={cx("relative w-full rounded-full bg-inset", tall ? "h-1.5" : "h-1", hasReserve && reserveTop && "mt-3.5")}
    >
      <div className={cx("h-full rounded-full transition-[width] duration-300", barClass ?? USAGE_TONE_BG[remainingTone(r, R)])} style={{ width: `${value}%` }} />
      {hasReserve && (
        <>
          <span
            aria-hidden
            data-protect-zone
            className={cx("pointer-events-none absolute inset-y-0", isUsed ? "right-0" : "left-0")}
            style={{
              width: `${R}%`,
              ...(isUsed
                ? { borderTopRightRadius: "9999px", borderBottomRightRadius: "9999px" }
                : { borderTopLeftRadius: "9999px", borderBottomLeftRadius: "9999px" }),
              backgroundImage: "repeating-linear-gradient(135deg, transparent 0 2px, color-mix(in srgb, var(--orange) 45%, transparent) 2px 3px)",
            }}
          />
          <span aria-hidden data-protect-line className="pointer-events-none absolute -top-1 -bottom-1 w-0.5 -translate-x-1/2 rounded-full bg-orange" style={{ left: `${protectPos}%` }} />
          <span aria-hidden data-protect-flag className={cx("pointer-events-none absolute -top-4 whitespace-nowrap rounded-sm bg-surface px-0.5 text-submeta font-bold leading-none text-orange", flagAlign)} style={flagStyle}>
            {protectFlag}
          </span>
        </>
      )}
      {paceTickPos !== undefined && <span aria-hidden data-pace-tick className="pointer-events-none absolute -top-px -bottom-px w-px -translate-x-1/2 rounded-full bg-ink-3 ring-1 ring-surface" style={{ left: `${paceTickPos}%` }} />}
    </div>
  );
}
