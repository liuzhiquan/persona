// First-screen subset of lib/new-agent.ts: opening New Agent and reading active launch placeholders.
// Keeps launchAgent / deliverLaunch / new-agent-delivery off app-first (FIRST_SCREEN_BUDGET).
import { agentId } from "./agent-kind";
import { isEcho, type Seen } from "./echo";
import { parseUserText } from "./turns";
import type { LocalAttachment } from "./attachments";
import { getState, putLaunch } from "./store";
import type { DraftImage } from "./drafts";
import type { OrchestratorConfig } from "./launcher-models";
import type { ContextRef } from "./links";
import type { Session } from "./types";
import type { WorkspaceTarget } from "./workspace-target";

export type { WorkspaceTarget } from "./workspace-target";

export interface AgentLaunch {
  id: string;
  machineId: string;
  cwd: string;
  launcher: string;
  runtime?: string;
  channel?: string;
  agentType?: string;
  /** Display-only effective target resolved at launch time (never sent to POST /sessions): keeps the sidebar Starting
   *  placeholder icon, StartingAgent header, and newly opened session composer aligned with Follow model settings. */
  displayLauncher?: string;
  displayEngine?: string;
  displayModel?: string;
  workSession?: boolean;
  /** Start with the first message when this harness takes it as part of creation. */
  inlinePrompt?: boolean;
  /** Picked in "New agent" for this start only (launcher-models.ts startPicks); none: the launcher's own. */
  model?: string;
  effort?: string;
  orchestrator?: OrchestratorConfig;
  serviceTier?: string;
  /** Keep the launcher's native effort even when Model settings configures this launcher. */
  launcherDefaultEffort?: boolean;
  /** Claude Code's permission mode for this start ("New agent"'s "Permission mode"); none: the launcher's own. */
  permissionMode?: string;
  /** The exact runtime workspace, scoped to machine and host; absent for an ordinary folder start. */
  workspaceId?: string;
  /** The exact native desktop project, independent of terminal-host workspaces. */
  desktopProjectId?: string;
  /** An explicit host stays explicit even when it equals the machine's default; none: follow the default. */
  host?: string;
  /** Turn ultracode on once Claude is up (#3428); only ever true: off is what a new Claude is (docs/protocol/protocol.md). */
  ultracode?: boolean;
  /** Optional title source when the first message contains private project content. */
  nameHint?: string;
  text: string;
  attachments: LocalAttachment[];
  todoId?: string;
  /** Optional Execution Pool ID or alias routed by Core (POST /api/v1/sessions {pool}). */
  pool?: string;
  stickyMachine?: string;
  phase: "creating" | "uploading" | "sending" | "failed" | "ready";
  session?: Session;
  outgoing?: { text: string; images: { mime: string; data: string }[] };
  uploaded: Record<string, string>;
  error?: string;
  /** The body of a shell_waiting refusal it failed with: the question the start's tab stopped on, answered from the
   *  launch's page (lib/start-continue.ts). */
  shellWaiting?: Record<string, unknown>;
  /** The start's op id (the hub does it once per id); `startPromptOpId` is for the Codex start with a first message. */
  startOpId: string;
  startPromptOpId: string;
  /** The first message's client_msg_id, its op id too. */
  messageId: string;
  /** The hub answered that it doesn't know how this went: only the person can say whether to go on. */
  uncertain?: boolean;
  /** The target is locked on retry: work-session choices or a start that the hub may already have. */
  repeatOnly?: boolean;
  /** A native session exists but desktop setup has not acknowledged completion. */
  desktopSetupIncomplete?: boolean;
  /** The node refused this directory before starting the session. */
  correctFolder?: boolean;
  clearable?: string;
  draft?: string;
  /** Epoch ms when a launch with an initial prompt entered handoff, keeping the session working until the hub reports working (#12380). */
  handoffAt?: number;
}

/** The engine mark ID for a starting placeholder in the sidebar; undefined falls back to the generic agent icon. */
export function launchDisplayEngine(launch: Pick<AgentLaunch, "launcher" | "runtime" | "channel" | "agentType" | "displayEngine" | "displayLauncher">): string | undefined {
  if (launch.displayEngine) return agentId(launch.displayEngine);
  if (launch.agentType) return agentId(launch.agentType);
  const name = (launch.displayLauncher || launch.launcher).trim().toLowerCase();
  if (!name) return undefined;
  if (name === "claude" || name === "codex" || name === "agy" || name === "omp" || name === "traex") return name;
  return undefined;
}

/**
 * The advertised start model for a newly launched session before its first transcript turn reports `session.model`.
 * Returns undefined as soon as the server reports a requested or running model (including "" for launcher default),
 * or if the launched launcher changed.
 */
export function launchModelForSession(
  launches: Record<string, AgentLaunch> | undefined,
  session: Pick<Session, "machine_id" | "session_id" | "launcher" | "model" | "requested_model">,
): string | undefined {
  if (!launches || session.model || session.requested_model !== undefined) return undefined;
  for (const launch of Object.values(launches)) {
    const launchMid = launch.session?.machine_id || launch.machineId;
    if (launchMid !== session.machine_id || launch.session?.session_id !== session.session_id) continue;
    const expectedLauncher = launch.launcher || launch.displayLauncher;
    if (expectedLauncher && session.launcher && expectedLauncher !== session.launcher) continue;
    const model = launch.model || launch.displayModel;
    if (model) return model;
  }
  return undefined;
}

/** `user` (a user message, or an item the hub tied to a message) is the copy of a started conversation's first message. */
export function acknowledgeLaunch(mid: string, sid: string, user: Seen) {
  for (const launch of Object.values(getState().launches)) {
    const launchMid = launch.session?.machine_id || launch.machineId;
    if (launch.phase !== "ready" || launchMid !== mid || launch.session?.session_id !== sid || !launch.outgoing) continue;
    // the conversation's first message: nothing older in it can say the same, so no time to compare
    if (isEcho({ id: launch.messageId, text: parseUserText(launch.outgoing.text).text, images: launch.outgoing.images, at: 0 }, user)) putLaunch({ ...launch, outgoing: undefined });
  }
}

/** What "New agent" opens with when another page opens it ("Knowledge"'s "Start agent"): the first message, and where if known. */
export interface NewAgentPreset {
  accountIntent?: import("./model-switch").ModelPickerIntent;
  /** Open the work-session picker from the main conversation. */
  workSession?: boolean;
  prompt?: string;
  machineId?: string;
  cwd?: string;
  /** Prefer the source's host and launcher when the chosen computer still offers them. */
  host?: string;
  launcher?: string;
  /** The exact native desktop project selected by the source page. */
  desktopProjectId?: string;
  /** Messages forwarded to a new Agent (#3899; several at once, #3838): their card over the first message, which carries
   *  them in front; and the pictures they had, attached. */
  forwards?: ContextRef[];
  images?: DraftImage[];
  /** Starting from a read-only conversation keeps its active to-do on the new Agent. */
  continuation?: { todo?: Session["todo"] };
  /** An exact workspace destination takes precedence over the legacy machine/folder preset. */
  workspace?: WorkspaceTarget;
  /** Hears the Agent started from this opening once its launch is ready, its first message sent (Inbox's "Hand to AI" ›
   *  "New agent…", #5933: it files the item and remembers the Agent; lib/new-agent-started.ts). Never for a cancelled
   *  sheet or a launch dropped before that. */
  onStarted?: (session: Session) => void;
}

const openers = new Set<(preset: NewAgentPreset) => void>();

/** Opens "New agent" (the app shell listens) with `preset` filled in. */
export function openNewAgent(preset: NewAgentPreset = {}) {
  openers.forEach((l) => l(preset));
}

export function onOpenNewAgent(l: (preset: NewAgentPreset) => void) {
  openers.add(l);
  return () => {
    openers.delete(l);
  };
}
