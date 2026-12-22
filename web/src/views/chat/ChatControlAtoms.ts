// Pure presentational chat control class constants shared across the shell/view boundary
// (`views/shell/chat/*` and Layout Workbench `ChatScene.tsx`). Non-shell chat components export
// their own co-located class constants directly so first-screen bundles stay compact.

export const REPLY_BAR_BUTTON = "flex size-6 shrink-0 items-center justify-center rounded-full transition-colors hover:bg-hover-2";

export const COMPOSER_ROUND_CLASS = "button-press touch-hit flex size-7 shrink-0 items-center justify-center rounded-full bg-ink text-surface enabled:hover:opacity-90 enabled:active:scale-[0.94] disabled:opacity-40";

export const COMPOSER_SAVED_PROMPT_CHIP_CLASS = "inline-flex h-6 max-w-44 shrink-0 items-center gap-1 rounded-full border border-line bg-inset/80 px-2.5 text-xs font-medium whitespace-nowrap text-ink-2 transition-colors duration-150 hover:border-line-strong hover:bg-hover hover:text-ink active:scale-[0.98] disabled:opacity-50";

export const AGENT_STATUS_ITEM_CLASS = "flex min-w-0 items-center gap-1 whitespace-nowrap text-submeta text-ink-3";
