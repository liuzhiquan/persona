// Floating bottom-right canvas viewport HUD (X-Ray hidden preview toggle, light/dark toggle, proportional zoom).
// Kept separate from governed WorkbenchStage.tsx as a clean settings-v2 workbench subcomponent (#28869).
import type { MouseEvent, PointerEvent } from "react";
import { t } from "../../../i18n";
import { Icon } from "../../../ui/icons";
import { MAX_SCALE, MIN_SCALE } from "./useStageScale";

export interface StageViewportHudProps {
  previewDark: boolean;
  showHidden: boolean;
  totalHiddenCount: number;
  effectiveScale: number;
  zoomPercent: number;
  isViewModified: boolean;
  fullscreen?: boolean;
  inspectorOpen?: boolean;
  onToggleShowHidden: () => void;
  onToggleTheme: () => void;
  onStepZoom: (direction: -1 | 1) => void;
  onResetView: () => void;
}

const stopPointer = (e: PointerEvent<HTMLDivElement>) => {
  e.stopPropagation();
};

const stopClick = (e: MouseEvent<HTMLDivElement>) => {
  e.stopPropagation();
};

export function StageViewportHud({
  previewDark,
  showHidden,
  totalHiddenCount,
  effectiveScale,
  zoomPercent,
  isViewModified,
  fullscreen = false,
  inspectorOpen = false,
  onToggleShowHidden,
  onToggleTheme,
  onStepZoom,
  onResetView,
}: StageViewportHudProps) {
  return (
    <div
      className="uil-stage-hud"
      data-testid="uil-stage-hud"
      data-uil-stage-hud="true"
      data-hud-fullscreen={fullscreen ? "true" : undefined}
      data-hud-inspector={fullscreen && inspectorOpen ? "true" : undefined}
      role="toolbar"
      aria-label={t("settings-ui-layout.hud_aria")}
      onPointerDown={stopPointer}
      onClick={stopClick}
    >
      <button
        type="button"
        className="uil-hud-xray-btn"
        data-testid="uil-show-hidden-toggle"
        aria-pressed={showHidden}
        title={t("settings-ui-layout.hud_xray_hint")}
        onClick={onToggleShowHidden}
      >
        <Icon name="eye" size={13} stroke={1.9} />
        <span className="uil-hud-xray-label">{t("settings-ui-layout.hud_xray_label")}</span>
        {totalHiddenCount > 0 && (
          <span className="uil-hud-count" data-testid="uil-hud-hidden-count">
            {totalHiddenCount}
          </span>
        )}
      </button>

      <span className="uil-hud-sep" aria-hidden="true" />

      <button
        type="button"
        className="uil-hud-icon-btn"
        data-testid="uil-theme-toggle"
        aria-label={t(previewDark ? "settings-ui-layout.theme_preview_dark" : "settings-ui-layout.theme_preview_light")}
        title={t(previewDark ? "settings-ui-layout.theme_preview_dark" : "settings-ui-layout.theme_preview_light")}
        onClick={onToggleTheme}
      >
        <Icon name={previewDark ? "sun" : "moon"} size={13} stroke={1.9} />
      </button>

      <span className="uil-hud-sep" aria-hidden="true" />

      <div className="uil-hud-zoom" data-testid="uil-zoom-control">
        <button
          type="button"
          className="uil-hud-zoom-btn"
          data-testid="uil-zoom-out"
          aria-label={t("settings-ui-layout.zoom_out")}
          title={t("settings-ui-layout.zoom_out")}
          disabled={effectiveScale <= MIN_SCALE + 0.005}
          onClick={() => onStepZoom(-1)}
        >
          <Icon name="minus" size={11} stroke={2.2} />
        </button>
        <button
          type="button"
          className="uil-hud-zoom-readout"
          data-testid="uil-zoom-reset"
          data-modified={isViewModified ? "true" : undefined}
          aria-label={t("settings-ui-layout.zoom_fit_aria", { percent: zoomPercent })}
          title={t("settings-ui-layout.zoom_fit")}
          onClick={onResetView}
        >
          {zoomPercent}%
        </button>
        <button
          type="button"
          className="uil-hud-zoom-btn"
          data-testid="uil-zoom-in"
          aria-label={t("settings-ui-layout.zoom_in")}
          title={t("settings-ui-layout.zoom_in")}
          disabled={effectiveScale >= MAX_SCALE - 0.005}
          onClick={() => onStepZoom(1)}
        >
          <Icon name="plus" size={11} stroke={2.2} />
        </button>
      </div>
    </div>
  );
}
