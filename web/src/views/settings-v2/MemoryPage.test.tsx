// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n } from "../../i18n";
import { setToken } from "../../lib/api";
import { setRosterDefault } from "../../lib/manager-choice";
import { DEFAULT_MEMORY_QUALITY_SETTINGS } from "../../lib/memory-quality";
import { MemoryPage } from "./MemoryPage";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

async function flush(times = 10) {
  for (let i = 0; i < times; i++) {
    await act(async () => {
      await Promise.resolve();
    });
  }
}

function memoryGroup(anchor: string) {
  const group = host.querySelector<HTMLElement>(`[data-settings-group="${anchor}"]`);
  expect(group, anchor).not.toBeNull();
  return group!;
}

function memoryGroupToggle(anchor: string) {
  const toggle = memoryGroup(anchor).querySelector<HTMLButtonElement>('[data-group-title] button[aria-expanded]');
  expect(toggle, anchor).not.toBeNull();
  return toggle!;
}

function expectMemoryGroupOpen(anchor: string, open: boolean) {
  expect(memoryGroupToggle(anchor).getAttribute("aria-expanded"), anchor).toBe(String(open));
  const body = memoryGroup(anchor).querySelector(".rounded-card");
  expect(body, anchor).not.toBeNull();
  expect(body!.closest("[inert]") !== null, anchor).toBe(!open);
}

async function expandMemoryGroup(anchor: string) {
  if (memoryGroupToggle(anchor).getAttribute("aria-expanded") !== "true") {
    await act(async () => memoryGroupToggle(anchor).click());
    await flush();
  }
  expectMemoryGroupOpen(anchor, true);
}

async function foldMemoryGroup(anchor: string) {
  await act(async () => memoryGroupToggle(anchor).click());
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 500));
  });
  await flush();
  expectMemoryGroupOpen(anchor, false);
}

async function renderMemory(path = "/settings?tab=memory") {
  history.replaceState(null, "", path);
  await act(async () => root.render(<MemoryPage manager="assistant" onOpenPermissions={() => {}} />));
  await flush(15);
}

function installMemoryFoldFetch() {
  const state = {
    profile: {
      manager: "assistant",
      notes: "Keep updates concise.",
      memory_dreaming: false,
      memory_extension_standing_bytes: 4096,
      task_lessons: false,
    },
    dreamState: "waiting",
    dreamError: false,
    history: [] as Array<Record<string, unknown>>,
    proposals: [] as Array<Record<string, unknown>>,
    quality: { ...DEFAULT_MEMORY_QUALITY_SETTINGS },
  };
  vi.stubGlobal("fetch", vi.fn<typeof globalThis.fetch>(async (input, init) => {
    const url = String(input);
    const method = init?.method ?? "GET";
    if (url.includes("/assistant/memory/dreams/proposals")) {
      return json({ proposals: state.proposals, regression_count: 0 });
    }
    if (url.includes("/assistant/memory/dreams")) {
      return state.dreamError
        ? json({ error: "dream load failed" }, 503)
        : json({ current: { state: state.dreamState }, history: state.history });
    }
    if (url.endsWith("/assistant/memory/settings") && method === "PUT") {
      state.quality = JSON.parse(String(init?.body ?? "{}")) as typeof state.quality;
      return json(state.quality);
    }
    if (url.endsWith("/assistant/memory/settings")) return json(state.quality);
    if (url.endsWith("/assistant/memory/quality-report")) return json({ enabled: false });
    if (url.includes("/assistant/directions/notes")) return json({ directions: [] });
    if (url.includes("/assistant/memory?view=cards")) return json({ files: [] });
    if (url.endsWith("/assistant") && method === "PUT") {
      state.profile = { ...state.profile, ...JSON.parse(String(init?.body ?? "{}")) };
      return json(state.profile);
    }
    if (url.endsWith("/assistant")) return json(state.profile);
    return json({});
  }));
  return state;
}

let host: HTMLDivElement;
let root: Root;

beforeEach(async () => {
  localStorage.clear();
  history.replaceState(null, "", "/settings?tab=memory");
  window.matchMedia ??= ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
  setToken("synthetic-credential");
  setRosterDefault("assistant");
  await initI18n("en");
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  setToken("");
  localStorage.clear();
  history.replaceState(null, "", "/settings");
});

describe("MemoryPage", () => {
  it("guards toggles against rapid double-clicks, validates manager on task_lessons, and suppresses post-unmount updates", async () => {
    const puts: Array<Record<string, unknown>> = [];
    let resolveDreaming!: (res: Response) => void;
    let taskLessonsReply: Record<string, unknown> = { manager: "other-manager", task_lessons: true };

    vi.stubGlobal("fetch", vi.fn<typeof globalThis.fetch>(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (url.includes("/assistant/memory/dreams")) return json({ runs: [] });
      if (url.includes("/assistant/directions/notes")) return json({ directions: [] });
      if (url.includes("/assistant/memory?view=cards")) return json({ files: [] });
      if (url.endsWith("/assistant") && method === "GET") {
        return json({
          manager: "assistant",
          notes: "",
          memory_dreaming: false,
          memory_extension_standing_bytes: 4096,
          task_lessons: false,
        });
      }
      if (url.endsWith("/assistant") && method === "PUT") {
        const body = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
        puts.push(body);
        if ("memory_dreaming" in body) {
          return new Promise<Response>((resolve) => { resolveDreaming = resolve; });
        }
        if ("task_lessons" in body) {
          return json(taskLessonsReply);
        }
      }
      return json({});
    }));

    await act(async () => root.render(<MemoryPage manager="assistant" onOpenPermissions={() => {}} />));
    await flush();
    await expandMemoryGroup("memory-dreaming");

    // 1. Cross-manager response for task_lessons must be rejected and rolled back.
    const lessonsSwitch = host.querySelector<HTMLButtonElement>('[data-settings-row="task-lessons"] [role="switch"]')!;
    expect(lessonsSwitch.getAttribute("aria-checked")).toBe("false");
    await act(async () => lessonsSwitch.click());
    await flush();
    expect(puts.filter((p) => "task_lessons" in p)).toHaveLength(1);
    expect(lessonsSwitch.getAttribute("aria-checked")).toBe("false");

    // 2. Valid manager confirmation persists task_lessons.
    taskLessonsReply = { manager: "assistant", task_lessons: true };
    await act(async () => lessonsSwitch.click());
    await flush();
    expect(lessonsSwitch.getAttribute("aria-checked")).toBe("true");

    // 3. Rapid double-click on memory_dreaming sends only one PUT request.
    const dreamSwitch = host.querySelector<HTMLButtonElement>('[data-settings-row="memory-dreaming-switch"] [role="switch"]')!;
    await act(async () => {
      dreamSwitch.click();
      dreamSwitch.click();
    });
    expect(puts.filter((p) => "memory_dreaming" in p)).toHaveLength(1);

    // 4. Unmounting while PUT is in flight suppresses late resolution errors/state updates cleanly.
    await act(async () => root.unmount());
    await act(async () => {
      resolveDreaming(json({ error: "late failure" }, 500));
      await Promise.resolve();
    });
  });

  it("surfaces memory refresh errors over cached entries and passes live refreshed entries to MemoryDialog", async () => {
    let memoryCall = 0;
    let failNextMemoryLoad = false;
    let serverBody = "**Initial body**";
    let serverRevision = "rev-1";

    vi.stubGlobal("fetch", vi.fn<typeof globalThis.fetch>(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (url.includes("/assistant/memory/dreams")) return json({ runs: [] });
      if (url.includes("/assistant/directions/notes")) return json({ directions: [] });
      if (url.includes("/assistant/memory?view=cards")) {
        memoryCall += 1;
        if (failNextMemoryLoad) return json({ error: "memory refresh boom" }, 500);
        return json({
          files: [{
            name: "note.md",
            content: "",
            card: { title: "Work note", category: "project", body: serverBody, revision: serverRevision, edit_metadata: true },
          }],
        });
      }
      if (url.includes("/assistant/memory/note.md") && method === "PATCH") {
        // Simulate a 409 conflict while the server now has rev-2.
        serverBody = "**Refreshed body from server**";
        serverRevision = "rev-2";
        return json({ error: "revision conflict" }, 409);
      }
      if (url.endsWith("/assistant")) {
        return json({ manager: "assistant", notes: "" });
      }
      return json({});
    }));

    await act(async () => root.render(<MemoryPage manager="assistant" onOpenPermissions={() => {}} />));
    await flush();

    // Open the memory dialog, edit, hit 409 (which triggers loadMemory -> rev-2), then cancel to inspect fresh entry.
    const rowBtn = [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes("Work note"))!;
    await act(async () => rowBtn.click());
    await flush();

    const dialogBtn = (label: string) =>
      [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find((b) => b.textContent?.trim() === label)!;
    await act(async () => dialogBtn("Edit").click());
    const textarea = document.querySelector<HTMLTextAreaElement>('[role="dialog"] textarea')!;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!;
      setter.call(textarea, "My conflicting edit");
      textarea.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => dialogBtn("Save").click());
    await flush();
    expect(memoryCall).toBe(2);

    await act(async () => dialogBtn("Cancel").click());
    await flush();
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain("**Refreshed body from server**");

    // Next refresh fails while cached entries remain: error must be surfaced with Retry, and Retry clears it.
    failNextMemoryLoad = true;
    await act(async () => dialogBtn("Edit").click());
    const ta2 = document.querySelector<HTMLTextAreaElement>('[role="dialog"] textarea')!;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!;
      setter.call(ta2, "Another edit");
      ta2.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => dialogBtn("Save").click());
    await flush();
    // Close dialog to inspect memory card group error banner.
    const closeBtn = document.querySelector<HTMLButtonElement>('[role="dialog"] button[aria-label="Close"]') ?? dialogBtn("Cancel");
    await act(async () => closeBtn.click());
    await flush();

    expect(host.textContent).toContain("memory refresh boom");
    expect(host.textContent).toContain("Work note");

    failNextMemoryLoad = false;
    const retryBtn = [...host.querySelectorAll<HTMLButtonElement>('[data-settings-group="memory-files"] button')].find((b) => b.textContent?.includes("Retry"))!;
    await act(async () => retryBtn.click());
    await flush();
    expect(host.textContent).not.toContain("memory refresh boom");
  });

  it("wires MemoryQualityControls with MemoryDreams so enabling style gate refreshes proposal evidence immediately", async () => {
    let qualitySettings = {
      quality_report: false,
      task_outcome_evidence: false,
      preference_source_evidence: false,
      weighted_lexical_ranking: false,
      unique_project_alias: false,
      repeat_memory_cooldown: false,
      style_regression_gate: false,
      budget_fairness: false,
    };
    let proposalFetches = 0;

    vi.stubGlobal("fetch", vi.fn<typeof globalThis.fetch>(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (url.endsWith("/assistant/memory/settings") && method === "GET") {
        return json(qualitySettings);
      }
      if (url.endsWith("/assistant/memory/settings") && method === "PUT") {
        qualitySettings = JSON.parse(String(init?.body ?? "{}")) as typeof qualitySettings;
        return json(qualitySettings);
      }
      if (url.endsWith("/assistant/memory/dreams/proposals")) {
        proposalFetches += 1;
        return json({
          proposals: [
            {
              id: "prop-style-live",
              scope: "entity_style",
              status: "pending",
              entity_key: "chats:team",
              entity_label: "Weekly Sync",
              entity_kind: "chats",
              lang: "en",
              after: "Short updates",
              pairs: [{ before: "Hello everyone, quick note.", after: "Quick note." }],
              summary: "1 tone example",
              created_at: "2026-12-15T10:00:00Z",
              ...(qualitySettings.style_regression_gate
                ? {
                    regression: {
                      status: "missing",
                      pass: 0,
                      fail: 0,
                      unverified: 0,
                      executable: 0,
                      hard_block: 0,
                      required_executable: 20,
                    },
                  }
                : {}),
            },
          ],
          regression_count: 4,
          ...(qualitySettings.preference_source_evidence
            ? { preference_evidence: { status: "verified", source_message_count: 3 } }
            : {}),
        });
      }
      if (url.endsWith("/assistant/memory/dreams")) {
        return json({ current: { state: "waiting" }, history: [] });
      }
      if (url.includes("/assistant/directions/notes")) return json({ directions: [] });
      if (url.includes("/assistant/memory?view=cards")) return json({ files: [] });
      if (url.endsWith("/assistant")) {
        return json({
          manager: "assistant",
          notes: "",
          memory_dreaming: true,
          memory_extension_standing_bytes: 4096,
          task_lessons: false,
        });
      }
      return json({});
    }));

    await act(async () => root.render(<MemoryPage manager="assistant" onOpenPermissions={() => {}} />));
    await flush(15);

    expect(proposalFetches).toBe(1);
    expect(host.querySelector('[data-testid="memory-dream-proposal-regression"]')).toBeNull();
    expectMemoryGroupOpen("memory-dreaming", true);
    await expandMemoryGroup("memory-quality");

    // Turning on style_regression_gate triggers an immediate MemoryDreams refresh showing the gate status.
    const gateSwitch = host.querySelector<HTMLButtonElement>(
      '[data-settings-row="memory-quality-style-regression-gate"] [role="switch"]',
    )!;
    await act(async () => gateSwitch.click());
    await flush(15);

    expect(proposalFetches).toBe(2);
    expect(host.querySelector('[data-testid="memory-dream-proposal-regression"]')?.textContent).toContain(
      "Replay check needed",
    );
  });

  it("keeps everyday Memory groups direct, folds both expert groups, and supports manual round trips", async () => {
    installMemoryFoldFetch();
    await renderMemory();

    for (const anchor of ["knows", "memory-files", "direction-notes"]) {
      const group = memoryGroup(anchor);
      expect(group.querySelector('[data-group-title] button[aria-expanded]'), anchor).toBeNull();
      expect(group.querySelector(".rounded-card")!.closest("[inert]"), anchor).toBeNull();
    }
    expectMemoryGroupOpen("memory-dreaming", false);
    expectMemoryGroupOpen("memory-quality", false);

    await expandMemoryGroup("memory-dreaming");
    expect(memoryGroup("memory-dreaming").querySelector('[data-settings-row="standing-memory"]')!.closest("[inert]")).toBeNull();
    await foldMemoryGroup("memory-dreaming");

    await expandMemoryGroup("memory-quality");
    const quality = memoryGroup("memory-quality");
    expect(quality.querySelectorAll("button[aria-expanded]")).toHaveLength(1);
    expect(quality.querySelector('[data-settings-row="memory-quality-quality-report"]')!.closest("[inert]")).toBeNull();
    await foldMemoryGroup("memory-quality");
  });

  it.each([
    "memory-dreaming",
    "memory-dreaming-switch",
    "standing-memory",
    "task-lessons",
    "memory-quality",
    "memory-quality-repeat-memory-cooldown",
    "memory-quality-quality-report",
  ])("reveals the complete expert group for a direct #%s link", async (anchor) => {
    installMemoryFoldFetch();
    await renderMemory(`/settings?tab=memory#${anchor}`);

    const groupAnchor = anchor.startsWith("memory-quality") ? "memory-quality" : "memory-dreaming";
    expectMemoryGroupOpen(groupAnchor, true);
    const target = anchor === groupAnchor
      ? memoryGroup(groupAnchor).querySelector(".rounded-card")
      : memoryGroup(groupAnchor).querySelector(`[data-settings-row="${anchor}"]`);
    expect(target, anchor).not.toBeNull();
    expect(target!.closest("[inert]"), anchor).toBeNull();
    expect(memoryGroup(groupAnchor).querySelectorAll("button[aria-expanded]")).toHaveLength(1);
  });

  it("reveals a new running edge and keeps a manual fold through unrelated refreshes", async () => {
    const state = installMemoryFoldFetch();
    await renderMemory();
    expectMemoryGroupOpen("memory-dreaming", false);

    state.dreamState = "running";
    await act(async () => window.dispatchEvent(new Event("focus")));
    await flush();
    expectMemoryGroupOpen("memory-dreaming", true);

    await foldMemoryGroup("memory-dreaming");
    await act(async () => window.dispatchEvent(new Event("focus")));
    await flush();
    expectMemoryGroupOpen("memory-dreaming", false);

    state.dreamState = "waiting";
    await act(async () => window.dispatchEvent(new Event("focus")));
    await flush();
    state.dreamState = "running";
    await act(async () => window.dispatchEvent(new Event("focus")));
    await flush();
    expectMemoryGroupOpen("memory-dreaming", true);
  });

  it("reveals pending proposal feedback without nested history or source folds", async () => {
    const state = installMemoryFoldFetch();
    state.history = [{
      id: "run-earlier",
      kind: "communication_style",
      state: "failed",
      started_at: "2026-12-14T10:00:00Z",
      reason: "memory",
    }];
    state.proposals = [{
      id: "prop-fold",
      scope: "entity_style",
      status: "pending",
      entity_key: "chats:team",
      entity_label: "Weekly Sync",
      entity_kind: "chats",
      lang: "en",
      after: "Short updates",
      pairs: [],
      summary: "1 tone example",
      created_at: "2026-12-15T10:00:00Z",
      sources: [{ href: "/persona/chat?machine=computer&manager=assistant", kind: "message", label: "Source thread" }],
    }];
    await renderMemory();

    expectMemoryGroupOpen("memory-dreaming", true);
    const group = memoryGroup("memory-dreaming");
    expect(group.querySelectorAll("button[aria-expanded]")).toHaveLength(1);
    expect(group.textContent).toContain("Source thread");
    expect(group.textContent).toContain("Failed");
    expect(group.querySelector("a")?.textContent).toBe("Source thread");

    await foldMemoryGroup("memory-dreaming");
    await act(async () => window.dispatchEvent(new Event("focus")));
    await flush();
    expectMemoryGroupOpen("memory-dreaming", false);
  });

  it("reveals a MemoryDreams load error and respects a later manual fold", async () => {
    const state = installMemoryFoldFetch();
    state.dreamError = true;
    await renderMemory();

    expectMemoryGroupOpen("memory-dreaming", true);
    expect(memoryGroup("memory-dreaming").querySelector('[role="alert"]')).not.toBeNull();
    await foldMemoryGroup("memory-dreaming");
    await act(async () => root.render(<MemoryPage manager="assistant" onOpenPermissions={() => {}} />));
    await flush();
    expectMemoryGroupOpen("memory-dreaming", false);
  });

  it("reveals a curation save failure after a manual fold during the write", async () => {
    installMemoryFoldFetch();
    const baseFetch = vi.mocked(fetch);
    let releasePut!: (response: Response) => void;
    vi.stubGlobal("fetch", vi.fn<typeof globalThis.fetch>(async (input, init) => {
      if (String(input).endsWith("/assistant") && init?.method === "PUT") {
        const body = JSON.parse(String(init.body ?? "{}")) as Record<string, unknown>;
        if ("memory_dreaming" in body) return new Promise<Response>((resolve) => { releasePut = resolve; });
      }
      return baseFetch(input, init);
    }));
    await renderMemory();
    await expandMemoryGroup("memory-dreaming");

    const control = memoryGroup("memory-dreaming").querySelector<HTMLButtonElement>(
      '[data-settings-row="memory-dreaming-switch"] [role="switch"]',
    )!;
    await act(async () => control.click());
    expect(control.disabled).toBe(true);
    await foldMemoryGroup("memory-dreaming");
    await act(async () => releasePut(json({ error: "curation save failed" }, 503)));
    await flush();
    expectMemoryGroupOpen("memory-dreaming", true);

    await foldMemoryGroup("memory-dreaming");
    await act(async () => root.render(<MemoryPage manager="assistant" onOpenPermissions={() => {}} />));
    await flush();
    expectMemoryGroupOpen("memory-dreaming", false);
  });

  it.each([
    { activity: "a running dream", field: "memory_dreaming", row: "memory-dreaming-switch" },
    { activity: "a running dream", field: "memory_extension_standing_bytes", row: "standing-memory" },
    { activity: "a running dream", field: "task_lessons", row: "task-lessons" },
    { activity: "pending proposals", field: "memory_dreaming", row: "memory-dreaming-switch" },
  ] as const)("reveals repeated $field save failures after manual folds during $activity", async ({ activity, field, row }) => {
    const state = installMemoryFoldFetch();
    if (activity === "a running dream") {
      state.dreamState = "running";
    } else {
      state.proposals = [{
        id: "prop-save-reveal",
        scope: "entity_style",
        status: "pending",
        entity_key: "chats:team",
        entity_label: "Weekly Sync",
        entity_kind: "chats",
        lang: "en",
        after: "Short updates",
        pairs: [],
        summary: "1 tone example",
        created_at: "2026-12-15T10:00:00Z",
      }];
    }
    const writes: Array<{ body: Record<string, unknown>; resolve: (response: Response) => void }> = [];
    const baseFetch = vi.mocked(fetch);
    vi.stubGlobal("fetch", vi.fn<typeof globalThis.fetch>(async (input, init) => {
      if (String(input).endsWith("/assistant") && init?.method === "PUT") {
        const body = JSON.parse(String(init.body ?? "{}")) as Record<string, unknown>;
        return new Promise<Response>((resolve) => writes.push({ body, resolve }));
      }
      return baseFetch(input, init);
    }));
    await renderMemory();
    expectMemoryGroupOpen("memory-dreaming", true);

    for (let attempt = 0; attempt < 2; attempt++) {
      await expandMemoryGroup("memory-dreaming");
      const control = memoryGroup("memory-dreaming").querySelector<HTMLElement>(`[data-settings-row="${row}"]`);
      if (field === "memory_extension_standing_bytes") {
        const select = control!.querySelector<HTMLSelectElement>("select")!;
        await act(async () => {
          select.value = "8192";
          select.dispatchEvent(new Event("change", { bubbles: true }));
        });
      } else {
        await act(async () => control!.querySelector<HTMLButtonElement>('[role="switch"]')!.click());
      }
      expect(writes).toHaveLength(1);

      await foldMemoryGroup("memory-dreaming");
      const write = writes.shift()!;
      expect(write.body).toEqual({ [field]: field === "memory_extension_standing_bytes" ? 8192 : true });
      await act(async () => write.resolve(json({ error: "curation save failed" }, 503)));
      await flush();
      expectMemoryGroupOpen("memory-dreaming", true);
      const rolledBack = memoryGroup("memory-dreaming").querySelector<HTMLElement>(`[data-settings-row="${row}"]`)!;
      expect(rolledBack.closest("[inert]")).toBeNull();
      if (field === "memory_extension_standing_bytes") {
        expect(rolledBack.querySelector<HTMLSelectElement>("select")!.value).toBe("4096");
      } else {
        expect(rolledBack.querySelector('[role="switch"]')!.getAttribute("aria-checked")).toBe("false");
      }

      await foldMemoryGroup("memory-dreaming");
      await act(async () => window.dispatchEvent(new Event("focus")));
      await flush();
      expectMemoryGroupOpen("memory-dreaming", false);
    }
  }, 20_000);
});
