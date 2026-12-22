// @vitest-environment jsdom
// The outline reads and changes the rows of the manager it shows, and its rows lead to that manager's conversations:
// the Overview follows the switcher, a direction's page its `?manager=`, a pinned outline its conversation's manager.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n } from "../../i18n";
import { DOUBLE_PRESS_MS } from "../../lib/click-intent";
import { chooseManager, MANAGER_HEADER, resetManagerChoice, setRosterDefault } from "../../lib/manager-choice";
import { OUTLINE_PATH } from "../../lib/overview-outline";

const apiMock = vi.hoisted(() => vi.fn());
const pageMock = vi.hoisted(() => vi.fn((sid: string, _mid?: string, manager?: string, at?: string) => ({ name: "persona", sid, manager, at })));
const navigateMock = vi.hoisted(() => vi.fn());
vi.mock("../../lib/api", async (original) => ({ ...await original<typeof import("../../lib/api")>(), api: apiMock }));
vi.mock("../../lib/conversation-page", async (original) => ({ ...await original<typeof import("../../lib/conversation-page")>(), conversationPage: pageMock }));
vi.mock("../../lib/router", async (original) => ({ ...await original<typeof import("../../lib/router")>(), navigate: navigateMock }));
vi.mock("../../lib/store", () => ({ useStore: (pick: (s: unknown) => unknown) => pick({ assistant: { main: "main-1" } }) }));

import OverviewOutline, { DirectionDetailOutline } from "./OverviewOutline";
import { PinnedOutline } from "./PinnedOutline";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

/** Each manager's outline holds one row named after it. */
function outlineOf(manager: string | undefined) {
  const who = manager ?? "default";
  return {
    group_by: "direction", view: "all",
    sections: [{ key: "d1", label: "Direction one", nodes: [{ id: `n-${who}`, kind: "question", title: `Row of ${who}`, source_conversation_id: `c-${who}`, source_message_anchor: "segment:1" }] }],
    counts: { all: 1 },
  };
}

const managerOf = (init: { headers?: Record<string, string> } | undefined) => init?.headers?.[MANAGER_HEADER];
const outlineReads = () => apiMock.mock.calls.filter(([path, init]) => path === OUTLINE_PATH && !init?.method).map(([, init]) => managerOf(init));

let root: Root;
let host: HTMLDivElement;
beforeAll(async () => {
  await initI18n("en");
});
beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  resetManagerChoice();
  localStorage.clear();
  apiMock.mockReset();
  apiMock.mockImplementation(async (path: string, init?: { headers?: Record<string, string> }) => (path === OUTLINE_PATH ? outlineOf(managerOf(init)) : { changed: 1 }));
  pageMock.mockClear();
  navigateMock.mockReset();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  resetManagerChoice();
  vi.useRealTimers();
});

const render = async (node: React.ReactNode) => act(async () => { root.render(node); });
const rows = () => [...host.querySelectorAll("[data-outline-node]")].map((r) => r.getAttribute("data-outline-node"));
const openRow = async (id: string) => {
  await act(async () => { host.querySelector<HTMLElement>(`[data-outline-node="${id}"] [data-outline-open]`)!.click(); });
  await act(async () => { vi.advanceTimersByTime(DOUBLE_PRESS_MS); });
};

describe("outline manager scoping", () => {
  it("names no manager before the roster names the default, then reads again from the real default", async () => {
    await render(<OverviewOutline />);
    // the placeholder default (`assistant`) is never sent: the hub answers for its own default
    expect(outlineReads()).toEqual([undefined]);
    expect(rows()).toEqual(["n-default"]);
    await openRow("n-default");
    expect(pageMock).toHaveBeenLastCalledWith("c-default", undefined, undefined, "segment:1");
    await act(async () => { setRosterDefault("m-default"); });
    expect(outlineReads()).toEqual([undefined, "m-default"]);
    expect(rows()).toEqual(["n-m-default"]);
  });

  it("names no placeholder on a direction's page before the roster is read", async () => {
    await render(<DirectionDetailOutline direction="d1" />);
    expect(outlineReads()).toEqual([undefined]);
  });

  it("reads the Overview's outline from the picked manager again after a switch, and its rows open that manager's conversations", async () => {
    await render(<OverviewOutline />);
    expect(rows()).toEqual(["n-default"]);
    await act(async () => { chooseManager("m2"); });
    expect(outlineReads().at(-1)).toBe("m2");
    expect(rows()).toEqual(["n-m2"]);
    await openRow("n-m2");
    expect(pageMock).toHaveBeenLastCalledWith("c-m2", undefined, "m2", "segment:1");
  });

  it("changes a row of the manager shown, not the switcher's pick", async () => {
    chooseManager("picked");
    await render(<DirectionDetailOutline direction="d1" manager="m2" />);
    expect(outlineReads()).toEqual(["m2"]);
    await openRow("n-m2");
    expect(pageMock).toHaveBeenLastCalledWith("c-m2", undefined, "m2", "segment:1");
    await act(async () => { host.querySelector<HTMLElement>('[data-outline-node="n-m2"] [aria-label="Clear"]')!.click(); });
    const clear = apiMock.mock.calls.find(([path]) => String(path).endsWith("/clear"));
    expect(managerOf(clear?.[1])).toBe("m2");
  });

  it("reads afresh when a direction's page names another manager, never drawing the last one's rows", async () => {
    let release: (() => void) | undefined;
    await render(<DirectionDetailOutline direction="d1" manager="m2" />);
    expect(rows()).toEqual(["n-m2"]);
    apiMock.mockImplementation((path: string, init?: { headers?: Record<string, string> }) =>
      new Promise((resolve) => { release = () => resolve(path === OUTLINE_PATH ? outlineOf(managerOf(init)) : {}); }));
    await render(<DirectionDetailOutline direction="d1" manager="m3" />);
    expect(rows()).toEqual([]);
    await act(async () => { release?.(); });
    expect(rows()).toEqual(["n-m3"]);
  });

  it("scopes a pinned outline to its conversation's manager and opens rows there", async () => {
    await render(<PinnedOutline conversation="dir-1" main={false} manager="m2" />);
    expect(outlineReads()).toEqual(["m2"]);
    await openRow("n-m2");
    expect(pageMock).toHaveBeenLastCalledWith("c-m2", undefined, "m2", "segment:1");
    expect(navigateMock).toHaveBeenCalled();
  });
});
