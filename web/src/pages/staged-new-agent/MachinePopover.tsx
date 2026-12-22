// Pre-session computer selector pill, popover, and adjacent dispatch recommendation notice strip.
import { t } from "../../i18n";
import { hubLabel } from "../../lib/mesh";
import { AUTO_MACHINE } from "../../lib/plan-edits";
import type { PlacementRecommendation } from "../../lib/machine-resources";
import type { PlacementLoadState } from "../../lib/placement-recommend";
import type { Machine } from "../../lib/types";
import { Button, cx, Pill, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { AnchoredPopover } from "./AnchoredPopover";
import { AGENTS_LAUNCH_MACHINE } from "./launch-bar-layout";
import type { DispatchMachineResources } from "./useDispatchResources";

export type MachineChipOption = Machine & {
  isAutoChoice?: boolean;
  headroom?: string;
  eligible?: boolean;
};

export interface MachineSelectorProps {
  open: boolean;
  anchor: HTMLElement | null;
  triggerRef: React.Ref<HTMLButtonElement>;
  hideTrigger?: boolean;
  onToggle: () => void;
  onClose: () => void;
  machines: Machine[];
  machineChips: MachineChipOption[];
  mid: string;
  pickedMachine: Machine | undefined;
  autoMachine: boolean;
  showAutoChoice: boolean;
  autoTargetName: string;
  hubFallback: boolean;
  selectedRec: PlacementRecommendation | undefined;
  workspaceLocked: boolean;
  onSelectMachine: (id: string) => void;
}

export function MachineSelector({
  open,
  anchor,
  triggerRef,
  hideTrigger = false,
  onToggle,
  onClose,
  machines,
  machineChips,
  mid,
  pickedMachine,
  autoMachine,
  showAutoChoice,
  autoTargetName,
  hubFallback,
  selectedRec,
  workspaceLocked,
  onSelectMachine,
}: MachineSelectorProps) {
  const autoActive = showAutoChoice && autoMachine;
  const dotClass = autoActive
    ? (hubFallback ? "bg-orange" : "bg-accent")
    : !pickedMachine?.online
      ? "bg-ink-3"
      : selectedRec?.eligible === false
        ? "bg-orange"
        : "bg-green";

  const pillLabel = autoActive
    ? (autoTargetName ? t("newagent.machine_auto_recommended", { name: autoTargetName }) : t("newagent.machine_auto"))
    : (pickedMachine?.name ?? t("newagent.computer"));

  return (
    <>
      {!hideTrigger && (
        <button
          ref={triggerRef}
          type="button"
          data-testid="new-agent-machine-trigger"
          data-ui-placement={AGENTS_LAUNCH_MACHINE}
          aria-haspopup="dialog"
          aria-expanded={open}
          title={pillLabel}
          onClick={onToggle}
          className={cx(
            "touch-hit inline-flex h-8 max-w-52 shrink-0 items-center gap-1.5 rounded-full border px-2.5 text-label font-medium whitespace-nowrap transition-colors duration-150",
            open
              ? "border-line-strong bg-hover text-ink"
              : "border-line bg-surface text-ink-2 hover:border-line-strong hover:bg-hover hover:text-ink",
          )}
        >
          <span className={cx("size-2 shrink-0 rounded-full", dotClass)} />
          <span className="min-w-0 truncate">{pillLabel}</span>
          <Icon name="chevron" size={12} stroke={2.2} className="shrink-0 text-ink-3" />
        </button>
      )}

      <AnchoredPopover
        open={open}
        anchor={anchor}
        onClose={onClose}
        label={t("newagent.computer")}
        width={320}
        testId="new-agent-machine-popover"
        className="p-1.5"
      >
        <div className="px-2 pt-1 pb-1.5 text-submeta font-medium text-ink-3">
          {t("newagent.computer")}
        </div>
        <div className="flex flex-col gap-0.5">
          {machineChips.map((m) => {
            const pressed = m.isAutoChoice ? autoMachine : (showAutoChoice ? (!autoMachine && mid === m.id) : mid === m.id);
            const itemDot = m.isAutoChoice
              ? (hubFallback ? "bg-orange" : "bg-accent")
              : !m.online
                ? "bg-ink-3"
                : m.eligible === false
                  ? "bg-orange"
                  : "bg-green";
            const disabled = workspaceLocked || !m.online;
            return (
              <button
                key={m.id}
                type="button"
                aria-pressed={pressed}
                title={m.headroom || undefined}
                data-machine-chip={m.id}
                disabled={disabled}
                onClick={() => {
                  if (!(m.isAutoChoice ? autoMachine : (showAutoChoice ? (!autoMachine && m.id === mid) : m.id === mid))) {
                    onSelectMachine(m.id);
                  }
                  onClose();
                }}
                className={cx(
                  "touch-hit flex w-full items-center gap-2 rounded-control px-2.5 py-2 text-left transition-colors duration-150",
                  workspaceLocked && mid === m.id ? "disabled:opacity-100" : "disabled:opacity-45",
                  pressed ? "bg-hover text-ink" : "text-ink-2 enabled:hover:bg-hover enabled:hover:text-ink",
                )}
              >
                <span className={cx("size-2 shrink-0 rounded-full", itemDot)} />
                <span className="min-w-0 flex-1">
                  <span className="flex items-baseline gap-1.5">
                    <span className={cx("truncate text-meta", pressed ? "font-medium text-ink" : "text-ink")}>{m.name}</span>
                    {!m.isAutoChoice && hubLabel(m, machines) && (
                      <span className="shrink-0 text-submeta text-ink-3">{hubLabel(m, machines)}</span>
                    )}
                    {!m.online && (
                      <span className="shrink-0 text-submeta text-ink-3">{t("machines.offline")}</span>
                    )}
                  </span>
                  {m.headroom && (
                    <span className={cx("mt-0.5 block truncate text-submeta", m.eligible === false ? "text-orange" : "text-ink-3")}>
                      {m.headroom}
                    </span>
                  )}
                </span>
                {pressed && <Icon name="check" size={14} stroke={2.4} className="shrink-0 text-ink" />}
              </button>
            );
          })}
        </div>
      </AnchoredPopover>
    </>
  );
}

export interface MachineRecommendationStripProps {
  dispatchState: PlacementLoadState<DispatchMachineResources>;
  showAutoChoice: boolean;
  autoMachine: boolean;
  autoTargetId: string;
  autoTargetName: string;
  mid: string;
  activeAutoSummary: string;
  selectedRec: PlacementRecommendation | undefined;
  selectedRecSummary: string;
  workspaceLocked: boolean;
  onSelectAuto: () => void;
}

export function MachineRecommendationStrip({
  dispatchState,
  showAutoChoice,
  autoMachine,
  autoTargetId,
  autoTargetName,
  mid,
  activeAutoSummary,
  selectedRec,
  selectedRecSummary,
  workspaceLocked,
  onSelectAuto,
}: MachineRecommendationStripProps) {
  const dispatchData = dispatchState.data;
  const canSwitchToRecommended = Boolean(
    autoTargetId && autoTargetId !== mid && !workspaceLocked,
  );

  return (
    <div
      data-testid="new-agent-machine-recommendation"
      aria-live="polite"
      className="flex flex-wrap items-center gap-x-2 gap-y-1 rounded-control bg-inset px-2.5 py-1.5 text-submeta shadow-hairline"
    >
      {dispatchState.status === "loading" && (
        <span className="flex items-center gap-1.5 text-ink-3" role="status">
          <Spinner size={12} />
          <span>{t("newagent.machine_rec_checking")}</span>
        </span>
      )}
      {dispatchState.status === "ready" && dispatchData && showAutoChoice && autoMachine && (
        <>
          <Pill tone={dispatchData.hub_fallback ? "orange" : "accent"} size="sm">
            {t("newagent.machine_auto")}
          </Pill>
          <span className={cx("min-w-0 flex-1 leading-snug [overflow-wrap:anywhere]", dispatchData.hub_fallback ? "text-orange" : "text-ink-2")}>
            {dispatchData.hub_fallback
              ? (activeAutoSummary
                  ? t("newagent.machine_rec_hub_fallback_detail", { name: autoTargetName, summary: activeAutoSummary })
                  : t("newagent.machine_rec_hub_fallback", { name: autoTargetName }))
              : (activeAutoSummary
                  ? t("newagent.machine_rec_auto_detail", { name: autoTargetName, summary: activeAutoSummary })
                  : t("newagent.machine_rec_auto_bare", { name: autoTargetName }))}
          </span>
        </>
      )}
      {dispatchState.status === "ready" && dispatchData && !autoTargetId && (
        <span role="status" className="leading-snug text-orange [overflow-wrap:anywhere]">
          {t("newagent.machine_rec_no_match")}
        </span>
      )}
      {dispatchState.status === "ready" && dispatchData && (!showAutoChoice || !autoMachine) && autoTargetId && (
        <>
          {selectedRecSummary && (
            <span className={cx("min-w-0 leading-snug [overflow-wrap:anywhere]", selectedRec && !selectedRec.eligible ? "text-orange" : "text-ink-2")}>
              {selectedRecSummary}
            </span>
          )}
          {autoTargetId !== mid && (
            <span className="text-ink-3">
              {t("newagent.machine_rec_manual_hint", { name: autoTargetName })}
            </span>
          )}
          {canSwitchToRecommended && (
            <button
              type="button"
              data-testid="new-agent-machine-rec-switch"
              onClick={onSelectAuto}
              className="touch-hit ml-auto shrink-0 whitespace-nowrap font-medium text-accent-ink hover:underline"
            >
              {t("newagent.machine_rec_switch", { name: autoTargetName || AUTO_MACHINE })}
            </button>
          )}
        </>
      )}
      {dispatchState.status === "error" && (
        <span className="flex w-full items-center justify-between gap-2 text-ink-3" role="status">
          <span className="min-w-0 flex-1 leading-snug">{t("newagent.machine_rec_unavailable")}</span>
          <Button size="sm" tone="quiet" onClick={dispatchState.retry} className="shrink-0 whitespace-nowrap">
            {t("newagent.retry")}
          </Button>
        </span>
      )}
    </div>
  );
}
