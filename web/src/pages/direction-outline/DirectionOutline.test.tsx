// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n } from "../../i18n";
import { DOUBLE_PRESS_MS } from "../../lib/click-intent";
import { parseOutlineAnswer, type OutlineAnswer, type OutlineClient, type OutlineQuery } from "../../lib/overview-outline";
import { DirectionOutline, OUTLINE_UNDO_MS, type DirectionOutlineProps } from "./DirectionOutline";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const NOW = new Date(2026, 11, 22, 15, 0);

function leaf(id: string, extra: Record<string, unknown> = {}) {
  return { id, direction_id: "d1", kind: "question", source_kind: "chat", title: `Item ${id}`, status: "concluded", revision: 1, read: false,
    updated_at: new Date(2026, 11, 22, 9, 5).toISOString(), source_conversation_id: "c1", source_message_anchor: `segment:${id}`, ...extra };
}

function answer(nodes: unknown[], extra: Record<string, unknown> = {}): OutlineAnswer {
  return parseOutlineAnswer({ group_by: "direction", view: "all", today: "2026-12-22",
    sections: [{ key: "d1", label: "Direction one", nodes: [{ id: "g1", kind: "group", title: "Group one", children: nodes }] }],
    counts: { all: nodes.length, unread: 1, read: 1, active_blocked: 1, cleared: 0 }, ...extra });
}

function fakeClient(first: OutlineAnswer) {
  const calls: string[] = [];
  const queries: OutlineQuery[] = [];
  let current = first;
  const client: OutlineClient = {
    list: vi.fn(async (q: OutlineQuery) => { queries.push(q); return current; }),
    add: vi.fn(),
    edit: vi.fn(async (id: string, e) => { calls.push(`edit ${id} ${e.title}`); return {} as never; }),
    ack: vi.fn(async (id: string, on: boolean) => { calls.push(`${on ? "ack" : "unack"} ${id}`); return {} as never; }),
    clear: vi.fn(async (id: string) => { calls.push(`clear ${id}`); return 1; }),
    restore: vi.fn(async (id: string) => { calls.push(`restore ${id}`); return 1; }),
    clearRead: vi.fn(async (d?: string) => { calls.push(`clear-read ${d ?? "*"}`); return 1; }),
    prompt: vi.fn(async () => ({ scope: "global", customInstructions: "", requireExplicitSubject: true, inherited: true, inheritedFrom: "default", updatedAt: null, effectivePrompt: "P" })),
    putPrompt: vi.fn(),
    resetPrompt: vi.fn(),
  } as unknown as OutlineClient;
  return { client, calls, queries, set: (a: OutlineAnswer) => { current = a; } };
}

let root: Root;
let host: HTMLDivElement;

beforeAll(async () => {
  await initI18n("en");
});
beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.useRealTimers();
});

async function render(props: Partial<DirectionOutlineProps> & { client: OutlineClient }) {
  await act(async () => {
    root.render(<DirectionOutline place="overview" onOpen={() => {}} now={() => NOW} {...props} />);
  });
}

const q = <T extends Element = HTMLElement>(sel: string) => host.querySelector<T & HTMLElement>(sel);
const press = async (el: Element | null) => act(async () => { (el as HTMLElement).click(); });
const wait = async (ms: number) => act(async () => { vi.advanceTimersByTime(ms); });

describe("DirectionOutline", () => {
  it("draws five tabs with counts, source icons, status marks and stamps", async () => {
    const f = fakeClient(answer([leaf("a"), leaf("b", { source_kind: "task", status: "interrupted" }), leaf("c", { read: true, status: "blocked" })]));
    await render({ client: f.client });
    const tabs = [...host.querySelectorAll('[role="tab"]')].map((t) => t.textContent);
    expect(tabs).toEqual(["All3", "Unread1", "Read1", "Active / blocked1", "Cleared"]);
    expect(q('[data-outline-node="a"] [data-outline-source]')?.dataset.outlineSource).toBe("chat");
    expect(q('[data-outline-node="b"] [data-outline-source]')?.dataset.outlineSource).toBe("task");
    expect(q('[data-outline-node="b"] [data-outline-status]')?.dataset.outlineStatus).toBe("interrupted");
    expect(q('[data-outline-node="c"] [data-outline-status]')?.dataset.outlineStatus).toBe("blocked");
    expect(q('[data-outline-node="a"]')?.textContent).toContain("09:05");
    expect(q('[data-outline-node="c"]')?.className).toContain("opacity-55");
    expect(q('[data-outline-node="c"] [data-outline-check]')?.dataset.outlineCheck).toBe("read");
    expect(f.queries[0]).toEqual({ direction: undefined, groupBy: "direction", view: "all" });
  });

  it("asks the manager for the tab picked", async () => {
    const f = fakeClient(answer([leaf("a")]));
    await render({ client: f.client });
    await press(host.querySelectorAll('[role="tab"]')[4]);
    expect(f.queries.at(-1)?.view).toBe("cleared");
  });

  it("marks read on one press of ✓ only after the double-press window, and unread again", async () => {
    const f = fakeClient(answer([leaf("a")]));
    await render({ client: f.client });
    await press(q('[data-outline-node="a"] [data-outline-check]'));
    expect(f.calls).toEqual([]);
    f.set(answer([leaf("a", { read: true })]));
    await wait(DOUBLE_PRESS_MS);
    expect(f.calls).toEqual(["ack a"]);
    expect(q('[data-outline-node="a"] [data-outline-check]')?.dataset.outlineCheck).toBe("read");
    expect(q('[data-outline-node="a"]')?.className).toContain("opacity-55");
    await press(q('[data-outline-node="a"] [data-outline-check]'));
    await wait(DOUBLE_PRESS_MS);
    expect(f.calls.at(-1)).toBe("unack a");
  });

  it("reads and clears on a double press, shows Undo in place, and Undo puts it back unread", async () => {
    const f = fakeClient(answer([leaf("a"), leaf("b")]));
    await render({ client: f.client });
    const check = q('[data-outline-node="a"] [data-outline-check]');
    await press(check);
    await press(check);
    expect(f.calls).toEqual(["ack a", "clear a"]);
    expect(q('[data-outline-undo="a"]')).not.toBeNull();
    await press(q('[data-outline-undo="a"] button'));
    expect(f.calls).toEqual(["ack a", "clear a", "restore a", "unack a"]);
    expect(q('[data-outline-undo="a"]')).toBeNull();
  });

  it("clears one row with ×, and the Undo goes after five seconds", async () => {
    const f = fakeClient(answer([leaf("a")]));
    await render({ client: f.client });
    const before = f.queries.length;
    await press(q('[data-outline-node="a"] [aria-label="Clear"]'));
    expect(f.calls).toEqual(["clear a"]);
    expect(q('[data-outline-undo="a"]')).not.toBeNull();
    await wait(OUTLINE_UNDO_MS);
    expect(q('[data-outline-undo="a"]')).toBeNull();
    expect(f.queries.length).toBeGreaterThan(before);
  });

  it("opens the source conversation at its anchor on one press of the row, and edits on two", async () => {
    const f = fakeClient(answer([leaf("a")]));
    const onOpen = vi.fn();
    await render({ client: f.client, onOpen });
    await press(q('[data-outline-node="a"] [data-outline-open]'));
    await wait(DOUBLE_PRESS_MS);
    expect(onOpen).toHaveBeenCalledWith(expect.objectContaining({ conversation: "c1", at: "segment:a" }));
    onOpen.mockClear();
    const body = q('[data-outline-node="a"] [data-outline-open]');
    await press(body);
    await press(body);
    expect(onOpen).not.toHaveBeenCalled();
    const input = q<HTMLInputElement>('[data-outline-node="a"] input');
    expect(input?.value).toBe("Item a");
    await act(async () => {
      const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
      set.call(input, "Renamed");
      input!.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => { input!.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true })); });
    expect(f.calls).toEqual(["edit a Renamed"]);
  });

  it("restores a cleared row with ↩ and clears every read item", async () => {
    const f = fakeClient(answer([leaf("a", { cleared_at: "2026-12-22T01:00:00Z" })]));
    await render({ client: f.client });
    await press(q('[data-outline-node="a"] [aria-label="Put back in the outline"]'));
    expect(f.calls).toEqual(["restore a"]);
    await press([...host.querySelectorAll("button")].find((b) => b.textContent === "Clear all read")!);
    expect(f.calls.at(-1)).toBe("clear-read *");
  });

  it("opens a direction's details from its header and switches to the daily feed", async () => {
    const f = fakeClient(answer([leaf("a")]));
    const onOpenDirection = vi.fn();
    await render({ client: f.client, onOpenDirection });
    await press([...host.querySelectorAll("button")].find((b) => b.textContent === "Direction one")!);
    expect(onOpenDirection).toHaveBeenCalledWith("d1");
    await press([...host.querySelectorAll("button")].find((b) => b.textContent === "By day")!);
    expect(f.queries.at(-1)?.groupBy).toBe("day");
  });

  it("reads one direction as a daily feed on its detail page", async () => {
    const f = fakeClient(parseOutlineAnswer({ group_by: "day", direction_id: "d1", sections: [{ key: "today", nodes: [leaf("a")] }, { key: "yesterday", nodes: [] }, { key: "earlier", nodes: [] }] }));
    await render({ client: f.client, place: "direction-detail", direction: "d1" });
    expect(f.queries[0]).toEqual({ direction: "d1", groupBy: "day", view: "all" });
    const heads = [...host.querySelectorAll("[data-outline-section]")].map((s) => s.firstElementChild?.textContent);
    expect(heads).toEqual(["Today", "Yesterday", "Earlier"]);
  });

  it("widens the main conversation's outline to every direction with Show all, and back", async () => {
    const f = fakeClient(answer([leaf("a")]));
    const onClose = vi.fn();
    await render({ client: f.client, place: "main-chat", direction: "", onClose });
    expect(f.queries[0]).toEqual({ direction: "", groupBy: "day", view: "all" });
    await press([...host.querySelectorAll("button")].find((b) => b.textContent === "Show all")!);
    expect(f.queries.at(-1)).toEqual({ direction: undefined, groupBy: "direction", view: "all" });
    await press([...host.querySelectorAll("button")].find((b) => b.textContent === "This conversation only")!);
    expect(f.queries.at(-1)?.direction).toBe("");
    await press(q('[aria-label="Close outline"]'));
    expect(onClose).toHaveBeenCalled();
  });
});
