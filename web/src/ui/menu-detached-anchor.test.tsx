// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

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

import { Menu, type MenuItem } from "./atoms";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
let anchor: HTMLButtonElement;
const originalAnimate = Object.getOwnPropertyDescriptor(Element.prototype, "animate");

function stubAnimate() {
  Object.defineProperty(Element.prototype, "animate", {
    configurable: true,
    writable: true,
    value() {
      return { finished: Promise.resolve(), cancel() {} } as unknown as Animation;
    },
  });
}

const settle = async () => {
  await act(async () => {
    await Promise.resolve();
  });
};

const baseItems: MenuItem[] = [
  { key: "a", label: "Alpha", onSelect: () => {} },
  { key: "b", label: "Beta", onSelect: () => {} },
];

beforeEach(() => {
  stubAnimate();
  host = document.createElement("div");
  anchor = document.createElement("button");
  anchor.getBoundingClientRect = () =>
    ({ left: 400, right: 440, top: 180, bottom: 204, width: 40, height: 24, x: 400, y: 180, toJSON: () => ({}) }) as DOMRect;
  document.body.append(host, anchor);
  root = createRoot(host);
});

afterEach(async () => {
  act(() => root.unmount());
  await settle();
  host.remove();
  anchor.remove();
  document.querySelectorAll("[data-menu-leaving]").forEach((el) => el.remove());
  if (originalAnimate) Object.defineProperty(Element.prototype, "animate", originalAnimate);
  else delete (Element.prototype as { animate?: unknown }).animate;
});

describe("MenuPanel detached and invalid anchor handling (#38815)", () => {
  it("keeps its prior placement, requests close, and skips exit clone when anchor detaches and items change", async () => {
    const onClose = vi.fn();
    act(() => root.render(<Menu anchor={anchor} align="right" width={200} onClose={onClose} items={baseItems} />));

    const panel = document.querySelector<HTMLElement>("[data-menu]")!;
    expect(panel).not.toBeNull();
    const initialLeft = panel.style.left;
    const initialTop = panel.style.top;
    expect(initialLeft).not.toBe("8px");
    expect(initialTop).not.toBe("8px");

    // Simulate the sidebar direction row unmounting (detached anchor returns 0,0,0,0) while items.length changes.
    anchor.remove();
    anchor.getBoundingClientRect = () =>
      ({ left: 0, right: 0, top: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect;

    act(() => root.render(<Menu anchor={anchor} align="right" width={200} onClose={onClose} items={[baseItems[0]]} />));

    expect(panel.style.left).toBe(initialLeft);
    expect(panel.style.top).toBe(initialTop);
    expect(panel.style.left).not.toBe("8px");
    expect(panel.style.top).not.toBe("8px");
    expect(onClose).toHaveBeenCalledTimes(1);

    act(() => root.render(null));
    await settle();
    expect(document.querySelector("[data-menu-leaving]")).toBeNull();
  });

  it("stays hidden, requests close, and skips exit clone when mounted with an already detached anchor", async () => {
    anchor.remove();
    anchor.getBoundingClientRect = () =>
      ({ left: 0, right: 0, top: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect;

    const onClose = vi.fn();
    act(() => root.render(<Menu anchor={anchor} align="right" width={200} onClose={onClose} items={baseItems} />));

    const panel = document.querySelector<HTMLElement>("[data-menu]")!;
    expect(panel.style.visibility).toBe("hidden");
    expect(panel.style.left).not.toBe("8px");
    expect(panel.style.top).not.toBe("8px");
    expect(onClose).toHaveBeenCalledTimes(1);

    act(() => root.render(null));
    await settle();
    expect(document.querySelector("[data-menu-leaving]")).toBeNull();
  });

  it("does not jump to (8px, 8px) or clone a leaving copy when a connected anchor collapses to an empty zero rect", async () => {
    const onClose = vi.fn();
    act(() => root.render(<Menu anchor={anchor} align="right" width={200} onClose={onClose} items={baseItems} />));

    const panel = document.querySelector<HTMLElement>("[data-menu]")!;
    const initialLeft = panel.style.left;
    const initialTop = panel.style.top;
    expect(initialLeft).not.toBe("8px");
    expect(initialTop).not.toBe("8px");

    anchor.getBoundingClientRect = () =>
      ({ left: 0, right: 0, top: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect;

    act(() => root.render(<Menu anchor={anchor} align="right" width={200} onClose={onClose} items={[baseItems[0]]} />));

    expect(panel.style.left).toBe(initialLeft);
    expect(panel.style.top).toBe(initialTop);

    act(() => root.render(null));
    await settle();
    expect(document.querySelector("[data-menu-leaving]")).toBeNull();
  });
});
