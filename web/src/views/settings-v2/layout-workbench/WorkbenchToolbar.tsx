// Single-row minimalist Studio workbench topbar (#28869):
// Unified 3-in-1 Device/Scope selector (with Preview-Only section), compact Scene selector (12 scenes),
// integrated Search + Region Directory, unified Layout Tools menu (Preset / Copy / History / Restore),
// Fullscreen toggle, and conditional Scope Mismatch strip (hidden when editing matches preview).
import { Suspense } from "react";
import { t } from "../../../i18n";
import { lazyPage } from "../../../lib/lazy-page";
import { uIPlacementScope, type UIPlacementScope } from "../../../lib/ui-placements-wire";
import { Icon, type IconName } from "../../../ui/icons";
import { setTheme } from "../../theme";
import type { WorkbenchScene } from "../interface-layout-catalog";
import { COPY_TARGET_OPTIONS } from "../interface-layout-model";
import { HistoryPopover } from "./HistoryPopover";
import { RestoreAllDialog } from "./RestoreAllDialog";
import { StageViewportHud } from "./StageViewportHud";
import type { WorkbenchController } from "./useWorkbenchController";
import {
  PREVIEW_HOST_OPTIONS,
  previewLabelFor,
  scopeLabelFor,
} from "./useWorkbenchNavigation";
import { WorkbenchSearch } from "./WorkbenchSearch";

const PRIMARY_SCENES: readonly { id: WorkbenchScene; icon: IconName }[] = [
  { id: "chat", icon: "chat" },
  { id: "files", icon: "folder" },
  { id: "terminal", icon: "terminal" },
  { id: "inbox", icon: "inbox" },
  { id: "overview", icon: "home" },
  { id: "tasks", icon: "checklist" },
  { id: "agents", icon: "agent" },
];

const SECONDARY_SCENES: readonly { id: WorkbenchScene; icon: IconName }[] = [
  { id: "messages", icon: "chat" },
  { id: "schedules", icon: "clock" },
  { id: "devices", icon: "machine" },
  { id: "spaces", icon: "layers" },
  { id: "web_preview", icon: "web" },
];

const ALL_SCENES = [...PRIMARY_SCENES, ...SECONDARY_SCENES];

const DEVICE_SCOPE_CHOICES: readonly UIPlacementScope[] = [
  uIPlacementScope("web:regular"),
  uIPlacementScope("web:compact"),
  uIPlacementScope("ios:compact"),
  uIPlacementScope("ios:regular"),
  uIPlacementScope("android:compact"),
  uIPlacementScope("harmony:compact"),
];

function scopeIconFor(scope: UIPlacementScope): IconName {
  const raw = scope as string;
  if (raw === "global") return "globe";
  if (raw === "compact" || raw.endsWith(":compact")) return "phone";
  return "monitor";
}

const CopyDiffDialog = lazyPage(() =>
  import("./CopyDiffDialog").then((m) => m.CopyDiffDialog),
);

export interface WorkbenchToolbarProps {
  controller: WorkbenchController;
  previewDark?: boolean;
  effectiveScale?: number;
  zoomPercent?: number;
  isViewModified?: boolean;
  onStepZoom?: (direction: -1 | 1) => void;
  onResetView?: () => void;
}

export function WorkbenchToolbar({
  controller,
  previewDark = false,
  effectiveScale,
  zoomPercent,
  isViewModified = false,
  onStepZoom,
  onResetView,
}: WorkbenchToolbarProps) {
  const { navigation, layout, restore, status, history, copyDiff, preset, edits } = controller;
  const {
    previewViewport,
    setPreviewViewport,
    previewHost,
    selectPreviewHost,
    editingScope,
    selectEditingScope,
    switchEditingToScope,
    scopeMismatch,
    effectiveScope,
    scene,
    setScene,
    fullscreen,
    setFullscreen,
    inspectorOpen,
    setInspectorOpen,
    showHidden,
    setShowHidden,
  } = navigation;
  const {
    toggleMenu,
    closeMenu,
    sceneRef,
    scopeRef,
    toolsRef,
    sceneMenuOpen,
    scopeMenuOpen,
    toolsMenuOpen,
    copyMenuOpen,
    historyOpen,
    historyAlignRight,
    confirmClearHistory,
    setConfirmClearHistory,
    restoreOpen,
    restoreAlignRight,
  } = navigation.toolbar;
  const { assistantName, totalHiddenCount } = layout;
  const {
    resetPlan,
    openRestoreDialog,
    canConfirmRestoreAll,
    restoreIncludePrivate,
    setRestoreIncludePrivate,
    restoreIncludeSidebar,
    setRestoreIncludeSidebar,
    restoreIncludeOverview,
    setRestoreIncludeOverview,
    handleConfirmRestoreAll,
    handleRollbackSnapshot,
  } = restore;
  const { canWritePlacements, busy } = status;
  const { historyEntries, currentPayloadFingerprint, clearHistory, removeHistoryEntry } = history;
  const { handleCopyToScope } = edits;

  const copyTargets = COPY_TARGET_OPTIONS.filter((opt) => opt.scope !== effectiveScope);
  const currentWebClientScope = uIPlacementScope(`web:${previewViewport}`);

  const isExtraCustomDeviceScope =
    editingScope !== "global" &&
    editingScope !== "regular" &&
    editingScope !== "compact" &&
    !DEVICE_SCOPE_CHOICES.includes(editingScope);

  const deviceScopeItems: {
    scope: UIPlacementScope;
    modeAttr?: string;
    label: string;
    icon: IconName;
  }[] = [
    ...DEVICE_SCOPE_CHOICES.map((scope) => ({
      scope,
      modeAttr: scope === currentWebClientScope ? "client" : undefined,
      label: scopeLabelFor(scope),
      icon: scopeIconFor(scope),
    })),
    ...(isExtraCustomDeviceScope
      ? [
          {
            scope: editingScope,
            label: scopeLabelFor(editingScope),
            icon: scopeIconFor(editingScope),
          },
        ]
      : []),
  ];

  const sharedScopeItems: {
    scope: UIPlacementScope;
    modeAttr: string;
    label: string;
    sub: string;
    icon: IconName;
  }[] = [
    {
      scope: uIPlacementScope("global"),
      modeAttr: "global",
      label: t("settings-ui-layout.scope_global"),
      sub: t("settings-ui-layout.scope_global_sub"),
      icon: "globe",
    },
    {
      scope: uIPlacementScope("regular"),
      modeAttr: "regular",
      label: t("settings-ui-layout.scope_all_regular"),
      sub: t("settings-ui-layout.scope_regular_sub"),
      icon: "monitor",
    },
    {
      scope: uIPlacementScope("compact"),
      modeAttr: "compact",
      label: t("settings-ui-layout.scope_all_compact"),
      sub: t("settings-ui-layout.scope_compact_sub"),
      icon: "phone",
    },
  ];

  const editingLabel = scopeLabelFor(editingScope);
  const previewLabel = previewLabelFor(previewHost, previewViewport);
  const activeSceneMeta = ALL_SCENES.find((entry) => entry.id === scene) ?? PRIMARY_SCENES[0]!;
  const toolsAnyOpen = toolsMenuOpen || copyMenuOpen || historyOpen || restoreOpen;

  return (
    <div className="uil-workbench-topbar" data-testid="uil-workbench-topbar">
      {/* Single-Row Minimalist Main Toolbar */}
      <div className="uil-topbar-row uil-topbar-row-single" data-testid="uil-topbar-row-primary">
        <div className="uil-topbar-primary-left">
          {/* 1. Unified 3-in-1 Device / Editing Scope Selector */}
          <div className="uil-locate-wrap" ref={scopeRef}>
            <button
              type="button"
              className="uil-bar-trigger uil-scope-unified-trigger"
              data-testid="uil-scope-trigger"
              data-active-scope={effectiveScope}
              data-mismatch={scopeMismatch ? "true" : undefined}
              aria-expanded={scopeMenuOpen}
              aria-haspopup="dialog"
              title={t("settings-ui-layout.scope_hint")}
              onClick={() => toggleMenu("scope")}
            >
              <Icon name={scopeIconFor(editingScope)} size={13} stroke={1.9} className="uil-trigger-icon" />
              <span className="uil-bar-trigger-label">{editingLabel}</span>
              {scopeMismatch && <span className="uil-scope-mismatch-dot" aria-hidden="true" />}
              <Icon name="chevron" size={11} stroke={2} className="uil-trigger-caret" />
            </button>

            {scopeMenuOpen && (
              <div
                className="uil-locate-menu uil-device-menu"
                role="dialog"
                data-testid="uil-device-scope-menu"
                aria-label={t("settings-ui-layout.scope_menu_aria")}
              >
                <div className="uil-locate-group" role="listbox" aria-label={t("settings-ui-layout.scope_group_devices")}>
                  <div className="uil-locate-group-label">{t("settings-ui-layout.scope_group_devices")}</div>
                  {deviceScopeItems.map((opt) => {
                    const selected = editingScope === opt.scope;
                    return (
                      <button
                        key={opt.scope}
                        type="button"
                        role="option"
                        aria-selected={selected}
                        data-scope-option={opt.modeAttr}
                        data-scope-value={opt.scope}
                        data-active={selected ? "true" : undefined}
                        className="uil-locate-item"
                        onClick={() => selectEditingScope(opt.scope)}
                      >
                        <Icon name={opt.icon} size={13} stroke={1.85} className="uil-menu-item-icon" />
                        <span className="uil-locate-item-label">{opt.label}</span>
                        {selected && <Icon name="check" size={12} stroke={2.2} />}
                      </button>
                    );
                  })}
                </div>

                <div className="uil-locate-group" role="listbox" aria-label={t("settings-ui-layout.scope_group_shared")}>
                  <div className="uil-locate-group-label">{t("settings-ui-layout.scope_group_shared")}</div>
                  {sharedScopeItems.map((opt) => {
                    const selected = editingScope === opt.scope;
                    return (
                      <button
                        key={opt.scope}
                        type="button"
                        role="option"
                        aria-selected={selected}
                        data-scope-option={opt.modeAttr}
                        data-scope-value={opt.scope}
                        data-active={selected ? "true" : undefined}
                        className="uil-locate-item uil-scope-item"
                        onClick={() => selectEditingScope(opt.scope)}
                      >
                        <Icon name={opt.icon} size={13} stroke={1.85} className="uil-menu-item-icon uil-scope-item-icon" />
                        <span className="uil-scope-item-copy">
                          <span className="uil-locate-item-label">{opt.label}</span>
                          <span className="uil-scope-item-sub">{opt.sub}</span>
                        </span>
                        {selected && <Icon name="check" size={12} stroke={2.2} />}
                      </button>
                    );
                  })}
                </div>

                {/* Advanced Preview-Only Controls (decoupled from editingScope) */}
                <div className="uil-scope-preview-panel" data-testid="uil-preview-only-section">
                  <div className="uil-scope-preview-head">
                    <span className="uil-locate-group-label uil-scope-preview-title">
                      {t("settings-ui-layout.scope_preview_only_title")}
                    </span>
                    <span className="uil-scope-preview-current">{previewLabel}</span>
                  </div>
                  <div className="uil-scope-preview-controls">
                    <div className="uil-seg uil-seg-full" role="group" aria-label={t("settings-ui-layout.form_factor_aria")}>
                      <button
                        type="button"
                        className="uil-seg-btn"
                        data-form-btn="regular"
                        aria-pressed={previewViewport === "regular"}
                        onClick={() => setPreviewViewport("regular")}
                      >
                        <Icon name="monitor" size={12} />
                        <span>{t("settings-ui-layout.form_desktop")}</span>
                      </button>
                      <button
                        type="button"
                        className="uil-seg-btn"
                        data-form-btn="compact"
                        aria-pressed={previewViewport === "compact"}
                        onClick={() => setPreviewViewport("compact")}
                      >
                        <Icon name="phone" size={12} />
                        <span>{t("settings-ui-layout.form_phone")}</span>
                      </button>
                    </div>

                    <div className="uil-host-pills" role="group" aria-label={t("settings-ui-layout.preview_host_aria")}>
                      {PREVIEW_HOST_OPTIONS.map((host) => {
                        const selected = previewHost === host;
                        return (
                          <button
                            key={host}
                            type="button"
                            className="uil-host-pill"
                            data-preview-host-option={host}
                            aria-pressed={selected}
                            onClick={() => selectPreviewHost(host)}
                          >
                            {t(`settings-ui-layout.platform_${host}`)}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                  <p className="uil-scope-preview-note">
                    {t("settings-ui-layout.scope_preview_only_note", { editing: editingLabel })}
                  </p>
                </div>
              </div>
            )}
          </div>

          {/* 2. Compact Scene Dropdown Selector (all 12 scenes grouped cleanly) */}
          <div className="uil-locate-wrap" ref={sceneRef}>
            <button
              type="button"
              className="uil-bar-trigger uil-scene-trigger"
              data-testid="uil-scene-trigger"
              data-active-scene={scene}
              aria-expanded={sceneMenuOpen}
              aria-haspopup="listbox"
              aria-label={t("settings-ui-layout.scene_group_aria")}
              onClick={() => toggleMenu("scene")}
            >
              <Icon name={activeSceneMeta.icon} size={13} stroke={1.9} className="uil-trigger-icon" />
              <span className="uil-bar-trigger-label">{t(`settings-ui-layout.scene_${scene}`)}</span>
              <Icon name="chevron" size={11} stroke={2} className="uil-trigger-caret" />
            </button>

            {sceneMenuOpen && (
              <div
                className="uil-locate-menu uil-scene-menu"
                role="listbox"
                data-testid="uil-scene-menu"
                aria-label={t("settings-ui-layout.scene_group_aria")}
              >
                <div className="uil-locate-group">
                  <div className="uil-locate-group-label">{t("settings-ui-layout.scene_primary_menu_title")}</div>
                  {PRIMARY_SCENES.map((entry) => {
                    const selected = scene === entry.id;
                    return (
                      <button
                        key={entry.id}
                        type="button"
                        role="option"
                        aria-selected={selected}
                        data-scene-btn={entry.id}
                        data-active={selected ? "true" : undefined}
                        className="uil-locate-item"
                        onClick={() => {
                          setScene(entry.id);
                          closeMenu("scene");
                        }}
                      >
                        <Icon name={entry.icon} size={13} stroke={1.85} className="uil-menu-item-icon" />
                        <span className="uil-locate-item-label">{t(`settings-ui-layout.scene_${entry.id}`)}</span>
                        {selected && <Icon name="check" size={12} stroke={2.2} />}
                      </button>
                    );
                  })}
                </div>
                <div className="uil-locate-group">
                  <div className="uil-locate-group-label">{t("settings-ui-layout.scene_more_menu_title")}</div>
                  {SECONDARY_SCENES.map((entry) => {
                    const selected = scene === entry.id;
                    return (
                      <button
                        key={entry.id}
                        type="button"
                        role="option"
                        aria-selected={selected}
                        data-scene-btn={entry.id}
                        data-active={selected ? "true" : undefined}
                        className="uil-locate-item"
                        onClick={() => {
                          setScene(entry.id);
                          closeMenu("scene");
                        }}
                      >
                        <Icon name={entry.icon} size={13} stroke={1.85} className="uil-menu-item-icon" />
                        <span className="uil-locate-item-label">{t(`settings-ui-layout.scene_${entry.id}`)}</span>
                        {selected && <Icon name="check" size={12} stroke={2.2} />}
                      </button>
                    );
                  })}
                </div>
              </div>
            )}
          </div>

          {/* 3. Search & Integrated Region Directory */}
          <WorkbenchSearch controller={controller} />
        </div>

        <div className="uil-topbar-primary-right">
          {/* 4. Unified Layout Tools Menu (Compact Focus / Copy to… / History / Restore defaults) */}
          <div className="uil-locate-wrap" ref={toolsRef}>
            <button
              type="button"
              className="uil-tools-trigger"
              data-testid="uil-tools-trigger"
              data-active={toolsAnyOpen ? "true" : undefined}
              aria-expanded={toolsAnyOpen}
              aria-haspopup="menu"
              aria-label={t("settings-ui-layout.tools_menu_title")}
              title={t("settings-ui-layout.tools_menu_title")}
              onClick={() => toggleMenu(toolsAnyOpen ? (toolsMenuOpen ? "tools" : copyMenuOpen ? "copy" : historyOpen ? "history" : "restore") : "tools")}
            >
              <Icon name="more" size={15} stroke={2} />
            </button>

            {toolsMenuOpen && (
              <div
                className="uil-locate-menu uil-tools-menu"
                role="menu"
                data-testid="uil-tools-menu"
                aria-label={t("settings-ui-layout.tools_menu_title")}
              >
                <div className="uil-locate-group-label">{t("settings-ui-layout.tools_menu_title")}</div>

                {preset.available && (
                  <button
                    type="button"
                    role="menuitem"
                    className="uil-locate-item uil-tools-item"
                    data-testid="uil-preset-trigger"
                    data-preset-id={preset.plan.presetId}
                    disabled={!canWritePlacements || busy}
                    title={t("settings-ui-layout.preset_compact_focus_hint")}
                    onClick={() => {
                      closeMenu("tools");
                      preset.expand();
                    }}
                  >
                    <Icon name="sparkles" size={13} stroke={1.85} className="uil-menu-item-icon" />
                    <span className="uil-locate-item-label">{t("settings-ui-layout.preset_compact_focus_trigger")}</span>
                  </button>
                )}

                <button
                  type="button"
                  role="menuitem"
                  className="uil-locate-item uil-tools-item"
                  data-testid="uil-copy-scope-trigger"
                  disabled={!canWritePlacements}
                  title={t("settings-ui-layout.copy_scope_title")}
                  onClick={() => toggleMenu("copy")}
                >
                  <Icon name="copy" size={13} stroke={1.85} className="uil-menu-item-icon" />
                  <span className="uil-locate-item-label">{t("settings-ui-layout.copy_scope_short")}</span>
                  <Icon name="chevronRight" size={12} stroke={2} className="uil-trigger-caret" />
                </button>

                <button
                  type="button"
                  role="menuitem"
                  className="uil-locate-item uil-tools-item"
                  data-testid="uil-history-trigger"
                  title={t("settings-ui-layout.history_title")}
                  onClick={() => toggleMenu("history")}
                >
                  <Icon name="history" size={13} stroke={1.85} className="uil-menu-item-icon" />
                  <span className="uil-locate-item-label">{t("settings-ui-layout.history_trigger")}</span>
                  {historyEntries.length > 0 && (
                    <span className="uil-toolbar-count" data-testid="uil-history-count">
                      {historyEntries.length}
                    </span>
                  )}
                </button>

                <div className="uil-menu-sep" role="separator" />

                <button
                  type="button"
                  role="menuitem"
                  className="uil-locate-item uil-tools-item uil-tools-item-danger uil-restore-all-btn"
                  data-testid="uil-restore-all-trigger"
                  disabled={!resetPlan.hasAnyCustomized || busy}
                  title={
                    resetPlan.hasAnyCustomized
                      ? t("settings-ui-layout.restore_all_title", { scope: editingLabel })
                      : t("settings-ui-layout.restore_all_already_default")
                  }
                  onClick={openRestoreDialog}
                >
                  <Icon name="rotateLeft" size={13} stroke={1.85} className="uil-menu-item-icon" />
                  <span className="uil-locate-item-label">{t("settings-ui-layout.restore_all_trigger")}</span>
                </button>
              </div>
            )}

            {copyMenuOpen && (
              <div
                className="uil-locate-menu uil-tools-menu uil-copy-submenu"
                role="menu"
                data-testid="uil-copy-menu"
                aria-label={t("settings-ui-layout.copy_scope_title")}
              >
                <div className="uil-submenu-head">
                  <button
                    type="button"
                    className="uil-submenu-back"
                    aria-label={t("settings-ui-layout.tools_menu_back")}
                    onClick={() => toggleMenu("tools")}
                  >
                    <Icon name="chevronLeft" size={12} stroke={2.1} />
                  </button>
                  <span className="uil-submenu-title">
                    {t("settings-ui-layout.copy_scope_from", { source: editingLabel })}
                  </span>
                </div>
                <div className="uil-submenu-list">
                  {copyTargets.map((opt) => (
                    <button
                      key={opt.scope}
                      type="button"
                      role="menuitem"
                      data-copy-target={opt.scope}
                      className="uil-locate-item"
                      onClick={() => handleCopyToScope(opt.scope as UIPlacementScope)}
                    >
                      <Icon name={scopeIconFor(opt.scope)} size={13} stroke={1.85} className="uil-menu-item-icon" />
                      <span className="uil-locate-item-label">{scopeLabelFor(opt.scope)}</span>
                    </button>
                  ))}
                </div>
              </div>
            )}

            {historyOpen && (
              <HistoryPopover
                effectiveScope={effectiveScope}
                alignRight={historyAlignRight}
                historyEntries={historyEntries}
                currentPayloadFingerprint={currentPayloadFingerprint}
                confirmClearHistory={confirmClearHistory}
                setConfirmClearHistory={setConfirmClearHistory}
                busy={busy}
                onClearHistory={clearHistory}
                onRemoveEntry={removeHistoryEntry}
                onRollbackSnapshot={(entry) => void handleRollbackSnapshot(entry)}
                onClose={() => closeMenu("history")}
              />
            )}

            {restoreOpen && (
              <RestoreAllDialog
                effectiveScope={effectiveScope}
                assistantName={assistantName}
                alignRight={restoreAlignRight}
                resetPlan={resetPlan}
                canConfirmRestoreAll={canConfirmRestoreAll}
                restoreIncludePrivate={restoreIncludePrivate}
                setRestoreIncludePrivate={setRestoreIncludePrivate}
                restoreIncludeSidebar={restoreIncludeSidebar}
                setRestoreIncludeSidebar={setRestoreIncludeSidebar}
                restoreIncludeOverview={restoreIncludeOverview}
                setRestoreIncludeOverview={setRestoreIncludeOverview}
                onConfirmRestoreAll={() => void handleConfirmRestoreAll()}
                onClose={() => closeMenu("restore")}
              />
            )}
          </div>

          {/* 5. Fullscreen right inspector collapse/expand toggle */}
          {fullscreen && (
            <button
              type="button"
              className="uil-icon-btn"
              data-testid="uil-inspector-toggle"
              data-active={inspectorOpen ? "true" : undefined}
              aria-pressed={inspectorOpen}
              aria-label={t("settings-ui-layout.inspector_toggle")}
              title={t("settings-ui-layout.inspector_toggle")}
              onClick={() => setInspectorOpen((v) => !v)}
            >
              <Icon name="sidebar" size={14} />
            </button>
          )}

          {/* 6. Fullscreen workbench toggle */}
          <button
            type="button"
            className="uil-fullscreen-btn"
            data-testid="uil-fullscreen-toggle"
            data-active={fullscreen ? "true" : undefined}
            aria-label={t(fullscreen ? "settings-ui-layout.fullscreen_exit" : "settings-ui-layout.fullscreen_enter")}
            title={t(fullscreen ? "settings-ui-layout.fullscreen_exit" : "settings-ui-layout.fullscreen_enter")}
            onClick={() => setFullscreen((f) => !f)}
          >
            <Icon name={fullscreen ? "x" : "expand"} size={13} />
            <span className="uil-fullscreen-label">
              {t(fullscreen ? "settings-ui-layout.fullscreen_exit" : "settings-ui-layout.fullscreen_enter")}
            </span>
          </button>
        </div>
      </div>

      {/* Conditional Scope Mismatch Strip — hidden cleanly whenever editing matches preview */}
      {scopeMismatch && (
        <div
          className="uil-scope-strip"
          data-testid="uil-scope-strip"
          data-mismatch="true"
          role="status"
        >
          <div className="uil-scope-strip-context">
            <span className="uil-scope-strip-item" data-testid="uil-editing-scope-badge">
              <span className="uil-scope-strip-key">{t("settings-ui-layout.status_editing_label")}</span>
              <strong className="uil-scope-strip-val">{editingLabel}</strong>
            </span>
            <span className="uil-scope-strip-sep" aria-hidden="true">/</span>
            <span className="uil-scope-strip-item" data-testid="uil-preview-target-badge">
              <span className="uil-scope-strip-key">{t("settings-ui-layout.status_preview_label")}</span>
              <span className="uil-scope-strip-val">{previewLabel}</span>
            </span>
          </div>

          <div
            className="uil-scope-mismatch"
            data-testid="uil-scope-mismatch-notice"
            data-mismatch-reason={scopeMismatch.reason}
          >
            <span className="uil-scope-mismatch-text">
              {t("settings-ui-layout.scope_mismatch_hint", { editing: editingLabel })}
            </span>
            <button
              type="button"
              className="uil-scope-switch-btn"
              data-testid="uil-switch-editing-scope-btn"
              data-suggested-scope={scopeMismatch.suggestedScope}
              onClick={() => switchEditingToScope(scopeMismatch.suggestedScope)}
            >
              {t("settings-ui-layout.scope_switch_to_target", {
                target: scopeLabelFor(scopeMismatch.suggestedScope),
              })}
            </button>
          </div>
        </div>
      )}

      {/* Floating Bottom-Right Canvas Viewport HUD (X-Ray, Theme, Zoom) */}
      {effectiveScale !== undefined && zoomPercent !== undefined && onStepZoom && onResetView && (
        <StageViewportHud
          previewDark={previewDark}
          showHidden={showHidden}
          totalHiddenCount={totalHiddenCount}
          effectiveScale={effectiveScale}
          zoomPercent={zoomPercent}
          isViewModified={isViewModified}
          fullscreen={fullscreen}
          inspectorOpen={inspectorOpen}
          onToggleShowHidden={() => setShowHidden((v) => !v)}
          onToggleTheme={() => setTheme(previewDark ? "light" : "dark")}
          onStepZoom={onStepZoom}
          onResetView={onResetView}
        />
      )}

      {/* Lazy-loaded Cross-Scope Copy Diff Confirmation Dialog (#28869 Phase 12-5) */}
      {copyDiff.plan && (
        <Suspense fallback={null}>
          <CopyDiffDialog
            plan={copyDiff.plan}
            busy={busy}
            onConfirm={() => void copyDiff.confirmCopy()}
            onCancel={copyDiff.cancelCopy}
          />
        </Suspense>
      )}
    </div>
  );
}
