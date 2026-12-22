// "+ Add to outline" (#38708) as the message footer's `core/message.add-to-outline` placement (MessageActions draws its
// face, so the control stays the registered placement's). This holds what the face needs: whether the message is in its
// direction's outline, and opening the add form or the conversation's pinned outline. The outline is the shown
// assistant's, so a conversation of another manager draws nothing and reads nothing (multi-assistant hubs).
import { useEffect, useState, type ReactNode } from "react";
import { t } from "../../i18n";
import { outlineClient, type OutlineClient } from "../../lib/overview-outline";
import { AddToOutlineForm, outlineAnchorsRead, useInOutline } from "../../pages/direction-outline/AddToOutline";
import { setOutlineOpen } from "../../pages/direction-outline/outline-pin";
import { useMessageFooter } from "../shell/chat/message-action-model";
import { useMessageOutlineDirection } from "./message-outline-eligibility";
import { MESSAGE_ADD_TO_OUTLINE, projectMessageOutline } from "./message-outline-placements";

export interface MessageOutlineSlotProps {
  /** The footer placement the face is drawn for (`core/message.add-to-outline`). */
  placementId?: string;
  /** The conversation the message is in; one that is not a direction's or the main one draws nothing. */
  conversation?: string;
  /** The message's ?at= anchor (a reply's item id, or the owner's message id). */
  anchor?: string;
  text: string;
  /** The manager the conversation belongs to (ChatActions.sourceManager); undefined is the shown one. */
  manager?: string;
  /** Opened from a menu (the placement in More): no face; the form opens at once, or the conversation's outline for a
   *  message already in it, and `onClose` runs when that is done. */
  opened?: boolean;
  onClose?: () => void;
  /** The host's face: `label` is "+ Add to outline" or "✓ In outline"; `open` shows the form, or the conversation's
   *  outline for a message already in it. The words load with this chunk, not with the first screen. */
  children?: (state: { inOutline: boolean; label: string; open: () => void }) => ReactNode;
  client?: OutlineClient;
}

export function MessageOutlineSlot({ placementId, conversation, anchor, text, manager, opened, onClose, children, client = outlineClient }: MessageOutlineSlotProps) {
  const direction = useMessageOutlineDirection(conversation, manager);
  const usable = direction !== undefined && Boolean(conversation && anchor && text.trim());
  const outline = projectMessageOutline(useMessageFooter());
  const [adding, setAdding] = useState(false);
  const inOutline = useInOutline(usable ? direction : undefined, anchor ?? "", client);
  const read = usable && outlineAnchorsRead(direction);
  // A menu opening is decided once, when the direction has been read.
  useEffect(() => {
    if (!opened) return;
    if (!usable) { onClose?.(); return; }
    if (!read) return;
    if (inOutline) { setOutlineOpen(conversation!, true); onClose?.(); }
    else setAdding(true);
  }, [opened, usable, read]);
  if (!usable) return null;
  if (adding) {
    const done = () => { setAdding(false); onClose?.(); };
    return outline.visible && (
      <div className="mt-1">
        <AddToOutlineForm placementId={MESSAGE_ADD_TO_OUTLINE} direction={direction} conversation={conversation!} anchor={anchor!} text={text} onDone={done} client={client} />
      </div>
    );
  }
  if (opened || !children) return null;
  const open = () => (inOutline ? setOutlineOpen(conversation!, true) : setAdding(true));
  return (
    <div data-outline-message={inOutline ? "in" : "out"} data-ui-placement={placementId}
      className={`mt-0.5 flex ${inOutline ? "" : "opacity-0 transition-opacity group-hover/msg:opacity-100 focus-within:opacity-100"}`}>
      {children({ inOutline, label: inOutline ? `✓ ${t("direction-outline.in_outline")}` : `+ ${t("direction-outline.add")}`, open })}
    </div>
  );
}
