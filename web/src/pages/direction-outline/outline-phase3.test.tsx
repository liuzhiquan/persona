// @vitest-environment jsdom
// Phase 3 of the outline (#38708): dragging rows by their ⋮⋮ handle, the arrow keys, "+ New outline", new and merged
// groups, editing titles at every level, and the change fences of the review follow-ups.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n } from "../../i18n";
import { ApiError } from "../../lib/api";
import { DOUBLE_PRESS_MS } from "../../lib/click-intent";
import { parseOutlineAnswer, parseOutlineNode, type OutlineAnswer, type OutlineClient, type OutlineNodeEdit, type OutlineQuery } from "../../lib/overview-outline";
import { DirectionOutline, type DirectionOutlineProps } from "./DirectionOutline";
import { OUTLINE_SORT_STEP } from "./outline-move";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const NOW = new Date(2026, 11, 22, 15, 0);

const leaf = (id: string, sort: number, extra: Record<string, unknown> = {}) => ({ id, direction_id: "d1", kind: "question", source_kind: "chat", title: `Item ${id}`,
  status: "concluded", sort_order: sort, revision: 1, source_conversation_id: "c1", source_message_anchor: `segment:${id}`, ...extra });

/** d1: g1 (a, b, c), g2 (d). */
function answer(extra: Record<string, unknown> = {}): OutlineAnswer {
  return parseOutlineAnswer({ group_by: "direction", view: "all", today: "2026-12-22",
    sections: [{ key: "d1", label: "Direction one", nodes: [
      { id: "g1", direction_id: "d1", kind: "group", title: "Group one", sort_order: 0, children: [leaf("a", 0), leaf("b", 1), leaf("c", 2)] },
      { id: "g2", direction_id: "d1", kind: "group", title: "Group two", sort_order: 1, children: [leaf("d", 0)] },
    ] }],
    counts: { all: 4, unread: 4, read: 0, active_blocked: 0, cleared: 0 }, ...extra });
}

function fakeClient(first: OutlineAnswer = answer()) {
  const calls: string[] = [];
  const edits: { id: string; edit: OutlineNodeEdit; manager?: string }[] = [];
  const queries: OutlineQuery[] = [];
  let current = first;
  const client = {
    list: vi.fn(async (q: OutlineQuery) => { queries.push(q); return current; }),
    add: vi.fn(async (input: { kind?: string; title: string; directionId: string }) => {
      calls.push(`add ${input.kind} ${input.title}`);
      return parseOutlineNode({ id: "new-g", direction_id: input.directionId, kind: input.kind, title: input.title });
    }),
    edit: vi.fn(async (id: string, edit: OutlineNodeEdit, manager?: string) => { edits.push({ id, edit, manager }); calls.push(`edit ${id}`); return {} as never; }),
    ack: vi.fn(async (id: string, on: boolean) => { calls.push(`${on ? "ack" : "unack"} ${id}`); return {} as never; }),
    clear: vi.fn(async (id: string) => { calls.push(`clear ${id}`); return 1; }),
    restore: vi.fn(async (id: string) => { calls.push(`restore ${id}`); return 1; }),
    clearRead: vi.fn(async () => 1),
    prompt: vi.fn(async (scope: string) => ({ scope, customInstructions: "", requireExplicitSubject: true, inherited: true, inheritedFrom: "default", updatedAt: null, effectivePrompt: "" })),
    putPrompt: vi.fn(),
    resetPrompt: vi.fn(),
  } as unknown as OutlineClient & { list: ReturnType<typeof vi.fn>; add: ReturnType<typeof vi.fn>; edit: ReturnType<typeof vi.fn>; clear: ReturnType<typeof vi.fn> };
  return { client, calls, edits, queries, set: (a: OutlineAnswer) => { current = a; } };
}

let root: Root;
let host: HTMLDivElement;
let under: Element | null = null;
const boxes = new Map<Element, { top: number; height: number }>();

beforeAll(async () => {
  await initI18n("en");
});
beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  under = null;
  boxes.clear();
  // jsdom lays nothing out: the test says what is under the pointer and where each row is
  document.elementFromPoint = () => under;
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
    const b = boxes.get(this) ?? { top: 0, height: 20 };
    return { top: b.top, height: b.height, bottom: b.top + b.height, left: 0, right: 200, width: 200, x: 0, y: b.top, toJSON: () => ({}) } as DOMRect;
  });
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

async function render(props: Partial<DirectionOutlineProps> & { client: OutlineClient }) {
  await act(async () => {
    root.render(<DirectionOutline place="overview" onOpen={props.onOpen ?? (() => {})} now={() => NOW} {...props} />);
  });
}

const q = <T extends Element = HTMLElement>(sel: string) => host.querySelector<T & HTMLElement>(sel);
const press = async (el: Element | null) => act(async () => { (el as HTMLElement).click(); });
const handle = (id: string) => q(`[data-outline-handle="${id}"]`)!;
const rowOf = (id: string) => q(`[data-outline-drop-id="${id}"]`)!;
const leavesOf = (group: string) => [...host.querySelectorAll(`[data-outline-drop-id="${group}"] + div [data-outline-node]`)].map((r) => r.getAttribute("data-outline-node"));

function pointer(type: string, target: EventTarget, x: number, y: number) {
  const e = new MouseEvent(type, { bubbles: true, cancelable: true, clientX: x, clientY: y, button: 0 });
  Object.defineProperty(e, "pointerId", { value: 1 });
  target.dispatchEvent(e);
}
const down = async (id: string, x = 0, y = 0) => act(async () => { pointer("pointerdown", handle(id), x, y); });
/** Moves the pointer over el (y inside its box: 0 its top, 1 its bottom). */
const over = async (el: Element | null, share = 0.25) => act(async () => {
  under = el;
  const box = el ? (boxes.get(el) ?? { top: 0, height: 20 }) : { top: 0, height: 20 };
  pointer("pointermove", window, 50, box.top + share * box.height);
});
const up = async () => act(async () => { pointer("pointerup", window, 50, 0); });
const typeInto = async (el: HTMLInputElement, value: string) => act(async () => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, value);
  el.dispatchEvent(new Event("input", { bubbles: true }));
});
const key = async (el: Element, k: string) => act(async () => { el.dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true })); });

describe("dragging by the ⋮⋮ handle", () => {
  it("gives every row and group a handle with a touch target that a touch screen can drag (touch-action: none)", async () => {
    const f = fakeClient();
    await render({ client: f.client });
    for (const id of ["g1", "a", "b", "c", "g2", "d"]) {
      const h = handle(id);
      expect(h.tagName).toBe("BUTTON");
      expect(h.className).toContain("touch-hit");
      expect(h.className).toContain("touch-none");
      expect(h.className).toContain("pointer-coarse:opacity-100");
    }
    expect(handle("a").getAttribute("aria-label")).toBe("Move “Item a”");
  });

  it("does not open the row's conversation when the handle is pressed, and a press that barely moves is no drag", async () => {
    const f = fakeClient();
    const onOpen = vi.fn();
    await render({ client: f.client, onOpen });
    await down("b", 10, 10);
    await act(async () => { under = rowOf("a"); pointer("pointermove", window, 12, 11); });
    expect(q("[data-outline-drag-preview]")).toBeNull();
    await up();
    await press(handle("b"));
    await act(async () => { vi.advanceTimersByTime(DOUBLE_PRESS_MS); });
    expect(onOpen).not.toHaveBeenCalled();
    expect(f.edits).toEqual([]);
  });

  it("follows the pointer with a preview, shows the blue line above or below the row under it, and moves there on release", async () => {
    const f = fakeClient();
    await render({ client: f.client });
    await down("c");
    await over(rowOf("a"), 0.25);
    expect(q("[data-outline-drag-preview]")?.textContent).toBe("Item c");
    expect(q('[data-outline-drop-id="a"] [data-outline-drop-line]')?.dataset.outlineDropLine).toBe("before");
    expect(q('[data-outline-drop-id="a"] [data-outline-drop-line]')?.className).toContain("bg-accent");
    await over(rowOf("a"), 0.75);
    expect(q('[data-outline-drop-id="a"] [data-outline-drop-line]')?.dataset.outlineDropLine).toBe("after");
    await up();
    expect(q("[data-outline-drag-preview]")).toBeNull();
    expect(f.edits.map((e) => [e.id, e.edit])).toEqual([
      ["c", { sortOrder: OUTLINE_SORT_STEP }],
      ["b", { sortOrder: 2 * OUTLINE_SORT_STEP }],
    ]);
    expect(f.queries.length).toBe(2); // read again once the move landed
  });

  it("draws the move at once, before the hub answers", async () => {
    const f = fakeClient();
    let land!: () => void;
    f.client.edit = vi.fn(() => new Promise((resolve) => { land = () => resolve({} as never); })) as never;
    await render({ client: f.client });
    await down("c");
    await over(rowOf("a"), 0.25);
    await up();
    expect(leavesOf("g1")).toEqual(["c", "a", "b"]);
    await act(async () => { land(); });
  });

  it("highlights a group's eyebrow as the target and moves the row into it", async () => {
    const f = fakeClient();
    await render({ client: f.client });
    await down("a");
    await over(rowOf("g2"), 0.5);
    expect(rowOf("g2").dataset.outlineDropInto).toBe("true");
    expect(rowOf("g2").className).toContain("bg-accent/10");
    await up();
    expect(f.edits[0]).toMatchObject({ id: "a", edit: { parentId: "g2", sortOrder: OUTLINE_SORT_STEP } });
  });

  it("splits a row out into a new group from the + New outline zone: the group first, then the move", async () => {
    const f = fakeClient();
    await render({ client: f.client });
    await down("b");
    await over(rowOf("a"));
    const zone = q('[data-outline-drop="new"]');
    expect(zone?.textContent).toContain("New outline");
    await over(zone);
    expect(zone?.className).toContain("bg-accent/10");
    await up();
    expect(f.calls.slice(0, 2)).toEqual(["add group Item b", "edit b"]);
    expect(f.edits[0]).toMatchObject({ id: "b", edit: { parentId: "new-g", sortOrder: 0 } });
  });

  it("takes the new group back and reads again when the split's move is refused", async () => {
    const f = fakeClient();
    f.client.edit = vi.fn(async () => { throw new ApiError(409, "refused", { code: "conflict" }); }) as never;
    await render({ client: f.client });
    await down("b");
    await over(rowOf("a"));
    await over(q('[data-outline-drop="new"]'));
    await up();
    expect(f.calls).toEqual(["add group Item b", "clear new-g"]);
    expect(leavesOf("g1")).toEqual(["a", "b", "c"]);
    expect(q('[role="alert"]')?.textContent).toBe("Couldn't save that change. The outline shows what was saved.");
    expect(f.queries.length).toBe(2);
  });

  it("puts the tree back and reads again when a move is refused", async () => {
    const f = fakeClient();
    f.client.edit = vi.fn(async () => { throw new Error("refused"); }) as never;
    await render({ client: f.client });
    await down("c");
    await over(rowOf("a"), 0.25);
    await up();
    expect(leavesOf("g1")).toEqual(["a", "b", "c"]);
    expect(q('[role="alert"]')).not.toBeNull();
    expect(f.queries.length).toBe(2);
  });

  it("leaves the row where it was on Escape, on a cancelled pointer and where it may not land", async () => {
    const f = fakeClient();
    await render({ client: f.client });
    await down("c");
    await over(rowOf("a"));
    await act(async () => { window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })); });
    expect(q("[data-outline-drag-preview]")).toBeNull();
    await up();
    await down("c");
    await over(rowOf("a"));
    await act(async () => { pointer("pointercancel", window, 0, 0); });
    await up();
    await down("g1");
    await over(rowOf("a")); // a group under one of its own rows
    expect(q("[data-outline-drop-line]")).toBeNull();
    await up();
    expect(f.edits).toEqual([]);
  });

  it("offers no handle in Cleared", async () => {
    const f = fakeClient();
    await render({ client: f.client });
    f.set(answer({ view: "cleared" }));
    await press(q('[data-outline-view="cleared"]'));
    expect(q("[data-outline-handle]")).toBeNull();
  });

  it("says in the daily feed that a row moves within its day", async () => {
    const f = fakeClient(answer({ group_by: "day" }));
    await render({ client: f.client, place: "direction-detail", direction: "d1" });
    await down("c");
    await over(rowOf("a"));
    expect(q("[data-outline-drag-hint]")?.textContent).toContain("moves within its day");
    await up();
    expect(q('[data-outline-handle="g1"]')).toBeNull(); // a group is drawn once a day there: only rows move
  });
});

describe("moving by keyboard", () => {
  it("moves a row one place with the arrow keys on its handle and keeps the focus there", async () => {
    const f = fakeClient();
    await render({ client: f.client });
    handle("b").focus();
    await key(handle("b"), "ArrowUp");
    expect(f.edits[0]).toMatchObject({ id: "b", edit: { sortOrder: -OUTLINE_SORT_STEP } });
    expect(document.activeElement).toBe(handle("b"));
    await key(handle("c"), "ArrowDown"); // already last
    expect(f.edits).toHaveLength(1);
  });
});

describe("new and merged groups", () => {
  it("makes an empty group with a name in the direction shown", async () => {
    const f = fakeClient();
    await render({ client: f.client, place: "direction-detail", direction: "d1" });
    await press(q("[data-outline-new-group]"));
    const input = q<HTMLInputElement>("[data-outline-new-group-form] input")!;
    await typeInto(input, "  Experiments  ");
    await act(async () => { q<HTMLFormElement>("[data-outline-new-group-form]")!.requestSubmit(); });
    expect(f.client.add).toHaveBeenCalledWith({ directionId: "d1", kind: "group", title: "Experiments" }, undefined);
    expect(q("[data-outline-new-group-form]")).toBeNull();
  });

  it("asks which direction where every direction shows", async () => {
    const two = parseOutlineAnswer({ group_by: "direction", view: "all", sections: [
      { key: "d1", label: "One", nodes: [{ id: "g1", direction_id: "d1", kind: "group", title: "G", children: [] }] },
      { key: "d2", label: "Two", nodes: [{ id: "h1", direction_id: "d2", kind: "group", title: "H", children: [] }] },
    ] });
    const f = fakeClient(two);
    await render({ client: f.client, manager: "m2" });
    await press(q("[data-outline-new-group]"));
    const select = q<HTMLSelectElement>("[data-outline-new-group-form] select")!;
    await act(async () => { select.value = "d2"; select.dispatchEvent(new Event("change", { bubbles: true })); });
    await typeInto(q<HTMLInputElement>("[data-outline-new-group-form] input")!, "Later");
    await act(async () => { q<HTMLFormElement>("[data-outline-new-group-form]")!.requestSubmit(); });
    expect(f.client.add).toHaveBeenCalledWith({ directionId: "d2", kind: "group", title: "Later" }, "m2");
  });

  it("merges a group into another: its rows move in order, then the empty group is cleared", async () => {
    const f = fakeClient();
    await render({ client: f.client });
    await press(q('[data-outline-drop-id="g1"] [data-outline-group-merge]'));
    const select = q<HTMLSelectElement>("[data-outline-merge-form] select")!;
    expect([...select.options].map((o) => o.textContent)).toEqual(["Group two"]);
    await press([...host.querySelectorAll("[data-outline-merge-form] button")].find((b) => b.textContent === "Merge")!);
    expect(f.calls.slice(0, 4)).toEqual(["edit a", "edit b", "edit c", "clear g1"]);
    expect(f.edits.map((e) => e.edit.parentId)).toEqual(["g2", "g2", "g2"]);
  });

  it("puts both groups back and reads again when a merge is refused", async () => {
    const f = fakeClient();
    f.client.clear = vi.fn(async () => { throw new Error("refused"); }) as never;
    await render({ client: f.client });
    await press(q('[data-outline-drop-id="g1"] [data-outline-group-merge]'));
    await press([...host.querySelectorAll("[data-outline-merge-form] button")].find((b) => b.textContent === "Merge")!);
    expect(leavesOf("g1")).toEqual(["a", "b", "c"]);
    expect(q('[role="alert"]')).not.toBeNull();
  });

  it("offers merging in All by direction only", async () => {
    const f = fakeClient(answer({ group_by: "day" }));
    await render({ client: f.client, place: "direction-detail", direction: "d1" });
    expect(q("[data-outline-group-merge]")).toBeNull();
  });
});

describe("editing titles in place", () => {
  it("saves once when ✎ is pressed again, keeping the focus in the field", async () => {
    const f = fakeClient();
    await render({ client: f.client });
    const pencil = q('[data-outline-drop-id="g1"] [data-outline-group-rename]')!;
    await press(pencil);
    await typeInto(q<HTMLInputElement>("[data-outline-title-field]")!, "Renamed");
    const md = new MouseEvent("mousedown", { bubbles: true, cancelable: true });
    await act(async () => { pencil.dispatchEvent(md); });
    expect(md.defaultPrevented).toBe(true);
    await press(pencil);
    expect(f.edits).toEqual([{ id: "g1", edit: { title: "Renamed" }, manager: undefined }]);
    expect(q("[data-outline-title-field]")).toBeNull();
  });

  it("gives up on Esc even when the field then loses the focus, and an emptied field keeps the title", async () => {
    const f = fakeClient();
    await render({ client: f.client });
    await press(q('[data-outline-node="a"] [aria-label="Rename"]'));
    const input = q<HTMLInputElement>("[data-outline-title-field]")!;
    await typeInto(input, "Not this");
    await key(input, "Escape");
    await act(async () => { input.dispatchEvent(new FocusEvent("focusout", { bubbles: true })); });
    await press(q('[data-outline-node="a"] [aria-label="Rename"]'));
    await typeInto(q<HTMLInputElement>("[data-outline-title-field]")!, "   ");
    await key(q("[data-outline-title-field]")!, "Enter");
    expect(f.edits).toEqual([]);
    expect(q('[data-outline-node="a"] [data-outline-open]')?.textContent).toBe("Item a");
  });

  it("edits a group or a row on a double press of the whole row, and a double press inside the field keeps what is typed", async () => {
    const f = fakeClient();
    const onOpen = vi.fn();
    await render({ client: f.client, onOpen });
    await act(async () => { q('[data-outline-node="a"] [data-outline-status]')!.dispatchEvent(new MouseEvent("dblclick", { bubbles: true })); });
    expect(q('[data-outline-node="a"] [data-outline-title-field]')).not.toBeNull();
    await key(q("[data-outline-title-field]")!, "Escape");
    await act(async () => { rowOf("g1").dispatchEvent(new MouseEvent("dblclick", { bubbles: true })); });
    const field = q<HTMLInputElement>('[data-outline-drop-id="g1"] [data-outline-title-field]')!;
    await typeInto(field, "Typed");
    await act(async () => { field.dispatchEvent(new MouseEvent("dblclick", { bubbles: true })); field.click(); });
    expect(field.value).toBe("Typed");
    expect(onOpen).not.toHaveBeenCalled();
  });
});

describe("change fences (review follow-ups)", () => {
  it("reads again with the query on screen once a slow write lands after the view changed", async () => {
    const f = fakeClient();
    let land!: () => void;
    f.client.clear = vi.fn(() => new Promise<number>((resolve) => { land = () => resolve(1); })) as never;
    await render({ client: f.client });
    await press(q('[data-outline-node="a"] [aria-label="Clear"]'));
    await press(q('[data-outline-view="unread"]'));
    const reads = f.queries.length;
    await act(async () => { land(); });
    expect(f.queries.length).toBe(reads + 1);
    expect(f.queries.at(-1)?.view).toBe("unread");
  });

  it("does not read again for a slow write once the manager changed", async () => {
    const f = fakeClient();
    let land!: () => void;
    f.client.clear = vi.fn(() => new Promise<number>((resolve) => { land = () => resolve(1); })) as never;
    await render({ client: f.client, manager: "m1" });
    await press(q('[data-outline-node="a"] [aria-label="Clear"]'));
    await render({ client: f.client, manager: "m2" });
    const reads = f.queries.length;
    await act(async () => { land(); });
    expect(f.queries.length).toBe(reads);
  });

  it("drops a refused change of the last manager: no alert, nothing put back, no read", async () => {
    const f = fakeClient();
    let refuse!: () => void;
    f.client.edit = vi.fn(() => new Promise((_, reject) => { refuse = () => reject(new Error("refused")); })) as never;
    await render({ client: f.client, manager: "m1" });
    await press(q('[data-outline-node="a"] [aria-label="Rename"]'));
    await typeInto(q<HTMLInputElement>("[data-outline-title-field]")!, "Mine");
    await key(q("[data-outline-title-field]")!, "Enter");
    f.set(answer({ sections: [{ key: "d1", nodes: [{ id: "g1", direction_id: "d1", kind: "group", title: "G", children: [leaf("a", 0, { title: "Of m2" })] }] }] }));
    await render({ client: f.client, manager: "m2" });
    const reads = f.queries.length;
    await act(async () => { refuse(); });
    expect(q('[data-outline-node="a"] [data-outline-open]')?.textContent).toBe("Of m2");
    expect(q('[role="alert"]')).toBeNull();
    expect(f.queries.length).toBe(reads);
  });

  it("never puts an older refused title over a newer rename", async () => {
    const f = fakeClient();
    const answers: Array<{ ok: () => void; no: () => void }> = [];
    f.client.edit = vi.fn(() => new Promise((resolve, reject) => { answers.push({ ok: () => resolve({} as never), no: () => reject(new Error("refused")) }); })) as never;
    await render({ client: f.client });
    for (const title of ["First", "Second"]) {
      await press(q('[data-outline-node="a"] [aria-label="Rename"]'));
      await typeInto(q<HTMLInputElement>("[data-outline-title-field]")!, title);
      await key(q("[data-outline-title-field]")!, "Enter");
    }
    await act(async () => { answers[0]!.no(); });
    expect(q('[data-outline-node="a"] [data-outline-open]')?.textContent).toBe("Second");
    const reads = f.queries.length;
    await act(async () => { answers[1]!.ok(); });
    expect(f.queries.length).toBe(reads + 1); // the outline is read once the newer rename has landed
  });
});

describe("review follow-ups of Phase 3", () => {
  const byText = (sel: string, text: string) => [...host.querySelectorAll<HTMLElement>(sel)].find((b) => b.textContent === text) ?? null;
  const mergeG1 = async () => {
    await press(q('[data-outline-drop-id="g1"] [data-outline-group-merge]'));
    await press(byText("[data-outline-merge-form] button", "Merge"));
  };
  const splitB = async () => {
    await down("b");
    await over(rowOf("a"));
    await over(q('[data-outline-drop="new"]'));
    await up();
  };
  /** d1 in Cleared: g1 holds s1 (whose rows are all cleared) and the cleared row y. */
  const clearedOfG1 = () => parseOutlineAnswer({ group_by: "direction", view: "cleared", today: "2026-12-22",
    sections: [{ key: "d1", nodes: [
      { id: "g1", direction_id: "d1", kind: "group", title: "Group one", sort_order: 0, children: [
        { id: "s1", direction_id: "d1", kind: "subgroup", title: "Sub", sort_order: 5, children: [leaf("x", 0, { cleared_at: "2026-12-21T10:00:00Z" })] },
        leaf("y", 6, { cleared_at: "2026-12-21T10:00:00Z" }),
      ] },
    ] }],
    counts: { all: 4, unread: 4, read: 0, active_blocked: 0, cleared: 2 } });
  /** The answer by view, recording every query. */
  const byView = (f: ReturnType<typeof fakeClient>, of: (q: OutlineQuery) => OutlineAnswer | Promise<OutlineAnswer>) => {
    f.client.list = vi.fn(async (query: OutlineQuery) => { f.queries.push(query); return of(query); }) as never;
  };

  it("moves the children All leaves out (a subgroup of cleared rows, a cleared row) into the target before clearing the source", async () => {
    const f = fakeClient();
    byView(f, (query) => {
      if (query.view !== "cleared") return answer();
      f.calls.push("read cleared");
      return clearedOfG1();
    });
    await render({ client: f.client });
    await mergeG1();
    // Cleared is read before any move, then the drawn children, the hidden ones, and last the source is cleared.
    expect(f.calls.slice(0, 7)).toEqual(["read cleared", "edit a", "edit b", "edit c", "edit s1", "edit y", "clear g1"]);
    expect(f.queries.find((query) => query.view === "cleared")).toMatchObject({ direction: "d1", view: "cleared", groupBy: "direction" });
    expect(f.edits.slice(3)).toMatchObject([
      { id: "s1", edit: { parentId: "g2", sortOrder: 4 * OUTLINE_SORT_STEP } },
      { id: "y", edit: { parentId: "g2", sortOrder: 5 * OUTLINE_SORT_STEP } },
    ]);
    expect(f.edits[3]!.edit.kind).toBeUndefined();
    expect(q('[role="alert"]')).toBeNull();
  });

  it("changes nothing when Cleared cannot be read, and puts the groups back", async () => {
    const f = fakeClient();
    byView(f, (query) => { if (query.view === "cleared") throw new Error("offline"); return answer(); });
    await render({ client: f.client });
    await mergeG1();
    expect(f.calls).toEqual([]); // nothing moved and nothing cleared: no half-applied merge on the hub
    expect(leavesOf("g1")).toEqual(["a", "b", "c"]);
    expect(q('[role="alert"]')).not.toBeNull();
    expect(f.queries.at(-1)?.view).toBe("all"); // read again
  });

  it("does not clear the source when a hidden child cannot be moved", async () => {
    const f = fakeClient();
    byView(f, (query) => (query.view === "cleared" ? clearedOfG1() : answer()));
    const edit = f.client.edit;
    f.client.edit = vi.fn(async (id: string, e: OutlineNodeEdit, m?: string) => {
      if (id === "y") throw new Error("refused");
      return edit(id, e, m);
    }) as never;
    await render({ client: f.client });
    await mergeG1();
    expect(f.calls).toEqual(["edit a", "edit b", "edit c", "edit s1"]);
    expect(q('[role="alert"]')).not.toBeNull();
  });

  /** All: g1 (a, b, c), g2 (d); any other query: only g9 (z). */
  const otherAnswer = () => parseOutlineAnswer({ group_by: "direction", view: "unread", today: "2026-12-22",
    sections: [{ key: "d1", nodes: [{ id: "g9", direction_id: "d1", kind: "group", title: "Other", sort_order: 0, children: [leaf("z", 0)] }] }],
    counts: { all: 1, unread: 1, read: 0, active_blocked: 0, cleared: 0 } });

  for (const [name, change, props] of [
    ["view", () => press(q('[data-outline-view="unread"]')), {}],
    ["grouping", () => press(byText("[aria-pressed]", "By day")), {}],
    ["scope", () => press(byText("[aria-pressed]", "Show all")), { place: "main-chat" as const, direction: "d1" }],
  ] as const) {
    it(`never draws the old tree back over a new ${name} when a pending move is refused and the read fails`, async () => {
      const f = fakeClient();
      let refuse!: () => void;
      let readFails = false;
      byView(f, () => {
        if (readFails) throw new Error("offline");
        const first = f.queries.length === 1;
        return first ? answer(name === "scope" ? { group_by: "day" } : {}) : otherAnswer();
      });
      f.client.edit = vi.fn(() => new Promise((_, reject) => { refuse = () => reject(new Error("refused")); })) as never;
      await render({ client: f.client, ...props });
      if (name === "scope") {
        await key(handle("c"), "ArrowUp");
      } else {
        await down("c");
        await over(rowOf("a"), 0.25);
        await up();
      }
      await change();
      expect(q('[data-outline-node="z"]')).not.toBeNull();
      readFails = true;
      await act(async () => { refuse(); });
      expect(q('[data-outline-node="a"]')).toBeNull();
      expect(q('[data-outline-node="z"]')).not.toBeNull();
      expect(q('[role="alert"]')).not.toBeNull();
    });
  }

  it("does not draw the old view back when a new group made while switching to All is refused", async () => {
    const f = fakeClient();
    let readFails = false;
    byView(f, (query) => { if (readFails) throw new Error("offline"); return query.view === "all" ? otherAnswer() : answer(); });
    let refuse!: () => void;
    f.client.add = vi.fn(() => new Promise((_, reject) => { refuse = () => reject(new Error("refused")); })) as never;
    await render({ client: f.client, place: "direction-detail", direction: "d1" });
    await press(q('[data-outline-view="unread"]'));
    expect(q('[data-outline-node="a"]')).not.toBeNull();
    await press(q("[data-outline-new-group]"));
    await typeInto(q<HTMLInputElement>("[data-outline-new-group-form] input")!, "Later");
    await act(async () => { q<HTMLFormElement>("[data-outline-new-group-form]")!.requestSubmit(); });
    expect(q('[data-outline-node="z"]')).not.toBeNull();
    readFails = true;
    await act(async () => { refuse(); });
    expect(q('[data-outline-node="a"]')).toBeNull();
    expect(q('[data-outline-node="z"]')).not.toBeNull();
  });

  /** After the split's move failed: d1 with new-g holding b (saved) or empty (not saved). */
  const afterSplit = (saved: boolean) => parseOutlineAnswer({ group_by: "direction", view: "all", today: "2026-12-22",
    sections: [{ key: "d1", nodes: [
      { id: "g1", direction_id: "d1", kind: "group", title: "Group one", sort_order: 0, children: saved ? [leaf("a", 0), leaf("c", 2)] : [leaf("a", 0), leaf("b", 1), leaf("c", 2)] },
      { id: "g2", direction_id: "d1", kind: "group", title: "Group two", sort_order: 1, children: [leaf("d", 0)] },
      { id: "new-g", direction_id: "d1", kind: "group", title: "Item b", sort_order: 2, children: saved ? [leaf("b", 0)] : [] },
    ] }],
    counts: { all: 4, unread: 4, read: 0, active_blocked: 0, cleared: 0 } });

  it("clears the new group at once when the hub refused the split's move (4xx), without reading first", async () => {
    const f = fakeClient();
    f.client.edit = vi.fn(async () => { throw new ApiError(404, "not found", { code: "not_found" }); }) as never;
    await render({ client: f.client });
    await splitB();
    expect(f.calls).toEqual(["add group Item b", "clear new-g"]);
    expect(f.queries.length).toBe(2); // the first read and the one after the refusal
    expect(q('[role="alert"]')).not.toBeNull();
  });

  for (const [name, error] of [["a 5xx", new ApiError(502, "bad gateway", {}, false)], ["a lost connection", new TypeError("Failed to fetch")]] as const) {
    it(`keeps a split that was saved although its answer was ${name}: nothing cleared, no alert`, async () => {
      const f = fakeClient();
      f.client.edit = vi.fn(async () => { f.set(afterSplit(true)); throw error; }) as never;
      await render({ client: f.client });
      await splitB();
      expect(f.calls).toEqual(["add group Item b"]);
      expect(f.queries[1]).toMatchObject({ direction: "d1", view: "all", groupBy: "direction" });
      expect(q('[role="alert"]')).toBeNull();
      expect(leavesOf("new-g")).toEqual(["b"]);
    });
  }

  it("clears the new group after a 5xx once a read shows it empty and the row still where it was", async () => {
    const f = fakeClient();
    f.client.edit = vi.fn(async () => { f.set(afterSplit(false)); throw new ApiError(500, "internal", { code: "internal" }); }) as never;
    await render({ client: f.client });
    await splitB();
    expect(f.calls).toEqual(["add group Item b", "clear new-g"]);
    expect(q('[role="alert"]')).not.toBeNull();
  });

  it("clears nothing after a 5xx when the read that would tell also fails", async () => {
    const f = fakeClient();
    let readFails = false;
    byView(f, () => { if (readFails) throw new Error("offline"); return answer(); });
    f.client.edit = vi.fn(async () => { readFails = true; throw new ApiError(503, "unavailable", {}, false); }) as never;
    await render({ client: f.client });
    await splitB();
    expect(f.calls).toEqual(["add group Item b"]);
    expect(q('[role="alert"]')).not.toBeNull();
  });
});
