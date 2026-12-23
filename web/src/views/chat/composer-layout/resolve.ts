import type { PublicPlacements } from "../../../lib/ui-placements-client";
import { shellPlacements, type ShellProjection } from "../../../core/ui-contracts";
import { orderPlacementGroup } from "../../../lib/ui-placements-effective";
import type { UIPlacementFormFactor } from "../../../lib/ui-placements-projection";
import type { UIPlacementVisibility } from "../../../lib/ui-placements-wire";
import {
  COMPOSER_ACTIONS_DEFAULTS, COMPOSER_ACTIONS_ENTRY_IDS, COMPOSER_ACTIONS_REGION,
  type ComposerActionEntryID, type ComposerPlusMenuEntryID,
} from "../composer-actions-placements";
import {
  COMPOSER_STATUS_BAR_REGION, COMPOSER_STATUS_QUOTA, COMPOSER_STATUS_SOURCE, COMPOSER_STATUS_WORKSPACE,
  type ComposerStatusBarEntryID,
} from "../composer-status-bar-placements";
import { attachmentsMenuPlacementBinding, composerTrailingPlacementBinding, fixedChatKeys } from "../fixed-chat-placements";

const meter = "core/composer.context-meter";
const trigger = "core/composer.open-attachments";
const permission = "core/composer.permission-mode";
const model = "core/composer.model";
export const COMPOSER_VOICE_CALL = "module/voice/call" as const;
const leftSlot = "in-composer-left" as const;
const rightSlot = "in-composer-right" as const;
const bottomSlot = "bottom-bar" as const;
const statusIds: readonly ComposerEntryID[] = [COMPOSER_STATUS_SOURCE, COMPOSER_STATUS_WORKSPACE, COMPOSER_STATUS_QUOTA];
const adoptedOrder = [...statusIds, ...COMPOSER_ACTIONS_ENTRY_IDS];
const originalOrder = [COMPOSER_STATUS_WORKSPACE, ...COMPOSER_ACTIONS_ENTRY_IDS, COMPOSER_STATUS_SOURCE, COMPOSER_STATUS_QUOTA] as const;

export type ComposerEntryID = ComposerActionEntryID | ComposerStatusBarEntryID | typeof COMPOSER_VOICE_CALL;
export type ComposerSlot = typeof leftSlot | typeof rightSlot | typeof bottomSlot;
export type ComposerScene = "agent" | "assistant" | "standalone";
export type ComposerEntry = {
  id: ComposerEntryID;
  slot: ComposerSlot;
  variant?: string;
  visibility: UIPlacementVisibility;
};

export interface ComposerLayoutPlan {
  inComposerLeft: readonly ComposerEntry[];
  inComposerRight: readonly ComposerEntry[];
  inComposer: readonly ComposerEntry[];
  bottomBar: readonly ComposerEntry[];
  overflow: readonly ComposerEntry[];
  hidden: readonly ComposerEntry[];
  needsOverflowTrigger: boolean;
  leadingPermission: boolean;
  live: boolean;
  resourceKinds: ReadonlySet<string>;
  trailingActions: ReadonlySet<string>;
  plusMenuOrder: readonly ComposerPlusMenuEntryID[];
  visibility: Readonly<Record<ComposerEntryID, UIPlacementVisibility>>;
  variants: Readonly<Partial<Record<ComposerEntryID, string>>>;
}

export function isMenuAction(id: ComposerEntryID): id is ComposerPlusMenuEntryID {
  return COMPOSER_ACTIONS_DEFAULTS[id as ComposerActionEntryID] === "more";
}

export function isStatusControl(id: ComposerEntryID) {
  return id === meter || statusIds.includes(id);
}

export function normalizeComposerSlot(id: string, slot?: string): ComposerSlot {
  if (slot === leftSlot || slot === rightSlot || slot === bottomSlot) return slot;
  return slot !== "in-composer" && isStatusControl(id as ComposerEntryID)
    ? bottomSlot
    : id === trigger || id === permission ? leftSlot : rightSlot;
}

export function meterVariant(value?: string) {
  return value === "ring" || value === "percent" ? value : "bar";
}

export function resolveComposerLayout(snapshot: PublicPlacements | undefined, factor: UIPlacementFormFactor, scene: ComposerScene = "agent") {
  return planComposerBuckets(shellPlacements(snapshot, factor), scene, Boolean(snapshot?.effective));
}

// Only optional tools participate. Input, delivery, interruption and recovery belong to the host.
export function planComposerBuckets(buckets: readonly ShellProjection[], scene: ComposerScene, unified: boolean): ComposerLayoutPlan {
  const bucketOf = (id: string) => buckets.find((b) => b.region_id === id);
  const actions = bucketOf(COMPOSER_ACTIONS_REGION);
  const status = bucketOf(COMPOSER_STATUS_BAR_REGION);
  const trailing = bucketOf(composerTrailingPlacementBinding.region);
  const accepted = new Map<string, NonNullable<ShellProjection["entries"]>[number]>();
  for (const bucket of [status, actions, trailing]) {
    for (const entry of bucket?.entries ?? []) {
      if (entry.binding?.hosts.includes("web") && entry.visibility) accepted.set(entry.id, entry);
    }
  }
  const adoptedStatus = scene === "assistant" || statusIds.some((id) => accepted.has(id));
  const order = orderPlacementGroup(adoptedStatus ? adoptedOrder : originalOrder, accepted);
  const visibility = { ...COMPOSER_ACTIONS_DEFAULTS } as Record<ComposerEntryID, UIPlacementVisibility>;
  const variants: Partial<Record<ComposerEntryID, string>> = {};
  const inComposerLeft: ComposerEntry[] = [];
  const inComposerRight: ComposerEntry[] = [];
  const inComposer: ComposerEntry[] = [];
  const bottomBar: ComposerEntry[] = [];
  const overflow: ComposerEntry[] = [];
  const hidden: ComposerEntry[] = [];
  const limits = [actions?.limit ?? Infinity, status?.limit ?? Infinity, trailing?.limit ?? Infinity];
  for (const id of [...order, COMPOSER_VOICE_CALL] as readonly ComposerEntryID[]) {
    const isCall = id === COMPOSER_VOICE_CALL;
    const entry = accepted.get(id);
    const historicalStatus = statusIds.includes(id);
    let mode = entry?.visibility ?? visibility[id] ?? "pinned";
    if (historicalStatus && !unified && mode === "more") mode = "pinned";
    // Skip assistant-hidden status entries before spending the shared exposed limit.
    if (scene === "assistant" && (id === COMPOSER_STATUS_WORKSPACE || id === COMPOSER_STATUS_QUOTA)) {
      visibility[id] = mode;
      continue;
    }
    if (mode === "pinned" && limits[isCall ? 2 : unified ? 0 : +historicalStatus]-- <= 0) mode = "more";
    visibility[id] = mode;
    const slot = normalizeComposerSlot(id, unified && scene !== "standalone" ? entry?.slot : undefined);
    if (unified && entry?.variant) variants[id] = entry.variant;
    const resolved: ComposerEntry = { id, visibility: mode, slot, variant: variants[id] };
    if (mode === "hidden") {
      if (!isCall || entry) hidden.push(resolved);
    } else if (mode === "more") {
      if (id !== trigger) overflow.push(resolved);
    } else if (slot === bottomSlot) bottomBar.push(resolved);
    else {
      if (!isCall) inComposer.push(resolved);
      if (slot === leftSlot) inComposerLeft.push(resolved);
      else if (isCall) {
        const i = inComposerRight.findIndex((e) => e.id === model);
        inComposerRight.splice(i >= 0 ? i + 1 : inComposerRight.length, 0, resolved);
      } else inComposerRight.push(resolved);
    }
  }
  const needsOverflowTrigger = visibility[trigger] === "pinned" || overflow.some(({ id }) => visibility[trigger] === "more" || !isMenuAction(id));
  return {
    inComposerLeft, inComposerRight, inComposer, bottomBar, overflow, hidden, needsOverflowTrigger,
    leadingPermission: visibility[permission] === "pinned" && (!unified || scene === "standalone" || !accepted.get(permission)?.slot),
    // Adopting only a new hidden action must not reorder the existing resource groups.
    live: COMPOSER_ACTIONS_ENTRY_IDS.some((id) => accepted.has(id) && COMPOSER_ACTIONS_DEFAULTS[id] !== "hidden"),
    resourceKinds: fixedChatKeys(buckets, attachmentsMenuPlacementBinding),
    trailingActions: fixedChatKeys(buckets, composerTrailingPlacementBinding),
    visibility, variants, plusMenuOrder: order.filter(isMenuAction),
  };
}
