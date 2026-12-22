// Settings › Labs: 3-tab Assistant sidebar, inline derived work popover, and session lineage (#25221).
// Stored on the selected Assistant when supported so server-side/remote toggles sync across clients, falling back to
// this browser's localStorage for older managers.
import { t } from "../i18n";
import { api, ApiError } from "./api";
import { checkUpdate, CONFIGURATION_VERSION, ConfigurationError, type ConfigurationDocument, type ConfigurationSource, type ConfigurationUpdate } from "./configuration/contract";
import { publicPlacementsSnapshot, subscribePublicUIPlacements } from "./ui-placements-client";
import { effectiveUIPlacements } from "./ui-placements-effective";
import { webUIPlacementScope } from "./ui-placements-projection";
import { localSidebarDerivedNavChoice, sidebarDerivedNav, subscribeSidebarDerivedNav, writeSidebarDerivedNav } from "./labs";
import { MANAGER_HEADER, sameManager, shownManager } from "./manager-choice";
import { onHubEvent, patchAssistant } from "./store";
import type { FeatureDecision } from "./types";
import { mediaMatches, NARROW, subscribeMedia } from "./viewport";

export { SIDEBAR_DERIVED_NAV_KEY, sidebarDerivedNav, useSidebarDerivedNav } from "./labs";
export const SIDEBAR_DERIVED_NAV_ID = "sidebar-derived-nav";
const FIELD = "derived_nav";
type Settings = { manager?: string; sidebar_derived_nav?: boolean; features?: FeatureDecision[] };

function workbenchThreeColumnActive(): boolean {
  const placements = publicPlacementsSnapshot();
  if (!placements) return false;
  const scope = webUIPlacementScope(mediaMatches(NARROW) ? "compact" : "regular");
  const region = "core/navigation.sidebar-conversations";
  const override = placements.layout.overrides.find((b) => b.region_id === region && b.scope === scope);
  if (override?.variant === "three-column") return true;
  if (override?.variant === "default" || override?.variant === "compact") return false;
  const effective = effectiveUIPlacements(placements, scope).find((b) => b.region_id === region);
  return effective?.variant === "three-column";
}

function document_(on: boolean, serverSynced: boolean, saved = false, serverValue = on): ConfigurationDocument {
  return {
    schema_version: CONFIGURATION_VERSION,
    id: SIDEBAR_DERIVED_NAV_ID,
    revision: `${serverValue}:${on}`,
    title: t("settings-labs.area_sidebar"),
    groups: [{
      id: "sidebar",
      title: t("settings-labs.trial"),
      fields: [{
        id: FIELD,
        kind: "toggle",
        default: false,
        title: t("settings-labs.sidebar_derived_nav_title"),
        description: t("settings-labs.sidebar_derived_nav_hint"),
        details: [
          {
            title: t("settings-labs.scope"),
            description: serverSynced ? t("settings-labs.sidebar_derived_nav_scope") : t("settings-labs.scope_browser"),
          },
          { title: t("settings-labs.activation"), description: t("settings-labs.sidebar_derived_nav_activation") },
          { title: t("settings-labs.rollback"), description: t("settings-labs.sidebar_derived_nav_rollback") },
        ],
      }],
    }],
    values: { [FIELD]: on },
    ...(saved && { notices: { [FIELD]: { kind: "info", message: t("settings-labs.sidebar_derived_nav_saved") } } }),
  };
}

export function sidebarDerivedNavLabsSource(manager = ""): ConfigurationSource {
  const headers = manager ? { [MANAGER_HEADER]: manager } : undefined;
  let serverSynced = false;
  let shownValue = false;
  let lastServerValue = false;
  return {
    key: manager ? `labs:${SIDEBAR_DERIVED_NAV_ID}:${manager}` : `labs:${SIDEBAR_DERIVED_NAV_ID}`,
    read: async (signal) => {
      const threeColBaseline = workbenchThreeColumnActive();
      if (!manager) {
        serverSynced = false;
        const localChoice = localSidebarDerivedNavChoice();
        const active = threeColBaseline ? localChoice !== false : localChoice === true;
        shownValue = active;
        lastServerValue = active;
        return document_(active, false, false, active);
      }
      const state = await api<Settings>("/assistant", { headers, signal });
      if (state?.manager === manager && typeof state.sidebar_derived_nav === "boolean") {
        serverSynced = true;
        const decision = state.features?.find((f) => f.id === "sidebar_derived_nav");
        const explicitLegacyOff = !decision && state.sidebar_derived_nav === false;
        const active = threeColBaseline && decision?.source !== "override" && !explicitLegacyOff
          ? true
          : state.sidebar_derived_nav;
        shownValue = active;
        lastServerValue = state.sidebar_derived_nav;
        return document_(active, true, false, lastServerValue);
      }
      serverSynced = false;
      const localChoice = localSidebarDerivedNavChoice();
      const active = threeColBaseline ? localChoice !== false : localChoice === true;
      shownValue = active;
      lastServerValue = active;
      return document_(active, false, false, active);
    },
    update: async (u: ConfigurationUpdate, signal) => {
      const threeColBaseline = workbenchThreeColumnActive();
      if (!manager || !serverSynced) {
        const current = localSidebarDerivedNavChoice();
        const active = threeColBaseline ? current !== false : current === true;
        const refused = checkUpdate(document_(active, false, false, active), u);
        if (refused) throw refused;
        const next = u.reset?.includes(FIELD) ? null : u.changes?.[FIELD] === true;
        if (!writeSidebarDerivedNav(next)) throw new ConfigurationError("storage_failed", t("settings-labs.save_failed"));
        const nextLocal = localSidebarDerivedNavChoice();
        const nextActive = threeColBaseline ? nextLocal !== false : nextLocal === true;
        shownValue = nextActive;
        lastServerValue = nextActive;
        return document_(nextActive, false, false, nextActive);
      }
      const expected = lastServerValue;
      const refused = checkUpdate(document_(shownValue, true, false, expected), u);
      if (refused) throw refused;
      const value = u.reset?.includes(FIELD) ? false : u.changes?.[FIELD] === true;
      try {
        const state = await api<Settings>("/assistant", {
          method: "PUT",
          headers,
          signal,
          json: { sidebar_derived_nav: value, expected_sidebar_derived_nav: expected },
        });
        if (state.sidebar_derived_nav !== value) throw new ConfigurationError("configuration_unavailable");
        if (sameManager(manager, shownManager())) {
          patchAssistant({
            sidebar_derived_nav: state.sidebar_derived_nav === true,
            ...(state.features && { features: state.features }),
          });
        }
        if (localSidebarDerivedNavChoice() !== null && sidebarDerivedNav() !== value) writeSidebarDerivedNav(value);
        shownValue = state.sidebar_derived_nav === true;
        lastServerValue = shownValue;
        return document_(shownValue, true, true, lastServerValue);
      } catch (e) {
        if (e instanceof ApiError) throw ConfigurationError.fromBody(e.body, e.status);
        throw e;
      }
    },
    subscribe: (changed) => {
      const offLocal = subscribeSidebarDerivedNav(changed);
      const offPlacements = subscribePublicUIPlacements(changed);
      const offMedia = subscribeMedia(NARROW, changed);
      const offHub = manager
        ? onHubEvent("assistant_settings", (event) => {
          if (event.manager === manager) changed();
        })
        : undefined;
      return () => {
        offLocal();
        offPlacements();
        offMedia();
        offHub?.();
      };
    },
  };
}
