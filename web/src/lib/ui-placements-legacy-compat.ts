import { UI_PLACEMENTS_FEATURE } from "./early-contract";
import type { UIPlacementFormFactor } from "./ui-placements-projection";
import type { UIPlacementOwnerRef, UIPlacementVisibility } from "./ui-placements-wire";

function placementOwner(kind: UIPlacementOwnerRef["kind"], value: unknown): UIPlacementOwnerRef | undefined {
  const o = value as UIPlacementOwnerRef | undefined;
  if (o?.kind === kind && typeof o.hub_scope === "string" && o.hub_scope && typeof o.manager_id === "string" && o.manager_id) return o;
}

export const publicPlacementOwner = (value: unknown) => placementOwner("hub_public", value);
export const privatePlacementOwner = (value: unknown) => placementOwner("assistant_private", value);

const ENTRY_PRESENTATION = "ui_placements_entry_presentation_v1";
const COMPOSER_SLOTS = "ui_placements_composer_slots_v1";

export function publicPlacementSource(hello: Record<string, unknown>) {
  const features = Array.isArray(hello.features) ? hello.features : [];
  const readable = features.includes(UI_PLACEMENTS_FEATURE);
  return {
    owner: publicPlacementOwner(hello.ui_placements_owner),
    // A current Hub still names the owner while its Manager is disconnected or rolled back.
    readable,
    view: readable && features.includes(ENTRY_PRESENTATION)
      ? `?view=${ENTRY_PRESENTATION}${features.includes(COMPOSER_SLOTS) ? "&composer_slots=1" : ""}`
      : "",
  };
}

/** The conversation header's shipped Web layout is available before any Hub data. */
export function bundledConversationTasks(formFactor: UIPlacementFormFactor): UIPlacementVisibility {
  return formFactor === "compact" ? "more" : "pinned";
}
