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
    const tabs = [...host.querySelectorAll('[role="radio"]')].map((t) => t.textContent);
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
    await press(host.querySelectorAll('[role="radio"]')[4]);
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

  it("picks a view in a radio group, not tabs, one keyboard stop with the counts", async () => {
    const f = fakeClient(answer([leaf("a")]));
    await render({ client: f.client });
    expect(host.querySelector('[role="tablist"], [role="tab"]')).toBeNull();
    const group = q('[role="radiogroup"]');
    expect(group?.getAttribute("aria-label")).toBe("Outline views");
    const radios = [...host.querySelectorAll<HTMLElement>('[role="radio"]')];
    expect(radios.map((r) => r.getAttribute("aria-checked"))).toEqual(["true", "false", "false", "false", "false"]);
    expect(radios.map((r) => r.tabIndex)).toEqual([0, -1, -1, -1, -1]);
    await act(async () => { radios[0]!.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true })); });
    expect(f.queries.at(-1)?.view).toBe("unread");
    expect(q('[data-outline-view="unread"]')?.getAttribute("aria-checked")).toBe("true");
  });

  it("gives every row-end icon button a 44 × 44 touch target", async () => {
    const f = fakeClient(answer([leaf("a"), leaf("b", { cleared_at: "2026-12-22T01:00:00Z" })]));
    await render({ client: f.client });
    for (const label of ["Mark read (press twice to clear)", "Rename", "Clear"]) {
      expect(q(`[data-outline-node="a"] [aria-label="${label}"]`)?.className).toContain("touch-hit");
    }
    expect(q('[data-outline-node="b"] [aria-label="Put back in the outline"]')?.className).toContain("touch-hit");
    await press(q('[data-outline-node="a"] [data-outline-check]'));
    await wait(DOUBLE_PRESS_MS);
    expect(q('[data-outline-node="a"] [data-outline-check]')?.className).toContain("touch-hit");
  });

  it("renames a group from a keyboard-reachable ✎", async () => {
    const f = fakeClient(answer([leaf("a")]));
    await render({ client: f.client });
    const pencil = q<HTMLButtonElement>('[data-outline-group] [data-outline-group-rename]');
    expect(pencil?.tagName).toBe("BUTTON");
    expect(pencil?.getAttribute("aria-label")).toBe("Rename group “Group one”");
    expect(pencil?.className).toContain("focus-visible:opacity-100");
    await press(pencil);
    const input = q<HTMLInputElement>("[data-outline-group] input");
    expect(input?.value).toBe("Group one");
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, "Renamed group");
      input!.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => { input!.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true })); });
    expect(f.calls).toEqual(["edit g1 Renamed group"]);
  });

  it("drops a pending Undo's reload when the view changes, so the old query never draws over the new one", async () => {
    const f = fakeClient(answer([leaf("a")]));
    await render({ client: f.client });
    await press(q('[data-outline-node="a"] [aria-label="Clear"]'));
    expect(q('[data-outline-undo="a"]')).not.toBeNull();
    await press(q('[data-outline-view="read"]'));
    expect(q('[data-outline-undo="a"]')).toBeNull();
    const reads = f.queries.length;
    await wait(OUTLINE_UNDO_MS);
    expect(f.queries.length).toBe(reads);
    expect(f.queries.at(-1)?.view).toBe("read");
  });

  it("reads with the query on screen when an Undo ends after the grouping changed", async () => {
    const f = fakeClient(answer([leaf("a")]));
    await render({ client: f.client });
    await press(q('[data-outline-node="a"] [aria-label="Clear"]'));
    await press([...host.querySelectorAll("button")].find((b) => b.textContent === "By day")!);
    await wait(OUTLINE_UNDO_MS);
    expect(f.queries.every((x, i) => i === 0 || x.groupBy === "day")).toBe(true);
  });

  it("puts the read mark back and reads again when the manager refuses it", async () => {
    const f = fakeClient(answer([leaf("a")]));
    let fail!: (e: Error) => void;
    f.client.ack = vi.fn(() => new Promise<never>((_, reject) => { fail = reject; }));
    await render({ client: f.client });
    await press(q('[data-outline-node="a"] [data-outline-check]'));
    await wait(DOUBLE_PRESS_MS);
    expect(q('[data-outline-node="a"] [data-outline-check]')?.dataset.outlineCheck).toBe("read");
    const reads = f.queries.length;
    await act(async () => { fail(new Error("refused")); });
    expect(q('[data-outline-node="a"] [data-outline-check]')?.dataset.outlineCheck).toBe("unread");
    expect(f.queries.length).toBe(reads + 1);
    expect(q('[role="alert"]')?.textContent).toBe("Couldn't save that change. The outline shows what was saved.");
  });

  it("puts the old title back and reads again when a rename is refused", async () => {
    const f = fakeClient(answer([leaf("a")]));
    f.client.edit = vi.fn(async () => { throw new Error("refused"); });
    await render({ client: f.client });
    await press(q('[data-outline-node="a"] [aria-label="Rename"]'));
    const input = q<HTMLInputElement>('[data-outline-node="a"] input');
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, "Renamed");
      input!.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const reads = f.queries.length;
    await act(async () => { input!.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true })); });
    expect(q('[data-outline-node="a"] [data-outline-open]')?.textContent).toBe("Item a");
    expect(f.queries.length).toBe(reads + 1);
    expect(q('[role="alert"]')).not.toBeNull();
  });

  it("restores only after a slow clear has landed, so Undo is never cleared again", async () => {
    const f = fakeClient(answer([leaf("a")]));
    let landed!: () => void;
    f.client.clear = vi.fn((id: string) => new Promise<number>((resolve) => { landed = () => { f.calls.push(`clear ${id}`); resolve(1); }; }));
    await render({ client: f.client });
    const check = q('[data-outline-node="a"] [data-outline-check]');
    await press(check);
    await press(check);
    await press(q('[data-outline-undo="a"] button'));
    expect(f.calls).toEqual(["ack a"]);
    await act(async () => { landed(); });
    expect(f.calls).toEqual(["ack a", "clear a", "restore a", "unack a"]);
  });

  it("names its manager on every read and change", async () => {
    const f = fakeClient(answer([leaf("a")]));
    await render({ client: f.client, manager: "m2" });
    expect(f.client.list).toHaveBeenLastCalledWith(expect.anything(), "m2");
    await press(q('[data-outline-node="a"] [aria-label="Clear"]'));
    expect(f.client.clear).toHaveBeenLastCalledWith("a", "m2");
    await press([...host.querySelectorAll("button")].find((b) => b.textContent === "Clear all read")!);
    expect(f.client.clearRead).toHaveBeenLastCalledWith(undefined, "m2");
    const reads = f.queries.length;
    await render({ client: f.client, manager: "m3" });
    expect(f.queries.length).toBe(reads + 1);
    expect(f.client.list).toHaveBeenLastCalledWith(expect.anything(), "m3");
  });
});
