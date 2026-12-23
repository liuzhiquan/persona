import type { ShellContribution, ShellProjection } from "../../core/ui-contracts";
import type { MenuItem } from "../../ui/menu-model";

// Fixed controls keep their native position. Only previously shipped keys have a fallback
// before adoption (including on older hubs). An accepted visibility always wins.
type FixedEntry = "hidden" | { key: string; defaultVisibility: "hidden"; shipped?: "pinned" | "more" };
type FixedBinding = {
  [R in ShellContribution["region"]]: {
    region: R;
    prefix?: string;
    shipped?: "pinned" | "more";
    entries: Partial<Record<Extract<ShellContribution, { region: R }>["id"], FixedEntry>>;
  }
}[ShellContribution["region"]];

export function fixedChatKeys(sheet: readonly ShellProjection[], binding: FixedBinding): ReadonlySet<string> {
  const bucket = sheet.find((item) => item.region_id === binding.region);
  const keys = new Set<string>();
  const prefixLen = binding.prefix?.length ?? 0;
  for (const [id, entry] of Object.entries(binding.entries)) {
    const key = typeof entry === "string" ? id.slice(prefixLen) : entry.key;
    const shipped = typeof entry === "string" ? binding.shipped : (entry.shipped ?? binding.shipped);
    const accepted = bucket?.entries?.find((item) => item.id === id && item.binding?.hosts.includes("web"));
    const visibility = accepted?.visibility ?? shipped ?? "hidden";
    if (visibility === "pinned" || visibility === "more") keys.add(key);
  }
  return keys;
}

export const headerActionsPlacementBinding = {
  region: "core/conversation.header-actions",
  prefix: "core/conversation.",
  shipped: "pinned",
  entries: {
    "core/conversation.team": "hidden",
    "core/conversation.screen": "hidden",
    "core/conversation.open-spatial": "hidden",
    "core/conversation.terminal-switch": "hidden",
    "core/conversation.takeover-button": "hidden",
    "core/conversation.space-actions": "hidden",
    "core/conversation.module-actions": "hidden",
    "core/conversation.panel-open-page": "hidden",
    "core/conversation.panel-beside": "hidden",
    "core/conversation.panel-lead": "hidden",
  },
} as const satisfies FixedBinding;

export const headerOverflowPlacementBinding = {
  region: "core/conversation.header-overflow",
  prefix: "core/conversation.",
  shipped: "more",
  entries: {
    "core/conversation.panel-open-window": { key: "open-window", defaultVisibility: "hidden" },
    "core/conversation.panel-remove-task": { key: "remove", defaultVisibility: "hidden" },
    "core/conversation.mark-read": "hidden",
    "core/conversation.space-agents": "hidden",
    "core/conversation.assistant-profile": { key: "profile", defaultVisibility: "hidden" },
    "core/conversation.assistant-info-copy": { key: "copyinfo", defaultVisibility: "hidden" },
    "core/conversation.manage-reviews": { key: "review-shares", defaultVisibility: "hidden" },
    "core/conversation.todo-detail": "hidden",
    "core/conversation.link-todo": "hidden",
    "core/conversation.relink-todo": "hidden",
    "core/conversation.unlink-todo": "hidden",
    "core/conversation.attach-live": { key: "attach", defaultVisibility: "hidden" },
    "core/conversation.side-sessions": { key: "sides", defaultVisibility: "hidden" },
    "core/conversation.resume-terminal": "hidden",
    "core/conversation.take-over": { key: "takeover", defaultVisibility: "hidden" },
    "core/conversation.continue-takeover": { key: "takeover-continue", defaultVisibility: "hidden" },
    "core/conversation.review-session": { key: "session-review", defaultVisibility: "hidden" },
    "core/conversation.review-session-with": { key: "session-review-with", defaultVisibility: "hidden" },
    "core/conversation.compare-runs": { key: "compare", defaultVisibility: "hidden" },
    "core/conversation.preview": "hidden",
    "core/conversation.open-in-lark": { key: "feishu", defaultVisibility: "hidden" },
    "core/conversation.important-turns": "hidden",
    "core/conversation.session-info": { key: "info", defaultVisibility: "hidden" },
    "core/conversation.rename-space": { key: "space", defaultVisibility: "hidden" },
    "core/conversation.copy-folder": { key: "cwd", defaultVisibility: "hidden" },
    "core/conversation.copy-resume-command": { key: "resume", defaultVisibility: "hidden" },
    "core/conversation.restore": "hidden",
    "core/conversation.close": "hidden",
    "core/conversation.project": { key: "conversation-project", defaultVisibility: "hidden" },
    "core/conversation.back-to-main": { key: "main", defaultVisibility: "hidden" },
    "core/conversation.mark-seen": { key: "seen", defaultVisibility: "hidden" },
  },
} as const satisfies FixedBinding;

export const attachmentsMenuPlacementBinding = {
  region: "core/composer.attachments-menu",
  prefix: "core/composer.reference-",
  shipped: "more",
  entries: {
    "core/composer.reference-role": "hidden",
    "core/composer.reference-workspace": "hidden",
    "core/composer.reference-direction": "hidden",
    "core/composer.reference-repository": "hidden",
  },
} as const satisfies FixedBinding;

export const composerTrailingPlacementBinding = {
  region: "core/composer.trailing-actions",
  shipped: "pinned",
  entries: {
    "module/voice/call": "hidden",
  },
} as const satisfies FixedBinding;

type OverflowEntries = typeof headerOverflowPlacementBinding.entries;
type OverflowKey = {
  [Id in keyof OverflowEntries & string]:
    OverflowEntries[Id] extends { key: infer K extends string } ? K
    : Id extends `core/conversation.${infer K}` ? K : never;
}[keyof OverflowEntries & string];
export type HeaderMenuItem<Key extends OverflowKey> = MenuItem & { key: Key };

export function isPanelMenuItem({ key }: MenuItem) {
  return key === "open-window" || key === "remove" || key === "todo-detail";
}
