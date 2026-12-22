// Projection for `core/message.add-to-outline` (#38708) in `core/message.footer`.
// The Go catalog ships it hidden in every scope, so an upgrade shows nothing new: the owner places it in Settings →
// Interface layout → Message actions (pinned: a row under the message; More: a row in its menus).
import type { UIPlacementVisibility } from "../../lib/ui-placements-wire";
import { type MessageFooterEntryID, type ResolvedMessageFooterPlacements } from "./message-footer-placements";

export const MESSAGE_ADD_TO_OUTLINE = "core/message.add-to-outline" satisfies MessageFooterEntryID;

export const messageOutlinePlacementBinding = {
  region: "core/message.footer",
  entries: {
    [MESSAGE_ADD_TO_OUTLINE]: { defaultVisibility: "hidden" },
  },
} as const;

export interface ProjectedMessageOutline {
  /** Placed at all (pinned or More). */
  visible: boolean;
  /** Pinned: its own row under the message. */
  inline: boolean;
  /** In More: a row in the message's menus. */
  inMenu: boolean;
}

/** Reads the footer projection the message host already resolved; an unadopted or older layout keeps it hidden. */
export function projectMessageOutline(footer: Pick<ResolvedMessageFooterPlacements, "visibility">): ProjectedMessageOutline {
  const vis = new Map<string, UIPlacementVisibility>([[MESSAGE_ADD_TO_OUTLINE, footer.visibility[MESSAGE_ADD_TO_OUTLINE] ?? "hidden"]]);
  return {
    visible: vis.get(MESSAGE_ADD_TO_OUTLINE) !== "hidden",
    inline: vis.get(MESSAGE_ADD_TO_OUTLINE) === "pinned",
    inMenu: vis.get(MESSAGE_ADD_TO_OUTLINE) === "more",
  };
}
