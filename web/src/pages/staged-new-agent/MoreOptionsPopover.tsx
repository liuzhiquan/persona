// Progressive-disclosure "Options" popover for low-frequency pre-session options
// (Git worktree, compare runs, project document, engine host), effort override, and
// `core/agents.launch-surface` extension slots, plus active indicator pills on the strip.
import { Fragment, type ReactNode } from "react";
import { t } from "../../i18n";
import { MAX_RUNS } from "../../lib/compare-runs";
import { engineName } from "../../lib/engines";
import { shortPath } from "../../lib/format";
import { effortTitle } from "../../lib/session-actions";
import type { Machine } from "../../lib/types";
import type { WorkspaceTarget } from "../../lib/workspace-target";
import { agentBranch, agentNameHint, suggestedPath, type WorktreeStatus } from "../../lib/worktree";
import { cx, Switch } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { ProjectDocumentSource, type ProjectDocumentSnapshot } from "../../views/NewAgentProjectDocument";
import { AnchoredPopover } from "./AnchoredPopover";
import {
  AGENTS_LAUNCH_COMPARE_RUNS,
  AGENTS_LAUNCH_EMPTY_START,
  AGENTS_LAUNCH_ENGINE_HOST,
  AGENTS_LAUNCH_MACHINE,
  AGENTS_LAUNCH_PROJECT_DOCUMENT,
  AGENTS_LAUNCH_WORKSPACE,
  AGENTS_LAUNCH_WORKTREE,
  type AgentsLaunchBarControlID,
} from "./launch-bar-layout";

export interface MoreOptionsProps {
  open: boolean;
  anchor: HTMLElement | null;
  triggerRef: React.Ref<HTMLButtonElement>;
  onToggle: () => void;
  onClose: () => void;
  moreOrder: readonly AgentsLaunchBarControlID[];
  pinnedSet: ReadonlySet<AgentsLaunchBarControlID>;
  picked: Machine | undefined;
  machineLabel: string;
  folderLabel: string;
  onOpenMachine: () => void;
  onOpenFolder: () => void;
  showQuickEmptyStart: boolean;
  wtBusy: boolean;
  onQuickEmptyStart: () => void;
  prompt: string;
  cwd: string;
  desktopStart: boolean;
  desktopScratch: boolean;
  workspace: WorkspaceTarget | null;
  worktreeOffered: boolean;
  inWorktree: boolean;
  setInWorktree: (on: boolean) => void;
  wtBranch: string;
  setWtBranch: (branch: string) => void;
  wtError: string;
  clearWtError: () => void;
  worktreeHighlighted: boolean;
  worktreeBranchRef: React.RefObject<HTMLInputElement | null>;
  repo: WorktreeStatus | null;
  runsOffered: boolean;
  runTimes: number;
  setRunTimes: (n: number) => void;
  runCount: number;
  hosts: string[];
  host: string;
  hostDefault: string;
  setHost: (h: string) => void;
  efforts: string[];
  effort: string;
  onEffortChange: (effort: string) => void;
  attachedDocument: ProjectDocumentSnapshot | null;
  hasDocumentScope: boolean;
  extensionSlot: ReactNode;
}

export function MoreOptionsSelector({
  open,
  anchor,
  triggerRef,
  onToggle,
  onClose,
  moreOrder,
  pinnedSet,
  picked,
  machineLabel,
  folderLabel,
  onOpenMachine,
  onOpenFolder,
  showQuickEmptyStart,
  wtBusy,
  onQuickEmptyStart,
  prompt,
  cwd,
  desktopStart,
  desktopScratch,
  workspace,
  worktreeOffered,
  inWorktree,
  setInWorktree,
  wtBranch,
  setWtBranch,
  wtError,
  clearWtError,
  worktreeHighlighted,
  worktreeBranchRef,
  repo,
  runsOffered,
  runTimes,
  setRunTimes,
  runCount,
  hosts,
  host,
  hostDefault,
  setHost,
  efforts,
  effort,
  onEffortChange,
  attachedDocument,
  hasDocumentScope,
  extensionSlot,
}: MoreOptionsProps) {
  const canWorktree = worktreeOffered && !desktopScratch;
  const canHosts = !desktopStart && !workspace && hosts.length > 1;
  const showEffort = efforts.length > 0;
  const canProjectDoc = Boolean(hasDocumentScope || attachedDocument);

  const worktreeInMore = moreOrder.includes(AGENTS_LAUNCH_WORKTREE);
  const runsInMore = moreOrder.includes(AGENTS_LAUNCH_COMPARE_RUNS);
  const hostInMore = moreOrder.includes(AGENTS_LAUNCH_ENGINE_HOST);
  const docInMore = moreOrder.includes(AGENTS_LAUNCH_PROJECT_DOCUMENT);
  const runsMergedIntoWorktree = worktreeInMore && runsInMore && canWorktree;

  const isSectionRenderable = (id: AgentsLaunchBarControlID): boolean => {
    switch (id) {
      case AGENTS_LAUNCH_MACHINE:
      case AGENTS_LAUNCH_WORKSPACE:
        return true;
      case AGENTS_LAUNCH_EMPTY_START:
        return showQuickEmptyStart;
      case AGENTS_LAUNCH_WORKTREE:
        return canWorktree;
      case AGENTS_LAUNCH_COMPARE_RUNS:
        return runsOffered && !runsMergedIntoWorktree;
      case AGENTS_LAUNCH_PROJECT_DOCUMENT:
        return canProjectDoc;
      case AGENTS_LAUNCH_ENGINE_HOST:
        return canHosts;
    }
  };

  const renderableMore = moreOrder.filter(isSectionRenderable);
  const hasExtensionSlot = Array.isArray(extensionSlot) ? extensionSlot.length > 0 : Boolean(extensionSlot);
  const hasPopoverContent = renderableMore.length > 0 || hasExtensionSlot || showEffort || Boolean(wtError);

  const worktreeActive = inWorktree && canWorktree && worktreeInMore && !pinnedSet.has(AGENTS_LAUNCH_WORKTREE);
  const runsActive = runCount > 1 && runsOffered && runsInMore && !pinnedSet.has(AGENTS_LAUNCH_COMPARE_RUNS);
  const nonDefaultHost = canHosts && Boolean(host && host !== hostDefault) && hostInMore && !pinnedSet.has(AGENTS_LAUNCH_ENGINE_HOST);
  const docActive = Boolean(attachedDocument) && docInMore && !pinnedSet.has(AGENTS_LAUNCH_PROJECT_DOCUMENT);

  if (!hasPopoverContent && !worktreeActive && !runsActive && !nonDefaultHost && !docActive) return null;

  const renderRunsControl = () => (
    <div data-new-agent-runs data-ui-placement={AGENTS_LAUNCH_COMPARE_RUNS} className={runsMergedIntoWorktree ? "mt-2 pl-5" : "rounded-control bg-inset px-3 py-2.5 shadow-hairline"}>
      <div className="flex items-center gap-2">
        <span id="new-agent-runs" className="shrink-0 text-submeta text-ink-3">{t("newagent.runs")}</span>
        <div role="radiogroup" aria-labelledby="new-agent-runs" className="flex gap-1">
          {Array.from({ length: MAX_RUNS }, (_, i) => i + 1).map((n) => (
            <ChoiceButton key={n} radio selected={runTimes === n} onClick={() => setRunTimes(n)}>
              {n}
            </ChoiceButton>
          ))}
        </div>
      </div>
      {runTimes > 1 && (
        <p className="mt-1 text-submeta leading-snug text-ink-3">
          {t("newagent.runs_hint", { count: runTimes })}
        </p>
      )}
    </div>
  );

  const renderMoreSection = (id: AgentsLaunchBarControlID) => {
    switch (id) {
      case AGENTS_LAUNCH_MACHINE:
        return (
          <button
            type="button"
            data-ui-placement={AGENTS_LAUNCH_MACHINE}
            onClick={() => {
              onClose();
              onOpenMachine();
            }}
            className="touch-hit flex w-full items-center gap-2 rounded-control bg-inset px-3 py-2 text-left text-meta text-ink shadow-hairline transition-colors hover:bg-hover"
          >
            <Icon name="machine" size={14} className="shrink-0 text-ink-3" />
            <span className="text-ink-2">{t("newagent.computer")}</span>
            <span className="ml-auto min-w-0 truncate font-medium text-ink">{machineLabel}</span>
            <Icon name="chevronRight" size={12} stroke={2.2} className="shrink-0 text-ink-3" />
          </button>
        );
      case AGENTS_LAUNCH_WORKSPACE:
        return (
          <button
            type="button"
            data-ui-placement={AGENTS_LAUNCH_WORKSPACE}
            onClick={() => {
              onClose();
              onOpenFolder();
            }}
            className="touch-hit flex w-full items-center gap-2 rounded-control bg-inset px-3 py-2 text-left text-meta text-ink shadow-hairline transition-colors hover:bg-hover"
          >
            <Icon name="folder" size={14} className="shrink-0 text-ink-3" />
            <span className="text-ink-2">{t("newagent.folder")}</span>
            <span className="ml-auto min-w-0 truncate font-mono text-submeta text-ink">{folderLabel}</span>
            <Icon name="chevronRight" size={12} stroke={2.2} className="shrink-0 text-ink-3" />
          </button>
        );
      case AGENTS_LAUNCH_EMPTY_START:
        return (
          <button
            type="button"
            data-testid="new-agent-quick-start"
            data-ui-placement={AGENTS_LAUNCH_EMPTY_START}
            disabled={wtBusy}
            title={t("newagent.quick_empty_start_hint")}
            onClick={() => {
              onClose();
              onQuickEmptyStart();
            }}
            className="touch-hit flex w-full items-center gap-2 rounded-control bg-inset px-3 py-2 text-left text-meta text-ink shadow-hairline transition-colors enabled:hover:bg-hover disabled:opacity-45"
          >
            <Icon name="terminal" size={14} className="shrink-0 text-ink-3" />
            <span className="min-w-0 flex-1 font-medium text-ink">{t("newagent.quick_empty_start")}</span>
            <span className="truncate text-submeta text-ink-3">{t("newagent.quick_empty_start_hint")}</span>
          </button>
        );
      case AGENTS_LAUNCH_WORKTREE:
        return (
          <div
            data-testid="new-agent-worktree"
            data-ui-placement={AGENTS_LAUNCH_WORKTREE}
            data-start-blocker-field={worktreeHighlighted ? "worktree" : undefined}
            className={cx(
              "rounded-control bg-inset px-3 py-2.5",
              worktreeHighlighted ? "ring-1 ring-red" : "shadow-hairline",
            )}
          >
            <div className="flex items-center gap-2">
              <Icon name="branch" size={13} stroke={2.2} className="shrink-0 text-ink-2" />
              <span className="min-w-0 flex-1 truncate text-meta font-medium text-ink">{t("newagent.worktree")}</span>
              <Switch on={inWorktree} onChange={setInWorktree} label={t("newagent.worktree")} />
            </div>
            <p className="mt-1 pl-5 text-submeta leading-snug text-ink-3">{t("newagent.worktree_hint")}</p>
            {inWorktree && (
              <label className="mt-2 flex items-center gap-2 pl-5">
                <span className="shrink-0 text-submeta text-ink-3">{t("newagent.worktree_branch")}</span>
                <input
                  ref={worktreeBranchRef}
                  value={wtBranch}
                  onChange={(e) => {
                    setWtBranch(e.target.value);
                    clearWtError();
                  }}
                  placeholder={agentBranch(agentNameHint(prompt, cwd))}
                  spellCheck={false}
                  data-worktree-branch
                  className="h-7 min-w-0 flex-1 rounded-control bg-surface px-2 font-mono text-label text-ink shadow-hairline outline-none placeholder:text-ink-3 focus:ring-1 focus:ring-accent"
                />
              </label>
            )}
            {inWorktree && repo?.checkouts && (
              <p data-worktree-path className="mt-1 truncate pl-5 font-mono text-submeta text-ink-3">
                {t("newagent.worktree_path", {
                  path: shortPath(suggestedPath(repo.checkouts, wtBranch.trim() || agentBranch(agentNameHint(prompt, cwd)))),
                })}
              </p>
            )}
            {runsMergedIntoWorktree && runsOffered && renderRunsControl()}
            {wtError && (
              <p role="alert" className="mt-1.5 pl-5 text-submeta leading-snug text-red">
                {t("newagent.worktree_failed", { error: wtError })}
              </p>
            )}
          </div>
        );
      case AGENTS_LAUNCH_COMPARE_RUNS:
        return runsOffered ? renderRunsControl() : null;
      case AGENTS_LAUNCH_ENGINE_HOST:
        return (
          <div data-ui-placement={AGENTS_LAUNCH_ENGINE_HOST}>
            <div className="mb-1.5 text-label font-medium text-ink-2">{t("lib-engines.start_in")}</div>
            <div role="radiogroup" aria-label={t("lib-engines.start_in")} data-testid="start-host" className="flex flex-wrap gap-1.5">
              {hosts.map((h) => (
                <ChoiceButton key={h} radio selected={(host || hostDefault) === h} onClick={() => setHost(h)}>
                  {engineName(h, picked)}
                  {h === hostDefault ? ` · ${t("lib-engines.default")}` : ""}
                </ChoiceButton>
              ))}
            </div>
          </div>
        );
      case AGENTS_LAUNCH_PROJECT_DOCUMENT:
        return (
          <div data-ui-placement={AGENTS_LAUNCH_PROJECT_DOCUMENT}>
            <ProjectDocumentSource />
          </div>
        );
    }
  };

  return (
    <>
      {hasPopoverContent && (
        <button
          ref={triggerRef}
          type="button"
          data-testid="new-agent-more-trigger"
          aria-haspopup="dialog"
          aria-expanded={open}
          onClick={onToggle}
          className={cx(
            "touch-hit inline-flex h-8 shrink-0 items-center gap-1.5 rounded-full border px-2.5 text-label font-medium whitespace-nowrap transition-colors duration-150",
            worktreeHighlighted
              ? "border-red bg-surface text-red"
              : open
                ? "border-line-strong bg-hover text-ink"
                : "border-line bg-surface text-ink-2 hover:border-line-strong hover:bg-hover hover:text-ink",
          )}
        >
          <Icon name="sliders-horizontal" size={13} className="shrink-0" />
          <span>{t("newagent.more_options")}</span>
        </button>
      )}

      {worktreeActive && (
        <button
          type="button"
          data-testid="new-agent-worktree-indicator"
          onClick={onToggle}
          title={wtBranch.trim() || t("newagent.worktree")}
          className={cx(
            "touch-hit inline-flex h-8 max-w-44 shrink-0 items-center gap-1.5 rounded-full border px-2.5 text-label font-medium whitespace-nowrap transition-colors duration-150",
            worktreeHighlighted
              ? "border-red bg-surface text-red"
              : "border-accent/40 bg-accent-tint text-accent-ink hover:border-accent",
          )}
        >
          <Icon name="branch" size={12} stroke={2.2} className="shrink-0" />
          <span className="truncate font-mono text-submeta">{wtBranch.trim() || t("newagent.worktree")}</span>
        </button>
      )}

      {runsActive && (
        <button
          type="button"
          data-testid="new-agent-runs-indicator"
          onClick={onToggle}
          className="touch-hit inline-flex h-8 shrink-0 items-center gap-1 rounded-full border border-accent/40 bg-accent-tint px-2.5 text-label font-medium whitespace-nowrap text-accent-ink transition-colors duration-150 hover:border-accent"
        >
          <Icon name="layers" size={12} stroke={2.2} className="shrink-0" />
          <span>{t("newagent.advanced_runs", { count: runCount })}</span>
        </button>
      )}

      {nonDefaultHost && (
        <button
          type="button"
          data-testid="new-agent-host-indicator"
          onClick={onToggle}
          className="touch-hit inline-flex h-8 shrink-0 items-center gap-1 rounded-full border border-line-strong bg-field px-2.5 text-label font-medium whitespace-nowrap text-ink transition-colors duration-150 hover:bg-hover"
        >
          <Icon name="terminal" size={12} stroke={2} className="shrink-0 text-ink-3" />
          <span>{engineName(host, picked)}</span>
        </button>
      )}

      {docActive && attachedDocument && (
        <button
          type="button"
          data-testid="new-agent-doc-indicator"
          onClick={onToggle}
          title={t("newagent.project_document_source", attachedDocument)}
          className="touch-hit inline-flex h-8 max-w-40 shrink-0 items-center gap-1 rounded-full border border-accent/40 bg-accent-tint px-2.5 text-label font-medium whitespace-nowrap text-accent-ink transition-colors duration-150 hover:border-accent"
        >
          <Icon name="file-text" size={12} stroke={2} className="shrink-0" />
          <span className="truncate">{attachedDocument.document}</span>
        </button>
      )}

      <AnchoredPopover
        open={open}
        anchor={anchor}
        onClose={onClose}
        label={t("newagent.more_options")}
        width={400}
        testId="new-agent-more-popover"
      >
        <div className="flex flex-col gap-3.5">
          {renderableMore.map((id) => (
            <Fragment key={id}>{renderMoreSection(id)}</Fragment>
          ))}

          {wtError && !worktreeInMore && (
            <p role="alert" className="rounded-control bg-inset px-3 py-2 text-submeta leading-snug text-red ring-1 ring-red">
              {t("newagent.worktree_failed", { error: wtError })}
            </p>
          )}

          {showEffort && (
            <div>
              <div className="mb-1.5 text-label font-medium text-ink-2">{t("ui-modelpanel.effort")}</div>
              <select
                aria-label={t("ui-modelpanel.effort")}
                data-testid="new-agent-effort"
                value={effort}
                onChange={(e) => onEffortChange(e.target.value)}
                className="h-9 w-full rounded-control bg-field px-3 text-meta text-ink shadow-inset-field outline-none focus:ring-1 focus:ring-accent"
              >
                <option value="">{t("newagent.follow_launcher")}</option>
                {efforts.map((value) => (
                  <option key={value} value={value}>{effortTitle(value)}</option>
                ))}
              </select>
            </div>
          )}

          {extensionSlot}
        </div>
      </AnchoredPopover>
    </>
  );
}

function ChoiceButton({
  selected,
  onClick,
  title,
  radio,
  children,
}: {
  selected: boolean;
  onClick: () => void;
  title?: string;
  radio?: boolean;
  children: ReactNode;
}) {
  return (
    <button
      type="button"
      role={radio ? "radio" : undefined}
      aria-checked={radio ? selected : undefined}
      aria-pressed={radio ? undefined : selected}
      onClick={onClick}
      title={title}
      className={cx(
        "h-7 rounded-control px-2.5 text-label whitespace-nowrap transition-colors",
        selected ? "bg-ink text-surface" : "bg-surface text-ink-2 shadow-btn hover:bg-hover hover:text-ink",
      )}
    >
      {children}
    </button>
  );
}
