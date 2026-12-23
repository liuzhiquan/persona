// Shared pure presentational Machines / Devices atoms & classes consumed by Machines and DevicesScene (#28869).
// Zero network, router, storage, or store side effects.
import { cx } from "../ui/atoms";
import { Icon } from "../ui/icons";

export const MACHINES_HEADER_CLASS = "flex h-14 shrink-0 items-center gap-2 border-b border-line px-3 sm:px-4";
export const DEVICE_LOAD_FOOTNOTE_CLASS = "col-span-full px-1 text-submeta leading-relaxed text-ink-3";

/** Real computer online/offline status pill shared by Machines MachineCard and DevicesScene. */
export function MachineStatusBadgeAtom({
  online,
  label,
}: {
  online: boolean;
  label: string;
}) {
  return (
    <span className={cx("inline-flex h-5 shrink-0 items-center gap-1 rounded-full px-1.5 text-submeta font-medium whitespace-nowrap", online ? "bg-green-tint text-green" : "bg-field text-ink-3")}>
      <span aria-hidden className={cx("size-1.5 rounded-full", online ? "bg-green" : "bg-ink-3")} />
      {label}
    </span>
  );
}

/** Pure presentational summary KPI card aligned with Machines ResourcesSummary styling. */
export function DeviceKpiCardAtom({
  value,
  label,
}: {
  value: string;
  label: string;
}) {
  return (
    <div className="flex flex-col gap-0.5 rounded-card border border-line bg-surface px-3 py-2.5 shadow-card">
      <span className="text-card-title font-semibold text-ink tabular-nums">{value}</span>
      <span className="text-submeta text-ink-3">{label}</span>
    </div>
  );
}

/** Pure presentational computer card shell aligned with Machines MachineCard styling. */
export function MachineCardAtom({
  name,
  meta,
  online = true,
  statusLabel,
  meters,
}: {
  name: string;
  meta: string;
  online?: boolean;
  statusLabel: string;
  meters: readonly { label: string; percent: number; tone?: "accent" | "green" }[];
}) {
  return (
    <section className="overflow-hidden rounded-card bg-surface p-3.5 shadow-card">
      <div className="flex items-start gap-3">
        <span className={cx("flex size-9 shrink-0 items-center justify-center rounded-[9px]", online ? "bg-field text-ink-2" : "bg-inset text-ink-3")}>
          <Icon name="machine" size={16} />
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <h2 className="truncate text-card-title font-semibold text-ink">{name}</h2>
            <MachineStatusBadgeAtom online={online} label={statusLabel} />
          </div>
          <p className="truncate text-submeta text-ink-3">{meta}</p>
        </div>
      </div>
      <div className="mt-3 flex flex-col gap-1.5">
        {meters.map((m) => (
          <div key={m.label} className="flex items-center gap-2 text-submeta text-ink-2 tabular-nums">
            <span className="w-8 shrink-0 text-ink-3">{m.label}</span>
            <span className="h-1.5 min-w-0 flex-1 overflow-hidden rounded-full bg-field">
              <span
                className={cx("block h-full rounded-full", m.tone === "green" ? "bg-green" : "bg-accent")}
                style={{ width: `${Math.min(100, Math.max(0, m.percent))}%` }}
              />
            </span>
            <span className="w-8 shrink-0 text-right">{m.percent}%</span>
          </div>
        ))}
      </div>
    </section>
  );
}

/** Pure presentational segmented control face matching assistant/parts Segmented visual styling. */
export function SegmentedFaceAtom({
  options,
  activeValue,
}: {
  options: readonly { v: string; label: string }[];
  activeValue: string;
}) {
  return (
    <span className="relative inline-flex gap-0.5 rounded-control bg-seg-track p-0.5">
      {options.map((o) => {
        const selected = o.v === activeValue;
        return (
          <span
            key={o.v}
            data-selected={selected ? "true" : undefined}
            className={cx(
              "relative z-[1] inline-flex min-h-7 items-center whitespace-nowrap rounded-[6px] px-2.5 py-1 text-tree-row transition-colors duration-150",
              selected ? "bg-surface font-medium text-ink shadow-btn" : "text-ink-3",
            )}
          >
            {o.label}
          </span>
        );
      })}
    </span>
  );
}
