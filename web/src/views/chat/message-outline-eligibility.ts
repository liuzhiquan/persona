// Whether a message can go into an outline (#38708): the one check the message host (MessageActions, which offers the
// `core/message.add-to-outline` row in More and mounts the slot) and MessageOutlineSlot share, so the menu never offers a
// row the slot would refuse. It stays light: no outline client, add form or outline words, which load with the slot.
import { useShownManager } from "../../lib/manager-choice";
import { useOutlineDirection } from "../../pages/direction-outline/outline-direction";

/** The outline direction a message of `conversation` goes into ("" the main conversation), or undefined when it has
 *  none: not a direction's or the main conversation, or a conversation of another manager than the shown one (the
 *  outline is the shown assistant's). It follows the shown manager as it changes. */
export function useMessageOutlineDirection(conversation: string | undefined, manager: string | undefined): string | undefined {
  const own = useOutlineDirection(conversation);
  const shown = useShownManager();
  return manager && manager !== shown ? undefined : own;
}
