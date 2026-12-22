// Which outline a conversation's messages go into (#38708), kept apart from the outline client and the add form so the
// message host can decide whether to offer "+ Add to outline" without loading them onto the first screen.
import { useStore } from "../../lib/store";

/** The outline direction of a conversation: "" for the main one, its own id for a direction's, undefined otherwise. */
export function useOutlineDirection(conversation: string | undefined): string | undefined {
  return useStore((s) => {
    if (!conversation || !s.assistant) return undefined;
    if (s.assistant.main === conversation) return "";
    return s.assistant.leaders?.includes(conversation) ? conversation : undefined;
  });
}
