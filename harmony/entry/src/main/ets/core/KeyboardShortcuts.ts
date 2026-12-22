/**
 * Pure-TS Hardware Keyboard Shortcut Engine, Pane Focus Cycling, Palette Navigation,
 * and Shortcut Cheat-Sheet Catalog for HarmonyOS tablets, foldables, and 2-in-1 workstations.
 *
 * Zero ArkUI dependencies so host `node --test` suites verify shortcut resolution,
 * modifier precedence, pane cycling, and palette navigation deterministically.
 */

import { acceptsPaneKeys, cycleVisiblePane } from './TriFoldPeripherals.ts';
import { resolveFoldKeyboardShortcut } from './FoldPosture.ts';
import type { QuickCommandCategory, QuickCommandEntry, QuickCommandGroup } from './QuickCommandPalette.ts';

export type KeyboardShortcutCategory =
  | 'navigation'
  | 'panes'
  | 'palette'
  | 'lists'
  | 'composer'
  | 'workbench';

export type WorkstationPaneId = 'master' | 'chat' | 'workbench';

export type GlobalShortcutAction =
  | 'open_palette'
  | 'search'
  | 'new_chat'
  | 'toggle_inspector'
  | 'workbench_pulse'
  | 'workbench_code'
  | 'workbench_machines'
  | 'open_xiaoyi'
  | 'next_unread'
  | 'prev_unread'
  | 'dismiss'
  | 'cycle_pane_next'
  | 'cycle_pane_prev'
  | 'toggle_code_window'
  | 'toggle_screen_window'
  | 'toggle_pulse_window'
  | 'toggle_shortcut_hud'
  | 'list_next'
  | 'list_prev'
  | 'list_done'
  | 'list_primary'
  | 'list_select_all'
  | 'local_search'
  | 'none';

export type PaletteKeyAction =
  | 'move_down'
  | 'move_up'
  | 'next_section'
  | 'prev_section'
  | 'execute'
  | 'close'
  | 'none';

export interface ShortcutKeyInput {
  readonly key: string;
  readonly ctrlOrMeta: boolean;
  readonly shift?: boolean;
  readonly alt?: boolean;
  readonly supportsInspector?: boolean;
  readonly codeWindowOpen?: boolean;
  readonly screenWindowOpen?: boolean;
  readonly pulseWindowOpen?: boolean;
  readonly textInputFocused?: boolean;
  readonly paletteOpen?: boolean;
  readonly listActive?: boolean;
}

export interface ShortcutCatalogItem {
  readonly id: string;
  readonly category: KeyboardShortcutCategory;
  readonly keys: readonly string[];
  readonly titleKey: string;
  readonly wideOnly?: boolean;
  readonly alternateTitleKey?: string;
}

export interface ShortcutCatalogGroup {
  readonly category: KeyboardShortcutCategory;
  readonly titleKey: string;
  readonly items: readonly ShortcutCatalogItem[];
}

export const SHORTCUT_CATEGORY_ORDER: readonly KeyboardShortcutCategory[] = [
  'navigation',
  'panes',
  'palette',
  'lists',
  'composer',
  'workbench'
];

export const KEYBOARD_SHORTCUT_CATALOG: readonly ShortcutCatalogItem[] = [
  // Navigation
  { id: 'nav.palette', category: 'navigation', keys: ['⌘/Ctrl', 'K'], titleKey: 'workstation_shortcut_palette' },
  { id: 'nav.new_chat', category: 'navigation', keys: ['⌘/Ctrl', 'N'], titleKey: 'workstation_shortcut_new_chat' },
  { id: 'nav.next_unread', category: 'navigation', keys: ['⌘/Ctrl', ']'], titleKey: 'workstation_shortcut_next_relay' },
  { id: 'nav.prev_unread', category: 'navigation', keys: ['⌘/Ctrl', '['], titleKey: 'workstation_shortcut_prev_relay' },
  { id: 'nav.xiaoyi', category: 'navigation', keys: ['⌘/Ctrl', '0'], titleKey: 'workstation_shortcut_xiaoyi' },
  { id: 'nav.dismiss', category: 'navigation', keys: ['Esc'], titleKey: 'workstation_shortcut_dismiss' },

  // Panes
  { id: 'pane.next', category: 'panes', keys: ['F6'], titleKey: 'workstation_shortcut_next_pane', wideOnly: true },
  { id: 'pane.next_alt', category: 'panes', keys: ['⌘/Ctrl', 'Tab'], titleKey: 'workstation_shortcut_cycle_panes', wideOnly: true },
  { id: 'pane.prev', category: 'panes', keys: ['Shift', 'F6'], titleKey: 'workstation_shortcut_prev_pane', wideOnly: true },
  { id: 'pane.prev_alt', category: 'panes', keys: ['⌘/Ctrl', 'Shift', 'Tab'], titleKey: 'workstation_shortcut_prev_pane', wideOnly: true },
  { id: 'pane.hud', category: 'panes', keys: ['⌘/Ctrl', '/'], titleKey: 'workstation_shortcut_hud' },

  // Palette
  { id: 'palette.arrows', category: 'palette', keys: ['↑', '↓'], titleKey: 'workstation_shortcut_palette_move' },
  { id: 'palette.tab', category: 'palette', keys: ['Tab'], titleKey: 'workstation_shortcut_palette_section' },
  { id: 'palette.enter', category: 'palette', keys: ['Enter'], titleKey: 'workstation_shortcut_palette_run' },

  // Lists
  { id: 'list.jk', category: 'lists', keys: ['J', 'K'], titleKey: 'workstation_shortcut_list_nav' },
  { id: 'list.done', category: 'lists', keys: ['E'], titleKey: 'workstation_shortcut_list_done' },
  { id: 'list.space', category: 'lists', keys: ['Space'], titleKey: 'workstation_shortcut_list_primary' },
  { id: 'list.select_all', category: 'lists', keys: ['⌘/Ctrl', 'A'], titleKey: 'workstation_shortcut_select_all' },
  { id: 'list.search', category: 'lists', keys: ['⌘/Ctrl', 'F'], titleKey: 'workstation_shortcut_local_search' },

  // Composer
  { id: 'composer.send', category: 'composer', keys: ['⌘/Ctrl', 'Enter'], titleKey: 'workstation_shortcut_composer_send' },
  { id: 'composer.newline', category: 'composer', keys: ['Shift', 'Enter'], titleKey: 'workstation_shortcut_composer_newline' },

  // Code / Workbench
  { id: 'wb.toggle', category: 'workbench', keys: ['⌘/Ctrl', 'I'], titleKey: 'workstation_shortcut_toggle_workbench', wideOnly: true },
  { id: 'wb.pulse', category: 'workbench', keys: ['⌘/Ctrl', '1'], titleKey: 'workstation_shortcut_tab_pulse', wideOnly: true },
  { id: 'wb.code', category: 'workbench', keys: ['⌘/Ctrl', '2'], titleKey: 'workstation_shortcut_tab_code', wideOnly: true },
  { id: 'wb.machines', category: 'workbench', keys: ['⌘/Ctrl', '3'], titleKey: 'workstation_shortcut_tab_machines', wideOnly: true },
  { id: 'window.pulse', category: 'workbench', keys: ['⌘/Ctrl', 'Shift', '1'], titleKey: 'workstation_float_pulse', alternateTitleKey: 'workstation_float_pulse_stop', wideOnly: true },
  { id: 'window.code', category: 'workbench', keys: ['⌘/Ctrl', 'Shift', '2'], titleKey: 'workstation_pop_out_code_title', alternateTitleKey: 'workstation_dock_window', wideOnly: true },
  { id: 'window.screen', category: 'workbench', keys: ['⌘/Ctrl', 'Shift', '3'], titleKey: 'workstation_pop_out_screen_title', alternateTitleKey: 'workstation_dock_window', wideOnly: true }
];

export function shortcutCategoryTitleKey(category: KeyboardShortcutCategory): string {
  if (category === 'navigation') return 'workstation_shortcuts_cat_navigation';
  if (category === 'panes') return 'workstation_shortcuts_cat_panes';
  if (category === 'palette') return 'workstation_shortcuts_cat_palette';
  if (category === 'lists') return 'workstation_shortcuts_cat_lists';
  if (category === 'composer') return 'workstation_shortcuts_cat_composer';
  return 'workstation_shortcuts_cat_workbench';
}

export function shortcutTitle(item: ShortcutCatalogItem, translate: (key: string) => string): string {
  const title = translate(item.titleKey);
  return item.alternateTitleKey ? title + ' / ' + translate(item.alternateTitleKey) : title;
}

export function shortcutHint(item: ShortcutCatalogItem): string {
  return item.keys.join(item.id === 'list.jk' || item.id === 'palette.arrows' ? ' / ' : ' + ');
}

export interface WindowShortcutAvailability {
  readonly code: boolean;
  readonly screen: boolean;
  readonly pulse: boolean;
}

export function groupedShortcutCatalog(
  supportsInspector: boolean, wide: boolean = supportsInspector, windows?: WindowShortcutAvailability
): ShortcutCatalogGroup[] {
  const groups: ShortcutCatalogGroup[] = [];
  for (const category of SHORTCUT_CATEGORY_ORDER) {
    const items = KEYBOARD_SHORTCUT_CATALOG.filter((item: ShortcutCatalogItem): boolean => {
      if (item.category !== category) return false;
      if (windows) {
        if (item.id === 'window.code') return windows.code;
        if (item.id === 'window.screen') return windows.screen;
        if (item.id === 'window.pulse') return windows.pulse;
      }
      return !item.wideOnly || (category === 'panes' ? wide : supportsInspector);
    });
    if (items.length > 0) {
      groups.push({
        category: category,
        titleKey: shortcutCategoryTitleKey(category),
        items: items
      });
    }
  }
  return groups;
}

export function availableWorkstationPanes(
  isWide: boolean,
  inspectorVisible: boolean
): WorkstationPaneId[] {
  if (!isWide) return ['chat'];
  return inspectorVisible ? ['master', 'chat', 'workbench'] : ['master', 'chat'];
}

export function cycleWorkstationPane(
  current: WorkstationPaneId,
  direction: 1 | -1,
  availablePanes: readonly WorkstationPaneId[]
): WorkstationPaneId {
  return cycleVisiblePane(current, direction, availablePanes);
}

/**
 * Resolves global hardware keyboard shortcuts without breaking existing `Esc`,
 * `Ctrl/Meta+K/N/I/1/2/3/0/[/]`, or composer `Ctrl/Meta+Enter` bindings.
 */
export function resolveGlobalShortcut(input: ShortcutKeyInput): GlobalShortcutAction {
  const normalized = input.key === ' ' ? 'space' : (input.key || '').trim().toLowerCase();
  if (!normalized) return 'none';
  const ctrlOrMeta = input.ctrlOrMeta === true;
  const shift = input.shift === true;
  const alt = input.alt === true;
  const supportsInspector = input.supportsInspector === true;
  const textInputFocused = input.textInputFocused === true;
  const paletteOpen = input.paletteOpen === true;
  const listActive = input.listActive === true;

  // These non-printing keys must still work after focus enters an editor.
  if (normalized === 'escape' || normalized === 'esc') {
    return !ctrlOrMeta && !shift && !alt ? 'dismiss' : 'none';
  }
  if (normalized === 'f6' && !paletteOpen && !ctrlOrMeta && !alt) {
    return shift ? 'cycle_pane_prev' : 'cycle_pane_next';
  }
  if (!acceptsPaneKeys(textInputFocused, ctrlOrMeta, alt)) return 'none';

  // Cheat-Sheet HUD toggle: Ctrl/Meta + / (or ? when Shift is held on some layouts).
  if (ctrlOrMeta && !alt && (normalized === '/' || normalized === '?')) {
    return 'toggle_shortcut_hud';
  }

  if (ctrlOrMeta && shift && normalized !== 'tab') {
    if (!paletteOpen) {
      if (normalized === '1' && (supportsInspector || input.pulseWindowOpen)) return 'toggle_pulse_window';
      if (normalized === '2' && (supportsInspector || input.codeWindowOpen)) return 'toggle_code_window';
      if (normalized === '3' && (supportsInspector || input.screenWindowOpen)) return 'toggle_screen_window';
    }
    return 'none';
  }

  if (!paletteOpen && normalized === 'tab' && ctrlOrMeta) {
    return shift ? 'cycle_pane_prev' : 'cycle_pane_next';
  }

  // Local list search & select all.
  if (ctrlOrMeta && !alt && !paletteOpen) {
    if (normalized === 'f' && listActive) {
      return 'local_search';
    }
    if (normalized === 'a' && listActive && !textInputFocused) {
      return 'list_select_all';
    }
  }

  // Delegate existing FoldPosture hardware shortcuts (Ctrl/Meta+K/N/I/1/2/3/0/[/]).
  if (ctrlOrMeta && !alt) {
    const legacy = resolveFoldKeyboardShortcut(normalized, true, supportsInspector);
    if (legacy !== 'none') {
      return legacy;
    }
  }

  // Unmodified single-key list triage shortcuts (only when no text input or palette is active).
  if (!ctrlOrMeta && !alt && !shift && !textInputFocused && !paletteOpen && listActive) {
    if (normalized === 'j') return 'list_next';
    if (normalized === 'k') return 'list_prev';
    if (normalized === 'e') return 'list_done';
    if (normalized === ' ' || normalized === 'space') return 'list_primary';
  }

  return 'none';
}

export function flattenPaletteEntries(groups: readonly QuickCommandGroup[]): QuickCommandEntry[] {
  const flat: QuickCommandEntry[] = [];
  for (const group of groups) {
    for (const entry of group.entries) {
      flat.push(entry);
    }
  }
  return flat;
}

export function clampPaletteHighlightIndex(index: number, total: number): number {
  if (total <= 0) return -1;
  if (!Number.isFinite(index) || index < 0) return 0;
  if (index >= total) return total - 1;
  return Math.floor(index);
}

export function stepPaletteHighlight(currentIndex: number, total: number, delta: 1 | -1): number {
  if (total <= 0) return -1;
  const base = currentIndex < 0 || currentIndex >= total ? (delta === 1 ? -1 : 0) : currentIndex;
  return (base + delta + total) % total;
}

/**
 * Returns the starting flat index for a specific palette section, or cycles to the next/previous
 * section when `targetCategory` is omitted (used by `Tab` / `Shift+Tab` inside `QuickCommandSheet`).
 */
export function jumpPaletteSectionIndex(
  groups: readonly QuickCommandGroup[],
  currentIndex: number,
  targetCategory?: QuickCommandCategory,
  direction: 1 | -1 = 1
): number {
  if (!groups || groups.length === 0) return -1;
  const starts: number[] = [];
  let cursor = 0;
  for (const group of groups) {
    starts.push(cursor);
    cursor += group.entries.length;
  }
  if (cursor === 0) return -1;

  if (targetCategory) {
    for (let i = 0; i < groups.length; i++) {
      if (groups[i].category === targetCategory) {
        return starts[i];
      }
    }
    return 0;
  }

  // Locate current group index from flat currentIndex.
  let activeGroupIdx = 0;
  for (let i = 0; i < groups.length; i++) {
    const end = starts[i] + groups[i].entries.length;
    if (currentIndex >= starts[i] && currentIndex < end) {
      activeGroupIdx = i;
      break;
    }
  }
  const nextGroupIdx = (activeGroupIdx + direction + groups.length) % groups.length;
  return starts[nextGroupIdx];
}

export function activePaletteCategory(
  groups: readonly QuickCommandGroup[],
  flatIndex: number
): QuickCommandCategory | null {
  if (!groups || groups.length === 0 || flatIndex < 0) return null;
  let cursor = 0;
  for (const group of groups) {
    const next = cursor + group.entries.length;
    if (flatIndex >= cursor && flatIndex < next) {
      return group.category;
    }
    cursor = next;
  }
  return groups[0]?.category ?? null;
}

export function resolvePaletteKeyAction(key: string, shift: boolean = false): PaletteKeyAction {
  const normalized = (key || '').trim().toLowerCase();
  if (normalized === 'arrowdown' || normalized === 'down' || normalized === 'dpad_down') return 'move_down';
  if (normalized === 'arrowup' || normalized === 'up' || normalized === 'dpad_up') return 'move_up';
  if (normalized === 'tab') return shift ? 'prev_section' : 'next_section';
  if (normalized === 'enter' || normalized === 'return') return 'execute';
  if (normalized === 'escape' || normalized === 'esc') return 'close';
  return 'none';
}

/**
 * Filters grouped hardware keyboard shortcuts with case-insensitive multi-token matching
 * across translated item titles, keycap labels, and category names/titles.
 */
export function filterShortcutCatalog(
  groups: readonly ShortcutCatalogGroup[],
  rawQuery: string,
  translateTitle: (titleKey: string) => string
): ShortcutCatalogGroup[] {
  const cleaned = (rawQuery || '').trim().toLowerCase();
  if (!cleaned) {
    return groups.slice();
  }
  const tokens = cleaned.split(/\s+/).filter((token: string): boolean => token.length > 0);
  const filtered: ShortcutCatalogGroup[] = [];
  for (let i = 0; i < groups.length; i++) {
    const group = groups[i];
    const catText = (group.category + ' ' + translateTitle(group.titleKey)).toLowerCase();
    const matchedItems: ShortcutCatalogItem[] = [];
    for (let j = 0; j < group.items.length; j++) {
      const item = group.items[j];
      const haystack = (
        shortcutTitle(item, translateTitle) + ' ' +
        shortcutHint(item) + ' ' +
        catText
      ).toLowerCase();
      let allMatch = true;
      for (let k = 0; k < tokens.length; k++) {
        if (!haystack.includes(tokens[k])) {
          allMatch = false;
          break;
        }
      }
      if (allMatch) {
        matchedItems.push(item);
      }
    }
    if (matchedItems.length > 0) {
      filtered.push({
        category: group.category,
        titleKey: group.titleKey,
        items: matchedItems
      });
    }
  }
  return filtered;
}
