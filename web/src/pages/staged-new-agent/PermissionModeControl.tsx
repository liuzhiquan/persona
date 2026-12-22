// Compact permission mode pill and popover inside the staged New Agent composer action row.
// Aligns visually with ChatView's PermissionPicker while supporting both Claude/Antigravity modes
// and provider-listed modes, keeping shared icons, calm warning styling, and bypassWarning().
import { useRef } from "react";
import { t } from "../../i18n";
import { permissionModeLook, permissionModeToneClass } from "../../lib/header-mode";
import { BYPASS_MODE, bypassWarning, listedModeOption, modeTitle, type ModeOption } from "../../lib/session-actions";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { AnchoredPopover } from "./AnchoredPopover";

const COMPOSER_PERMISSION_PLACEMENT = "core/composer.permission-mode";

export interface PermissionModeControlProps {
  open: boolean;
  onToggle: () => void;
  onClose: () => void;
  claudeModes: boolean;
  claudeModeOptions: ModeOption[];
  effectiveClaudeMode: string;
  resolvedClaudeDefault: string;
  resolvedClaudeMode: string;
  onChooseClaudeMode: (mode: string) => void;
  providerModes: string[] | undefined;
  providerMode: string;
  resolvedProviderDefault: string;
  resolvedProviderMode: string;
  onChooseProviderMode: (mode: string) => void;
}

export function PermissionModeControl({
  open,
  onToggle,
  onClose,
  claudeModes,
  claudeModeOptions,
  effectiveClaudeMode,
  resolvedClaudeDefault,
  resolvedClaudeMode,
  onChooseClaudeMode,
  providerModes,
  providerMode,
  resolvedProviderDefault,
  resolvedProviderMode,
  onChooseProviderMode,
}: PermissionModeControlProps) {
  const triggerRef = useRef<HTMLButtonElement>(null);

  const showProviderModes = Boolean(providerModes && providerModes.some((m) => m !== "default"));
  if (!claudeModes && !showProviderModes) return null;

  const activeMode = claudeModes ? resolvedClaudeMode : resolvedProviderMode;
  const bypass = activeMode === BYPASS_MODE;
  const listedDefault = Boolean(showProviderModes && !resolvedProviderMode);
  const look = permissionModeLook(activeMode || undefined, { listedDefault });

  const chipLabel = claudeModes
    ? (effectiveClaudeMode
        ? modeTitle(effectiveClaudeMode)
        : resolvedClaudeDefault
          ? modeTitle(resolvedClaudeDefault)
          : t("newagent.follow_launcher"))
    : (resolvedProviderMode
        ? listedModeOption(resolvedProviderMode).title
        : t("newagent.follow_launcher"));

  const chipTip = bypass
    ? bypassWarning()
    : claudeModes
      ? (claudeModeOptions.find((m) => m.id === activeMode)?.detail ?? t("newagent.permission_mode_hint"))
      : (activeMode ? listedModeOption(activeMode).detail : t("newagent.provider_mode_hint"));

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        data-testid="new-agent-permission-trigger"
        data-ui-placement={COMPOSER_PERMISSION_PLACEMENT}
        data-mode={activeMode || undefined}
        data-bypass={bypass || undefined}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label={t("newagent.permission_mode") + ": " + chipLabel}
        title={chipTip}
        onMouseDown={(e) => e.preventDefault()}
        onClick={onToggle}
        className={cx(
          "touch-hit inline-flex h-8 min-w-0 max-w-44 shrink items-center gap-1 rounded-full border px-2.5 text-label font-medium whitespace-nowrap transition-colors duration-150",
          bypass
            ? "border-orange/40 bg-orange-tint text-orange hover:bg-hover"
            : open
              ? "border-line-strong bg-hover text-ink"
              : "border-transparent text-ink-2 hover:border-line-strong hover:bg-hover hover:text-ink",
          !bypass && look.tone === "accent" && "text-mode-acts",
        )}
      >
        <Icon name={look.icon} size={14} stroke={2} className="shrink-0" />
        <span className="min-w-0 truncate">{chipLabel}</span>
        <Icon name="chevron" size={12} stroke={2.2} className="shrink-0 opacity-70" />
      </button>

      <AnchoredPopover
        open={open}
        anchor={triggerRef.current}
        onClose={onClose}
        label={t("newagent.permission_mode")}
        width={340}
        testId="new-agent-permission-popover"
        className="p-2"
      >
        <div className="px-2 pt-1 pb-1.5 text-submeta font-medium text-ink-3">
          {t("newagent.permission_mode")}
        </div>

        {claudeModes && (
          <>
            <div role="radiogroup" aria-label={t("newagent.permission_mode")} className="flex flex-col gap-0.5">
              <ModeRow
                selected={effectiveClaudeMode === ""}
                icon={permissionModeLook(resolvedClaudeDefault || undefined).icon}
                toneClass={permissionModeToneClass(permissionModeLook(resolvedClaudeDefault || undefined).tone)}
                title={resolvedClaudeDefault
                  ? t("newagent.follow_launcher_mode", { mode: modeTitle(resolvedClaudeDefault) })
                  : t("newagent.follow_launcher")}
                onClick={() => {
                  onChooseClaudeMode("");
                  onClose();
                }}
              />
              {claudeModeOptions.map((m) => {
                const itemLook = permissionModeLook(m.id);
                const isBypass = m.id === BYPASS_MODE;
                return (
                  <ModeRow
                    key={m.id}
                    selected={effectiveClaudeMode === m.id}
                    icon={itemLook.icon}
                    toneClass={isBypass && effectiveClaudeMode === m.id ? "text-red" : permissionModeToneClass(itemLook.tone)}
                    title={m.title}
                    detail={m.detail}
                    onClick={() => {
                      onChooseClaudeMode(m.id);
                      onClose();
                    }}
                  />
                );
              })}
            </div>
            <p className={cx("mt-2 border-t border-line px-2 pt-2 text-submeta leading-snug", resolvedClaudeMode === BYPASS_MODE ? "text-red" : "text-ink-3")}>
              {effectiveClaudeMode === BYPASS_MODE
                ? bypassWarning()
                : effectiveClaudeMode
                  ? claudeModeOptions.find((m) => m.id === effectiveClaudeMode)?.detail ?? t("newagent.permission_mode_hint")
                  : resolvedClaudeDefault
                    ? t("newagent.permission_mode_resolved", {
                        mode: modeTitle(resolvedClaudeDefault),
                        detail: resolvedClaudeDefault === BYPASS_MODE
                          ? bypassWarning()
                          : claudeModeOptions.find((m) => m.id === resolvedClaudeDefault)?.detail ?? t("newagent.permission_mode_hint"),
                      })
                    : t("newagent.permission_mode_hint")}
            </p>
          </>
        )}

        {showProviderModes && providerModes && (
          <>
            <div
              role="radiogroup"
              aria-label={t("newagent.permission_mode")}
              data-testid="new-agent-provider-modes"
              className="flex flex-col gap-0.5"
            >
              <ModeRow
                selected={providerMode === "" || providerMode === "default" || !providerModes.includes(providerMode)}
                icon={permissionModeLook(undefined, { listedDefault: true }).icon}
                toneClass="text-ink-2"
                title={t("newagent.follow_launcher")}
                onClick={() => {
                  onChooseProviderMode("");
                  onClose();
                }}
              />
              {providerModes.filter((id) => id !== "default").map(listedModeOption).map((m) => {
                const itemLook = permissionModeLook(m.id);
                const isBypass = m.id === BYPASS_MODE;
                return (
                  <ModeRow
                    key={m.id}
                    selected={providerMode === m.id}
                    icon={itemLook.icon}
                    toneClass={isBypass && providerMode === m.id ? "text-red" : permissionModeToneClass(itemLook.tone)}
                    title={m.title}
                    detail={m.detail}
                    onClick={() => {
                      onChooseProviderMode(m.id);
                      onClose();
                    }}
                  />
                );
              })}
            </div>
            <p className={cx("mt-2 border-t border-line px-2 pt-2 text-submeta leading-snug", resolvedProviderMode === BYPASS_MODE ? "text-red" : "text-ink-3")}>
              {resolvedProviderMode === BYPASS_MODE
                ? bypassWarning()
                : !providerMode && resolvedProviderDefault
                  ? t("newagent.permission_mode_resolved", {
                      mode: listedModeOption(resolvedProviderDefault).title,
                      detail: listedModeOption(resolvedProviderDefault).detail || t("newagent.provider_mode_hint"),
                    })
                  : t("newagent.provider_mode_hint")}
            </p>
          </>
        )}
      </AnchoredPopover>
    </>
  );
}

function ModeRow({
  selected,
  icon,
  toneClass,
  title,
  detail,
  onClick,
}: {
  selected: boolean;
  icon: string;
  toneClass: string;
  title: string;
  detail?: string;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      role="radio"
      aria-checked={selected}
      onClick={onClick}
      className={cx(
        "touch-hit flex w-full items-start gap-2 rounded-control px-2.5 py-2 text-left transition-colors duration-150",
        selected ? "bg-hover text-ink" : "text-ink-2 hover:bg-hover hover:text-ink",
      )}
    >
      <Icon name={icon} size={14} stroke={2} className={cx("mt-0.5 shrink-0", toneClass)} />
      <span className="min-w-0 flex-1">
        <span className={cx("block text-meta", selected ? "font-medium text-ink" : "text-ink")}>{title}</span>
        {detail && <span className="mt-0.5 block text-submeta leading-snug text-ink-3">{detail}</span>}
      </span>
      {selected && <Icon name="check" size={14} stroke={2.4} className="mt-0.5 shrink-0 text-ink" />}
    </button>
  );
}
