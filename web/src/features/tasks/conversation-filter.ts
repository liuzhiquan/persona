// Conversation-scoped Core task reads (#34745): the capability decision shared by the history popover and the
// saved-link page. Kept out of the startup-loaded todo-domain-wire module so the extra negotiation stays lazy.

/** The hub hello feature that aggregates `related_conversation_id` support across every connected manager. */
export const TASK_CONVERSATION_FILTER_FEATURE = "tasks_conversation_filter_v1";

/**
 * Whether a conversation-scoped Core `/tasks` list may ask for `related_conversation_id`. The hub publishes the
 * aggregate flag only when every connected manager supports the filter; for a page pinned to one manager that row's
 * own `tasks_conversation_filter_v1` is the precise signal. An online roster row without it is authoritative (this
 * manager does not offer the filter); only a missing/offline row falls back to the aggregate hello feature, and
 * neither signal means the legacy `/todos?related_conversation_id` read stays in use.
 */
export function taskConversationFilterEnabled(
  features: readonly string[] | undefined,
  managerOnline: boolean | undefined,
  managerFlag: boolean | undefined,
): boolean {
  if (managerFlag === true) return true;
  if (managerOnline === true) return false;
  return Boolean(features?.includes(TASK_CONVERSATION_FILTER_FEATURE));
}
