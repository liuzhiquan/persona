// Typed client for GET /api/v1/extensions/-/discover (docs/extensions/extensions.md "Task discovery", #31301):
// joins verified marketplace snapshots and installed extension capabilities into TaskOffer rows without side effects.
import { api } from "./api";
import { BASE } from "./base";
import { extRoot } from "./extension-api";
import type { Catalog, CatalogItem, MarketPreview, PackMemberStatus } from "./extension-market";
import type { PackMember } from "./extension-model";
import type { WebBundleProvenance } from "./extension-web-bundle";
import type { Platform } from "./extension-wire";
import { stampedHeaders } from "./manager-choice";
import type { Route } from "./router";
import type { ScopedAssistantClient } from "./scoped-assistant-api";
import { integrationHref } from "./settings-href";

export type TaskOfferState =
  | "available"
  | "installed_enabled"
  | "installed_disabled"
  | "upgradable"
  | "incompatible";

export type TaskOfferAction = "use" | "open" | "load" | "configure" | "install";

export type TaskOfferClientTier = "headless" | "declarative" | "web_bundle";

export type TaskOfferProvenance = WebBundleProvenance;

export interface TaskOffer {
  id: string;
  name: string;
  description?: string;
  market_id?: string;
  market_name?: string;
  version: string;
  publisher?: string;
  homepage?: string;
  icon_url?: string;
  downloads?: number;
  provenance?: TaskOfferProvenance;
  install_state: TaskOfferState;
  installed_version?: string;
  problem?: string;
  blocker?: string;
  next_action?: TaskOfferAction;
  contributes?: Record<string, string[]>;
  tags?: string[];
  categories?: string[];
  clients?: Platform[];
  client_tier: TaskOfferClientTier;
  zero_config: boolean;
  match_score?: number;
}

export interface TaskOffersResponse {
  offers?: TaskOffer[] | null;
}

export interface DiscoverExtensionsParams {
  q?: string;
  kind?: string;
  category?: string;
  state?: TaskOfferState | "installed";
  client?: Platform;
  zeroConfig?: boolean;
  limit?: number;
  manager?: string;
  signal?: AbortSignal;
  clientApi?: ScopedAssistantClient;
}

/** Query string for GET /api/v1/extensions/-/discover. */
export function discoverQuery(params: Omit<DiscoverExtensionsParams, "manager" | "signal" | "clientApi"> = {}): string {
  const q = new URLSearchParams();
  const keyword = params.q?.trim();
  if (keyword) q.set("q", keyword);
  if (params.kind?.trim()) q.set("kind", params.kind.trim());
  if (params.category?.trim()) q.set("category", params.category.trim());
  if (params.state) q.set("state", params.state);
  if (params.client) q.set("client", params.client);
  if (typeof params.zeroConfig === "boolean") q.set("zero_config", params.zeroConfig ? "true" : "false");
  if (typeof params.limit === "number" && Number.isFinite(params.limit) && params.limit >= 1) {
    q.set("limit", String(Math.floor(params.limit)));
  }
  const s = q.toString();
  return s ? `?${s}` : "";
}

/** Read typed TaskOffers from GET /api/v1/extensions/-/discover with optional cancellation and multi-manager routing. */
export async function discoverExtensions(params: DiscoverExtensionsParams = {}): Promise<TaskOffer[]> {
  const { manager, signal, clientApi, ...query } = params;
  const path = `${extRoot()}/-/discover${discoverQuery(query)}`;
  const res = clientApi
    ? await clientApi.read<TaskOffersResponse>(path, { signal })
    : await api<TaskOffersResponse>(path, { signal, headers: stampedHeaders(manager) });
  return Array.isArray(res?.offers) ? res.offers : [];
}

export interface DebouncedDiscover {
  run: (
    params: Omit<DiscoverExtensionsParams, "signal">,
    onResult: (offers: TaskOffer[]) => void,
    onError?: (error: unknown) => void,
  ) => void;
  cancel: () => void;
}

/** Debounced extension discovery that aborts in-flight requests and ignores stale responses. */
export function createDebouncedDiscover(
  delayMs = 200,
  fetcher: (params: DiscoverExtensionsParams) => Promise<TaskOffer[]> = discoverExtensions,
): DebouncedDiscover {
  let timer: ReturnType<typeof setTimeout> | null = null;
  let ctrl: AbortController | null = null;
  let seq = 0;

  const cancel = () => {
    seq += 1;
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
    if (ctrl) {
      ctrl.abort();
      ctrl = null;
    }
  };

  const run: DebouncedDiscover["run"] = (params, onResult, onError) => {
    cancel();
    const token = ++seq;
    const nextCtrl = new AbortController();
    ctrl = nextCtrl;
    const execute = () => {
      timer = null;
      if (nextCtrl.signal.aborted || token !== seq) return;
      void fetcher({ ...params, signal: nextCtrl.signal }).then(
        (offers) => {
          if (nextCtrl.signal.aborted || token !== seq) return;
          onResult(offers);
        },
        (error) => {
          if (nextCtrl.signal.aborted || token !== seq) return;
          onError?.(error);
        },
      );
    };
    if (delayMs > 0) timer = setTimeout(execute, delayMs);
    else execute();
  };

  return { run, cancel };
}

/** Stable list identity for one TaskOffer row. */
export function offerKey(offer: Pick<TaskOffer, "id" | "market_id" | "install_state">): string {
  return offer.install_state === "available" || offer.install_state === "incompatible"
    ? `${offer.market_id || "catalog"}:${offer.id}`
    : `installed:${offer.id}`;
}

/** Look up the matching TaskOffer for a CatalogItem without borrowing provenance across mismatched markets. */
export function findCatalogOffer(
  offers: readonly TaskOffer[],
  item: { market: string; id: string; installed?: string },
): TaskOffer | undefined {
  const exact = offers.find((o) => o.id === item.id && o.market_id === item.market);
  if (exact) return exact;
  if (item.installed) {
    return offers.find(
      (o) =>
        o.id === item.id &&
        o.install_state !== "available" &&
        (!o.market_id || o.market_id === item.market),
    );
  }
  return undefined;
}

/** Primary UI page id contributed by an extension offer, preferring a rich WebUI page when present. */
export function primaryOfferUI(offer: Pick<TaskOffer, "contributes">): string {
  return offer.contributes?.web_bundle?.[0] || offer.contributes?.ui?.[0] || "";
}

export type OfferNavigationTarget =
  | { kind: "route"; route: Route }
  | { kind: "path"; path: string };

/**
 * Resolve where selecting a TaskOffer navigates:
 * - installed & ready with UI (`open` / `use`): opens the extension's page directly;
 * - headless `use`, `load`, or `configure`: opens the extension's settings & configuration detail;
 * - uninstalled `install` with market: opens the market preview page and triggers the explicit consent dialog (`#install`);
 * - `incompatible` with market: opens the market item detail so the user can read the compatibility explanation.
 */
export function offerTarget(offer: TaskOffer, manager?: string): OfferNavigationTarget {
  const ui = primaryOfferUI(offer);
  if (offer.next_action === "open" || offer.next_action === "use") {
    if (ui) return { kind: "route", route: { name: "extension", extension: offer.id, ui } };
    return { kind: "path", path: integrationHref({ kind: "extension", id: offer.id }, manager) };
  }
  if (offer.next_action === "configure" || offer.next_action === "load") {
    return { kind: "path", path: integrationHref({ kind: "extension", id: offer.id }, manager) };
  }
  if (offer.next_action === "install" && offer.market_id) {
    return { kind: "path", path: `${integrationHref({ kind: "item", market: offer.market_id, id: offer.id }, manager)}#install` };
  }
  if (offer.market_id && (offer.install_state === "available" || offer.install_state === "incompatible")) {
    return { kind: "path", path: integrationHref({ kind: "item", market: offer.market_id, id: offer.id }, manager) };
  }
  return { kind: "path", path: integrationHref({ kind: "extension", id: offer.id }, manager) };
}

export type OfferBadgeTone = "accent" | "green" | "orange" | "gray";

export interface OfferProvenanceBadge {
  labelKey: string;
  shortKey: string;
  tone: OfferBadgeTone;
  tier: "official" | "third_party" | "unsigned";
}

export function offerProvenanceBadge(provenance?: TaskOfferProvenance): OfferProvenanceBadge | null {
  switch (provenance) {
    case "official_signed":
      return {
        labelKey: "extension-discover.provenance_official",
        shortKey: "extension-discover.provenance_official_short",
        tone: "accent",
        tier: "official",
      };
    case "third_party_signed":
      return {
        labelKey: "extension-discover.provenance_third_party",
        shortKey: "extension-discover.provenance_third_party_short",
        tone: "green",
        tier: "third_party",
      };
    case "unsigned":
      return {
        labelKey: "extension-discover.provenance_unsigned",
        shortKey: "extension-discover.provenance_unsigned_short",
        tone: "orange",
        tier: "unsigned",
      };
    default:
      return null;
  }
}

export interface OfferClientTierBadge {
  labelKey: string;
  shortKey: string;
  tone: OfferBadgeTone;
  tier: TaskOfferClientTier;
}

export function offerClientTierBadge(tier: TaskOfferClientTier): OfferClientTierBadge {
  switch (tier) {
    case "web_bundle":
      return {
        labelKey: "extension-discover.tier_web_bundle",
        shortKey: "extension-discover.tier_web_bundle_short",
        tone: "accent",
        tier,
      };
    case "declarative":
      return {
        labelKey: "extension-discover.tier_declarative",
        shortKey: "extension-discover.tier_declarative_short",
        tone: "gray",
        tier,
      };
    case "headless":
    default:
      return {
        labelKey: "extension-discover.tier_headless",
        shortKey: "extension-discover.tier_headless_short",
        tone: "gray",
        tier: "headless",
      };
  }
}

export interface OfferActionBadge {
  labelKey: string;
  tone: OfferBadgeTone;
}

export function offerActionBadge(offer: Pick<TaskOffer, "next_action" | "install_state">): OfferActionBadge {
  if (offer.install_state === "incompatible") {
    return { labelKey: "extension-discover.action_incompatible", tone: "orange" };
  }
  switch (offer.next_action) {
    case "open":
      return { labelKey: "extension-discover.action_open", tone: "accent" };
    case "use":
      return { labelKey: "extension-discover.action_use", tone: "accent" };
    case "load":
      return { labelKey: "extension-discover.action_load", tone: "gray" };
    case "configure":
      return { labelKey: "extension-discover.action_configure", tone: "gray" };
    case "install":
      return { labelKey: "extension-discover.action_install", tone: "green" };
    default:
      return offer.install_state === "upgradable"
        ? { labelKey: "extension-discover.action_upgrade", tone: "accent" }
        : { labelKey: "extension-discover.action_details", tone: "gray" };
  }
}

// ── Official essentials-pack first-install discovery & pack member states ──

export const STARTER_PACK_ID = "essentials-pack";

const STARTER_PACK_DISMISS_PREFIX = "persona.starterPack.dismissed.";
const VALID_PACK_MEMBER_STATUS = new Set<PackMemberStatus>(["install", "upgrade", "installed", "disabled"]);

/**
 * Find the official signed `essentials-pack` starter collection in a Full-edition catalog.
 * Strictly requires `edition === "full"`, a verified error-free official market
 * (`official && !error && signature?.state === "signed"`), exact id `"essentials-pack"`,
 * `kind === "extension_pack"` when `kind` is present, and an installable, not-yet-installed entry.
 * Never falls back to tag matching (which could match example packs such as `starter-pack`) and
 * never hardcodes member extension IDs.
 */
export function findStarterPack(catalog?: Catalog | null): CatalogItem | null {
  if (!catalog || catalog.edition !== "full") return null;
  const verifiedOfficial = new Set(
    (catalog.markets ?? [])
      .filter((m) => m.official && !m.error && m.signature?.state === "signed")
      .map((m) => m.id),
  );
  if (verifiedOfficial.size === 0) return null;
  return (
    (catalog.extensions ?? []).find(
      (it) =>
        verifiedOfficial.has(it.market) &&
        it.id === STARTER_PACK_ID &&
        (it.kind === undefined || it.kind === "extension_pack") &&
        !it.problem &&
        !it.installed,
    ) ?? null
  );
}

/** Hub origin + base prefix used to scope starter-pack dismissal per hub and manager. */
export function currentHubScope(): string {
  const origin = typeof globalThis.location?.origin === "string" ? globalThis.location.origin : "";
  return `${origin}${BASE}`;
}

/** Combine hub scope and manager ID into a stable dismissal scope key. */
export function starterPackScopeKey(hubScope: string, managerId: string): string {
  return `${hubScope}::${managerId}`;
}

function starterPackDismissKey(scopeKey: string, packId: string): string {
  return `${STARTER_PACK_DISMISS_PREFIX}${scopeKey}::${packId}`;
}

/** Whether the user dismissed the starter pack prompt for this `(hubScope, managerId, packId)` scope. */
export function isStarterPackDismissed(scopeKey: string, packId: string): boolean {
  if (!scopeKey || !packId) return false;
  try {
    return typeof localStorage !== "undefined" && localStorage.getItem(starterPackDismissKey(scopeKey, packId)) === "1";
  } catch {
    return false;
  }
}

/** Persist starter pack dismissal for this `(hubScope, managerId, packId)` scope; degrades silently if storage is blocked. */
export function dismissStarterPack(scopeKey: string, packId: string): void {
  if (!scopeKey || !packId) return;
  try {
    if (typeof localStorage !== "undefined") {
      localStorage.setItem(starterPackDismissKey(scopeKey, packId), "1");
    }
  } catch {
    // Ignore storage errors (private browsing, quota, or disabled localStorage).
  }
}

export interface InstalledPackMember {
  id: string;
  name: string;
  enabled?: boolean;
  status?: string;
}

/**
 * Resolve one pack member's effective preview status:
 * - prefers explicit `serverStates[member.id]` when valid;
 * - when the member appears in `bundleById`, derives `"upgrade"` or `"install"`;
 * - when the member is omitted from `bundleById` and `installedMap` is unknown (`null`/`undefined`),
 *   returns `undefined` so rows do not show a misleading `"install"` pill while loading or on error;
 * - once `installedMap` is loaded, derives `"install" | "upgrade" | "installed" | "disabled"`.
 */
export function resolvePackMemberStatus(
  member: Pick<PackMember, "id">,
  installedMap: ReadonlyMap<string, Pick<InstalledPackMember, "enabled" | "status">> | null | undefined,
  bundleById: ReadonlyMap<string, Pick<MarketPreview, "upgrade">>,
  serverStates?: Record<string, PackMemberStatus>,
): PackMemberStatus | undefined {
  const serverState = serverStates?.[member.id];
  if (serverState && VALID_PACK_MEMBER_STATUS.has(serverState)) {
    return serverState;
  }
  const installed = installedMap?.get(member.id);
  const bundled = bundleById.get(member.id);
  if (bundled) {
    return bundled.upgrade || installed ? "upgrade" : "install";
  }
  if (!installedMap) {
    return undefined;
  }
  if (installed) {
    return installed.enabled === false || installed.status === "disabled" ? "disabled" : "installed";
  }
  return "install";
}

/** True when at least one pack member is already installed or disabled and will be preserved as is. */
export function hasPreservedMembers(statuses: Iterable<PackMemberStatus | undefined>): boolean {
  for (const status of statuses) {
    if (status === "installed" || status === "disabled") return true;
  }
  return false;
}
