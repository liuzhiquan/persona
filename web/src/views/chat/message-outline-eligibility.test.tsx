// @vitest-environment jsdom
// The shared "+ Add to outline" eligibility (#38708): a direction's or the main conversation of the shown manager only,
// following the shown manager as it changes.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { chooseManager } from "../../lib/manager-choice";

const storeState = vi.hoisted(() => ({ current: { assistant: { main: "main-1", leaders: ["dir-1"] } } as Record<string, unknown> }));
vi.mock("../../lib/store", () => ({ useStore: (pick: (s: unknown) => unknown) => pick(storeState.current) }));

import { useMessageOutlineDirection } from "./message-outline-eligibility";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root;
let host: HTMLDivElement;
let seen: (string | undefined)[] = [];

function Probe({ conversation, manager }: { conversation?: string; manager?: string }) {
  seen.push(useMessageOutlineDirection(conversation, manager));
  return null;
}
const render = (conversation?: string, manager?: string) => act(() => root.render(<Probe conversation={conversation} manager={manager} />));
const last = () => seen[seen.length - 1];

beforeEach(() => {
  seen = [];
  localStorage.clear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  act(() => chooseManager(null));
});

describe("useMessageOutlineDirection", () => {
  it("is the direction's id for a direction's conversation and \"\" for the main one", () => {
    render("dir-1");
    expect(last()).toBe("dir-1");
    render("main-1");
    expect(last()).toBe("");
  });

  it("is undefined for a plain conversation and for none", () => {
    render("plain-chat");
    expect(last()).toBeUndefined();
    render(undefined);
    expect(last()).toBeUndefined();
  });

  it("is undefined for another manager's conversation, and follows the shown manager as it changes", () => {
    render("dir-1", "m-other");
    expect(last()).toBeUndefined();
    act(() => chooseManager("m-other"));
    expect(last()).toBe("dir-1");
    act(() => chooseManager(null));
    expect(last()).toBeUndefined();
  });
});
