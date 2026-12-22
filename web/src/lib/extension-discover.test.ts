// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  createDebouncedDiscover,
  discoverExtensions,
  discoverQuery,
  dismissStarterPack,
  findCatalogOffer,
  findStarterPack,
  hasPreservedMembers,
  isStarterPackDismissed,
  offerActionBadge,
  offerClientTierBadge,
  offerKey,
  offerProvenanceBadge,
  offerTarget,
  resolvePackMemberStatus,
  STARTER_PACK_ID,
  starterPackScopeKey,
  type DiscoverExtensionsParams,
  type InstalledPackMember,
  type TaskOffer,
} from "./extension-discover";
import type { Catalog, CatalogItem, Market, MarketPreview, PackMemberStatus } from "./extension-market";
import * as apiMod from "./api";
import * as extApiMod from "./extension-api";

const offer = (overrides: Partial<TaskOffer> = {}): TaskOffer => ({
  id: "weather",
  name: "Weather",
  description: "Forecasts and local alerts",
  market_id: "official",
  market_name: "Official extensions",
  version: "1.2.0",
  provenance: "official_signed",
  install_state: "available",
  next_action: "install",
  client_tier: "web_bundle",
  zero_config: true,
  ...overrides,
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe("discoverQuery", () => {
  it("builds empty string when no parameters are provided", () => {
    expect(discoverQuery()).toBe("");
    expect(discoverQuery({ q: "   " })).toBe("");
  });

  it("serializes all supported discovery filters cleanly", () => {
    expect(
      discoverQuery({
        q: "  weather ",
        kind: "tool",
        category: "productivity",
        state: "installed",
        client: "web",
        zeroConfig: true,
        limit: 6,
      }),
    ).toBe("?q=weather&kind=tool&category=productivity&state=installed&client=web&zero_config=true&limit=6");
  });

  it("serializes zeroConfig=false and drops invalid limit values", () => {
    expect(discoverQuery({ zeroConfig: false, limit: 0 })).toBe("?zero_config=false");
    expect(discoverQuery({ limit: -3 })).toBe("");
    expect(discoverQuery({ limit: 4.9 })).toBe("?limit=4");
  });
});

describe("discoverExtensions", () => {
  it("calls GET /extensions/-/discover with stampedHeaders and AbortSignal", async () => {
    vi.spyOn(extApiMod, "extRoot").mockReturnValue("/extensions");
    const spy = vi.spyOn(apiMod, "api").mockResolvedValue({ offers: [offer()] });
    const ctrl = new AbortController();

    const result = await discoverExtensions({ q: "weather", limit: 6, manager: "work", signal: ctrl.signal });
    expect(result).toHaveLength(1);
    expect(result[0]?.id).toBe("weather");
    expect(spy).toHaveBeenCalledWith(
      "/extensions/-/discover?q=weather&limit=6",
      expect.objectContaining({
        signal: ctrl.signal,
        headers: expect.objectContaining({ "X-Persona-Manager": "work" }),
      }),
    );
  });

  it("delegates to ScopedAssistantClient.read when clientApi is provided", async () => {
    vi.spyOn(extApiMod, "extRoot").mockReturnValue("/extensions");
    const read = vi.fn(async () => ({ offers: [offer({ id: "notes" })] }));
    const ctrl = new AbortController();

    const result = await discoverExtensions({
      q: "notes",
      clientApi: { read } as unknown as DiscoverExtensionsParams["clientApi"],
      signal: ctrl.signal,
    });
    expect(result.map((o) => o.id)).toEqual(["notes"]);
    expect(read).toHaveBeenCalledWith("/extensions/-/discover?q=notes", { signal: ctrl.signal });
  });

  it("returns an empty array when offers is missing or malformed", async () => {
    vi.spyOn(extApiMod, "extRoot").mockReturnValue("/extensions");
    vi.spyOn(apiMod, "api").mockResolvedValue({} as never);
    expect(await discoverExtensions({ q: "anything" })).toEqual([]);
  });
});

describe("createDebouncedDiscover", () => {
  it("debounces rapid typing, aborts previous in-flight requests, and drops stale responses", async () => {
    vi.useFakeTimers();
    const signals: AbortSignal[] = [];
    const resolvers: Array<(offers: TaskOffer[]) => void> = [];
    const fetcher = vi.fn(
      (params: { signal?: AbortSignal }) =>
        new Promise<TaskOffer[]>((resolve) => {
          if (params.signal) signals.push(params.signal);
          resolvers.push(resolve);
        }),
    );
    const runner = createDebouncedDiscover(150, fetcher);
    const onResult = vi.fn();

    runner.run({ q: "w" }, onResult);
    vi.advanceTimersByTime(100);
    runner.run({ q: "wea" }, onResult);
    vi.advanceTimersByTime(150);
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(signals[0]?.aborted).toBe(false);

    // Start a newer query while the first request is still in-flight
    runner.run({ q: "weather" }, onResult);
    expect(signals[0]?.aborted).toBe(true);
    vi.advanceTimersByTime(150);
    expect(fetcher).toHaveBeenCalledTimes(2);

    // Resolve stale first request -> ignored
    resolvers[0]?.([offer({ id: "stale" })]);
    await Promise.resolve();
    expect(onResult).not.toHaveBeenCalled();

    // Resolve latest request -> delivered
    resolvers[1]?.([offer({ id: "weather" })]);
    await Promise.resolve();
    expect(onResult).toHaveBeenCalledWith([expect.objectContaining({ id: "weather" })]);

    runner.cancel();
  });
});

describe("offerTarget & catalog matching", () => {
  it("routes open/use with UI to the extension page route", () => {
    const target = offerTarget(
      offer({
        id: "weather",
        install_state: "installed_enabled",
        next_action: "open",
        contributes: { ui: ["forecast"], web_bundle: ["forecast"] },
      }),
    );
    expect(target).toEqual({ kind: "route", route: { name: "extension", extension: "weather", ui: "forecast" } });
  });

  it("routes headless use, load, and configure to extension settings", () => {
    for (const next_action of ["use", "load", "configure"] as const) {
      const target = offerTarget(
        offer({ id: "github-tools", install_state: "installed_disabled", next_action, contributes: { mcp_tools: ["search"] } }),
        "work",
      );
      expect(target).toEqual({
        kind: "path",
        path: "/settings?tab=integrations&manager=work&integration=ext%3Agithub-tools%40work",
      });
    }
  });

  it("routes installable candidates to market item preview with #install consent trigger", () => {
    const target = offerTarget(offer({ id: "weather", market_id: "official", install_state: "available", next_action: "install" }));
    expect(target).toEqual({
      kind: "path",
      path: "/settings?tab=integrations&integration=-market%2Fofficial%2Fweather#install",
    });
  });

  it("routes incompatible market candidates to market item detail without auto-install", () => {
    const target = offerTarget(
      offer({ id: "legacy", market_id: "official", install_state: "incompatible", next_action: undefined, problem: "Needs newer Persona" }),
    );
    expect(target).toEqual({
      kind: "path",
      path: "/settings?tab=integrations&integration=-market%2Fofficial%2Flegacy",
    });
  });

  it("never borrows provenance across different markets when matching catalog items", () => {
    const offers = [
      offer({ id: "notes", market_id: "official", provenance: "official_signed", install_state: "available" }),
      offer({ id: "notes", market_id: "community", provenance: "unsigned", install_state: "available" }),
    ];
    expect(findCatalogOffer(offers, { market: "community", id: "notes" })?.provenance).toBe("unsigned");
    expect(findCatalogOffer(offers, { market: "other", id: "notes" })).toBeUndefined();
    expect(offerKey(offers[0]!)).toBe("official:notes");
  });

  it("returns consistent provenance, client tier, and action badges", () => {
    expect(offerProvenanceBadge("official_signed")?.tier).toBe("official");
    expect(offerProvenanceBadge("third_party_signed")?.tier).toBe("third_party");
    expect(offerProvenanceBadge("unsigned")?.tier).toBe("unsigned");
    expect(offerProvenanceBadge(undefined)).toBeNull();
    expect(offerClientTierBadge("web_bundle").tier).toBe("web_bundle");
    expect(offerClientTierBadge("declarative").tier).toBe("declarative");
    expect(offerClientTierBadge("headless").tier).toBe("headless");
    expect(offerActionBadge({ install_state: "available", next_action: "install" }).labelKey).toBe("extension-discover.action_install");
    expect(offerActionBadge({ install_state: "incompatible" }).labelKey).toBe("extension-discover.action_incompatible");
  });
});

describe("findStarterPack", () => {
  const officialMarket = (overrides: Partial<Market> = {}): Market => ({
    id: "official",
    spec: "github:nwverse/persona-extensions",
    name: "Official extensions",
    has_token: false,
    extensions: 10,
    official: true,
    signature: { state: "signed", key_id: "k1" },
    ...overrides,
  });

  const catalogItem = (overrides: Partial<CatalogItem> = {}): CatalogItem => ({
    market: "official",
    market_name: "Official extensions",
    id: STARTER_PACK_ID,
    name: "常用合集",
    version: "0.1.0",
    kind: "extension_pack",
    pack_member_count: 6,
    ...overrides,
  });

  it("matches official signed essentials-pack on full edition when installable and not installed", () => {
    const cat: Catalog = {
      edition: "full",
      markets: [officialMarket()],
      extensions: [catalogItem()],
    };
    expect(findStarterPack(cat)?.id).toBe("essentials-pack");
    // Forward-compatible when kind is omitted by an older hub.
    const noKind: Catalog = {
      edition: "full",
      markets: [officialMarket()],
      extensions: [catalogItem({ kind: undefined })],
    };
    expect(findStarterPack(noKind)?.id).toBe("essentials-pack");
  });

  it("never matches legacy starter-pack even with starter tags on full official market", () => {
    const cat: Catalog = {
      edition: "full",
      markets: [officialMarket()],
      extensions: [
        catalogItem({
          id: "starter-pack",
          name: "Starter Pack",
          tags: ["starter", "official", "常用"],
          kind: "extension_pack",
        }),
      ],
    };
    expect(findStarterPack(cat)).toBeNull();
  });

  it("returns null on core edition or when edition is omitted", () => {
    expect(findStarterPack({ edition: "core", markets: [officialMarket()], extensions: [catalogItem()] })).toBeNull();
    expect(findStarterPack({ markets: [officialMarket()], extensions: [catalogItem()] })).toBeNull();
    expect(findStarterPack(null)).toBeNull();
    expect(findStarterPack(undefined)).toBeNull();
  });

  it("requires a verified error-free official market", () => {
    const cases: Market[] = [
      officialMarket({ official: false }),
      officialMarket({ error: "network down" }),
      officialMarket({ signature: { state: "unsigned" } }),
      officialMarket({ signature: { state: "key_changed" } }),
      officialMarket({ signature: undefined }),
    ];
    for (const m of cases) {
      expect(findStarterPack({ edition: "full", markets: [m], extensions: [catalogItem({ market: m.id })] })).toBeNull();
    }
  });

  it("rejects non-pack kind, problematic items, installed packs, and non-official copies", () => {
    expect(
      findStarterPack({ edition: "full", markets: [officialMarket()], extensions: [catalogItem({ kind: "tool" })] }),
    ).toBeNull();
    expect(
      findStarterPack({ edition: "full", markets: [officialMarket()], extensions: [catalogItem({ problem: "needs newer hub" })] }),
    ).toBeNull();
    expect(
      findStarterPack({ edition: "full", markets: [officialMarket()], extensions: [catalogItem({ installed: "0.1.0" })] }),
    ).toBeNull();
    const thirdParty = officialMarket({ id: "community", official: false });
    expect(
      findStarterPack({
        edition: "full",
        markets: [officialMarket(), thirdParty],
        extensions: [catalogItem({ market: "community" })],
      }),
    ).toBeNull();
  });
});

describe("starter pack dismiss persistence", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("persists dismissal isolated by (hubScope, managerId, packId)", () => {
    const store = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => void store.set(k, v),
      removeItem: (k: string) => void store.delete(k),
    });

    const scopeA = starterPackScopeKey("https://hub-a.example", "assistant");
    const scopeB = starterPackScopeKey("https://hub-a.example", "work");
    const scopeOtherHub = starterPackScopeKey("https://hub-b.example", "assistant");

    expect(isStarterPackDismissed(scopeA, STARTER_PACK_ID)).toBe(false);
    dismissStarterPack(scopeA, STARTER_PACK_ID);

    expect(isStarterPackDismissed(scopeA, STARTER_PACK_ID)).toBe(true);
    expect(isStarterPackDismissed(scopeB, STARTER_PACK_ID)).toBe(false);
    expect(isStarterPackDismissed(scopeOtherHub, STARTER_PACK_ID)).toBe(false);
    expect(isStarterPackDismissed(scopeA, "other-pack")).toBe(false);
  });

  it("degrades safely when localStorage throws", () => {
    vi.stubGlobal("localStorage", {
      getItem: () => { throw new Error("SecurityError"); },
      setItem: () => { throw new Error("QuotaExceededError"); },
    });
    const scope = starterPackScopeKey("https://hub.example", "assistant");
    expect(() => dismissStarterPack(scope, STARTER_PACK_ID)).not.toThrow();
    expect(isStarterPackDismissed(scope, STARTER_PACK_ID)).toBe(false);
  });
});

describe("resolvePackMemberStatus and hasPreservedMembers", () => {
  const pv = (upgrade?: boolean): Pick<MarketPreview, "upgrade"> => ({ upgrade });
  const installed = (id: string, extra: Partial<InstalledPackMember> = {}): InstalledPackMember => ({
    id,
    name: id,
    enabled: true,
    status: "running",
    ...extra,
  });

  it("resolves install, upgrade, installed, and disabled states accurately", () => {
    const installedMap = new Map<string, InstalledPackMember>([
      ["up-me", installed("up-me")],
      ["kept-on", installed("kept-on", { enabled: true, status: "running" })],
      ["kept-off-flag", installed("kept-off-flag", { enabled: false, status: "stopped" })],
      ["kept-off-status", installed("kept-off-status", { status: "disabled" })],
    ]);
    const bundleById = new Map<string, Pick<MarketPreview, "upgrade">>([
      ["fresh", pv(false)],
      ["up-me", pv(true)],
    ]);

    expect(resolvePackMemberStatus({ id: "fresh" }, installedMap, bundleById)).toBe("install");
    expect(resolvePackMemberStatus({ id: "up-me" }, installedMap, bundleById)).toBe("upgrade");
    expect(resolvePackMemberStatus({ id: "kept-on" }, installedMap, bundleById)).toBe("installed");
    expect(resolvePackMemberStatus({ id: "kept-off-flag" }, installedMap, bundleById)).toBe("disabled");
    expect(resolvePackMemberStatus({ id: "kept-off-status" }, installedMap, bundleById)).toBe("disabled");
    expect(resolvePackMemberStatus({ id: "unknown" }, installedMap, bundleById)).toBe("install");
  });

  it("prefers valid serverStates over client derivation and ignores unknown values", () => {
    const emptyInstalled = new Map<string, InstalledPackMember>();
    const emptyBundle = new Map<string, Pick<MarketPreview, "upgrade">>();
    const serverStates: Record<string, PackMemberStatus> = {
      a: "disabled",
      b: "upgrade",
      c: "installed",
    };
    expect(resolvePackMemberStatus({ id: "a" }, emptyInstalled, emptyBundle, serverStates)).toBe("disabled");
    expect(resolvePackMemberStatus({ id: "b" }, emptyInstalled, emptyBundle, serverStates)).toBe("upgrade");
    expect(resolvePackMemberStatus({ id: "c" }, emptyInstalled, emptyBundle, serverStates)).toBe("installed");
    expect(
      resolvePackMemberStatus(
        { id: "d" },
        emptyInstalled,
        emptyBundle,
        { d: "invalid" as unknown as PackMemberStatus },
      ),
    ).toBe("install");
  });

  it("returns undefined for omitted bundle members when installed state is unknown", () => {
    const bundleById = new Map<string, Pick<MarketPreview, "upgrade">>([
      ["fresh", pv(false)],
      ["up-me", pv(true)],
    ]);
    const serverStates: Record<string, PackMemberStatus> = {
      "kept-on": "installed",
      "kept-off": "disabled",
    };

    for (const unknownInstalled of [undefined, null] as const) {
      expect(resolvePackMemberStatus({ id: "fresh" }, unknownInstalled, bundleById)).toBe("install");
      expect(resolvePackMemberStatus({ id: "up-me" }, unknownInstalled, bundleById)).toBe("upgrade");
      expect(resolvePackMemberStatus({ id: "omitted" }, unknownInstalled, bundleById)).toBeUndefined();
      expect(
        resolvePackMemberStatus(
          { id: "omitted" },
          unknownInstalled,
          bundleById,
          { omitted: "invalid" as unknown as PackMemberStatus },
        ),
      ).toBeUndefined();
      expect(resolvePackMemberStatus({ id: "kept-on" }, unknownInstalled, bundleById, serverStates)).toBe("installed");
      expect(resolvePackMemberStatus({ id: "kept-off" }, unknownInstalled, bundleById, serverStates)).toBe("disabled");
    }
  });

  it("detects preserved installed or disabled members", () => {
    expect(hasPreservedMembers([])).toBe(false);
    expect(hasPreservedMembers([undefined, "install", "upgrade"])).toBe(false);
    expect(hasPreservedMembers(["install", "installed"])).toBe(true);
    expect(hasPreservedMembers([undefined, "disabled"])).toBe(true);
  });
});
