// @vitest-environment jsdom
// Regression suite for #28869:
// - 5-way Composer destination switching (`in-composer-left` / `in-composer-right` / `bottom-bar` / `more` / `hidden`)
// - Cross-left/right canvas drag & drop (including `module/voice/call` in `core/composer.trailing-actions`)
// - Dynamic module & installed-extension availability gating across preview, region list, search, hidden/modified counts,
//   and preservation of historical overrides while a module is disabled or uninstalled.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});

import {
  connectModuleHub,
  MODULES_FEATURE,
  registerModule,
  resetModulesForTest,
  type ModuleDescriptor,
} from "../../../core/module-host";
import { forgetModuleSwitches } from "../../../core/module-switch";
import { setModuleSwitchedOff } from "../../../core/module-switch-write";
import { initI18n } from "../../../i18n";
import * as extSlots from "../../../lib/extension-slots";
import * as client from "../../../lib/ui-placements-client";
import {
  uIPlacementID,
  uIPlacementManagerID,
  uIPlacementRegionID,
  uIPlacementRevision,
  uIPlacementScope,
  uIPlacementSlotID,
  type UIPlacementBucket,
  type UIPlacementEntry,
  type UIPlacementEntryChoices,
  type UIPlacementVisibility,
} from "../../../lib/ui-placements-wire";
import { InterfaceLayoutPage } from "../InterfaceLayoutPage";
import { WORKBENCH_REGIONS } from "../interface-layout-catalog";
import {
  applyOptimisticPlacementEdits,
  buildScopeResetPlan,
  COMPOSER_TRAILING_ACTIONS_REGION,
  resolveWorkbenchRegion,
} from "../interface-layout-model";
import { isWorkbenchEntryAvailable } from "./module-gating";
import { buildCanvasComposerDropOps } from "./useCanvasDrag";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const OWNER = {
  kind: "hub_public" as const,
  hub_scope: "hub-lr",
  manager_id: uIPlacementManagerID("m-owner"),
};
const ACTIONS_REGION = uIPlacementRegionID("core/composer.actions");
const TRAILING_REGION = COMPOSER_TRAILING_ACTIONS_REGION;
const ONLINE_MEETINGS_REGION = uIPlacementRegionID("core/media.online-meetings");
const HEALTH_STARTER_REGION = uIPlacementRegionID("core/media.health-starter");
const GLOBAL = uIPlacementScope("global");
const WEB_REGULAR = uIPlacementScope("web:regular");

const LR_SLOTS = [
  uIPlacementSlotID("in-composer-left"),
  uIPlacementSlotID("in-composer-right"),
  uIPlacementSlotID("bottom-bar"),
];

function webEntry(id: string, visibility: UIPlacementVisibility, slot?: string): UIPlacementEntry {
  return {
    id: uIPlacementID(id),
    binding: { hosts: ["web"] },
    visibility,
    ...(slot ? { slot: uIPlacementSlotID(slot) } : {}),
  };
}

function makeFakeModule(id: string, defaultOff = false): ModuleDescriptor {
  return {
    id,
    api: 1,
    needs: [],
    feature: `module.${id}`,
    title: () => id,
    description: () => `${id} module`,
    ...(defaultOff ? { defaultOff: true as const } : {}),
    load: async () => ({}),
  };
}

function makeThreeSlotSnapshot(opts?: {
  callOverrideSlot?: string;
  callOverrideVisibility?: UIPlacementVisibility;
  modelSlot?: string;
  revision?: string;
}): client.PublicPlacements {
  const actionEntries: UIPlacementEntry[] = [
    webEntry("core/composer.open-attachments", "pinned", "in-composer-left"),
    webEntry("core/composer.permission-mode", "pinned", "in-composer-left"),
    webEntry("core/composer.model", "pinned", opts?.modelSlot ?? "in-composer-right"),
    webEntry("module/voice/dictation", "pinned", "in-composer-right"),
    webEntry("core/composer.context-meter", "pinned", "bottom-bar"),
    webEntry("core/composer.status-source", "pinned", "bottom-bar"),
    webEntry("core/composer.status-workspace", "pinned", "bottom-bar"),
    webEntry("core/composer.status-quota", "pinned", "bottom-bar"),
  ];
  const callVis = opts?.callOverrideVisibility ?? "pinned";
  const callSlot = opts?.callOverrideSlot ?? "in-composer-right";
  const trailingEntries: UIPlacementEntry[] = [webEntry("module/voice/call", callVis, callSlot)];

  const choices: UIPlacementEntryChoices[] = [
    ...actionEntries.map((entry) => ({
      scope: WEB_REGULAR,
      region_id: ACTIONS_REGION,
      id: entry.id,
      slots: LR_SLOTS,
      variants: [],
      visibilities: ["pinned", "more", "hidden"] as UIPlacementVisibility[],
    })),
    {
      scope: WEB_REGULAR,
      region_id: TRAILING_REGION,
      id: uIPlacementID("module/voice/call"),
      slots: LR_SLOTS,
      variants: [],
      visibilities: ["pinned", "more", "hidden"],
    },
  ];

  const overrides: UIPlacementBucket[] = [];
  if (opts?.callOverrideSlot || opts?.callOverrideVisibility) {
    overrides.push({
      scope: WEB_REGULAR,
      region_id: TRAILING_REGION,
      entries: [
        {
          id: uIPlacementID("module/voice/call"),
          ...(opts.callOverrideSlot ? { slot: uIPlacementSlotID(opts.callOverrideSlot) } : {}),
          ...(opts.callOverrideVisibility ? { visibility: opts.callOverrideVisibility } : {}),
        },
      ],
    });
  }

  return {
    layout: {
      owner: OWNER,
      revision: uIPlacementRevision(opts?.revision ?? "rev-lr-1"),
      baseline: [
        { scope: GLOBAL, region_id: ACTIONS_REGION, entries: actionEntries },
        { scope: GLOBAL, region_id: TRAILING_REGION, entries: [webEntry("module/voice/call", "pinned", "in-composer-right")] },
      ],
      overrides,
    },
    recommendation: {
      digest: "digest-lr-1",
      baseline: [
        { scope: GLOBAL, region_id: ACTIONS_REGION, entries: actionEntries },
        { scope: GLOBAL, region_id: TRAILING_REGION, entries: [webEntry("module/voice/call", "pinned", "in-composer-right")] },
      ],
      entry_choices: choices,
    },
    effective: [
      { scope: WEB_REGULAR, region_id: ACTIONS_REGION, entries: actionEntries },
      { scope: WEB_REGULAR, region_id: TRAILING_REGION, entries: trailingEntries },
    ],
  };
}

function makePointerEvent(type: string, opts: { clientX: number; clientY: number; pointerId?: number; button?: number }) {
  const ev = new MouseEvent(type, {
    bubbles: true,
    cancelable: true,
    clientX: opts.clientX,
    clientY: opts.clientY,
    button: opts.button ?? 0,
  });
  Object.defineProperty(ev, "pointerId", { value: opts.pointerId ?? 1 });
  Object.defineProperty(ev, "pointerType", { value: "mouse" });
  return ev;
}

function mockRect(el: Element, left: number, top: number, width: number, height: number) {
  vi.spyOn(el, "getBoundingClientRect").mockReturnValue({
    left,
    top,
    right: left + width,
    bottom: top + height,
    width,
    height,
    x: left,
    y: top,
    toJSON() {
      return {};
    },
  } as DOMRect);
}

async function flush(turns = 3) {
  for (let i = 0; i < turns; i++) {
    await act(async () => {
      await Promise.resolve();
    });
  }
}

describe("Composer left/right free arrangement & dynamic module/extension gating", () => {
  let host: HTMLDivElement;
  let root: Root;

  beforeAll(async () => {
    await initI18n("zh-Hans");
  });

  beforeEach(() => {
    localStorage.clear();
    forgetModuleSwitches();
    resetModulesForTest();
    connectModuleHub(
      () => ({ conn: "online", loaded: true, features: [MODULES_FEATURE, "module.voice"] }),
      () => () => {},
    );
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
    vi.spyOn(client, "usePublicUIPlacementsReadOnly").mockReturnValue(undefined);
    vi.spyOn(client, "usePrivateUIPlacements").mockReturnValue(undefined);
    vi.spyOn(client, "usePrivateUIPlacementsReadOnly").mockReturnValue("not_ready");
  });

  afterEach(() => {
    if (root) act(() => root.unmount());
    host?.remove();
    resetModulesForTest();
    localStorage.clear();
    forgetModuleSwitches();
    vi.restoreAllMocks();
  });

  it("gates module/* and extension/* controls dynamically based on installed and enabled state", () => {
    expect(
      isWorkbenchEntryAvailable("core/composer.model", {
        isModuleEnabled: () => false,
        enabledExtensions: new Set(),
      }),
    ).toBe(true);
    expect(
      isWorkbenchEntryAvailable("module/voice/call", {
        isModuleEnabled: (id) => id === "voice",
        enabledExtensions: new Set(),
      }),
    ).toBe(true);
    expect(
      isWorkbenchEntryAvailable("module/voice/call", {
        isModuleEnabled: () => false,
        enabledExtensions: new Set(),
      }),
    ).toBe(false);
    expect(
      isWorkbenchEntryAvailable("extension/demo-plugin/action", {
        isModuleEnabled: () => false,
        enabledExtensions: new Set(["demo-plugin"]),
      }),
    ).toBe(true);
    expect(
      isWorkbenchEntryAvailable("extension/demo-plugin/action", {
        isModuleEnabled: () => false,
        enabledExtensions: new Set(),
      }),
    ).toBe(false);
  });

  it("shows module/voice/call when voice module is enabled, supports 5-way destination switches and cross-left/right drag", async () => {
    registerModule(makeFakeModule("voice"));
    let snap = makeThreeSlotSnapshot();
    vi.spyOn(client, "usePublicUIPlacements").mockImplementation(() => snap);
    const patchSpy = vi.spyOn(client, "patchPublicUIPlacements").mockImplementation(async ({ operations }) => {
      snap = {
        ...applyOptimisticPlacementEdits(snap, WEB_REGULAR, operations),
        layout: {
          ...applyOptimisticPlacementEdits(snap, WEB_REGULAR, operations).layout,
          revision: uIPlacementRevision(`rev-lr-${patchSpy.mock.calls.length + 1}`),
        },
      };
      return { status: "saved", revision: snap.layout.revision };
    });

    await act(async () => root.render(<InterfaceLayoutPage />));
    await act(async () => { await vi.dynamicImportSettled(); });
    await flush();

    // Voice call renders in right composer slot and in the Composer editor list with 5 destinations.
    expect(
      host.querySelector('[data-composer-slot="in-composer-right"] [data-ui-placement="module/voice/call"]'),
    ).not.toBeNull();
    const callRow = host.querySelector<HTMLElement>('[data-deck-row="module/voice/call"]')!;
    expect(callRow).not.toBeNull();
    expect(callRow.querySelector('[data-dest-btn="module/voice/call:in-composer-left"]')?.textContent).toBe("输入框左下");
    expect(callRow.querySelector('[data-dest-btn="module/voice/call:in-composer-right"]')?.textContent).toBe("输入框右下");
    expect(callRow.querySelector('[data-dest-btn="module/voice/call:bottom-bar"]')?.textContent).toBe("最底部状态栏");
    expect(callRow.querySelector('[data-dest-btn="module/voice/call:more"]')).not.toBeNull();
    expect(callRow.querySelector('[data-dest-btn="module/voice/call:hidden"]')).not.toBeNull();

    // Click "输入框左下" -> PATCHes core/composer.trailing-actions with slot: in-composer-left and moves on canvas.
    await act(async () => {
      callRow.querySelector<HTMLButtonElement>('[data-dest-btn="module/voice/call:in-composer-left"]')!.click();
    });
    await flush();
    expect(patchSpy).toHaveBeenCalledTimes(1);
    expect(patchSpy.mock.calls[0]![0].operations).toEqual([
      {
        op: "set_slot",
        target: { region_id: TRAILING_REGION, id: uIPlacementID("module/voice/call") },
        slot: uIPlacementSlotID("in-composer-left"),
      },
    ]);
    expect(
      host.querySelector('[data-composer-slot="in-composer-left"] [data-ui-placement="module/voice/call"]'),
    ).not.toBeNull();

    // Drag core/composer.model across from in-composer-right -> in-composer-left on the canvas.
    const leftSlot = host.querySelector<HTMLElement>('[data-composer-drop-zone="in-composer-left"]')!;
    const rightSlot = host.querySelector<HTMLElement>('[data-composer-drop-zone="in-composer-right"]')!;
    const modelItem = rightSlot.querySelector<HTMLElement>('[data-composer-drop-item="core/composer.model"]')!;
    mockRect(leftSlot, 100, 620, 220, 36);
    mockRect(rightSlot, 500, 620, 260, 36);
    mockRect(modelItem, 520, 624, 120, 28);

    await act(async () => {
      modelItem.dispatchEvent(makePointerEvent("pointerdown", { clientX: 540, clientY: 636 }));
      window.dispatchEvent(makePointerEvent("pointermove", { clientX: 160, clientY: 636 }));
      window.dispatchEvent(makePointerEvent("pointerup", { clientX: 160, clientY: 636 }));
    });
    await flush();
    expect(patchSpy).toHaveBeenCalledTimes(2);
    expect(patchSpy.mock.calls[1]![0].operations).toEqual([
      {
        op: "set_slot",
        target: { region_id: ACTIONS_REGION, id: uIPlacementID("core/composer.model") },
        slot: uIPlacementSlotID("in-composer-left"),
      },
    ]);

    // Pure drop ops check for moving module/voice/call to bottom-bar targets core/composer.trailing-actions.
    const actionsDef = WORKBENCH_REGIONS.find((r) => r.id === ACTIONS_REGION)!;
    const resolved = resolveWorkbenchRegion(actionsDef, snap, WEB_REGULAR, "regular", undefined, () => true);
    const callToBottomOps = buildCanvasComposerDropOps(snap, resolved, WEB_REGULAR, {
      subject: { kind: "placement", owner: "hub_public", regionId: ACTIONS_REGION, entryId: "module/voice/call" },
      destination: "bottom-bar",
    });
    expect(callToBottomOps).toEqual([
      {
        op: "set_slot",
        target: { region_id: TRAILING_REGION, id: uIPlacementID("module/voice/call") },
        slot: uIPlacementSlotID("bottom-bar"),
      },
    ]);
  });

  it("hides disabled/uninstalled module controls across preview, list, search, and counters without losing saved overrides", async () => {
    registerModule(makeFakeModule("voice"));
    registerModule(makeFakeModule("recording", true));
    registerModule(makeFakeModule("health", true));

    // Saved override places module/voice/call in in-composer-left and hidden; voice is initially disabled on browser.
    const snap = makeThreeSlotSnapshot({
      callOverrideSlot: "in-composer-left",
      callOverrideVisibility: "hidden",
    });
    vi.spyOn(client, "usePublicUIPlacements").mockReturnValue(snap);
    vi.spyOn(extSlots, "useLoadedExtensionSlot").mockReturnValue([]);

    // Disable voice in browser switch (recording and health are defaultOff and absent from hub features).
    setModuleSwitchedOff("voice", true);

    await act(async () => root.render(<InterfaceLayoutPage />));
    await act(async () => { await vi.dynamicImportSettled(); });
    await flush();

    // 1. Voice controls are absent from canvas preview, editor rows, and module-only regions stay hidden.
    expect(host.querySelector('[data-ui-placement="module/voice/call"]')).toBeNull();
    expect(host.querySelector('[data-ui-placement="module/voice/dictation"]')).toBeNull();
    expect(host.querySelector('[data-deck-row="module/voice/call"]')).toBeNull();
    expect(host.querySelector('[data-deck-row="module/voice/dictation"]')).toBeNull();
    expect(host.querySelector(`[data-feed-slot="${ONLINE_MEETINGS_REGION}"]`)).toBeNull();
    expect(host.querySelector(`[data-feed-slot="${HEALTH_STARTER_REGION}"]`)).toBeNull();

    // 2. Modified count ignores overrides belonging to disabled modules, and scope reset plan preserves them!
    const composerFeedCard = host.querySelector<HTMLElement>(`[data-feed-slot="${ACTIONS_REGION}"]`)!;
    expect(composerFeedCard.querySelector(".uil-modified-dot")).toBeNull();
    const resetPlanDisabled = buildScopeResetPlan({
      regions: WORKBENCH_REGIONS,
      publicSnapshot: snap,
      canWritePublic: true,
      privateSnapshot: undefined,
      canWritePrivate: false,
      privateItemIds: [],
      scope: WEB_REGULAR,
      sidebarCustomized: false,
      overviewCustomized: false,
      isEntryAvailable: (id) => !id.startsWith("module/voice/"),
    });
    expect(resetPlanDisabled.publicOps).toEqual([]);

    // 3. Re-enable voice module -> voice controls immediately reappear with saved override intact!
    await act(async () => {
      setModuleSwitchedOff("voice", false);
    });
    await flush();

    expect(host.querySelector('[data-deck-row="module/voice/call"]')).not.toBeNull();
    expect(host.querySelector('[data-deck-row="module/voice/dictation"]')).not.toBeNull();
    expect(composerFeedCard.querySelector(".uil-modified-dot")).not.toBeNull();
    // Saved override (hidden + in-composer-left) is still intact on module/voice/call!
    expect(
      host.querySelector('[data-dest-btn="module/voice/call:hidden"]')?.getAttribute("aria-pressed"),
    ).toBe("true");
  });
});
