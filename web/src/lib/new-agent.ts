import { t } from "../i18n";
import { errorText } from "./api";
import { uuid } from "./format";
import { currentPlatform, modName, type Platform } from "./shortcuts";
import { navigate } from "./router";
import { getState, putLaunch, dropLaunch } from "./store";
import type { AgentLaunch } from "./new-agent-open";

export {
  acknowledgeLaunch,
  launchDisplayEngine,
  launchModelForSession,
  onOpenNewAgent,
  openNewAgent,
  type AgentLaunch,
  type NewAgentPreset,
  type WorkspaceTarget,
} from "./new-agent-open";

/** `open: false` starts it without opening its conversation (Compare runs starts several and opens their page, #8916). */
export function launchAgent(input: Pick<AgentLaunch, "machineId" | "cwd" | "workspaceId" | "desktopProjectId" | "launcher" | "runtime" | "channel" | "agentType" | "displayLauncher" | "displayEngine" | "displayModel" | "workSession" | "inlinePrompt" | "model" | "effort" | "orchestrator" | "serviceTier" | "launcherDefaultEffort" | "permissionMode" | "host" | "ultracode" | "text" | "nameHint" | "attachments" | "todoId" | "pool" | "stickyMachine">, options: { open?: boolean } = {}) {
  const launch: AgentLaunch = { ...input, id: `local-${uuid()}`, phase: "creating", uploaded: {}, ...launchOpIds() };
  putLaunch(launch);
  if (options.open !== false) navigate({ name: "session", mid: launch.machineId, sid: launch.id });
  // Let the local conversation paint before serialization, uploads and remote startup.
  setTimeout(() => void deliverLaunch(launch.id), 0);
  return launch.id;
}

/** Fresh op ids: the hub keeps its answer to an id, so a try after a refusal needs new ones (a gap keeps the old ones). */
function launchOpIds() {
  return { startOpId: uuid(), startPromptOpId: uuid(), messageId: uuid() };
}

const delivering = new Set<string>();

/** Load transport work on intent; repeated clicks during loading or delivery share the same launch. */
export async function deliverLaunch(id: string, clearDraft?: string) {
  const launch = getState().launches[id];
  if (!launch || delivering.has(id) || (launch.phase !== "failed" && launch.phase !== "creating")) return;
  delivering.add(id);
  try {
    const delivery = await import("./new-agent-delivery");
    await delivery.deliverLaunch(id, clearDraft);
  } catch (e) {
    // A missing chunk has made no request. Keep the draft and operation IDs so Retry remains safe.
    const current = getState().launches[id];
    if (current) putLaunch({ ...current, phase: "failed", error: t("lib-new-agent.start_failed", { error: errorText(e) }) });
  } finally {
    delivering.delete(id);
  }
}

/** Dismiss a definitively failed launch: the person chose to let this attempt go, so nothing is sent, retried or acknowledged. */
export function dismissLaunch(id: string) {
  const launch = getState().launches[id];
  if (!launch || launch.phase !== "failed") return;
  dropLaunch(id);
}

/**
 * The keys that start "New agent" from the first-message box, for its placeholder: Mod ↵ (⌘ on Apple, Ctrl elsewhere, as
 * the shortcuts name it), and none on a touch-only device (a phone has no ⌘ key, so the hint would only take up room).
 */
export function startKeys(platform: Platform, touchOnly: boolean): string | null {
  return touchOnly ? null : `${modName(platform)} ↵`;
}

/** startKeys for this browser. */
export function browserStartKeys(): string | null {
  const touchOnly = typeof matchMedia === "function" && matchMedia("(hover: none) and (pointer: coarse)").matches;
  return startKeys(currentPlatform(), touchOnly);
}

/** The first message with a preset: its text first, then what was already being written (a draft isn't lost). */
export function presetPrompt(preset: string | undefined, draft: string): string {
  const p = (preset ?? "").trimEnd();
  if (!p) return draft;
  if (!draft.trim()) return `${p}\n\n`;
  if (draft.startsWith(p)) return draft;
  return `${p}\n\n${draft.trim()}`;
}
