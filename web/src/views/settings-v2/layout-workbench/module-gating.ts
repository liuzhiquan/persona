// Dynamic module and installed-extension availability gating for the Interface Layout Workbench (#28869).
// Lives inside the lazy settings-v2 workbench chunk so FIRST_SCREEN_BUDGET stays untouched.
// Disabled or uninstalled modules/extensions are hidden across canvas previews, region lists, search, and
// hidden/modified counters while preserving any historical placement overrides untouched for later re-enable.
import { useMemo } from "react";
import { moduleOn, useModuleStates } from "../../../core/module-host";
import { useLoadedExtensionSlot } from "../../../lib/extension-slots";

export type EntryAvailabilityPredicate = (entryId: string) => boolean;

export interface WorkbenchAvailabilityContext {
  isModuleEnabled?: (moduleId: string) => boolean;
  enabledExtensions?: ReadonlySet<string>;
}

/** Extract the built-in module ID from `module/<moduleId>/<entry>`, or null for non-module IDs. */
export function moduleIdFromPlacementId(id: string): string | null {
  if (!id.startsWith("module/")) return null;
  const slash = id.indexOf("/", 7);
  return slash > 7 ? id.slice(7, slash) : null;
}

/** Extract the extension/plugin ID from `extension/<id>/*`, `ext/<id>/*`, or `plugin/<id>/*`. */
export function extensionIdFromPlacementId(id: string): string | null {
  for (const prefix of ["extension/", "ext/", "plugin/"]) {
    if (!id.startsWith(prefix)) continue;
    const rest = id.slice(prefix.length);
    const slash = rest.indexOf("/");
    return slash > 0 ? rest.slice(0, slash) : null;
  }
  return null;
}

/** True when a placement entry belongs to Core or to a currently installed and enabled module/extension. */
export function isWorkbenchEntryAvailable(
  entryId: string,
  ctx?: WorkbenchAvailabilityContext,
): boolean {
  const moduleId = moduleIdFromPlacementId(entryId);
  if (moduleId !== null) {
    return (ctx?.isModuleEnabled ?? moduleOn)(moduleId);
  }
  const extensionId = extensionIdFromPlacementId(entryId);
  if (extensionId !== null) {
    return ctx?.enabledExtensions ? ctx.enabledExtensions.has(extensionId) : false;
  }
  return true;
}

/**
 * Passive reactive availability gate for the workbench: subscribes to `core/module-host` module states
 * and already-loaded extension UI places across all slots without initiating network fetches.
 */
export function useWorkbenchEntryAvailability(manager?: string): {
  isAvailable: EntryAvailabilityPredicate;
  availabilityKey: string;
} {
  const moduleStatesKey = useModuleStates();
  const navPlaces = useLoadedExtensionSlot("nav_page", manager);
  const overviewPlaces = useLoadedExtensionSlot("overview_card", manager);
  const machinePlaces = useLoadedExtensionSlot("machine_section", manager);
  const inboxPlaces = useLoadedExtensionSlot("inbox_item", manager);
  const sidePlaces = useLoadedExtensionSlot("side_panel", manager);
  const meetingPlaces = useLoadedExtensionSlot("meetings_section", manager);

  const enabledExtensions = useMemo(() => {
    const ids = new Set<string>();
    for (const list of [navPlaces, overviewPlaces, machinePlaces, inboxPlaces, sidePlaces, meetingPlaces]) {
      for (const place of list) {
        if (place.extension) ids.add(place.extension);
      }
    }
    return ids;
  }, [navPlaces, overviewPlaces, machinePlaces, inboxPlaces, sidePlaces, meetingPlaces]);

  const extensionKey = useMemo(
    () => [...enabledExtensions].sort().join(","),
    [enabledExtensions],
  );
  const availabilityKey = `${moduleStatesKey}|${extensionKey}`;

  const isAvailable = useMemo<EntryAvailabilityPredicate>(
    () => {
      void moduleStatesKey;
      return (entryId: string) =>
        isWorkbenchEntryAvailable(entryId, {
          isModuleEnabled: (id) => moduleOn(id, undefined, manager),
          enabledExtensions,
        });
    },
    [enabledExtensions, manager, moduleStatesKey],
  );

  return { isAvailable, availabilityKey };
}
