// Where the outline's rows lead (#38708): a row opens its source conversation at its exact ?at= anchor (a task row
// opens the conversation that assigned or supervises it), and a direction header opens that direction's detail page.
// "" is the main conversation; with no conversation at all the row opens the main conversation.
import { conversationPage } from "../../lib/conversation-page";
import { navigate, type Route } from "../../lib/router";
import type { OutlineOpenTarget } from "./DirectionOutline";

/** The route a row opens, or null when it names no conversation and the main one has no id here. */
export function outlineRowRoute(target: Pick<OutlineOpenTarget, "conversation" | "at">, mainConversation?: string, manager?: string): Route | null {
  const sid = target.conversation || mainConversation;
  if (!sid) return null;
  return conversationPage(sid, undefined, manager, target.at || undefined);
}

export function outlineDirectionRoute(direction: string, manager?: string): Route {
  return { name: "tasks", direction, ...(manager ? { manager } : {}) };
}

/** The history state a row's jump leaves, so the conversation can offer "Back to outline". */
export const OUTLINE_BACK = "outlineBack";

export function openOutlineRow(target: OutlineOpenTarget, mainConversation?: string, manager?: string): void {
  const route = outlineRowRoute(target, mainConversation, manager);
  if (route) navigate(route, false, { [OUTLINE_BACK]: location.pathname + location.search });
}

/** Where "Back to outline" returns, when this page was opened from an outline row. */
export function outlineBackAddress(state: unknown = typeof history === "undefined" ? null : history.state): string | null {
  const v = state && typeof state === "object" ? (state as Record<string, unknown>)[OUTLINE_BACK] : undefined;
  return typeof v === "string" && v ? v : null;
}

export function openOutlineDirection(direction: string, mainConversation?: string, manager?: string): void {
  // The main conversation has no direction page; its header opens the conversation itself.
  if (!direction) {
    if (mainConversation) navigate(conversationPage(mainConversation, undefined, manager));
    return;
  }
  navigate(outlineDirectionRoute(direction, manager));
}
