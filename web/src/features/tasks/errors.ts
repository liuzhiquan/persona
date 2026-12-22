// The Tasks refusals the first screen has to recognize (target-capability.ts, behind App's to-do links), kept apart
// from the Tasks client (api.ts, which re-exports them) so recognizing one does not load the client.
import { ApiError } from "../../lib/api";
import { CODE_ASSISTANT_OFFLINE, CODE_TASKS_CONTRACTS_UNAVAILABLE, CODE_TASK_CONVERSATION_UNAVAILABLE } from "./types";

/** Whether the error indicates Task Kernel / Core Task routes are turned off or unsupported on the target Manager. */
export function isTasksContractsUnavailableError(err: unknown): boolean {
  return err instanceof ApiError && err.status === 409 && err.code === CODE_TASKS_CONTRACTS_UNAVAILABLE;
}

/**
 * Whether the hub refused a conversation-scoped Core read before querying because a manager in the aggregate cannot
 * apply `related_conversation_id`. A manager-pinned read with a current capability should never see it; the scoped
 * history/page read treats it as a stale capability signal and makes its one legacy `/todos` replay.
 */
export function isTaskConversationUnavailableError(err: unknown): boolean {
  return err instanceof ApiError && err.status === 409 && err.code === CODE_TASK_CONVERSATION_UNAVAILABLE;
}

/** Whether the error indicates the owning Manager is currently offline. */
export function isTaskManagerOfflineError(err: unknown): boolean {
  return err instanceof ApiError && err.status === 503 && err.code === CODE_ASSISTANT_OFFLINE;
}
