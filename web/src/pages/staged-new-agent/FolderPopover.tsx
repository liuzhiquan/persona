// Pre-session workspace and directory selector pill + popover.
// Carries the complete folder browser, breadcrumbs, Windows drives, recent directories,
// desktop temporary sessions, new-folder naming, and Orca/Paseo workspace selection.
import { Suspense, useLayoutEffect, useRef } from "react";
import { t } from "../../i18n";
import { engineName } from "../../lib/engines";
import { baseName, shortPath } from "../../lib/format";
import { lazyPage } from "../../lib/lazy-page";
import type { StartBlockerTone } from "../../lib/new-agent-start";
import type { Machine } from "../../lib/types";
import type { HostWorkspace } from "../../lib/workspace-catalog";
import type { StartGroup } from "../../lib/workspace-start";
import type { WorkspaceTarget } from "../../lib/workspace-target";
import { Button, cx, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { onSegmentKey, SegmentedTrack } from "../../ui/Segmented";
import { WorkspaceChoices } from "../../views/NewAgentWorkspaces";
import { AnchoredPopover } from "./AnchoredPopover";
import { AGENTS_LAUNCH_WORKSPACE } from "./launch-bar-layout";

const FOLDER_VIEWS = ["browse", "recent"] as const;

const DesktopTemporaryRow = lazyPage(() => import("../../views/NewAgentDesktop").then((m) => m.DesktopTemporaryRow));
const DesktopFolderNote = lazyPage(() => import("../../views/NewAgentDesktop").then((m) => m.DesktopFolderNote));
const NewFolderButton = lazyPage(() => import("../../views/NewAgentDesktop").then((m) => m.NewFolderButton));
const NewFolderNaming = lazyPage(() => import("../../views/NewAgentDesktop").then((m) => m.NewFolderNaming));

export interface DirsSnapshot {
  path: string;
  parent?: string;
  entries: { name: string; path: string; is_git?: boolean }[];
  recent?: { path: string; name: string; last_used?: string }[];
}

export interface DriveRoot {
  path: string;
  label: string;
}

export interface FolderSelectorProps {
  open: boolean;
  anchor: HTMLElement | null;
  triggerRef: React.Ref<HTMLButtonElement>;
  hideTrigger?: boolean;
  onToggle: () => void;
  onClose: () => void;
  picked: Machine | undefined;
  windowsMachine: boolean;
  workspace: WorkspaceTarget | null;
  workspaceCurrent: boolean;
  workspaceGroups: StartGroup[];
  catalogFailed: boolean;
  onClearWorkspace: () => void;
  onPickWorkspace: (w: HostWorkspace) => void;
  cwd: string;
  onTypeCwd: (text: string) => void;
  onClearCwd: () => void;
  onNavigateFolder: (dir: string) => void;
  folderInputRef: React.RefObject<HTMLInputElement | null>;
  workspaceCardRef: React.RefObject<HTMLDivElement | null>;
  folderHighlighted: boolean;
  workspaceHighlighted: boolean;
  advancedBlockerTone: StartBlockerTone | undefined;
  directoryBlocked: boolean;
  resolvingFolder: boolean;
  desktopStart: boolean;
  desktopScratch: boolean;
  codexApp: boolean;
  onUseTemporary: () => void;
  naming: boolean;
  setNaming: (on: boolean) => void;
  dirs: DirsSnapshot | null;
  loadingDirs: boolean;
  visibleEntries: { name: string; path: string; is_git?: boolean }[];
  recentFolders: { path: string; name: string; last_used?: string }[];
  folderView: "browse" | "recent";
  setFolderView: (view: "browse" | "recent") => void;
  showRecent: boolean;
  breadcrumbs: { label: string; path: string }[];
  canUp: boolean;
  drivesView: boolean;
  setDrivesView: (on: boolean) => void;
  openDrives: () => void;
  currentDrive: string;
  driveRoots: DriveRoot[];
  driveRootsLoading: boolean;
  driveRootsError: string;
  onRetryDriveRoots: () => void;
}

export function FolderSelector({
  open,
  anchor,
  triggerRef,
  hideTrigger = false,
  onToggle,
  onClose,
  picked,
  windowsMachine,
  workspace,
  workspaceCurrent,
  workspaceGroups,
  catalogFailed,
  onClearWorkspace,
  onPickWorkspace,
  cwd,
  onTypeCwd,
  onClearCwd,
  onNavigateFolder,
  folderInputRef,
  workspaceCardRef,
  folderHighlighted,
  workspaceHighlighted,
  advancedBlockerTone,
  directoryBlocked,
  resolvingFolder,
  desktopStart,
  desktopScratch,
  codexApp,
  onUseTemporary,
  naming,
  setNaming,
  dirs,
  loadingDirs,
  visibleEntries,
  recentFolders,
  setFolderView,
  showRecent,
  breadcrumbs,
  canUp,
  drivesView,
  setDrivesView,
  openDrives,
  currentDrive,
  driveRoots,
  driveRootsLoading,
  driveRootsError,
  onRetryDriveRoots,
}: FolderSelectorProps) {
  const breadcrumbRef = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const nav = breadcrumbRef.current;
    if (nav) nav.scrollLeft = nav.scrollWidth;
  }, [dirs?.path, showRecent, drivesView, open]);

  const hasErrorHighlight = folderHighlighted || workspaceHighlighted;
  const pillIcon = workspace ? "git" : desktopScratch ? "spark" : "folder";
  const pillLabel = workspace
    ? (workspace.label || baseName(workspace.cwd) || t("newagent-workspace.destination"))
    : desktopScratch
      ? t("newagent.temporary_session")
      : cwd.trim()
        ? shortPath(cwd)
        : t("newagent.choose_folder_pill");
  const pillTitle = workspace ? workspace.cwd : cwd.trim() || pillLabel;

  return (
    <>
      {!hideTrigger && (
        <button
          ref={triggerRef}
          type="button"
          data-testid="new-agent-folder-trigger"
          data-ui-placement={AGENTS_LAUNCH_WORKSPACE}
          aria-haspopup="dialog"
          aria-expanded={open}
          title={pillTitle}
          onClick={onToggle}
          className={cx(
            "touch-hit inline-flex h-8 max-w-64 min-w-0 shrink items-center gap-1.5 rounded-full border px-2.5 text-label font-medium whitespace-nowrap transition-colors duration-150",
            hasErrorHighlight
              ? (advancedBlockerTone === "error"
                  ? "border-red bg-surface text-red"
                  : "border-accent bg-surface text-accent-ink")
              : open
                ? "border-line-strong bg-hover text-ink"
                : "border-line bg-surface text-ink-2 hover:border-line-strong hover:bg-hover hover:text-ink",
          )}
        >
          <Icon name={pillIcon} size={13} className={cx("shrink-0", hasErrorHighlight ? "" : "text-ink-3")} />
          <span className={cx("min-w-0 truncate", !workspace && !desktopScratch && cwd.trim() && "font-mono text-submeta")}>
            {pillLabel}
          </span>
          {loadingDirs && <Spinner size={10} />}
          <Icon name="chevron" size={12} stroke={2.2} className="shrink-0 text-ink-3" />
        </button>
      )}

      <AnchoredPopover
        open={open}
        anchor={anchor}
        onClose={onClose}
        label={t("newagent.folder")}
        width={440}
        testId="new-agent-folder-popover"
      >
        <div className="flex flex-col gap-3">
          {catalogFailed && (
            <p role="alert" className="text-submeta text-red">
              {t("newagent.workspace_load_failed")}
            </p>
          )}
          {workspace ? (
            <div>
              <div className="mb-1.5 text-label font-medium text-ink-2">{t("newagent-workspace.destination")}</div>
              <div
                ref={workspaceCardRef}
                data-testid="new-agent-workspace"
                data-start-blocker-field={workspaceHighlighted ? "workspace" : undefined}
                className={cx(
                  "flex min-w-0 flex-col gap-1.5 rounded-control bg-inset px-3 py-2.5 text-meta text-ink",
                  workspaceHighlighted ? "ring-1 ring-red" : "shadow-hairline",
                )}
              >
                <span className="font-medium [overflow-wrap:anywhere]">
                  {workspace.label || baseName(workspace.cwd) || t("newagent-workspace.destination")}
                </span>
                <span className="font-mono text-ink-2 [overflow-wrap:anywhere]">{workspace.cwd}</span>
                <span className="text-ink-2 [overflow-wrap:anywhere]">{engineName(workspace.host, picked)}</span>
                <p className="text-submeta text-ink-3">{t("newagent-workspace.existing_hint")}</p>
                {!workspaceCurrent && (
                  <p role="alert" className="text-red">{t("newagent-workspace.owner_changed")}</p>
                )}
                <div>
                  <Button tone="quiet" onClick={onClearWorkspace}>
                    {t("newagent-workspace.choose_folder")}
                  </Button>
                </div>
              </div>
            </div>
          ) : (
            <>
              {workspaceGroups.length > 0 && (
                <div>
                  <div className="mb-1.5 text-label font-medium text-ink-2">{t("newagent-workspace.destination")}</div>
                  <WorkspaceChoices
                    groups={workspaceGroups}
                    onPick={(w) => {
                      onPickWorkspace(w);
                      onClose();
                    }}
                  />
                </div>
              )}
              <div>
                <div className="mb-1.5 text-label font-medium text-ink-2">{t("newagent.folder")}</div>
                {desktopScratch && (
                  <Suspense fallback={null}>
                    <DesktopTemporaryRow codex={codexApp} />
                  </Suspense>
                )}
                <div className="relative">
                  <input
                    ref={folderInputRef}
                    value={desktopScratch ? "" : cwd}
                    onChange={(e) => onTypeCwd(e.target.value)}
                    placeholder={t(windowsMachine ? "newagent.folder_placeholder_windows" : "newagent.folder_placeholder")}
                    spellCheck={false}
                    aria-invalid={folderHighlighted || undefined}
                    data-start-blocker-field={folderHighlighted ? "folder" : undefined}
                    className={cx(
                      "h-9 w-full rounded-control bg-inset px-3 font-mono text-meta text-ink outline-none placeholder:font-sans placeholder:text-ink-3",
                      folderHighlighted
                        ? (advancedBlockerTone === "error" ? "ring-1 ring-red" : "ring-2 ring-accent")
                        : "shadow-hairline focus:ring-1 focus:ring-accent",
                      !desktopScratch && cwd && "pr-8",
                    )}
                  />
                  {!desktopScratch && cwd && (
                    <button
                      type="button"
                      aria-label={t("newagent.clear_folder")}
                      onClick={onClearCwd}
                      className="touch-hit absolute top-1/2 right-1.5 flex size-6 -translate-y-1/2 items-center justify-center rounded-chip text-ink-3 hover:bg-hover hover:text-ink"
                    >
                      <Icon name="x" size={12} stroke={2.2} />
                    </button>
                  )}
                </div>
                {directoryBlocked && cwd.trim() && !resolvingFolder && (
                  <p role="alert" className="mt-1 text-submeta text-red">
                    {t("newagent.folder_absolute_required")}
                  </p>
                )}
                <div className="mt-2 flex max-h-56 flex-col overflow-hidden rounded-control bg-inset shadow-hairline">
                  <div className="flex shrink-0 items-center gap-1.5 border-b border-line bg-surface px-2 py-1.5">
                    {showRecent ? (
                      <span className="min-w-0 flex-1 truncate text-submeta font-medium text-ink-3">
                        {t("newagent.recent_folders")}
                      </span>
                    ) : (
                      <div className="flex min-w-0 flex-1 items-center gap-1">
                        {canUp && (
                          <button
                            type="button"
                            aria-label={t("newagent.parent_folder")}
                            onClick={() => {
                              if (dirs?.parent && dirs.parent !== dirs.path) onNavigateFolder(dirs.parent);
                              else openDrives();
                            }}
                            className="touch-hit -ml-1 flex size-5 shrink-0 items-center justify-center rounded-chip text-ink-3 hover:bg-hover hover:text-ink"
                          >
                            <Icon name="chevronLeft" size={12} stroke={2.4} />
                          </button>
                        )}
                        {breadcrumbs.length > 0 ? (
                          <nav ref={breadcrumbRef} aria-label={t("newagent.folder_path")} className="flex min-w-0 flex-1 items-center gap-0.5 overflow-x-auto text-label">
                            {breadcrumbs.map((seg, i) => {
                              const last = i === breadcrumbs.length - 1;
                              return (
                                <span key={`${seg.path}:${i}`} className="flex shrink-0 items-center gap-0.5">
                                  {i > 0 && <span aria-hidden className="px-0.5 text-ink-3">{windowsMachine ? "\\" : "/"}</span>}
                                  <button
                                    type="button"
                                    data-breadcrumb-path={seg.path}
                                    aria-current={last ? "location" : undefined}
                                    title={seg.path}
                                    onClick={() => (seg.path === "drives" ? openDrives() : onNavigateFolder(seg.path))}
                                    className={cx(
                                      "touch-hit rounded-chip px-1 py-0.5 whitespace-nowrap transition-colors hover:bg-hover hover:text-ink",
                                      last ? "font-medium text-ink" : "text-ink-2",
                                    )}
                                  >
                                    {seg.label}
                                  </button>
                                </span>
                              );
                            })}
                          </nav>
                        ) : (
                          <span className="min-w-0 flex-1 truncate text-label text-ink-3">
                            {t("newagent.home_folder")}
                          </span>
                        )}
                      </div>
                    )}
                    {!showRecent && driveRoots.length > 0 && (
                      <select
                        value={currentDrive}
                        onChange={(e) => e.target.value && onNavigateFolder(e.target.value)}
                        aria-label={t("newagent.drive_selector")}
                        className="h-6 max-w-24 shrink-0 rounded-chip bg-inset px-1 text-submeta text-ink shadow-hairline outline-none"
                      >
                        <option value="">{t("newagent.drives")}</option>
                        {driveRoots.map((drive) => (
                          <option key={drive.path} value={drive.path}>{drive.label}</option>
                        ))}
                      </select>
                    )}
                    {loadingDirs && <Spinner size={10} />}
                    {!showRecent && !drivesView && desktopStart && dirs?.path && !naming && (
                      <Suspense fallback={null}>
                        <NewFolderButton onClick={() => setNaming(true)} />
                      </Suspense>
                    )}
                    {recentFolders.length > 0 && (
                      <SegmentedTrack
                        role="radiogroup"
                        label={t("newagent.folder_view")}
                        data-testid="folder-view-toggle"
                        className="flex h-6 shrink-0 items-center rounded-chip p-0.5"
                        thumbClassName="rounded-chip"
                      >
                        {FOLDER_VIEWS.map((view, i) => {
                          const selected = (showRecent ? "recent" : "browse") === view;
                          return (
                            <button
                              key={view}
                              type="button"
                              role="radio"
                              aria-checked={selected}
                              tabIndex={selected ? 0 : -1}
                              data-selected={selected}
                              onClick={() => { setDrivesView(false); setFolderView(view); }}
                              onKeyDown={(e) => onSegmentKey(e, i, FOLDER_VIEWS.length, (j) => { setDrivesView(false); setFolderView(FOLDER_VIEWS[j]!); })}
                              className={cx(
                                "touch-hit relative z-10 h-5 whitespace-nowrap rounded-chip px-1.5 text-submeta font-medium transition-colors duration-150",
                                selected ? "text-ink" : "text-ink-3 hover:text-ink",
                              )}
                            >
                              {t(view === "browse" ? "newagent.browse" : "newagent.recent")}
                            </button>
                          );
                        })}
                      </SegmentedTrack>
                    )}
                  </div>
                  <div className="min-h-0 flex-1 overflow-y-auto bg-surface p-1">
                    {drivesView ? (
                      <div data-testid="new-agent-drives" className="flex flex-col">
                        {driveRootsLoading ? (
                          <div className="flex items-center justify-center px-2 py-4"><Spinner size={14} /></div>
                        ) : driveRootsError ? (
                          <div role="alert" className="flex items-center gap-2 px-2 py-2 text-label text-red">
                            <span className="min-w-0 flex-1">{t("newagent.drives_load_failed", { error: driveRootsError })}</span>
                            <Button tone="quiet" onClick={onRetryDriveRoots}>{t("newagent.retry")}</Button>
                          </div>
                        ) : driveRoots.length === 0 ? (
                          <p className="px-2 py-4 text-center text-label text-ink-3">{t("newagent.drives_empty")}</p>
                        ) : (
                          driveRoots.map((drive) => (
                            <DirRow
                              key={drive.path}
                              name={drive.label}
                              path={drive.path}
                              sub={drive.path}
                              selected={cwd === drive.path}
                              onPick={() => onNavigateFolder(drive.path)}
                            />
                          ))
                        )}
                      </div>
                    ) : showRecent ? (
                      recentFolders.map((d) => (
                        <DirRow
                          key={d.path}
                          name={d.name || baseName(d.path)}
                          path={d.path}
                          sub={shortPath(d.path)}
                          selected={!desktopScratch && cwd === d.path}
                          onPick={() => {
                            onNavigateFolder(d.path);
                            onClose();
                          }}
                        />
                      ))
                    ) : (
                      <>
                        {naming && dirs?.path && (
                          <Suspense fallback={null}>
                            <NewFolderNaming
                              key={dirs.path}
                              folder={dirs.path}
                              onCancel={() => setNaming(false)}
                              onUse={(made) => {
                                onNavigateFolder(made);
                                setNaming(false);
                              }}
                            />
                          </Suspense>
                        )}
                        {visibleEntries.length > 0 ? (
                          visibleEntries.map((d) => (
                            <DirRow
                              key={d.path}
                              name={d.name}
                              path={d.path}
                              git={d.is_git}
                              selected={!desktopScratch && cwd === d.path}
                              drillable
                              onPick={() => onNavigateFolder(d.path)}
                            />
                          ))
                        ) : (
                          !loadingDirs && dirs && !naming && (
                            <div className="px-2 py-3 text-center text-label text-ink-3">
                              {t("newagent.no_subfolders")}
                            </div>
                          )
                        )}
                      </>
                    )}
                  </div>
                </div>
                {desktopStart && (
                  <Suspense fallback={null}>
                    <DesktopFolderNote codex={codexApp} scratch={desktopScratch} onUseTemporary={onUseTemporary} />
                  </Suspense>
                )}
              </div>
            </>
          )}
        </div>
      </AnchoredPopover>
    </>
  );
}

function DirRow({
  name,
  path,
  sub,
  git,
  selected,
  drillable,
  onPick,
}: {
  name: string;
  path: string;
  sub?: string;
  git?: boolean;
  selected: boolean;
  drillable?: boolean;
  onPick: () => void;
}) {
  return (
    <button
      type="button"
      data-dir-row
      onClick={onPick}
      title={path}
      className={cx(
        "group/dir flex h-8 w-full items-center gap-2 rounded-chip px-2 text-left transition-colors pointer-coarse:min-h-11",
        selected ? "bg-accent-tint" : "hover:bg-hover",
      )}
    >
      <Icon name={git ? "git" : "folder"} size={13} className={cx("shrink-0", selected ? "text-accent-ink" : "text-ink-3")} />
      <span className={cx("shrink-0 truncate text-meta", selected ? "font-medium text-accent-ink" : "text-ink")}>{name}</span>
      {sub && <span className="min-w-0 truncate font-mono text-submeta text-ink-3">{sub}</span>}
      {drillable && <Icon name="chevronRight" size={12} stroke={2.4} className="ml-auto shrink-0 text-ink-3 transition-colors group-hover/dir:text-ink" />}
    </button>
  );
}
